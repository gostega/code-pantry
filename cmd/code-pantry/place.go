package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/render"
	"github.com/gostega/code-pantry/internal/target"
)

// cmdPlace carries the placement plan out, or with -dry-run shows it.
//
// It never asks anything. What a medium takes was confirmed when the medium was
// configured, and -dry-run is the place for second thoughts (ADR-0008). A
// question here would be a bug: see AGENTS.md principle 5.
func cmdPlace(ctx context.Context, p *app.Pantry, dryRun, paths bool, only string) error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	if paths {
		pl, err := p.Plan()
		if err != nil {
			return err
		}
		return placePaths(p, pl, only)
	}
	if dryRun {
		if err := placeDryRun(ctx, p, only); err != nil {
			return err
		}
		_, err := reportDisconnected(p, only)
		return err
	}

	_, ok, err := placeNow(ctx, p, only)
	if err != nil {
		return err
	}
	if err := flushAndReport(p, only, ok); err != nil {
		return err
	}
	if !ok {
		// Every item was still attempted. The exit code is for a script, which
		// would otherwise take a drive with gaps in it for a complete one.
		os.Exit(2)
	}
	return nil
}

// placeNow fills the attached media and prints how it went. ok is false when
// something that was wanted did not happen; no room does not count.
func placeNow(ctx context.Context, p *app.Pantry, only string) (rep app.PlaceReport, ok bool, err error) {
	bar := newPlaceBar()
	rep, err = p.Place(ctx, app.PlaceOptions{
		TargetID: only,
		Progress: bar.update,
		Result: func(r app.PlaceResult) {
			bar.clear()
			printPlaced(r)
		},
	})
	bar.clear()
	if err != nil {
		return rep, false, err
	}
	printPlaceSummary(p, rep)
	if err := p.Flush(); err != nil {
		return rep, false, err
	}
	if rep.Interrupted {
		return rep, false, fmt.Errorf("stopped before the end. What was finished is recorded, and `place` carries on from there")
	}
	return rep, rep.Count("failed")+rep.Count("not-removed") == 0 && !anyBlind(rep.Mirrors) &&
		!anyErr(rep.Untouched) && !noCatalogue(rep.Snapshots), nil
}

func anyErr(notes []app.MediumNote) bool {
	for _, n := range notes {
		if n.Err {
			return true
		}
	}
	return false
}

func anyBlind(notes []app.MirrorNote) bool {
	for _, n := range notes {
		if n.Blind != nil && n.Armed {
			return true
		}
	}
	return false
}

func noCatalogue(snaps []app.ReplicaResult) bool {
	for _, s := range snaps {
		if s.Err != nil {
			return true
		}
	}
	return false
}

func printPlaced(r app.PlaceResult) {
	switch r.Action {
	case "held":
		return // counted in the summary; a line each would bury what changed
	case "failed":
		fmt.Printf("  %-12s %-14s %-28s %v\n", "FAILED", r.TargetID, r.Item, r.Err)
	case "no-room":
		fmt.Printf("  %-12s %-14s %-28s %s\n", "NO ROOM", r.TargetID, r.Item, r.Note)
	case "removed":
		if r.Inside != "" {
			return // counted in the summary: one repacked mirror leaves hundreds
		}
		fmt.Printf("  %-12s %-14s %-28s %10s  %s\n", r.Action, r.TargetID, r.Item, render.Bytes(r.Bytes), r.Path)
		if r.Note != "" {
			fmt.Printf("  %-12s   %s\n", "", r.Note)
		}
	case "not-removed":
		fmt.Printf("  %-12s %-14s %-28s %v\n", "NOT REMOVED", r.TargetID, r.Path, r.Err)
	case "not-on-shelf":
		fmt.Printf("  %-12s %-14s %-28s not in the pantry yet, so there is nothing to copy — `sync` fetches it\n",
			"skipped", r.TargetID, r.Item)
	default:
		fmt.Printf("  %-12s %-14s %-28s %10s  %s\n",
			r.Action, r.TargetID, r.Item, render.Bytes(r.Bytes), r.Duration.Round(time.Millisecond))
		if r.Note != "" {
			fmt.Printf("  %-12s   %s\n", "", r.Note)
		}
	}
}

func printPlaceSummary(p *app.Pantry, rep app.PlaceReport) {
	for _, pr := range rep.Plan.Problems {
		fmt.Println("  !", pr)
	}
	for _, n := range rep.Plan.Notes {
		fmt.Println("  note:", n)
	}
	printUntouched(p, rep.Untouched)
	for _, s := range rep.Snapshots {
		if s.Err != nil {
			fmt.Fprintf(os.Stderr, "  ! %s: catalogue not written: %v\n", s.TargetID, s.Err)
		}
	}

	printMirrors(rep.Mirrors)
	flagged := map[string]int{}
	var order []string
	flag := func(id string) {
		if flagged[id] == 0 {
			order = append(order, id)
		}
		flagged[id]++
	}
	mirror := map[string]bool{}
	for _, m := range rep.Mirrors {
		mirror[m.TargetID] = true
		for _, e := range m.Flagged {
			flag(e.TargetID)
		}
	}
	for _, e := range rep.Plan.Extras {
		if !mirror[e.TargetID] {
			flag(e.TargetID)
		}
	}
	for _, id := range order {
		fmt.Printf("  %s: %d thing(s) on it that its policy does not call for. They stay;\n"+
			"    `place -dry-run -id %s` lists them\n", id, flagged[id], id)
	}

	waiting := 0
	for _, w := range rep.Plan.Wants {
		if !w.Online && !w.Held {
			waiting++
		}
	}
	if waiting > 0 {
		fmt.Printf("  %d item(s) are waiting for a medium that is not attached\n", waiting)
	}
	if n := len(rep.Plan.Shortfalls); n > 0 {
		fmt.Printf("  %d item(s) ask for more copies than any medium takes — `place -dry-run` lists them\n", n)
	}

	for _, l := range rep.Leftovers {
		fmt.Printf("  %s: %s is an unfinished copy of something it is no longer to have, %s. It is safe to delete\n",
			l.TargetID, l.Path, render.Bytes(l.Bytes))
	}

	if len(rep.Results) == 0 {
		switch {
		case rep.Interrupted: // the caller says so
		case len(rep.Untouched) > 0:
			fmt.Println("Nothing was copied.")
		default:
			fmt.Println("Nothing to copy: no attached medium takes anything it could be given.")
		}
		return
	}
	var bytes, freed int64
	for _, r := range rep.Results {
		switch r.Action {
		case "copied", "updated":
			bytes += r.Bytes
		case "removed":
			freed += r.Bytes
		}
	}
	fmt.Printf("%d copied, %d updated, %d already there, %d without room, %d failed — %s written and read back\n",
		rep.Count("copied"), rep.Count("updated"), rep.Count("held"), rep.Count("no-room"), rep.Count("failed"),
		render.Bytes(bytes))
	if n := rep.Count("removed"); n > 0 {
		inside := 0
		for _, r := range rep.Results {
			if r.Action == "removed" && r.Inside != "" {
				inside++
			}
		}
		of := ""
		if inside > 0 {
			of = fmt.Sprintf(", %d of them old files inside items that stay", inside)
		}
		fmt.Printf("%d removed from hard mirrors%s — %s freed\n", n, of, render.Bytes(freed))
	}
}

// printMirrors says what a mirror could not be made exact about, and why.
func printMirrors(notes []app.MirrorNote) {
	for _, n := range notes {
		if n.Blind != nil {
			what := "what is extra on it cannot be told"
			if n.Armed {
				what = "nothing is removed from it, because what is extra cannot be told"
			}
			fmt.Fprintf(os.Stderr, "  ! %s: %s: %v\n", n.TargetID, what, n.Blind)
		}
		for _, l := range n.Left {
			fmt.Printf("  %s: stays, though not called for: %s\n", n.TargetID, l)
		}
	}
}

func printUntouched(p *app.Pantry, notes []app.MediumNote) {
	for _, n := range notes {
		if n.Err {
			fmt.Fprintf(os.Stderr, "  ! %s: %s\n", n.TargetID, n.Why)
			continue
		}
		fmt.Printf("  %s: place writes nothing to it, because %s\n", n.TargetID, n.Why)
		if n.Mode == target.ModeReport {
			fmt.Printf("    to copy it by hand:\n    code-pantry place -paths -id %s | rsync -rt --modify-window=2 --files-from=- %s %s\n",
				n.TargetID, shellQuote(p.Settings.Base+"/"), shellQuote(n.Root+"/"))
		}
	}
}

// shellQuote makes a path one word of a command somebody will paste.
func shellQuote(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@%", r))
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func placeDryRun(ctx context.Context, p *app.Pantry, only string) error {
	pl, err := p.PlacePlan(only)
	if err != nil {
		return err
	}
	re, err := p.Rehearse(ctx, pl)
	if err != nil {
		return err
	}
	// What cannot be copied is taken out of the WOULD COPY list and given its
	// own, so that list is only things place would really do.
	cannot := map[string]bool{}
	for _, r := range append(re.NoRoom, re.Problems...) {
		cannot[r.TargetID+"\x00"+r.Item] = true
	}
	for _, w := range re.NotOnShelf {
		cannot[w.TargetID+"\x00"+w.Item] = true
	}
	untouched := map[string]bool{}
	for _, n := range re.Untouched {
		untouched[n.TargetID] = true
	}
	kept := pl.Wants[:0:0]
	for _, w := range pl.Wants {
		if !untouched[w.TargetID] && !cannot[w.TargetID+"\x00"+w.Item] {
			kept = append(kept, w)
		}
	}
	pl.Wants = kept
	// A mirror was looked at itself, so what is extra comes from there and not
	// from what the ledger has recorded.
	looked := map[string]bool{}
	for _, n := range re.Mirrors {
		looked[n.TargetID] = true
	}
	extras := re.Remove
	for _, n := range re.Mirrors {
		extras = append(extras, n.Flagged...)
	}
	for _, e := range pl.Extras {
		if !looked[e.TargetID] {
			extras = append(extras, e)
		}
	}
	pl.Extras = app.Grouped(extras)

	wants, extraRows, short := planRows(pl)
	render.Plan(os.Stdout, wants, extraRows, short, pl.Problems, pl.Notes, false)
	if len(re.Mirrors) > 0 {
		fmt.Println()
		printMirrors(re.Mirrors)
		for _, n := range re.Mirrors {
			if n.Armed && n.Blind == nil && !removes(re.Remove, n.TargetID) {
				fmt.Printf("  %s: looked through, and nothing would be removed\n", n.TargetID)
			}
		}
	}

	if len(re.Updates) > 0 {
		fmt.Printf("\nWOULD CHECK AND UPDATE — %d item(s)\n\n", len(re.Updates))
		fmt.Println("  Already on the medium, with a file that is missing, or whose size, date or")
		fmt.Println("  contents are not what the pantry has.")
		fmt.Println()
		for _, w := range re.Updates {
			fmt.Printf("  ↻ %-14s %-28s %9s\n", w.TargetID, w.Item, render.Bytes(w.SizeBytes))
		}
	}
	if len(re.NoRoom) > 0 {
		fmt.Printf("\nNO ROOM — %d item(s)\n\n", len(re.NoRoom))
		for _, r := range re.NoRoom {
			fmt.Printf("  ! %-14s %-28s %s\n", r.TargetID, r.Item, r.Note)
		}
	}
	if len(re.NotOnShelf) > 0 {
		fmt.Printf("\nNOT IN THE PANTRY YET — %d item(s)\n\n", len(re.NotOnShelf))
		fmt.Println("  Wanted, and not here to be copied. `sync` fetches what it can.")
		fmt.Println()
		for _, w := range re.NotOnShelf {
			fmt.Printf("  · %-14s %s\n", w.TargetID, w.Item)
		}
	}
	for _, r := range re.Problems {
		fmt.Fprintf(os.Stderr, "  ! %s: %s: %v\n", r.TargetID, r.Item, r.Err)
	}
	if len(re.Untouched) > 0 {
		fmt.Println()
		printUntouched(p, re.Untouched)
	}
	fmt.Println()
	fmt.Println("Dry run. No medium was changed. `place` without -dry-run carries this out.")
	return p.Flush()
}

func removes(extras []app.Extra, id string) bool {
	for _, e := range extras {
		if e.TargetID == id {
			return true
		}
	}
	return false
}

// placeBar draws one line of progress on a terminal, and nothing anywhere else.
type placeBar struct {
	on      bool
	item    string
	started time.Time
	drawn   time.Time
}

func newPlaceBar() *placeBar { return &placeBar{on: isTTY(os.Stderr)} }

func (b *placeBar) clear() {
	if b.on {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
}

func (b *placeBar) update(pr app.PlaceProgress) {
	if !b.on {
		return
	}
	now := time.Now()
	if key := pr.TargetID + "\x00" + pr.Item; key != b.item {
		b.item, b.started = key, now
	}
	if now.Sub(b.drawn) < 200*time.Millisecond {
		return
	}
	b.drawn = now
	if pr.Total == 0 {
		fmt.Fprintf(os.Stderr, "\r\033[K  %s  %s  %s…", pr.TargetID, pr.Item, pr.Phase)
		return
	}
	line := fmt.Sprintf("  %s  %s  %d%% of %s, %s", pr.TargetID, pr.Item,
		pr.Done*100/pr.Total, render.Bytes(pr.Total/2), pr.Phase)
	// Time left is what tells somebody whether to wait or walk away.
	if spent := now.Sub(b.started); spent > 2*time.Second && pr.Done > 0 {
		left := time.Duration(float64(spent) * float64(pr.Total-pr.Done) / float64(pr.Done))
		line += fmt.Sprintf(", about %s left", left.Round(time.Second))
	}
	fmt.Fprint(os.Stderr, "\r\033[K"+line)
}
