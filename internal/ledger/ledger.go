// Package ledger is the resolved fact: what is actually present right now,
// where, with what checksum, and whether it is healthy.
//
// ADR-0002: SQLite is authoritative; a plain-text mirror is regenerated after
// every mutating command and never read back. The mirror exists because the
// whole point of the pantry is to be legible when things are broken, and a
// ledger you can only read by running a binary that may not run is a ledger
// that fails in exactly the scenario it was built for.
package ledger

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/gostega/code-pantry/internal/model"
	_ "modernc.org/sqlite" // pure Go, no cgo — ADR-0001
)

// Presence is where one item's bytes were last seen on one target.
type Presence struct {
	CID          string
	TargetID     string
	Path         string
	SizeBytes    int64
	SHA256       string
	LastSeen     time.Time
	TargetOnline bool

	// Version is what these bytes are called upstream: a release's tag, or for a
	// git mirror its latest tag and commit date. It belongs to the copy and not
	// to the item because two copies of one item can be different versions, and
	// "which one is on this stick" is the question. Empty means not known.
	Version string

	// VerifiedAt is when the bytes were last actually re-read and hashed, and
	// VerifyResult what came of it. Distinct from LastSeen on purpose: seeing
	// that a file is still there is not the same as knowing it still says what
	// it said, and conflating the two is how bit-rot goes unnoticed for years.
	VerifiedAt   time.Time
	VerifyResult VerifyResult
}

// VerifyResult is what the last verification concluded.
type VerifyResult string

const (
	// VerifyUnknown: never verified. The starting state, and not a problem —
	// just an absence of evidence.
	VerifyUnknown VerifyResult = ""
	// VerifyOK: re-read and the checksum matched.
	VerifyOK VerifyResult = "ok"
	// VerifyMismatch: re-read and the checksum did NOT match. The bytes on the
	// disk are not the bytes the ledger recorded.
	VerifyMismatch VerifyResult = "mismatch"
	// VerifyMissing: the file the ledger points at was not there to read.
	VerifyMissing VerifyResult = "missing"
	// VerifyUnreadable: it is there and could not be read. Not the same as
	// missing, and not the same as wrong.
	VerifyUnreadable VerifyResult = "unreadable"
)

// Bad reports whether this result is one somebody has to look at.
func (v VerifyResult) Bad() bool {
	return v == VerifyMismatch || v == VerifyMissing || v == VerifyUnreadable
}

// Row is an item as the ledger knows it, joined with what is known about its
// copies.
type Row struct {
	model.Item
	Copies    []Presence
	FirstSeen time.Time
	LastSeen  time.Time
}

// PresentSomewhere reports whether any copy is known, online or not.
//
// The distinction ADR-0004 insists on: an item on an unplugged drive is
// PRESENT-ELSEWHERE, never MISSING. Only an item with no known copy at all is
// actually absent.
func (r Row) PresentSomewhere() bool { return len(r.Copies) > 0 }

// PresentOnline reports whether a copy is reachable right now.
func (r Row) PresentOnline() bool {
	for _, c := range r.Copies {
		if c.TargetOnline {
			return true
		}
	}
	return false
}

// Store is the ledger database.
type Store struct {
	db   *sql.DB
	path string
}

const schema = `
CREATE TABLE IF NOT EXISTS items (
  cid             TEXT PRIMARY KEY,
  name            TEXT NOT NULL,
  kind            TEXT NOT NULL,
  driver          TEXT NOT NULL,
  storage_class   TEXT NOT NULL,
  grp             TEXT NOT NULL DEFAULT '',
  priority        TEXT NOT NULL DEFAULT '',
  bootstrap_role  TEXT NOT NULL DEFAULT '',
  recoverability  TEXT NOT NULL,
  classification  TEXT NOT NULL,
  source_url      TEXT NOT NULL DEFAULT '',
  source_repo     TEXT NOT NULL DEFAULT '',
  notes           TEXT NOT NULL DEFAULT '',
  first_seen      TEXT NOT NULL,
  last_seen       TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS items_name ON items(name);
CREATE INDEX IF NOT EXISTS items_recoverability ON items(recoverability);
CREATE INDEX IF NOT EXISTS items_classification ON items(classification);

CREATE TABLE IF NOT EXISTS presence (
  cid         TEXT NOT NULL,
  target_id   TEXT NOT NULL,
  path        TEXT NOT NULL,
  size_bytes  INTEGER NOT NULL DEFAULT 0,
  sha256      TEXT NOT NULL DEFAULT '',
  last_seen   TEXT NOT NULL,
  PRIMARY KEY (cid, target_id)
);

CREATE TABLE IF NOT EXISTS targets (
  cid        TEXT PRIMARY KEY,
  id         TEXT NOT NULL UNIQUE,
  label      TEXT NOT NULL DEFAULT '',
  root       TEXT NOT NULL DEFAULT '',
  online     INTEGER NOT NULL DEFAULT 0,
  last_seen  TEXT NOT NULL
);

-- review holds what a human decided about a discovery, separately from the
-- item row itself. Separate because these are DECISIONS about an item, not
-- facts about it: a snooze has an expiry, an ignore has a reason, and neither
-- belongs in a table whose job is "what is actually on the disk".
--
-- ADR-0003 is untouched by this. Recording that you ignored something is not
-- writing inventory.yaml; adopting is still a fragment you paste.
CREATE TABLE IF NOT EXISTS review (
  cid            TEXT PRIMARY KEY,
  snoozed_until  TEXT NOT NULL DEFAULT '',
  reason         TEXT NOT NULL DEFAULT '',
  decided_at     TEXT NOT NULL
);

-- generation increments on every mutating command. The text mirror records the
-- generation it was written from, so status can tell you it is stale rather
-- than quietly trusting it (ADR-0002).
CREATE TABLE IF NOT EXISTS meta (
  key    TEXT PRIMARY KEY,
  value  TEXT NOT NULL
);
`

// Open opens or creates the ledger.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// The ledger is written by one process at a time, but a scan holds a write
	// transaction for a while. WAL keeps a concurrent read (a `status` in
	// another terminal) from blocking.
	for _, pragma := range []string{
		// First, so that it covers the rest: two drives plugged in together
		// open the ledger together, and one waits for the other.
		"PRAGMA busy_timeout=10000",
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("creating schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrating schema: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// migrate adds columns to tables that already exist.
//
// `CREATE TABLE IF NOT EXISTS` does nothing to a table that is already there,
// so a new column never appears in a ledger written by an older build. That
// matters here more than in most programs: the whole premise is that a pantry
// created two years ago still opens, and refusing to run against it would be
// the tool failing at the one moment it exists for.
//
// Additive only, and each step is idempotent. Nothing here drops or rewrites a
// column, so an older binary opening a newer ledger simply ignores what it does
// not know about.
func migrate(db *sql.DB) error {
	for _, m := range []struct{ table, column, decl string }{
		{"presence", "verified_at", "TEXT NOT NULL DEFAULT ''"},
		{"presence", "verify_result", "TEXT NOT NULL DEFAULT ''"},
		// Space figures are LAST-KNOWN, not current: they are measured while a
		// medium is attached and kept so an unplugged drive can still answer
		// "how full were you" with a date instead of a zero (TASK-28, AC #6).
		{"targets", "capacity_bytes", "INTEGER NOT NULL DEFAULT 0"},
		{"targets", "free_bytes", "INTEGER NOT NULL DEFAULT 0"},
		{"targets", "space_seen", "TEXT NOT NULL DEFAULT ''"},
		{"presence", "version", "TEXT NOT NULL DEFAULT ''"},
		// When place last left nothing missing on the medium. Not the date its
		// catalogue was written, which every scan moves on (GitHub issue 1).
		{"targets", "filled_at", "TEXT NOT NULL DEFAULT ''"},
		{"targets", "always_connected", "INTEGER NOT NULL DEFAULT 0"},
	} {
		has, err := hasColumn(db, m.table, m.column)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s",
			m.table, m.column, m.decl)); err != nil {
			return fmt.Errorf("adding %s.%s: %w", m.table, m.column, err)
		}
	}
	return nil
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) Close() error { return s.db.Close() }

const stamp = time.RFC3339

// UpsertItem records an item, preserving its cid and first-seen date.
//
// The cid is the identity: an item that changes name keeps its row. ADR-0008
// says a cid is forever, so this never writes a new one over an existing one.
func (s *Store) UpsertItem(it model.Item) error {
	now := time.Now().UTC().Format(stamp)
	_, err := s.db.Exec(`
INSERT INTO items (cid,name,kind,driver,storage_class,grp,priority,bootstrap_role,
                   recoverability,classification,source_url,source_repo,notes,
                   first_seen,last_seen)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(cid) DO UPDATE SET
  name=excluded.name, kind=excluded.kind, driver=excluded.driver,
  storage_class=excluded.storage_class, grp=excluded.grp,
  priority=excluded.priority, bootstrap_role=excluded.bootstrap_role,
  recoverability=excluded.recoverability, classification=excluded.classification,
  source_url=excluded.source_url, source_repo=excluded.source_repo,
  notes=excluded.notes, last_seen=excluded.last_seen`,
		it.CID, it.Name, it.Kind, it.Driver, it.StorageClass, it.Group,
		it.Priority, it.BootstrapRole, it.Recoverability, it.Classification,
		it.Source.URL, it.SourceRepo, it.Notes, now, now)
	return err
}

// FindByName returns an existing item's cid, so that reloading the inventory
// reuses the cid already minted rather than creating a duplicate row each run.
func (s *Store) FindByName(name string) (string, bool) {
	var cid string
	err := s.db.QueryRow(`SELECT cid FROM items WHERE name = ?`, name).Scan(&cid)
	if err != nil {
		return "", false
	}
	return cid, true
}

// NameOf is the name of the item that has a cid, if any has.
func (s *Store) NameOf(cid string) (name string, found bool) {
	err := s.db.QueryRow(`SELECT name FROM items WHERE cid = ?`, cid).Scan(&name)
	return name, err == nil
}

// RecordPresence notes that an item's bytes were seen on a target.
//
// An observation that carries no checksum does NOT erase the one already
// recorded. Plenty of honest observations have nothing to say about a checksum —
// scan skips hashing anything over its size limit, and a routine sync does not
// re-read a file it decided to retain — and treating "I did not look" as "there
// is no checksum" would quietly strip the sums off the largest and least
// replaceable items in the pantry. Keeping last-known-good state per item is the
// failure model spec.md §10 asks for.
//
// A version is kept the same way, but only while the size is unchanged: bytes
// that have become something else are no longer the version they were.
func (s *Store) RecordPresence(p Presence) error {
	_, err := s.db.Exec(`
INSERT INTO presence (cid,target_id,path,size_bytes,sha256,version,last_seen)
VALUES (?,?,?,?,?,?,?)
ON CONFLICT(cid,target_id) DO UPDATE SET
  path=excluded.path, size_bytes=excluded.size_bytes,
  sha256=CASE WHEN excluded.sha256 = '' THEN presence.sha256 ELSE excluded.sha256 END,
  version=CASE WHEN excluded.version = '' AND excluded.size_bytes = presence.size_bytes
               THEN presence.version ELSE excluded.version END,
  last_seen=excluded.last_seen`,
		p.CID, p.TargetID, p.Path, p.SizeBytes, p.SHA256, p.Version,
		time.Now().UTC().Format(stamp))
	return err
}

// SetVersion says which version a copy is, including that nobody knows.
func (s *Store) SetVersion(cid, targetID, version string) error {
	_, err := s.db.Exec(`UPDATE presence SET version=? WHERE cid=? AND target_id=?`, version, cid, targetID)
	return err
}

// PresenceAt returns where an item's bytes were last seen on one target.
//
// The path is what makes a relocation detectable: an item that has been renamed
// or reclassified has a new RelPath, and comparing the two is how the tool
// notices the bytes did not move with the decision.
func (s *Store) PresenceAt(cid, targetID string) (Presence, bool) {
	var p Presence
	var seen string
	var verified, result string
	err := s.db.QueryRow(`
SELECT cid,target_id,path,size_bytes,sha256,last_seen,verified_at,verify_result,version
FROM presence WHERE cid = ? AND target_id = ?`, cid, targetID).
		Scan(&p.CID, &p.TargetID, &p.Path, &p.SizeBytes, &p.SHA256, &seen, &verified, &result, &p.Version)
	if err != nil {
		return Presence{}, false
	}
	p.LastSeen, _ = time.Parse(stamp, seen)
	if verified != "" {
		p.VerifiedAt, _ = time.Parse(stamp, verified)
	}
	p.VerifyResult = VerifyResult(result)
	return p, true
}

// Review is what a human decided about a discovery.
type Review struct {
	CID          string
	SnoozedUntil time.Time
	Reason       string
	DecidedAt    time.Time
}

// Snoozed reports whether this decision is still suppressing the item.
func (r Review) Snoozed(now time.Time) bool {
	return !r.SnoozedUntil.IsZero() && now.Before(r.SnoozedUntil)
}

// Snooze suppresses an item until a date without marking it ignored.
//
// The distinction matters: `ignored` is a decision with a reason attached and
// it is permanent until reversed, whereas a snooze is "not now". Collapsing
// them would mean the only way to clear today's noise is to make a permanent
// claim about something you have not looked at yet.
func (s *Store) Snooze(cid string, until time.Time, reason string) error {
	_, err := s.db.Exec(`
INSERT INTO review (cid, snoozed_until, reason, decided_at) VALUES (?,?,?,?)
ON CONFLICT(cid) DO UPDATE SET
  snoozed_until=excluded.snoozed_until, reason=excluded.reason, decided_at=excluded.decided_at`,
		cid, until.UTC().Format(stamp), reason, time.Now().UTC().Format(stamp))
	return err
}

// SetClassification records a review verdict against an item.
//
// It writes to the LEDGER, which is fact about what has been decided — never to
// inventory.yaml, which is the maintainer's decision record and which this program has
// no marshaller for (ADR-0003, AGENTS.md principle 1).
func (s *Store) SetClassification(cid string, c model.Classification, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE items SET classification=? WHERE cid=?`, string(c), cid); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO review (cid, snoozed_until, reason, decided_at) VALUES (?,'',?,?)
ON CONFLICT(cid) DO UPDATE SET reason=excluded.reason, decided_at=excluded.decided_at,
  snoozed_until=''`,
		cid, reason, time.Now().UTC().Format(stamp)); err != nil {
		return err
	}
	return tx.Commit()
}

// Reviews returns every recorded review decision, keyed by cid.
func (s *Store) Reviews() (map[string]Review, error) {
	rows, err := s.db.Query(`SELECT cid, snoozed_until, reason, decided_at FROM review`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Review{}
	for rows.Next() {
		var r Review
		var until, at string
		if err := rows.Scan(&r.CID, &until, &r.Reason, &at); err != nil {
			return nil, err
		}
		if until != "" {
			r.SnoozedUntil, _ = time.Parse(stamp, until)
		}
		r.DecidedAt, _ = time.Parse(stamp, at)
		out[r.CID] = r
	}
	return out, rows.Err()
}

// RecordVerification stores the outcome of re-reading one copy.
//
// It writes ONLY the verification columns. A mismatch must not quietly update
// the recorded sha256 to whatever is on the disk now — that would turn the
// discovery "these bytes changed" into "these bytes are fine", which is the one
// thing verification exists to prevent. The ledger keeps what it recorded; the
// disagreement is the information (AGENTS.md principle 2).
func (s *Store) RecordVerification(cid, targetID string, result VerifyResult, when time.Time) error {
	_, err := s.db.Exec(
		`UPDATE presence SET verified_at=?, verify_result=? WHERE cid=? AND target_id=?`,
		when.UTC().Format(stamp), string(result), cid, targetID)
	return err
}

// ForgetPresence removes one item's presence on one target.
//
// Called only when a target is ONLINE and the bytes are demonstrably not there.
// Never for an offline medium: an unplugged drive still holds what it held, and
// forgetting it because nobody could see it is exactly the "absent is missing"
// mistake AGENTS.md principle 3 forbids.
func (s *Store) ForgetPresence(cid, targetID string) error {
	_, err := s.db.Exec(`DELETE FROM presence WHERE cid=? AND target_id=?`, cid, targetID)
	return err
}

// ForgetItem removes an item from the ledger: its row, every presence record
// for it on every medium, and its review state, in one transaction.
//
// It touches no bytes anywhere. It exists for rows that are no longer true of
// anything the inventory asks for — an entry removed from inventory.yaml, a
// discovery that has since been claimed under another name — which otherwise
// stay in the ledger, and in every drive's catalogue, for ever. The caller
// decides which rows qualify; see app.Pantry.Forget.
func (s *Store) ForgetItem(cid string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM presence WHERE cid=?`,
		`DELETE FROM review WHERE cid=?`,
		`DELETE FROM items WHERE cid=?`,
	} {
		if _, err := tx.Exec(q, cid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PresenceOn returns every recorded copy on one target.
func (s *Store) PresenceOn(targetID string) ([]Presence, error) {
	rows, err := s.db.Query(
		`SELECT cid,target_id,path,size_bytes,sha256,last_seen,verified_at,verify_result,version
FROM presence WHERE target_id=? ORDER BY cid`,
		targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Presence
	for rows.Next() {
		var p Presence
		var seen, verified, result string
		if err := rows.Scan(&p.CID, &p.TargetID, &p.Path, &p.SizeBytes, &p.SHA256,
			&seen, &verified, &result, &p.Version); err != nil {
			return nil, err
		}
		p.LastSeen, _ = time.Parse(stamp, seen)
		if verified != "" {
			p.VerifiedAt, _ = time.Parse(stamp, verified)
		}
		p.VerifyResult = VerifyResult(result)
		out = append(out, p)
	}
	return out, rows.Err()
}

// AdoptCID moves an item's ledger row, and its copies, onto the cid the curated
// inventory declares for it.
//
// This is not a cid changing, which ADR-0008 forbids. It is the ledger learning
// an identity it never had: a cid minted here as a placeholder for an item whose
// file declared none is exactly that — a stand-in — and when the curator writes
// the real one down, the placeholder gives way to it. A declared cid is the
// identity; anything this package invented is a guess at one.
func (s *Store) AdoptCID(from, to string) error {
	if from == to {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE items SET cid = ? WHERE cid = ?`, to, from); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE presence SET cid = ? WHERE cid = ?`, to, from); err != nil {
		return err
	}
	return tx.Commit()
}

// Target is a medium as the ledger remembers it.
//
// Note what is NOT here: mode, fill and mirror_policy. Those live in the
// medium's own marker file and nowhere else (ADR-0004). Caching them would
// create a second, staler answer to "is this drive armed to delete things",
// and that is not a question worth being nearly right about.
type Target struct {
	CID      string
	ID       string
	Label    string
	Root     string
	Online   bool
	LastSeen time.Time

	// CapacityBytes and FreeBytes are the medium's space figures as of
	// SpaceSeen — measured while it was attached, kept after it left. They are
	// deliberately in the ledger and not the marker: the marker's
	// capacity_hint is what a human wrote once, these are what statfs said.
	// SpaceSeen zero means never measured, which renders as an absence, not as
	// an empty drive.
	CapacityBytes int64
	FreeBytes     int64
	SpaceSeen     time.Time

	// FilledAt is when place last finished with everything the plan wanted on
	// the medium being on it. Zero means it never has.
	FilledAt time.Time

	// AlwaysConnected is a decision and not a finding: this medium is meant to
	// stay plugged in to the machine this ledger belongs to. It is here and not
	// in the marker because it only matters when the marker cannot be read
	// (ADR-0012).
	AlwaysConnected bool
}

// Targets returns every medium the ledger has ever seen, ordered by id.
//
// Offline media are included and are the normal case: most of the pantry is
// unplugged most of the time, and a target list that showed only what is
// currently mounted would answer a question nobody asked.
func (s *Store) Targets() ([]Target, error) {
	rows, err := s.db.Query(`SELECT cid,id,label,root,online,last_seen,
       capacity_bytes,free_bytes,space_seen,filled_at,always_connected FROM targets ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Target
	for rows.Next() {
		var t Target
		var online int
		var seen, spaceSeen, filled string
		if err := rows.Scan(&t.CID, &t.ID, &t.Label, &t.Root, &online, &seen,
			&t.CapacityBytes, &t.FreeBytes, &spaceSeen, &filled, &t.AlwaysConnected); err != nil {
			return nil, err
		}
		if filled != "" {
			t.FilledAt, _ = time.Parse(stamp, filled)
		}
		t.Online = online == 1
		t.LastSeen, _ = time.Parse(stamp, seen)
		if spaceSeen != "" {
			t.SpaceSeen, _ = time.Parse(stamp, spaceSeen)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RecordTargetSpace stores what statfs measured on an attached medium. Only
// ever called with a live measurement — the whole value of the columns is that
// they are last-KNOWN, and writing a guess into them would poison that.
func (s *Store) RecordTargetSpace(id string, capacity, free int64) error {
	_, err := s.db.Exec(
		`UPDATE targets SET capacity_bytes=?, free_bytes=?, space_seen=? WHERE id=?`,
		capacity, free, time.Now().UTC().Format(stamp), id)
	return err
}

// RecordFilled notes that a medium now holds everything it was meant to.
func (s *Store) RecordFilled(id string, when time.Time) error {
	_, err := s.db.Exec(`UPDATE targets SET filled_at=? WHERE id=?`, when.UTC().Format(stamp), id)
	return err
}

// SetAlwaysConnected says whether a medium is meant to stay plugged in.
func (s *Store) SetAlwaysConnected(id string, on bool) error {
	_, err := s.db.Exec(`UPDATE targets SET always_connected=? WHERE id=?`, on, id)
	return err
}

// TargetByID looks a medium up by the id in its marker file.
func (s *Store) TargetByID(id string) (Target, bool, error) {
	var t Target
	var online int
	var seen, spaceSeen, filled string
	err := s.db.QueryRow(`SELECT cid,id,label,root,online,last_seen,
       capacity_bytes,free_bytes,space_seen,filled_at,always_connected FROM targets WHERE id=?`, id).
		Scan(&t.CID, &t.ID, &t.Label, &t.Root, &online, &seen,
			&t.CapacityBytes, &t.FreeBytes, &spaceSeen, &filled, &t.AlwaysConnected)
	if err == sql.ErrNoRows {
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	t.Online = online == 1
	t.LastSeen, _ = time.Parse(stamp, seen)
	if spaceSeen != "" {
		t.SpaceSeen, _ = time.Parse(stamp, spaceSeen)
	}
	if filled != "" {
		t.FilledAt, _ = time.Parse(stamp, filled)
	}
	return t, true, nil
}

// SetTargetOffline marks a target that was looked for at root and not found, so
// that a medium unplugged since the last run stops claiming to be reachable. If
// another run has found it somewhere else in the meantime, that stands.
//
// It does not touch last_seen: that is the date the drawer question turns on
// — "when did I last actually have this drive in my hand" — and overwriting it
// with the moment we noticed the drive was absent would destroy the only
// number worth having.
func (s *Store) SetTargetOffline(id, root string) error {
	_, err := s.db.Exec(`UPDATE targets SET online=0 WHERE id=? AND root=?`, id, root)
	return err
}

// UpsertTarget records a medium and whether it is reachable right now.
func (s *Store) UpsertTarget(cid, id, label, root string, online bool) error {
	n := 0
	if online {
		n = 1
	}
	_, err := s.db.Exec(`
INSERT INTO targets (cid,id,label,root,online,last_seen) VALUES (?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  label=excluded.label, root=excluded.root, online=excluded.online,
  last_seen=CASE WHEN excluded.online=1 THEN excluded.last_seen ELSE targets.last_seen END`,
		cid, id, label, root, n, time.Now().UTC().Format(stamp))
	return err
}

// Rows returns every item with its known copies, ordered by cid so that the
// text mirror diffs cleanly and reads in the order things entered the pantry.
func (s *Store) Rows() ([]Row, error) {
	rows, err := s.db.Query(`
SELECT cid,name,kind,driver,storage_class,grp,priority,bootstrap_role,
       recoverability,classification,source_url,source_repo,notes,first_seen,last_seen
FROM items ORDER BY cid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Row
	for rows.Next() {
		var r Row
		var first, last string
		if err := rows.Scan(&r.CID, &r.Name, &r.Kind, &r.Driver, &r.StorageClass,
			&r.Group, &r.Priority, &r.BootstrapRole, &r.Recoverability,
			&r.Classification, &r.Source.URL, &r.SourceRepo, &r.Notes,
			&first, &last); err != nil {
			return nil, err
		}
		r.Recoverability = r.Recoverability.OrUnknown()
		r.FirstSeen, _ = time.Parse(stamp, first)
		r.LastSeen, _ = time.Parse(stamp, last)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.attachPresence(out)
}

func (s *Store) attachPresence(items []Row) ([]Row, error) {
	rows, err := s.db.Query(`
SELECT p.cid, p.target_id, p.path, p.size_bytes, p.sha256, p.last_seen,
       p.verified_at, p.verify_result, p.version, COALESCE(t.online, 0)
FROM presence p LEFT JOIN targets t ON t.id = p.target_id
ORDER BY p.target_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byCID := map[string][]Presence{}
	for rows.Next() {
		var p Presence
		var seen, verified, result string
		var online int
		if err := rows.Scan(&p.CID, &p.TargetID, &p.Path, &p.SizeBytes,
			&p.SHA256, &seen, &verified, &result, &p.Version, &online); err != nil {
			return nil, err
		}
		p.LastSeen, _ = time.Parse(stamp, seen)
		if verified != "" {
			p.VerifiedAt, _ = time.Parse(stamp, verified)
		}
		p.VerifyResult = VerifyResult(result)
		p.TargetOnline = online == 1
		byCID[p.CID] = append(byCID[p.CID], p)
	}
	for i := range items {
		items[i].Copies = byCID[items[i].CID]
	}
	return items, rows.Err()
}

// Bump increments the generation counter. Called after any mutating command so
// the text mirror can tell whether it is current.
func (s *Store) Bump() (int, error) {
	var gen int
	_ = s.db.QueryRow(`SELECT value FROM meta WHERE key='generation'`).Scan(&gen)
	gen++
	_, err := s.db.Exec(`INSERT INTO meta (key,value) VALUES ('generation',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, gen)
	return gen, err
}

// Generation returns the current counter.
func (s *Store) Generation() int {
	var gen int
	_ = s.db.QueryRow(`SELECT value FROM meta WHERE key='generation'`).Scan(&gen)
	return gen
}
