package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	gitdriver "github.com/gostega/code-pantry/internal/drivers/git"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// VerifyInterval is how long a copy's verification stays good, by how badly you
// would miss the thing.
//
// Tiering is the whole point (spec.md §7). Hashing 1.8 TB on every run is not
// something anyone will wait for, so scrutiny has to be spent where losing the
// bytes would actually hurt. An ISO you cannot download again earns a look every
// week; a tarball you could rebuild from source earns one twice a year.
//
// These are defaults, not laws — a `verify --deep` ignores them entirely.
func VerifyInterval(r model.Recoverability) time.Duration {
	const day = 24 * time.Hour
	switch r {
	case model.NotRecoverable:
		return 7 * day
	case model.RecoverabilityUnknown:
		// Unknown outranks "probably fine" deliberately: the point of checking
		// is to find out, and an item nobody has classified is the one most
		// likely to be quietly rotting.
		return 30 * day
	case model.SourceNotVerified:
		return 60 * day
	case model.RecoverableWithToolchain:
		return 120 * day
	default: // FullyRecoverable
		return 180 * day
	}
}

// VerifyOptions configures a pass.
type VerifyOptions struct {
	// Deep hashes everything, regardless of both the tier schedule and the
	// scan hash limit. This is the "I have time, check it all" run.
	Deep bool
	// Item limits the pass to one item by name.
	Item string
	// Progress is called before each copy is read. Long runs must not look
	// hung: hashing a 40 GB file is minutes of silence otherwise, and silence
	// is indistinguishable from a wedged process.
	Progress func(done, total int, item string, sizeBytes int64)
}

// Discrepancy is one copy that is not what the ledger says it is.
type Discrepancy struct {
	Item     string
	CID      string
	TargetID string
	Path     string
	Result   ledger.VerifyResult
	// Recorded and Found are the checksums. Both are kept: "it changed" is
	// worth more than "it is wrong", and the pair is what lets someone work
	// out which copy elsewhere is the good one.
	Recorded, Found string
	Err             error
}

// VerifyResult is what one pass concluded.
type VerifyReport struct {
	Checked    int
	OK         int
	Skipped    int
	SkipReason map[string]int
	Bad        []Discrepancy
	Errors     []error
	// Interrupted is set when the pass was stopped part way.
	Interrupted bool
}

// Verify re-reads copies and compares them against the ledger.
//
// It NEVER re-downloads and never repairs. A mismatch is reported and recorded,
// and that is the end of what this command does — AGENTS.md principle 2 says
// the ledger is fact and the two disagreeing is information, and a verify that
// quietly healed the disagreement would destroy the only evidence that anything
// had happened. Deciding what to do about it is a human's job, with `sync` or a
// copy from another medium.
//
// A git mirror has no checksum, because its bytes change whenever git repacks
// it. Git itself can say whether it is whole, so for those it is asked.
func (p *Pantry) Verify(ctx context.Context, opts VerifyOptions) (VerifyReport, error) {
	rep := VerifyReport{SkipReason: map[string]int{}}

	rows, _, err := p.Rows()
	if err != nil {
		return rep, err
	}
	views, err := p.Targets()
	if err != nil {
		return rep, err
	}
	roots := map[string]string{p.LocalTargetID: p.Settings.Base}
	away := map[string]bool{}
	cids := map[string]string{}
	for _, v := range views {
		if v.Marker != nil {
			roots[v.ID] = v.Marker.Root
			cids[v.ID] = v.Marker.CID
		}
		away[v.ID] = v.Marker == nil && v.AlwaysConnected
	}

	now := time.Now().UTC()
	type job struct {
		row ledger.Row
		c   ledger.Presence
	}
	var jobs []job

	for _, r := range rows {
		if opts.Item != "" && r.Name != opts.Item {
			continue
		}
		for _, c := range r.Copies {
			_, online := roots[c.TargetID]
			if !online {
				// An unplugged medium is skipped, never failed. Same rule as
				// everywhere else: absent is not missing, and a copy we cannot
				// look at is not a copy we have lost.
				rep.Skipped++
				if away[c.TargetID] {
					rep.SkipReason["on a drive that should be connected, and is not"]++
				} else {
					rep.SkipReason["medium not attached"]++
				}
				continue
			}
			mirror := r.Driver == model.DriverGit
			if mirror && !gitdriver.Installed() {
				rep.Skipped++
				rep.SkipReason["git mirrors, and git is not installed to check them"]++
				continue
			}
			if c.SHA256 == "" && !mirror {
				// Nothing recorded to compare against. Not a failure — it is
				// what a large file looks like after a sampling scan.
				rep.Skipped++
				rep.SkipReason["no recorded checksum to compare against"]++
				continue
			}
			// Size before schedule, deliberately. A file over the hash limit
			// is never checked by a routine pass however overdue it gets, so
			// "use --deep" is the actionable thing to say — where "not due
			// yet" would imply it will come round on its own, and it will not.
			if !opts.Deep && p.Settings.Scan.HashLimitBytes > 0 &&
				c.SizeBytes > p.Settings.Scan.HashLimitBytes {
				rep.Skipped++
				rep.SkipReason["larger than the hash limit — use --deep"]++
				continue
			}
			if !opts.Deep && !dueForVerify(c, r.Recoverability, now) {
				rep.Skipped++
				rep.SkipReason["verified recently enough for its tier"]++
				continue
			}
			jobs = append(jobs, job{r, c})
		}
	}

	// Worst first: if somebody stops a long run half way, the things they
	// would most hate to lose have already been checked.
	sort.SliceStable(jobs, func(i, j int) bool {
		return jobs[i].row.Recoverability.Disposability() >
			jobs[j].row.Recoverability.Disposability()
	})

	gone := map[string]bool{}
	for i, jb := range jobs {
		if ctx.Err() != nil {
			break
		}
		if gone[jb.c.TargetID] {
			rep.Skipped++
			rep.SkipReason[wentAway]++
			continue
		}
		if opts.Progress != nil {
			opts.Progress(i+1, len(jobs), jb.row.Name, jb.c.SizeBytes)
		}
		res, found, err := p.verifyOne(ctx, roots[jb.c.TargetID], jb.row, jb.c)
		if ctx.Err() != nil {
			continue // whatever it said, it was not allowed to finish
		}
		if res != ledger.VerifyOK && !p.stillThere(jb.c.TargetID, cids[jb.c.TargetID], roots[jb.c.TargetID]) {
			// Pulled out while it was being read. Everything on it looks missing
			// or broken from here, and none of that is about the copies.
			gone[jb.c.TargetID] = true
			rep.Skipped++
			rep.SkipReason[wentAway]++
			rep.Errors = append(rep.Errors, fmt.Errorf(
				"%s went away while it was being checked. What was not finished is not judged", jb.c.TargetID))
			continue
		}
		if res == ledger.VerifyUnknown {
			rep.Errors = append(rep.Errors, fmt.Errorf("%s on %s was not checked: %w", jb.row.Name, jb.c.TargetID, err))
			continue
		}
		rep.Checked++
		if err != nil && res != ledger.VerifyMismatch {
			rep.Errors = append(rep.Errors, err)
		}
		if res == ledger.VerifyOK {
			rep.OK++
		} else {
			rep.Bad = append(rep.Bad, Discrepancy{
				Item: jb.row.Name, CID: jb.c.CID, TargetID: jb.c.TargetID,
				Path: jb.c.Path, Result: res,
				Recorded: jb.c.SHA256, Found: found, Err: err,
			})
		}
		if err := p.Store.RecordVerification(jb.c.CID, jb.c.TargetID, res, time.Now().UTC()); err != nil {
			rep.Errors = append(rep.Errors, err)
		}
	}
	rep.Interrupted = ctx.Err() != nil
	return rep, nil
}

const wentAway = "on a drive that went away during the check"

// stillThere reports whether a medium that was attached when a pass began still
// is.
func (p *Pantry) stillThere(id, cid, root string) bool {
	if diskGone(root) {
		return false
	}
	if id == p.LocalTargetID {
		_, err := os.Stat(p.Roots.Manifests)
		return err == nil
	}
	m, err := target.Read(root)
	return err == nil && m.CID == cid
}

func (p *Pantry) verifyOne(ctx context.Context, root string, row ledger.Row, c ledger.Presence) (ledger.VerifyResult, string, error) {
	full, ok := containedJoin(root, c.Path)
	if !ok {
		return ledger.VerifyUnreadable, "", fmt.Errorf(
			"refusing to look outside %s for %q", root, c.Path)
	}
	if _, err := os.Stat(full); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ledger.VerifyMissing, "", nil
		}
		return ledger.VerifyUnreadable, "", err
	}
	if row.Driver == model.DriverGit {
		check := gitdriver.CheckApart
		if c.TargetID == p.LocalTargetID {
			check = gitdriver.Check
		}
		if _, err := os.Stat(filepath.Join(full, ".git")); err == nil {
			full = filepath.Join(full, ".git") // a working copy somebody put there
		}
		err := check(ctx, full)
		var fault gitdriver.Fault
		switch {
		case err == nil:
			return ledger.VerifyOK, "", nil
		case errors.As(err, &fault):
			return ledger.VerifyMismatch, "", err
		}
		// No verdict. It is not recorded, so what the last check that did finish
		// said still stands.
		return ledger.VerifyUnknown, "", err
	}
	sum, err := checksumOf(full)
	if err != nil {
		// Present and unreadable is its own state. It is not "missing", and it
		// is emphatically not "wrong" — calling a permission error a mismatch
		// would send somebody hunting for corruption that is not there.
		return ledger.VerifyUnreadable, "", err
	}
	if sum != c.SHA256 {
		return ledger.VerifyMismatch, sum, nil
	}
	return ledger.VerifyOK, sum, nil
}

// dueForVerify answers whether this copy has gone long enough without a look.
func dueForVerify(c ledger.Presence, r model.Recoverability, now time.Time) bool {
	if c.VerifiedAt.IsZero() {
		return true // never checked
	}
	if c.VerifyResult.Bad() {
		// Something was wrong last time. Keep looking until it is not — a
		// known-bad copy that falls off the schedule is one you stop being
		// told about.
		return true
	}
	return now.Sub(c.VerifiedAt) >= VerifyInterval(r)
}
