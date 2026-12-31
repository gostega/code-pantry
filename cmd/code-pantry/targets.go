package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/render"
	"github.com/gostega/code-pantry/internal/target"
)

func cmdTargets(p *app.Pantry) error {
	views, err := p.Targets()
	if err != nil {
		return err
	}
	rows := make([]render.TargetRow, 0, len(views))
	for _, v := range views {
		r := render.TargetRow{
			ID:       v.ID,
			Label:    v.Label,
			Root:     v.Root,
			Policy:   v.Policy(),
			Online:   v.Online,
			Always:   v.AlwaysConnected,
			LastSeen: "never",
		}
		if !v.LastSeen.IsZero() {
			r.LastSeen = v.LastSeen.Format("2006-01-02")
		}
		if v.Err != nil {
			r.Err = v.Err.Error()
		}
		rows = append(rows, r)
	}
	render.Targets(os.Stdout, rows)
	return p.Flush()
}

// cmdTargetShow reports what a medium says about itself, and — when it says
// nothing — that it would be refused for writes. This is the surface that makes
// the safety property visible before it has to be relied on.
func cmdTargetShow(p *app.Pantry, root string) error {
	m, err := target.Read(root)
	if errors.Is(err, target.ErrNoMarker) {
		fmt.Printf("%s is NOT a code-pantry target.\n\n", root)
		fmt.Println("  No " + target.MarkerName + ", so nothing will ever be written here.")
		fmt.Println("  That is the safety property, not a problem to work around: a drive")
		fmt.Println("  plugged in for some other reason cannot be filled by this tool.")
		fmt.Println()
		fmt.Printf("  code-pantry target add %s     to make it one\n", root)
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s\n\n", root)
	fmt.Printf("  id            %s\n", m.ID)
	fmt.Printf("  cid           %s\n", m.CID)
	fmt.Printf("  schema        v%d\n", m.SchemaVersion)
	if m.Created != "" {
		fmt.Printf("  created       %s\n", m.Created)
	}
	if m.Updated != "" {
		fmt.Printf("  updated       %s   by code-pantry %s\n", m.Updated, orDash(m.WrittenBy))
	}
	if m.Label != "" {
		fmt.Printf("  label         %s\n", m.Label)
	}
	fmt.Printf("  role          %s\n", m.Role)
	fmt.Printf("  mode          %s\n", m.Mode)
	fmt.Printf("  fill          %s\n", m.Fill)
	if m.MirrorPolicy != "" {
		fmt.Printf("  mirror        %s\n", m.MirrorPolicy)
	}
	if m.CapacityHint != "" {
		fmt.Printf("  capacity      %s\n", m.CapacityHint)
	}
	if m.Reserve != "" {
		fmt.Printf("  reserve       %s\n", m.Reserve)
	}
	if len(m.Accepts.Labels) > 0 {
		fmt.Printf("  accepts       %s\n", strings.Join(m.Accepts.Labels, ", "))
	}
	if m.Accepts.Where != "" {
		fmt.Printf("  where         %s\n", m.Accepts.Where)
	}
	if len(m.Accepts.Labels) == 0 && m.Accepts.Where == "" {
		fmt.Println("  takes         nothing by policy — only items that pin it by id.")
		fmt.Println("                code-pantry target set " + app.ShellQuote(root) + " -where '…'   to change that")
	}
	if m.Armed() {
		fmt.Println()
		fmt.Println("  ARMED: this medium deletes anything policy does not call for, without")
		fmt.Println("  asking, whenever it is filled. That was decided when it was armed, and there is no")
		fmt.Println("  prompt at use time by design. Change it here if it is not what you want.")
	}
	if !m.Writable() {
		fmt.Println()
		fmt.Printf("  Nothing is written to this medium: mode is %s.\n", m.Mode)
	}
	return nil
}

func cmdTargetAdd(p *app.Pantry, root string, opts app.AddTargetOptions, assumeYes bool) error {
	if root == "" {
		return errors.New("target add needs a path: code-pantry target add /media/you/DRIVE")
	}
	// A medium that is already a target only has its path refreshed, which
	// changes nothing on it, so there is nothing to confirm.
	existing, readErr := target.Read(root)
	if readErr == nil && (opts.ID == "" || opts.ID == existing.ID) && targetChangeFromFlags().MarkerUntouched() {
		if err := p.RegisterTarget(existing); err != nil {
			return err
		}
		fmt.Printf("%s is target %q, and the pantry now looks for it here. Nothing on it was changed.\n", root, existing.ID)
		if on := targetChangeFromFlags().AlwaysConnected; on != nil {
			return setAlwaysConnected(p, existing.ID, *on)
		}
		checkConnectedSoon(p, existing.ID)
		return p.Flush()
	}
	if !assumeYes && errors.Is(readErr, target.ErrNoMarker) {
		ok, err := confirmTarget(root, opts)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("nothing written.")
			return nil
		}
	}
	m, err := p.AddTarget(root, opts)
	if err != nil {
		return err
	}
	fmt.Printf("%s is now target %q\n", root, m.ID)
	fmt.Printf("  wrote %s\n", target.MarkerPath(root))
	fmt.Printf("  cid %s — this medium keeps that identity wherever it is mounted\n", m.CID)
	if opts.AlwaysConnected {
		if err := setAlwaysConnected(p, m.ID, true); err != nil {
			return err
		}
	}
	if m.Armed() {
		fmt.Println()
		fmt.Println("  ARMED. Whenever it is filled, it deletes anything policy does not call")
		fmt.Println("  for, unattended and without asking. You have just made that decision;")
		fmt.Println("  it will not be put to you again.")
	}
	return p.Flush()
}

// confirmTarget asks before writing a marker.
//
// The confirmation lives HERE, at configure time, and nowhere near the code
// that later writes to this drive — AGENTS.md principle 5, ADR-0010. Arming a
// medium is a decision, so it is interactive; using one is not, so it never is.
//
// With no terminal there is no one to ask, so it refuses rather than blocks.
// A run under a systemd timer that hangs forever waiting for a keypress is the
// failure mode ADR-0010 exists to make unreachable.
func confirmTarget(root string, opts app.AddTargetOptions) (bool, error) {
	if !isTTY(os.Stdin) {
		return false, errors.New("target add needs a terminal to confirm on, or -yes to say you have already decided")
	}
	fmt.Printf("Make %s a code-pantry target?\n\n", root)
	fmt.Println("  This writes " + target.MarkerName + " at its root. From then on this tool may")
	fmt.Println("  write to this medium, and only to media carrying such a file.")
	if opts.MirrorPolicy == target.MirrorHard {
		fmt.Println()
		fmt.Println("  YOU ARE ARMING A HARD MIRROR. Whenever it is filled, it will DELETE anything")
		fmt.Println("  policy does not call for, unattended, with no further confirmation — that")
		fmt.Println("  is the point of it, and this is the only time you will be asked.")
	}
	fmt.Print("\nType yes to continue: ")

	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false, err
	}
	return strings.EqualFold(strings.TrimSpace(line), "yes"), nil
}

func orDash(s string) string {
	if s == "" {
		return "(version not recorded)"
	}
	return s
}

// isTTY reports whether f is an interactive terminal.
//
// Done by mode bits rather than a dependency: golang.org/x/term is one more
// thing in a tree ADR-0001 wants small enough to audit, for four lines.
func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// planRows flattens a plan for the renderer.
func planRows(pl app.Plan) ([]render.PlanRow, []render.PlanExtra, []render.PlanShortfall) {
	wants := make([]render.PlanRow, 0, len(pl.Wants))
	for _, w := range pl.Wants {
		wants = append(wants, render.PlanRow{
			Item: w.Item, TargetID: w.TargetID, RelPath: w.RelPath,
			SizeBytes: w.SizeBytes, Reason: w.Reason, Held: w.Held, Online: w.Online,
		})
	}
	extras := make([]render.PlanExtra, 0, len(pl.Extras))
	for _, e := range pl.Extras {
		extras = append(extras, render.PlanExtra{
			Item: e.Item, TargetID: e.TargetID, RelPath: e.RelPath,
			SizeBytes: e.SizeBytes, WouldRemove: e.WouldRemove,
			Files: e.Files, OnlyCopy: e.OnlyCopy,
		})
	}
	short := make([]render.PlanShortfall, 0, len(pl.Shortfalls))
	for _, s := range pl.Shortfalls {
		short = append(short, render.PlanShortfall{
			Item: s.Item, Want: s.Want, Have: s.Have,
			Describe: s.Describe(), Reason: s.Reason,
		})
	}
	return wants, extras, short
}

func cmdReplicate(p *app.Pantry) error {
	if !reportReplication(p) {
		return nil
	}
	return flushAndReport(p, "", true)
}

// reportReplication writes the snapshot onto attached replicas and says what it
// did. It never fails the run: a medium that cannot be written is one medium,
// and the pantry is unaffected (AGENTS.md principle 7).
func reportReplication(p *app.Pantry) bool {
	results, err := p.Replicate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "  ! replication:", err)
		return false
	}
	for _, r := range results {
		switch {
		case r.Err != nil:
			fmt.Fprintf(os.Stderr, "  ! %s: %v\n", r.TargetID, r.Err)
		case r.Skipped != "":
			fmt.Printf("  %-14s snapshot skipped — %s\n", r.TargetID, r.Skipped)
		case len(r.Wrote) > 0:
			fmt.Printf("  %-14s snapshot written (%d file(s))\n", r.TargetID, len(r.Wrote))
		}
	}
	return true
}

// targetChangeFromFlags builds a change from the flags actually given on the
// command line. A flag left out is left alone; a flag given as "" clears the
// field, which is how a rule or a label list is removed.
func targetChangeFromFlags() app.TargetChange {
	var c app.TargetChange
	flag.Visit(func(f *flag.Flag) {
		v := f.Value.String()
		switch f.Name {
		case "label":
			c.Label = &v
		case "mode":
			m := target.Mode(v)
			c.Mode = &m
		case "fill":
			fl := target.Fill(v)
			c.Fill = &fl
		case "mirror":
			mp := target.MirrorPolicy(v)
			c.MirrorPolicy = &mp
		case "accepts":
			l := splitList(v)
			c.Labels = &l
		case "where":
			c.Where = &v
		case "medium":
			k := target.MediumKind(v)
			c.MediumKind = &k
		case "location":
			c.Location = &v
		case "capacity":
			c.CapacityHint = &v
		case "reserve":
			c.Reserve = &v
		case "always-connected":
			on := v == "true"
			c.AlwaysConnected = &on
		}
	})
	return c
}

// lastSeenAt is the id of the drive the pantry remembers at a path, or "".
func lastSeenAt(p *app.Pantry, root string) string {
	root, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	all, err := p.Store.Targets()
	if err != nil {
		return ""
	}
	for _, t := range all {
		if t.Root == root && t.ID != p.LocalTargetID {
			return t.ID
		}
	}
	return ""
}

// cmdTargetSet changes what an existing target takes.
//
// It is confirmed like `target add`, for the same reason: what a medium may be
// filled with, and whether it deletes, is decided here at configure time and
// never asked again when the medium is used (AGENTS.md principle 5).
func cmdTargetSet(p *app.Pantry, root string, c app.TargetChange, assumeYes bool) error {
	if root == "" {
		return errors.New("target set needs a path: code-pantry target set /media/you/DRIVE -where 'group == crews'")
	}
	before, err := target.ReadToChange(root)
	if err != nil {
		// By its id, which is all there is when the drive is away.
		known, found, lookErr := p.Store.TargetByID(root)
		switch {
		case lookErr != nil:
			return lookErr
		case found && c.AlwaysConnected != nil && c.MarkerUntouched():
			return setAlwaysConnected(p, known.ID, *c.AlwaysConnected)
		case found:
			root = known.Root
			if before, err = target.ReadToChange(root); err == nil && before.CID != known.CID {
				err = target.ErrNoMarker
			}
			if errors.Is(err, target.ErrNoMarker) {
				return fmt.Errorf("%s is not attached, and what it takes is written on the drive itself. "+
					"Only -always-connected can be changed while it is away", known.ID)
			}
		}
	}
	if errors.Is(err, target.ErrNoMarker) {
		if id := lastSeenAt(p, root); id != "" {
			return fmt.Errorf("%s is not at %s now. While it is away, use its id, and only -always-connected "+
				"can be changed: code-pantry target set -always-connected=false %s", id, root, id)
		}
		return fmt.Errorf("%s is not a target yet — use: code-pantry target add %s", root, app.ShellQuote(root))
	}
	if err != nil {
		return err
	}
	after := c.Apply(before)
	if checked := after; !c.MarkerUntouched() {
		if err := checked.Validate(); err != nil {
			return err
		}
	}
	changes := markerDiff(before, after)
	if len(changes) == 0 && c.AlwaysConnected != nil {
		// The setting is kept by id, so this has to be the drive that has the id.
		if err := p.RegisterTarget(before); err != nil {
			return err
		}
		return setAlwaysConnected(p, before.ID, *c.AlwaysConnected)
	}
	if len(changes) == 0 {
		fmt.Printf("%s (target %q): nothing to change.\n", root, before.ID)
		return nil
	}
	if !assumeYes {
		if !isTTY(os.Stdin) {
			return errors.New("target set needs a terminal to confirm on, or -yes to say you have already decided")
		}
		fmt.Printf("Change target %q at %s?\n\n", before.ID, root)
		for _, l := range changes {
			fmt.Println("  " + l)
		}
		if after.Armed() && !before.Armed() {
			fmt.Println()
			fmt.Println("  YOU ARE ARMING A HARD MIRROR. Whenever it is filled, it will DELETE anything")
			fmt.Println("  policy does not call for, unattended, with no further confirmation — that")
			fmt.Println("  is the point of it, and this is the only time you will be asked.")
		}
		fmt.Print("\nType yes to continue: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(line), "yes") {
			fmt.Println("nothing written.")
			return nil
		}
	}
	_, now, err := p.SetTarget(root, c)
	if err != nil {
		return err
	}
	fmt.Printf("target %q updated\n", now.ID)
	for _, l := range changes {
		fmt.Println("  " + l)
	}
	fmt.Printf("  wrote %s\n", target.MarkerPath(root))
	if c.AlwaysConnected != nil {
		if err := setAlwaysConnected(p, now.ID, *c.AlwaysConnected); err != nil {
			return err
		}
	}
	if now.Armed() && !before.Armed() {
		fmt.Println()
		fmt.Println("  ARMED. Whenever it is filled, it deletes anything policy does not call")
		fmt.Println("  for, unattended and without asking. You have just made that decision;")
		fmt.Println("  it will not be put to you again.")
	}
	return p.Flush()
}

// markerDiff lists the policy fields that differ, as "field: old → new".
func markerDiff(a, b target.Marker) []string {
	var out []string
	add := func(name, x, y string) {
		if x != y {
			out = append(out, fmt.Sprintf("%-14s %s → %s", name, orNone(x), orNone(y)))
		}
	}
	add("label", a.Label, b.Label)
	add("mode", string(a.Mode), string(b.Mode))
	add("fill", string(a.Fill), string(b.Fill))
	add("mirror_policy", string(a.MirrorPolicy), string(b.MirrorPolicy))
	add("accepts", strings.Join(a.Accepts.Labels, ","), strings.Join(b.Accepts.Labels, ","))
	add("where", a.Accepts.Where, b.Accepts.Where)
	add("medium_kind", string(a.MediumKind), string(b.MediumKind))
	add("location", a.Location, b.Location)
	add("capacity", a.CapacityHint, b.CapacityHint)
	add("reserve", a.Reserve, b.Reserve)
	return out
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// placePaths prints, one per line, every path the plan wants on one medium —
// held or not — relative to the pantry base, which is also the path it goes
// at from the medium's root. That is the input `rsync --files-from` takes, so
// a hand copy is the plan and nothing else:
//
//	code-pantry place -paths -id fieldkit1 |
//	  rsync -rt --modify-window=2 --files-from=- /srv/pantry/ /media/you/FIELDKIT1/
//
// Everything wanted is listed, not only what is missing, so the same command
// run twice copies nothing the second time and the medium converges on the
// plan. Nothing else is printed to stdout, so the list can be piped as it is.
func placePaths(p *app.Pantry, pl app.Plan, only string) error {
	if only == "" {
		return errors.New("place -paths needs the medium: place -paths -id <target id>")
	}
	found := false
	views, err := p.Targets()
	if err != nil {
		return err
	}
	for _, v := range views {
		if v.ID == only {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("no target with id %q — `code-pantry targets` lists them", only)
	}
	n := 0
	for _, w := range pl.Wants {
		if w.TargetID == only && w.RelPath != "" {
			fmt.Println(w.RelPath)
			n++
		}
	}
	for _, note := range pl.Notes {
		if strings.HasPrefix(note, only+" ") {
			fmt.Fprintln(os.Stderr, "note:", note)
		}
	}
	if n == 0 {
		fmt.Fprintf(os.Stderr, "the plan puts nothing on %s\n", only)
	}
	return p.Flush()
}
