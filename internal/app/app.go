// Package app wires the pieces together: load intent, walk reality, reconcile
// them in the ledger, render. Kept out of cmd/ so the commands are testable.
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/config"
	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/drivers"
	gitdriver "github.com/gostega/code-pantry/internal/drivers/git"
	rawdriver "github.com/gostega/code-pantry/internal/drivers/raw"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/render"
	"github.com/gostega/code-pantry/internal/scan"
	"github.com/gostega/code-pantry/internal/target"
)

// Pantry is one configured pantry: its settings, its curated inventory, its
// roots and its ledger.
type Pantry struct {
	Settings  config.Settings
	Inventory *config.Inventory
	Roots     config.Roots
	Drift     []model.Drift
	Store     *ledger.Store

	// RootNotes records where the inventory pins roots that are not being
	// used, so the command can say so instead of silently diverging.
	RootNotes []RootNote

	// Ephemeral is set when the pantry directory does not exist and the ledger
	// is in memory. Nothing is persisted; status still renders.
	Ephemeral bool

	// LocalTargetID is the id of the medium the pantry base sits on. It comes
	// from the base's own .code-pantry-target marker once one exists, and is
	// "local" before that — which is what every pantry created before markers
	// has in its presence rows, so nothing needs migrating to read them.
	LocalTargetID string

	// LocalMarker is the pantry base's marker, when it has one. nil means the
	// base has not been through init since markers arrived; it is a normal
	// state, not a broken one.
	LocalMarker *target.Marker

	// synced is the version this run's sync brought each item to, for the scan
	// that follows it to record.
	synced map[string]string

	// InventoryPath is the inventory this run was pointed at, found or not.
	InventoryPath string

	// Accept is an item whose changed bytes somebody has said are right.
	Accept string

	// TargetID is the id init should give this pantry's own medium.
	TargetID string

	// ConfigPath is the settings file this run resolved to, and ConfigSource
	// which rung of the ladder chose it. Reported by status: which config file
	// is actually in play is the question behind most of an afternoon lost to
	// a setting that appeared not to take effect. ConfigPath may name a file
	// that does not exist — that is a normal state, not an error.
	ConfigPath   string
	ConfigSource config.Source

	// Raw is the raw driver. Exposed so a test can point it at a local server:
	// nothing in this package's tests may reach the network, and a sync that
	// silently did would be both slow and a liar about what it proved.
	Raw rawdriver.Driver
}

// Paths within the pantry.
func (p *Pantry) LedgerDB() string   { return filepath.Join(p.Roots.Manifests, "ledger.db") }
func (p *Pantry) LedgerYAML() string { return filepath.Join(p.Roots.Manifests, "ledger.yaml") }
func (p *Pantry) IndexHTML() string  { return filepath.Join(p.Roots.Manifests, "index.html") }
func (p *Pantry) DiscoveredYAML() string {
	return filepath.Join(p.Roots.Manifests, "inventory.discovered.yaml")
}

// Options configures how a pantry is opened.
type Options struct {
	// ConfigPath is the -config flag, empty when not given. The resolution
	// ladder in config.ResolveSettingsPath takes it from there.
	ConfigPath    string
	InventoryPath string
	// Pantry names which configured shelf to work against, empty for the
	// default. Only meaningful when settings declare `pantries:`.
	Pantry string
	// TargetID is the id to give this pantry's medium when init creates its
	// marker. Empty means "local", which is what presence rows written before
	// markers existed already say.
	TargetID string
	// Base overrides the root recorded in settings AND any absolute roots
	// pinned in the inventory. Passing -base means "this pantry lives here",
	// and half-honouring it would put the ledger in one place and the content
	// in another.
	Base string
	// CreateDirs makes the manifests directory if it is missing. Read-only
	// commands leave it false so that pointing at an unmounted medium reports
	// that it is offline rather than silently creating an empty pantry on the
	// mountpoint.
	CreateDirs bool
	// NewRuleFor is the path or the id of the medium whose rule is about to be replaced, if any. When it
	// is the pantry itself, a rule there that can't be read doesn't stop the
	// pantry from opening, or nothing could replace it.
	NewRuleFor string
}

// RootNote records a disagreement between where settings say the pantry is and
// where the inventory pins its roots. Reported, never resolved silently — a
// tool that quietly picks one is a tool that writes terabytes to a surprising
// disk.
type RootNote struct {
	Field, InventorySays, Using string
}

// Open loads settings and inventory and opens the ledger.
//
// inventoryPath may be empty or absent, in which case the pantry runs on
// discovery alone — a valid state, and the one a brand-new pantry is in.
func Open(opts Options) (*Pantry, error) {
	configPath, configSource := config.ResolveSettingsPath(opts.ConfigPath)
	s, err := config.LoadSettings(configPath)
	if err != nil {
		return nil, err
	}
	// Which shelf, before which base: -base is a per-run override of whichever
	// pantry was selected, so selecting first keeps `-pantry go-bag -base /tmp`
	// meaning "the go-bag pantry, temporarily over there" rather than silently
	// dropping one of the two flags.
	if s, err = s.Select(opts.Pantry); err != nil {
		return nil, err
	}
	if opts.Base != "" {
		s.Base = opts.Base
	}
	p := &Pantry{
		Settings:      s,
		Inventory:     &config.Inventory{},
		LocalTargetID: "local",
		TargetID:      opts.TargetID,
		InventoryPath: opts.InventoryPath,
		ConfigPath:    configPath,
		ConfigSource:  configSource,
		Raw:           rawdriver.Driver{Token: os.Getenv("GITHUB_TOKEN")},
	}

	if opts.InventoryPath != "" {
		if inv, err := config.LoadInventory(opts.InventoryPath); err == nil {
			p.Inventory = inv
			_, p.Drift = inv.ItemsWithDrift()
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}

	pinned := p.Inventory.Storage.Roots
	if opts.Base != "" {
		// An explicit -base relocates the whole pantry.
		p.Roots = config.Roots{}.Resolve(s.Base)
	} else {
		p.Roots = pinned.Resolve(s.Base)
	}
	// Compared in both branches, not only under -base. Resolve now refuses to
	// move the ledger off the pantry (ADR-0002), so a `manifests:` root pinned
	// in the inventory is disregarded even when nothing else is — and being
	// disregarded silently is how someone spends an evening wondering where
	// their ledger went.
	p.RootNotes = compareRoots(pinned, p.Roots)

	if opts.CreateDirs {
		if err := os.MkdirAll(p.Roots.Manifests, 0o755); err != nil {
			// The base is the one thing a first run has to get right, and it
			// does not come from the inventory: say where it did come from
			// and how to change it, not only which mkdir failed.
			from := string(configSource)
			if opts.Base != "" {
				from = "-base"
			}
			return nil, fmt.Errorf("creating manifests directory: %w\n"+
				"        The pantry base is %s (from %s). Choose another with -base <dir>,\n"+
				"        e.g. code-pantry -base /srv/pantry init, which also writes it into the settings file",
				err, s.Base, from)
		}
	} else if _, err := os.Stat(p.Roots.Manifests); err != nil {
		// Open the ledger in memory rather than refusing: status on a pantry
		// that does not exist yet should say so, not fail to start.
		st, err := ledger.Open(":memory:")
		if err != nil {
			return nil, err
		}
		p.Store = st
		p.Ephemeral = true
		return p, nil
	}

	st, err := ledger.Open(p.LedgerDB())
	if err != nil {
		return nil, err
	}
	p.Store = st
	if err := p.readLocalMarker(opts.NewRuleFor); err != nil {
		st.Close()
		return nil, err
	}
	return p, nil
}

// readLocalMarker loads the pantry base's own marker, if it has one.
//
// A marker that will not parse is fatal here rather than ignored. Everywhere
// else an unreadable marker means "that medium is not available"; on the
// pantry itself it means the tool does not know what it is standing on, and
// carrying on would be writing to a disk it cannot describe.
func (p *Pantry) readLocalMarker(newRuleFor string) error {
	read := target.Read
	if _, err := target.ReadToChange(newRuleFor); err != nil {
		// Not a drive's path, so it may be an id. `target set` looks in this order.
		if t, found, err := p.Store.TargetByID(newRuleFor); err == nil && found {
			newRuleFor = t.Root
		}
	}
	if a, err := os.Stat(newRuleFor); err == nil {
		if b, err := os.Stat(p.Settings.Base); err == nil && os.SameFile(a, b) {
			read = target.ReadToChange
		}
	}
	m, err := read(p.Settings.Base)
	switch {
	case err == nil:
		p.LocalMarker = &m
		p.LocalTargetID = m.ID
		return nil
	case errors.Is(err, target.ErrNoMarker):
		// Not yet initialised, or a pantry predating markers. Both fine.
		return nil
	default:
		return err
	}
}

func compareRoots(pinned, using config.Roots) []RootNote {
	var out []RootNote
	for _, c := range []struct {
		field, pin, use string
	}{
		{"source", pinned.Source, using.Source},
		{"assets", pinned.Assets, using.Assets},
		{"critical_assets", pinned.CriticalAssets, using.CriticalAssets},
		{"manifests", pinned.Manifests, using.Manifests},
	} {
		if c.pin != "" && c.pin != c.use {
			out = append(out, RootNote{Field: c.field, InventorySays: c.pin, Using: c.use})
		}
	}
	return out
}

func (p *Pantry) Close() error { return p.Store.Close() }

// Init creates the identifiable root folder and its subdirectories.
//
// Q14 asked for this explicitly. The README is what makes the folder
// identifiable to a human rather than only to the tool.
func (p *Pantry) Init() ([]string, error) {
	var made []string
	for _, d := range p.Roots.All() {
		if _, err := os.Stat(d); os.IsNotExist(err) {
			made = append(made, d)
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return made, err
		}
	}
	readme := filepath.Join(p.Settings.Base, "README.txt")
	if _, err := os.Stat(readme); os.IsNotExist(err) {
		if err := os.WriteFile(readme, []byte(ledger.PantryReadme), 0o644); err != nil {
			return made, err
		}
		made = append(made, readme)
	}
	marker, err := p.initMarker()
	if err != nil {
		return made, err
	}
	if marker != "" {
		made = append(made, marker)
	}
	return made, nil
}

// initMarker gives the pantry's own medium a marker, so that the disk describes
// itself the same way every other medium does (ADR-0004). It returns the path
// it wrote, or "" if there already was one.
//
// The subtlety is the cid. A pantry that existed before markers already has a
// target row in its ledger, and every presence record points at that row. A cid
// is forever (AGENTS.md principle 10), so the marker ADOPTS the identity the
// ledger already holds rather than minting a second one — which would leave
// every recorded copy hanging off a medium that no longer exists.
func (p *Pantry) initMarker() (string, error) {
	if p.LocalMarker != nil {
		return "", nil
	}
	id := p.TargetID
	if id == "" {
		id = p.LocalTargetID // "local" — what pre-marker presence rows say
	}
	if !target.ValidID(id) {
		return "", fmt.Errorf("%q is not a usable target id", id)
	}

	cid := ""
	if existing, found, err := p.Store.TargetByID(id); err != nil {
		return "", err
	} else if found {
		cid = existing.CID
	} else if p.TargetID != "" {
		// A rename, not a first run: the operator asked for an id this pantry
		// has never used. Refusing beats silently starting a second medium
		// alongside the one holding every presence record.
		if old, found, err := p.Store.TargetByID(p.LocalTargetID); err == nil && found {
			return "", fmt.Errorf("this pantry is already target %q (cid %s); "+
				"naming it %q would orphan every recorded copy. "+
				"Edit the id in %s if you mean to rename it",
				old.ID, old.CID, id, target.MarkerPath(p.Settings.Base))
		}
	}
	if cid == "" {
		cid = model.NewCID()
	}

	m := target.Marker{
		CID:   cid,
		ID:    id,
		Label: "pantry base " + p.Settings.Base,
		// The pantry is the one authoritative medium: it is where ledger.db
		// lives, and ADR-0011 allows exactly one.
		Role: target.RolePantry,
		// Manual, not auto. The pantry is written by commands you ran on
		// purpose; nothing about initialising a shelf should also arm it.
		Mode: target.ModeManual,
		Fill: target.FillPolicy,
	}
	if err := target.Write(p.Settings.Base, m); err != nil {
		return "", err
	}
	m.Root = p.Settings.Base
	p.LocalMarker = &m
	p.LocalTargetID = m.ID
	if err := p.Store.UpsertTarget(m.CID, m.ID, m.Label, m.Root, true); err != nil {
		return "", err
	}
	return target.MarkerPath(p.Settings.Base), nil
}

// WriteSettingsFile records this run's settings at the resolved config path,
// so the pantry base is written down rather than living only in whoever's
// shell history. It reports whether it wrote anything.
//
// It never overwrites and it is never fatal: a pantry with no settings file
// works fine on defaults, and refusing to initialise because the config
// directory is read-only would be the tool failing at the one job — having a
// shelf — for the sake of a preferences file.
func (p *Pantry) WriteSettingsFile() (bool, error) {
	if p.ConfigPath == "" {
		return false, nil
	}
	if _, err := os.Stat(p.ConfigPath); err == nil {
		return false, nil
	}
	s := p.Settings
	// Write the base that was actually used, which may have come from -base
	// rather than from any file. That is the point: -base is how you say where
	// the pantry is the first time, and init is what makes it stick.
	if name := s.ActivePantry(); name != "" {
		pc := s.Pantries[name]
		pc.Base = s.Base
		s.Pantries[name] = pc
		s.Base = ""
	}
	if err := config.WriteSettings(p.ConfigPath, s); err != nil {
		return false, err
	}
	return true, nil
}

// Reconcile loads the curated inventory into the ledger, reusing each item's
// existing cid so a reload does not duplicate rows. inventory.yaml carries no
// cids — ADR-0003 keeps the tool out of that file — so the ledger is where
// identity is remembered.
func (p *Pantry) Reconcile() (int, error) {
	items := p.Inventory.Items()
	for i := range items {
		// A declared cid IS the identity, and outranks the name — that is the
		// entire reason ADR-0008 asks for one. Matching by name instead would
		// mint a fresh cid the moment an item is renamed, orphaning its bytes
		// and its history in the same move.
		if !items[i].CIDDeclared {
			if cid, ok := p.Store.FindByName(items[i].Name); ok {
				items[i].CID = cid
			}
		} else if cid, ok := p.Store.FindByName(items[i].Name); ok && cid != items[i].CID {
			// The ledger holds this name under a cid it minted before the
			// curator wrote one down. Move the row onto the declared identity
			// rather than colliding with it on the unique name index.
			if owner, taken := p.Store.NameOf(items[i].CID); taken {
				return i, fmt.Errorf("the inventory gives %s the cid %s, which is the cid of %s. "+
					"Take that line out of %[1]s; if %[3]s has none, put it there",
					items[i].Name, items[i].CID, owner)
			}
			if err := p.Store.AdoptCID(cid, items[i].CID); err != nil {
				return i, err
			}
		}
		if err := p.Store.UpsertItem(items[i]); err != nil {
			return i, err
		}
	}
	if err := p.Store.UpsertTarget(model.NewCID(), p.LocalTargetID,
		"pantry base "+p.Settings.Base, p.Settings.Base, true); err != nil {
		return len(items), err
	}
	return len(items), nil
}

// ScanResult is what one scan pass found.
type ScanResult struct {
	Claimed int
	// Forgotten counts copies cleared because the bytes are no longer on the
	// pantry. Only ever the pantry: an offline medium keeps what it had.
	Forgotten   int
	Discoveries []scan.Discovery
	Misplaced   []Misplacement
	// Changed is items whose bytes are no longer the ones recorded.
	Changed []Changed
	Errors  []error
}

// Misplacement is an item whose bytes are not where the inventory now says they
// belong — the ordinary result of renaming, regrouping or reclassifying
// something after it was fetched.
//
// It is reported and never acted on. Principle 2: the ledger is fact, the
// inventory is intent, and the two disagreeing is information rather than
// something to reconcile silently. Principle 4: nothing in this program moves or
// removes data outside armed hard-mirror, and quietly relocating gigabytes
// because a YAML field changed is exactly the surprise that rule exists to
// prevent.
type Misplacement struct {
	Item      string
	FoundAt   string // relative to the pantry base
	Expected  string // the item's RelPath under its current classification
	SizeBytes int64

	// How the bytes were recognised: "ledger" when a presence row still
	// records this path, "checksum" when the sha256 matches what the ledger
	// recorded for the item. The second is what survives a rebuilt ledger.
	Matched string
}

// Scan walks the content roots and records what it finds.
//
// Manifests are excluded: a ledger that discovers itself is a lovely infinite
// regress and a large one.
func (p *Pantry) Scan() (ScanResult, error) {
	var out ScanResult
	items := p.Inventory.Items()

	// Where the inventory says each item's bytes belong.
	claimedBy := map[string]string{}
	expected := map[string]string{}
	byCID := map[string]string{}
	declared := map[string]string{} // checksums somebody wrote in the inventory
	for _, it := range items {
		if sum, err := digest.Normalise(it.Checksum); err == nil {
			declared[it.Name] = sum
		}
		claimedBy[it.RelPath()] = it.Name
		expected[it.Name] = it.RelPath()
		byCID[it.CID] = it.Name
	}

	// ...and where the ledger last actually saw them, which is not always the
	// same place. Renaming or reclassifying an item changes its RelPath without
	// touching a byte on disk, and a scan that only knew the new path would file
	// the old one as somebody else's file — counting the same gigabytes twice
	// and then downloading them again.
	knownSums := map[string]string{}
	rows, err := p.Store.Rows()
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		name, curated := byCID[r.CID]
		if !curated {
			continue
		}
		for _, c := range r.Copies {
			if c.TargetID != p.LocalTargetID {
				continue
			}
			if c.Path != "" && c.Path != expected[name] {
				claimedBy[c.Path] = name
			}
			if c.SHA256 != "" {
				knownSums[c.SHA256] = name
			}
		}
	}

	opts := scan.Options{
		MinSizeBytes:   p.Settings.Scan.MinSizeBytes,
		HashLimitBytes: p.Settings.Scan.HashLimitBytes,
		Ignore:         p.Inventory.Ignore,
	}

	found := map[string][]scan.Found{}
	for _, class := range []model.StorageClass{model.ClassSource, model.ClassAssets, model.ClassCritical} {
		root := p.Roots.For(class)
		// RelPath includes the class directory, so claims are keyed relative to
		// the pantry base rather than to each root.
		prefixed := map[string]string{}
		for rel, name := range claimedBy {
			if len(rel) > len(class.Dir()) && rel[:len(class.Dir())] == class.Dir() {
				prefixed[rel[len(class.Dir())+1:]] = name
			}
		}
		res := scan.Walk(root, prefixed, opts)
		out.Errors = append(out.Errors, res.Errors...)
		for _, d := range res.Discoveries {
			// Re-key relative to the pantry base so a discovery's identity does
			// not change if a root is later repointed at another disk.
			d.RelPath = filepath.Join(class.Dir(), d.RelPath)
			out.Discoveries = append(out.Discoveries, d)
		}

		for name, f := range res.Claimed {
			f.RelPath = filepath.Join(class.Dir(), f.RelPath)
			found[name] = append(found[name], f)
		}
	}

	// Reconcile where the bytes are against where they were supposed to be.
	// Done once, after every root has been walked, because an item that has
	// moved between storage classes is found under a different root from the one
	// its inventory entry now names.
	foundCIDs := map[string]bool{}
	for name, copies := range found {
		out.Claimed++
		at := copies[0]
		for _, c := range copies {
			if c.RelPath == expected[name] {
				at = c // the bytes are where they should be; prefer that copy
				break
			}
		}
		cid, ok := p.Store.FindByName(name)
		if !ok {
			continue
		}
		if at.RelPath != expected[name] {
			out.Misplaced = append(out.Misplaced, Misplacement{
				Item: name, FoundAt: at.RelPath, Expected: expected[name],
				SizeBytes: at.SizeBytes, Matched: "ledger",
			})
		}
		foundCIDs[cid] = true
		// The presence row records where the bytes ACTUALLY are. The ledger is
		// fact; recording the path the inventory wishes they were at would make
		// it agree with intent by lying about reality.
		changed, err := p.observe(name, seen{
			at: ledger.Presence{
				CID: cid, TargetID: p.LocalTargetID, Path: at.RelPath,
				SizeBytes: at.SizeBytes, SHA256: at.SHA256, Version: p.mirrorVersion(cid, at),
			},
			full: at.Path, git: at.IsGitDir, files: at.Files, trusted: declared[name],
		})
		if err != nil {
			out.Errors = append(out.Errors, err)
		}
		if changed != nil {
			out.Changed = append(out.Changed, *changed)
		}
	}

	// What the scan stopped finding matters as much as what it found. Without
	// this, an item deleted from the shelf would keep reporting as held
	// forever. Safe here and only here: the pantry is by definition attached
	// whenever this runs, so "not found" means gone rather than unplugged.
	if n, err := p.forgetVanishedLocal(foundCIDs); err != nil {
		out.Errors = append(out.Errors, err)
	} else {
		out.Forgotten = n
	}

	// A discovery whose checksum matches an item the ledger already knows is not
	// a discovery at all — it is that item's bytes, somewhere unexpected. This is
	// the path that survives a ledger rebuilt from scratch against an existing
	// disk, where no presence row remains to recognise the old location by.
	kept := out.Discoveries[:0]
	for _, d := range out.Discoveries {
		if name, ok := knownSums[d.SHA256]; ok && d.SHA256 != "" {
			out.Misplaced = append(out.Misplaced, Misplacement{
				Item: name, FoundAt: d.RelPath, Expected: expected[name],
				SizeBytes: d.SizeBytes, Matched: "checksum",
			})
			continue
		}
		kept = append(kept, d)
	}
	out.Discoveries = kept

	sort.Slice(out.Discoveries, func(i, j int) bool {
		return out.Discoveries[i].SizeBytes > out.Discoveries[j].SizeBytes
	})
	sort.Slice(out.Misplaced, func(i, j int) bool {
		return out.Misplaced[i].Item < out.Misplaced[j].Item
	})

	// Discoveries belong in the ledger. The ledger is FACT — what is actually
	// present — and a 4.7GB file is present whether or not anyone has ruled on
	// it. Leaving them out would make the headline "unknown recoverability"
	// figure permanently zero, which is the one number Q7 says matters most.
	//
	// What keeps them distinct from curated items is `classification`, not
	// absence: unreviewed means nobody has decided, and ADR-0003's rule about
	// not writing inventory.yaml is untouched by recording the fact here.
	if err := p.recordDiscoveries(out.Discoveries); err != nil {
		out.Errors = append(out.Errors, err)
	}
	return out, nil
}

// discoveryName derives a stable item name from a discovery's path, so that a
// second scan updates the same ledger row rather than creating a new one each
// time — which would also mint a fresh cid, and ADR-0008 says a cid is forever.
func discoveryName(relPath string) string {
	return "discovered:" + filepath.ToSlash(relPath)
}

func (p *Pantry) recordDiscoveries(ds []scan.Discovery) error {
	for _, d := range ds {
		name := discoveryName(d.RelPath)
		it := model.Item{
			Name:   name,
			Kind:   d.DetectedKind,
			Driver: model.DriverRaw,
			// Deliberately NOT d.Suggested.Recoverability. The suggestion is a
			// proposal for a human; the ledger records what is known, and what
			// is known is that nobody has decided.
			Recoverability: model.RecoverabilityUnknown,
			Classification: model.Unreviewed,
			Notes:          d.Reason,
		}
		if d.Ignored {
			it.Classification = model.Ignored
		}
		it.StorageClass = d.Suggested.StorageClass
		it.Normalise()
		if cid, ok := p.Store.FindByName(name); ok {
			it.CID = cid
		}
		if err := p.Store.UpsertItem(it); err != nil {
			return err
		}
		if err := p.Store.RecordPresence(ledger.Presence{
			CID: it.CID, TargetID: p.LocalTargetID,
			Path: d.RelPath, SizeBytes: d.SizeBytes, SHA256: d.SHA256,
		}); err != nil {
			return err
		}
	}
	return nil
}

// SyncResult is one sync pass.
type SyncResult struct {
	Results []drivers.Result
	Skipped []string // items whose driver is not implemented in this build
}

// Sync fetches everything the inventory asks for that this build can fetch.
//
// One failure never fails the run (AGENTS.md principle 7): every item is
// attempted and every result reported.
func (p *Pantry) Sync(ctx context.Context, only string) SyncResult {
	var out SyncResult
	items := p.Inventory.Items()

	for _, it := range items {
		if only != "" && it.Name != only {
			continue
		}
		if v, bad := it.Mistaken("driver"); bad {
			// Guessing at another way to get it could fetch the wrong thing.
			out.Skipped = append(out.Skipped, fmt.Sprintf("%s (there is no driver %q)", it.Name, v))
			continue
		}
		if !it.Driver.Implemented() {
			// ADR-0005: a deferred driver is a roadmap entry, not an error.
			out.Skipped = append(out.Skipped,
				fmt.Sprintf("%s (driver %q not implemented in this build)", it.Name, it.Driver))
			continue
		}
		if at, ok := p.bytesElsewhere(it); ok {
			// Fetching now would download a second copy of something already on
			// the shelf, and leave two. Moving it would be this program relocating
			// data on its own initiative, which principle 4 does not allow. So it
			// says what it found and does neither.
			out.Results = append(out.Results, drivers.Result{
				Name: it.Name, Path: at, Action: "misplaced",
				Note: fmt.Sprintf("bytes are at %s, not %s — nothing fetched, nothing moved", at, it.RelPath()),
			})
			continue
		}
		dest := filepath.Join(p.Settings.Base, it.RelPath())
		var r drivers.Result
		switch it.Driver {
		case model.DriverGit:
			r = gitdriver.Sync(ctx, it.Source.URL, dest)
		case model.DriverRaw:
			r = p.Raw.Sync(ctx, rawdriver.Request{
				Name:        it.Name,
				URL:         rawSourceURL(it, items),
				FilePattern: it.Source.FilePattern,
				Files:       it.Source.Files,
				Checksum:    it.Checksum,
			}, dest)
		}
		r.Name = it.Name
		out.Results = append(out.Results, r)

		if err := p.recordSynced(it, r); err != nil {
			out.Skipped = append(out.Skipped,
				fmt.Sprintf("%s (ledger: %v)", it.Name, err))
		}
	}
	return out
}

// bytesElsewhere reports that an item's bytes are already held, under a path
// its inventory entry no longer names — the state left behind by a rename or a
// reclassification. The file is checked for, not merely remembered: a ledger row
// pointing at something deleted since is a memory, not a copy.
func (p *Pantry) bytesElsewhere(it model.Item) (string, bool) {
	if p.Ephemeral {
		return "", false
	}
	pr, ok := p.Store.PresenceAt(it.CID, p.LocalTargetID)
	if !ok || pr.Path == "" || pr.Path == it.RelPath() {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(p.Settings.Base, pr.Path)); err != nil {
		return "", false
	}
	return pr.Path, true
}

// rawSourceURL is where a raw item's bytes come from.
//
// An asset that declares only a file_pattern borrows the URL of the repo it
// names in source_repo — ventoy-livecd-iso is written exactly that way in the
// curated inventory, and the release it wants is Ventoy's. Guessing from the
// item's name instead would be a coincidence, not a resolution.
func rawSourceURL(it model.Item, all []model.Item) string {
	if it.Source.URL != "" {
		return it.Source.URL
	}
	if it.SourceRepo == "" {
		return ""
	}
	for _, other := range all {
		if other.Name == it.SourceRepo {
			return other.Source.URL
		}
	}
	return ""
}

// recordSynced puts what the driver learned into the ledger.
//
// Done here rather than left to the scan that follows because scan does not hash
// anything over its size limit. Waiting for it would mean the 4 GB ISO the
// driver just checksummed byte for byte ends up in the ledger with no checksum
// at all — the one item where it matters most.
func (p *Pantry) recordSynced(it model.Item, r drivers.Result) error {
	if r.SizeBytes == 0 && r.SHA256 == "" && r.Version != "" {
		// A mirror: the driver knows what it holds and not how big it is. The
		// scan that follows measures it.
		if cid, ok := p.Store.FindByName(it.Name); ok {
			return p.Store.SetVersion(cid, p.LocalTargetID, r.Version)
		}
	}
	if r.SizeBytes == 0 && r.SHA256 == "" {
		// Nothing landed: a skip, or a failure before any bytes existed. Saying
		// "present, zero bytes" would be worse than saying nothing.
		return nil
	}
	cid, ok := p.Store.FindByName(it.Name)
	if !ok {
		return nil
	}
	if had, ok := p.Store.PresenceAt(cid, p.LocalTargetID); ok && r.SHA256 == "" && had.SHA256 != "" {
		// The driver did not read everything that is there, so it cannot say
		// that a new size is a sound one. The scan that follows can.
		if r.Version == "" {
			return nil
		}
		if p.synced == nil {
			p.synced = map[string]string{}
		}
		p.synced[cid] = r.Version
		return p.Store.SetVersion(cid, p.LocalTargetID, r.Version)
	}
	return p.Store.RecordPresence(ledger.Presence{
		CID: cid, TargetID: p.LocalTargetID, Path: it.RelPath(),
		SizeBytes: r.SizeBytes, SHA256: r.SHA256, Version: r.Version,
	})
}

// mirrorVersion asks a git mirror on the shelf what it holds, when the ledger
// does not know or the mirror has changed size since. Asking every mirror on
// every scan would start two processes for each one to learn nothing.
func (p *Pantry) mirrorVersion(cid string, at scan.Found) string {
	if !at.IsGitDir {
		return ""
	}
	had, ok := p.Store.PresenceAt(cid, p.LocalTargetID)
	if ok && had.Version != "" && had.SizeBytes == at.SizeBytes {
		return ""
	}
	return gitdriver.Version(context.Background(), at.Path)
}

// Rows returns the ledger contents with a summary.
func (p *Pantry) Rows() ([]ledger.Row, ledger.Summary, error) {
	rows, err := p.Store.Rows()
	if err != nil {
		return nil, ledger.Summary{}, err
	}
	return rows, ledger.Summarise(rows), nil
}

// Export writes the self-contained static index.
//
// It lives here rather than in the command so that the TUI and the CLI run the
// same code (ADR-0010: the TUI is a front end to the commands, never a second
// code path). Two implementations of "write the survival surface" is one too
// many, and the second one would be the one nobody noticed had broken.
func (p *Pantry) Export() error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	rows, sum, err := p.Rows()
	if err != nil {
		return err
	}
	here, err := p.here(p.LocalTargetID, rows, hostname())
	if err != nil {
		return err
	}
	f, err := os.Create(p.IndexHTML())
	if err != nil {
		return err
	}
	defer f.Close()
	return render.HTML(f, rows, sum, p.Store.Generation(), here)
}

// Flush bumps the generation and regenerates the derived surfaces. Called after
// every mutating command so the text mirror and the static index never lag the
// database (ADR-0002).
func (p *Pantry) Flush() error {
	if p.Ephemeral {
		// Nothing to persist: the pantry directory does not exist yet.
		return nil
	}
	gen, err := p.Store.Bump()
	if err != nil {
		return err
	}
	rows, err := p.Store.Rows()
	if err != nil {
		return err
	}
	return ledger.WriteMirror(p.LedgerYAML(), rows, gen)
}

// MisplacementViews adapts misplacements for the renderer.
func (r ScanResult) MisplacementViews() []render.MisplacementView {
	out := make([]render.MisplacementView, 0, len(r.Misplaced))
	for _, m := range r.Misplaced {
		out = append(out, render.MisplacementView{
			Item: m.Item, FoundAt: m.FoundAt, Expected: m.Expected,
			Matched: m.Matched, SizeBytes: m.SizeBytes,
		})
	}
	return out
}

// DiscoveryViews adapts scan discoveries for the renderer.
func (r ScanResult) DiscoveryViews() []render.DiscoveryView {
	out := make([]render.DiscoveryView, 0, len(r.Discoveries))
	for _, d := range r.Discoveries {
		out = append(out, render.DiscoveryView{
			RelPath:        d.RelPath,
			SizeBytes:      d.SizeBytes,
			DetectedKind:   d.DetectedKind,
			Ignored:        d.Ignored,
			SuggestedClass: d.Suggested.StorageClass,
			SuggestedRec:   d.Suggested.Recoverability,
		})
	}
	return out
}

// WriteDiscovered regenerates inventory.discovered.yaml.
//
// ADR-0003: generated and disposable. It carries a `suggested:` block kept
// strictly separate from the real fields, so a proposal is never mistaken for a
// decision, and the header says plainly that pasting is the promotion step.
func (p *Pantry) WriteDiscovered(res ScanResult) error {
	if p.Ephemeral {
		return nil
	}
	var b strings.Builder
	b.WriteString(`# code-pantry discoveries — GENERATED. Safe to delete; regenerated by scan.
#
# These are things found on disk that the curated inventory does not claim.
# Nothing here has been decided. classification: unreviewed means exactly that.
#
# To adopt one, copy its block into inventory.yaml and edit it — replacing the
# suggested: values with real ones. code-pantry does not write inventory.yaml
# (docs/adr/0003): it is your decision record, and the reasons in it are the
# most valuable thing about it.

discovered:
`)
	if len(res.Discoveries) == 0 {
		b.WriteString("  []\n")
	}
	for _, d := range res.Discoveries {
		fmt.Fprintf(&b, "  - path: %s\n", d.Path)
		fmt.Fprintf(&b, "    size_bytes: %d\n", d.SizeBytes)
		if d.SHA256 != "" {
			fmt.Fprintf(&b, "    sha256: %s\n", d.SHA256)
		} else {
			fmt.Fprintf(&b, "    sha256: null            # over the scan hash limit\n")
		}
		fmt.Fprintf(&b, "    detected_kind: %s\n", d.DetectedKind)
		if d.Ignored {
			fmt.Fprintf(&b, "    classification: ignored\n")
			fmt.Fprintf(&b, "    reason: %q\n", d.Reason)
		} else {
			fmt.Fprintf(&b, "    classification: unreviewed\n")
		}
		fmt.Fprintf(&b, "    recoverability: unknown\n")
		fmt.Fprintf(&b, "    discovered_at: %s\n", time.Now().UTC().Format(time.RFC3339))
		fmt.Fprintf(&b, "    suggested:\n")
		fmt.Fprintf(&b, "      kind: %s\n", d.Suggested.Kind)
		fmt.Fprintf(&b, "      storage_class: %s\n", d.Suggested.StorageClass)
		fmt.Fprintf(&b, "      recoverability: %s\n", d.Suggested.Recoverability)
		fmt.Fprintf(&b, "    notes: null\n")
	}
	tmp := p.DiscoveredYAML() + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p.DiscoveredYAML())
}
