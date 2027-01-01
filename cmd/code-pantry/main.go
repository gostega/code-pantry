// Command code-pantry keeps and reports an offline readiness inventory.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/render"
	"github.com/gostega/code-pantry/internal/target"
	"github.com/gostega/code-pantry/internal/tui"
)

// version is stamped at build time from `git describe --tags` via ldflags.
// Never a literal in source. A build outside the release
// path reads "dev".
var version = "dev"

const usage = `code-pantry — an offline readiness inventory

  What do I actually have on hand, where is each copy, and which of it could I
  never make again?

Usage:
  code-pantry                    open the interactive view
  code-pantry [flags] <command>

Commands:
  (none)       open the interactive view — the four panes below, live
  init         create the pantry root and its directories
  status       what is on the shelf, and what needs deciding
  scan         walk the pantry and find unknown commitments of disk space, and
               files that have changed since they were recorded. -accept <item>
               says a change was yours
  sync         fetch or refresh what the inventory asks for
  list         one line per item
  discovered   unreviewed items found by the last scan
  review       walk the unreviewed largest-first; prints fragments with no terminal
  targets      every medium the pantry spans, and which are attached
  devices      each medium's space, banded by how replaceable its contents are
  target add   make a medium part of the pantry (writes its marker)
  target set   change what an existing target takes: any of -label -mode
               -fill -mirror -accepts -where -medium -location -capacity
               -reserve; a flag given as "" clears that field.
               -always-connected works by the drive's id too, while it is away
  target show  what a medium says about itself
  lint         everything to put right in inventory.yaml, with a cid to paste into
               each item that has none
  drift        uses of superseded field names in inventory.yaml
  forget       remove an item the inventory no longer lists from the ledger,
               with its recorded copies; never touches any bytes
  export       write the self-contained static index
  place        copy onto each attached medium what its policy calls for, and
               check every file by reading it back. From a medium armed as a hard
               mirror, remove everything else. -id <medium> does one medium;
               -dry-run shows what would be copied and removed, and why;
               -paths -id <medium> prints just the paths, for rsync --files-from
  attach       what to do when a drive is plugged in, which 'make install-attach'
               arranges: a drive in mode auto is filled, one in mode prompt
               says what it lacks, and the rest are left alone. Takes a folder or a
               device. A drive with no marker is passed over
  connected    check the drives set to be always connected, and nothing else.
               'make install-connected' runs it, and shows an alert when one goes
  verify       re-read what is on the shelf and check it against the ledger
  replicate    write the ledger snapshot onto attached media (the catalogue,
               not the items)
  version      print the version

Flags:
  -inventory   path to the curated inventory (default ./inventory.yaml)
  -config      path to settings.yaml
  -pantry      which configured pantry to work against
  -base        pantry root, overriding settings
  -item        limit sync to one item
  -id          target id, for target add, init and place
  -label       human label for a medium
  -mode        auto | prompt | manual | report | frozen
  -fill        policy | top-up | mirror
  -mirror      soft | hard   (only with -fill mirror). hard deletes whatever
               the medium's policy does not call for, and never asks
  -accepts     item labels this medium takes, comma-separated: an item whose
               labels: list names any of them is taken
  -where       rule for what it takes, e.g. "group == crews && size < 1G".
               Fields: recoverability bootstrap_role kind class storage_class
               size name group priority labels. Operators: == != < <= > >=,
               "x" in labels, && || ! and parentheses
  -medium      what the drive IS: usb | hdd | ssd | optical | tape | paper | …
  -location    where it normally lives, so copies can be spread across places
  -always-connected   this drive should stay plugged in: when it isn't, that is an
               error and not a drive in a drawer. =false turns it off
  -yes         skip the confirmation for target add, target set and forget
  -paths       with place -id: print only that medium's planned paths
  -dry-run     with place: print the plan and change no medium
  -accept      with scan: this item's changed bytes are the right ones
  -notify      with attach and connected: say on the desktop how it is going
  -deep        with verify: check everything, ignoring tiers and the hash limit

A medium with no .code-pantry-target marker is never written to. That is the
safety property: a drive plugged in for some other reason cannot be filled by
this tool. Arming a medium is a decision made once, when you configure it —
never a prompt at the moment it is used.

Settings resolve in one order: -config, then $CODE_PANTRY_CONFIG, then
$XDG_CONFIG_HOME/code-pantry/settings.yaml, then built-in defaults. The status
command prints which one is in play. A missing settings file is normal, not an error.

The tool never writes inventory.yaml. It is your decision record; ` + "`review`" + `
emits YAML for you to paste. See docs/adr/0003.
`

func main() {
	err := run()
	var code exitCode
	switch {
	case errors.As(err, &code):
		os.Exit(int(code))
	case err != nil:
		fmt.Fprintln(os.Stderr, "code-pantry:", err)
		os.Exit(1)
	}
}

// exitCode ends a run that has already said what is wrong. It is an error, and
// not a call to os.Exit, so that what comes after the command still happens.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprintf("exit code %d", int(c)) }

// somethingWrong is for a run that did all it could and has something to report
// that a timer or a script should notice.
const somethingWrong exitCode = 2

func run() (err error) {
	var (
		inventory = flag.String("inventory", "inventory.yaml", "curated inventory path")
		cfg       = flag.String("config", "", "settings.yaml path")
		settings  = flag.String("settings", "", "deprecated alias for -config")
		pantry    = flag.String("pantry", "", "which configured pantry to work against")
		base      = flag.String("base", "", "pantry root, overriding settings")
		item      = flag.String("item", "", "limit to one item")

		targetID  = flag.String("id", "", "target id")
		label     = flag.String("label", "", "human label for a medium")
		mode      = flag.String("mode", "", "auto | prompt | manual | report | frozen")
		fill      = flag.String("fill", "", "policy | top-up | mirror")
		mirror    = flag.String("mirror", "", "soft | hard")
		accepts   = flag.String("accepts", "", "comma-separated labels this medium accepts")
		where     = flag.String("where", "", "rule for what this medium accepts, e.g. 'size < 5G'")
		medium    = flag.String("medium", "", "usb | hdd | ssd | optical | tape | paper | network | other")
		location  = flag.String("location", "", "where this medium normally lives, e.g. go-bag")
		capacity  = flag.String("capacity", "", "capacity hint, e.g. 128G")
		reserve   = flag.String("reserve", "", "keep this much free, e.g. 8G")
		assumeYes = flag.Bool("yes", false, "skip the confirmation for target add, target set and forget")
		dryRun    = flag.Bool("dry-run", false, "with place: print the plan and change no medium")
		paths     = flag.Bool("paths", false, "with place and -id: print only the planned paths for that medium")
		accept    = flag.String("accept", "", "with scan: record this item's changed bytes as the right ones")
		notify    = flag.Bool("notify", false, "with attach and connected: say on the desktop how it is going")
		always    = flag.Bool("always-connected", false, "with target add and set: this medium should stay plugged in")
		deep      = flag.Bool("deep", false, "verify everything, ignoring the tier schedule and hash limit")
	)
	// A mistyped flag gets one line, not the whole usage text with the reason
	// scrolled off the top of it. The usage is printed only when asked for.
	flag.CommandLine.Init("code-pantry", flag.ContinueOnError)
	flag.CommandLine.Usage = func() {}
	flag.CommandLine.SetOutput(io.Discard)
	if err := flag.CommandLine.Parse(os.Args[1:]); err != nil {
		return flagError(err)
	}

	// Go's flag package stops parsing at the first non-flag word, so
	// `target add -id x /media/DRIVE` would hand `-id` to the subcommand as a
	// positional argument and silently ignore it. Commands here have
	// subcommands and paths, and nobody writing them out is going to remember
	// that every flag has to come first.
	words, err := parseInterleaved()
	if err != nil {
		return flagError(err)
	}
	arg := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}

	// Markers and the static index record the build that wrote them (Suite
	// Conventions §1: the version is stamped, never a literal). Set before
	// anything can write one.
	target.SetVersion(version)
	render.SetVersion(version)

	cmd := arg(0)
	if cmd == "help" {
		printUsage()
		return nil
	}
	if cmd == "version" {
		fmt.Println("code-pantry", version)
		return nil
	}

	// -settings was the old spelling. Kept working rather than removed: this
	// is a tool whose whole point is being reachable on a bad day, and a flag
	// that errors out because it was renamed is a bad day made worse.
	configPath := *cfg
	if configPath == "" {
		configPath = *settings
	}

	// Commands that persist anything must be allowed to create the manifests
	// directory. The rest stay read-only so that pointing at an unmounted
	// medium reports that it is offline rather than silently creating an empty
	// pantry on the mountpoint.
	//
	// scan belongs here: it records discoveries in the ledger, and a scan whose
	// findings evaporate is worse than no scan at all.
	// Bare invocation opens the interactive view (decided 2026-08-30, ADR-0010).
	// It is treated as a writing command because the actions it can start —
	// scan, sync, replicate, export — all write.
	writes := map[string]bool{
		"init": true, "sync": true, "scan": true, "export": true,
		"target": true, "place": true, "replicate": true, "verify": true, "forget": true, "": true,
	}[cmd]

	if cmd == "connected" && *notify {
		// Before anything is looked at. A check that is overtaken could otherwise
		// raise an alert for what another has since seen put right.
		defer lockAlerts()()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var attached target.Marker
	if cmd == "attach" {
		// Before the pantry is opened: a drive that is none of our business gets
		// one line in the log, whatever state the pantry is in.
		var mine bool
		if attached, mine, err = findAttached(ctx, arg(1)); err != nil || !mine {
			return err
		}
	}

	newRuleFor := ""
	if cmd == "target" && arg(1) == "set" && targetChangeFromFlags().Where != nil {
		newRuleFor = arg(2)
	}

	opts := app.Options{
		ConfigPath:    configPath,
		InventoryPath: *inventory,
		Pantry:        *pantry,
		Base:          *base,
		TargetID:      *targetID,
		CreateDirs:    writes,
		NewRuleFor:    newRuleFor,
	}
	if cmd == "lint" {
		return cmdLint(os.Stdout, opts)
	}
	p, err := app.Open(opts)
	if err != nil {
		if cmd == "attach" && *notify {
			tellDesktop(0, true, mediumName(attached)+" was not filled", err.Error())
		}
		if cmd == "connected" && *notify {
			alertUnchecked(err)
		}
		return err
	}
	defer p.Close()
	reportRootNotes(p)
	if cmd != "connected" {
		// That one looks at the drives and at nothing in the inventory. A typing
		// mistake there must not look like a drive that has gone.
		defer func() {
			if reportMistakes(os.Stderr, *inventory, p.Inventory.Mistakes()) && err == nil {
				err = somethingWrong
			}
		}()
	}

	switch cmd {
	case "":
		// The TUI, or its printed equivalent when there is no terminal to draw
		// on. Chosen by detection rather than by a flag: forgetting a flag
		// must never be able to hang a job (ADR-0010).
		if err := tui.Run(p, version); err != nil {
			if err != tui.ErrNotInteractive {
				return err
			}
			return tui.Summary(os.Stdout, p, version)
		}
		return p.Flush()
	case "init":
		return cmdInit(p)
	case "status":
		return cmdStatus(p)
	case "scan":
		return cmdScan(p, *accept)
	case "sync":
		return cmdSync(ctx, p, *item)
	case "list":
		return cmdList(p)
	case "discovered":
		return cmdDiscovered(p)
	case "review":
		// The promote loop (ADR-0003): interactive when there is a terminal,
		// and the same fragments printed when there is not — a run under a
		// timer or a pipe must complete, never hang (ADR-0010).
		if err := tui.RunReview(p, version); err != nil {
			if err != tui.ErrNotInteractive {
				return err
			}
			return tui.Fragments(os.Stdout, p)
		}
		return p.Flush()
	case "drift":
		render.Drift(os.Stdout, p.Drift)
		return nil
	case "export":
		return cmdExport(p)
	case "targets":
		return cmdTargets(p)
	case "devices":
		return cmdDevices(p)
	case "place":
		return cmdPlace(ctx, p, *dryRun, *paths, *targetID)
	case "attach":
		return cmdAttach(ctx, p, attached, *notify)
	case "connected":
		return cmdConnected(p, *notify)
	case "replicate":
		return cmdReplicate(p)
	case "forget":
		return cmdForget(p, arg(1), *assumeYes)
	case "verify":
		return cmdVerify(ctx, p, *deep, *item)
	case "target":
		switch arg(1) {
		case "add":
			return cmdTargetAdd(p, arg(2), app.AddTargetOptions{
				ID:           *targetID,
				Label:        *label,
				Mode:         target.Mode(*mode),
				Fill:         target.Fill(*fill),
				MirrorPolicy: target.MirrorPolicy(*mirror),
				Labels:       splitList(*accepts),
				Where:        *where,
				MediumKind:   target.MediumKind(*medium),
				Location:     *location,
				CapacityHint: *capacity,
				Reserve:      *reserve,

				AlwaysConnected: *always,
			}, *assumeYes)
		case "set":
			return cmdTargetSet(p, arg(2), targetChangeFromFlags(), *assumeYes)
		case "show":
			return cmdTargetShow(p, arg(2))
		case "":
			return fmt.Errorf("target needs a subcommand: add, set or show")
		default:
			return fmt.Errorf("unknown target subcommand %q — try add, set or show", arg(1))
		}
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func printUsage() { fmt.Fprint(os.Stderr, usage) }

// flagError turns what the flag package says into something short. Asking for
// help is not an error, and gets the help.
func flagError(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		printUsage()
		return nil
	}
	return fmt.Errorf("%w — see code-pantry -h", err)
}

// reportRootNotes says when the inventory pins roots that are not being used.
// Silence here would mean writing terabytes to a directory the curated file
// says nothing about.
func reportRootNotes(p *app.Pantry) {
	for _, n := range p.RootNotes {
		fmt.Fprintf(os.Stderr, "note: inventory.yaml pins %s at %s; using %s\n",
			n.Field, n.InventorySays, n.Using)
	}
	if p.Ephemeral {
		fmt.Fprintf(os.Stderr, "note: %s does not exist — nothing is being written. Run `code-pantry init`.\n",
			p.Settings.Base)
	}
}

// reportMistakes says what in the inventory could not be meant as it is written.
// It is the last thing a run prints, so that it is what is left on the screen,
// and it never goes where a list of paths or a fragment is being piped.
func reportMistakes(w io.Writer, inventory string, mistakes []model.Mistake) bool {
	if len(mistakes) == 0 {
		return false
	}
	what := "A MISTAKE"
	if len(mistakes) > 1 {
		what = fmt.Sprintf("%d MISTAKES", len(mistakes))
	}
	fmt.Fprintf(w, "\n  ✗ %s IN %s\n\n", what, inventory)
	unsettled := false
	for _, m := range mistakes {
		name := m.Item
		if name == "" {
			name = "(no name)"
		}
		if m.Field == "ignore" {
			name = "an ignore rule"
		}
		fmt.Fprintf(w, "  %s\n    %s", name, m.Field)
		if m.Value != "" {
			fmt.Fprintf(w, ": %s", m.Value)
		}
		fmt.Fprintln(w)
		if len(m.Allowed) > 0 {
			fmt.Fprintln(w, "      It can be:")
			for _, line := range wrapped(m.Allowed, 70) {
				fmt.Fprintf(w, "        %s\n", line)
			}
		} else {
			fmt.Fprintf(w, "      It %s.\n", m.Wrong)
		}
		fmt.Fprintf(w, "      Until it is fixed, %s.\n\n", m.Meanwhile)
		unsettled = unsettled || m.Unsettles
	}
	if unsettled {
		fmt.Fprintln(w, "  Until then nothing is removed from any hard mirror, because a mistake can make")
		fmt.Fprintln(w, "  something look unwanted.")
	}
	return true
}

// wrapped lays a list of words out in lines.
func wrapped(words []string, width int) []string {
	lines := []string{""}
	for i, w := range words {
		if i < len(words)-1 {
			w += ","
		}
		last := &lines[len(lines)-1]
		switch {
		case *last == "":
			*last = w
		case len(*last)+1+len(w) <= width:
			*last += " " + w
		default:
			lines = append(lines, w)
		}
	}
	return lines
}

func cmdInit(p *app.Pantry) error {
	made, err := p.Init()
	if err != nil {
		return err
	}
	// Establish a settings file as part of initialising, so the pantry base is
	// written down somewhere rather than living only in the -base flag of
	// whoever ran init. Existing settings are never overwritten; they may have
	// been hand-edited, and `init` run twice must not be how you find out.
	switch wrote, err := p.WriteSettingsFile(); {
	case err != nil:
		fmt.Fprintln(os.Stderr, "note: settings not written:", err)
	case wrote:
		made = append(made, p.ConfigPath)
	}
	if len(made) == 0 {
		fmt.Printf("pantry already initialised at %s\n", p.Settings.Base)
	} else {
		fmt.Printf("initialised pantry at %s\n", p.Settings.Base)
		for _, m := range made {
			fmt.Println("  created", m)
		}
	}
	n, err := p.Reconcile()
	if err != nil {
		return err
	}
	fmt.Printf("  %d item(s) from the curated inventory recorded in the ledger\n", n)
	return p.Flush()
}

func cmdStatus(p *app.Pantry) error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	rows, sum, err := p.Rows()
	if err != nil {
		return err
	}
	render.Status(os.Stdout, rows, sum, p.Drift, p.Store.Generation())

	// Per-medium deficits, for ATTACHED media only. An unplugged drive is not
	// a deficit, it is a drawer — spec.md §5, absent ≠ missing.
	pl, err := p.Plan()
	if err != nil {
		return err
	}
	wants, _, _ := planRows(pl)
	render.TargetDeficits(os.Stdout, wants)

	printConfig(os.Stdout, p)
	return flushAndReport(p, "", true)
}

// printConfig says which settings file is in play, and which pantry. Silence
// here is how an afternoon gets lost to a setting that appeared not to take
// effect because a second config file was winning.
func printConfig(w io.Writer, p *app.Pantry) {
	fmt.Fprintln(w)
	if p.ConfigPath == "" {
		fmt.Fprintf(w, "  config    %s\n", p.ConfigSource)
	} else {
		state := ""
		if _, err := os.Stat(p.ConfigPath); os.IsNotExist(err) {
			state = "  (does not exist — using defaults)"
		}
		fmt.Fprintf(w, "  config    %s   via %s%s\n", p.ConfigPath, p.ConfigSource, state)
	}
	if n := p.Settings.ActivePantry(); n != "" {
		fmt.Fprintf(w, "  pantry    %s   %s\n", n, p.Settings.Base)
	} else {
		fmt.Fprintf(w, "  pantry    %s\n", p.Settings.Base)
	}
	fmt.Fprintf(w, "  ledger    %s   (not relocatable — docs/adr/0002)\n", p.LedgerDB())
}

func cmdScan(p *app.Pantry, accept string) error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	if accept != "" {
		if _, ok := p.Store.FindByName(accept); !ok {
			return fmt.Errorf("no item called %q — `list` shows their names", accept)
		}
		p.Accept = accept
	}
	res, err := p.Scan()
	if err != nil {
		return err
	}
	fmt.Printf("scanned %s\n", p.Settings.Base)
	fmt.Printf("  %d inventoried item(s) found on disk\n", res.Claimed)
	fmt.Printf("  %d discovery/discoveries\n", len(res.Discoveries))
	for _, e := range res.Errors {
		fmt.Fprintln(os.Stderr, "  ! ", e)
	}
	if err := p.WriteDiscovered(res); err != nil {
		return err
	}
	if res.Forgotten > 0 {
		fmt.Printf("  %d copy/copies no longer on the pantry — cleared\n", res.Forgotten)
	}
	// Attached media are checked too. Unattached ones are SKIPPED and keep
	// everything the ledger recorded about them: absent is not missing.
	sw, err := p.Sweep()
	if err != nil {
		return err
	}
	for _, m := range sw.Media {
		fmt.Printf("  checked %s: %d of %d inventoried item(s) on it\n", m.ID, m.Found, m.Looked)
		if m.Found == 0 && m.Looked > 0 {
			fmt.Printf("    copies count only at their shelf path from the medium's root, e.g.\n")
			fmt.Printf("    %s — `place -paths -id %s` lists them\n", filepath.Join(m.Root, examplePath(p)), m.ID)
		}
	}
	for _, sk := range sw.Skipped {
		fmt.Printf("  skipped %s\n", sk)
	}
	if sw.Confirmed > 0 || sw.Forgotten > 0 {
		fmt.Printf("  %d copy/copies confirmed on other media, %d cleared\n", sw.Confirmed, sw.Forgotten)
	}
	for _, e := range sw.Errors {
		fmt.Fprintln(os.Stderr, "  ! ", e)
	}
	fmt.Println("  wrote", p.DiscoveredYAML())
	// Replication is on by default: a medium that arrives carrying bytes and
	// no catalogue is mute, and the fix costs a few megabytes.
	reportReplication(p)
	render.Misplacements(os.Stdout, res.MisplacementViews())
	fmt.Println()
	printDiscoveries(res)
	changed := append(res.Changed, sw.Changed...)
	printChanged(p, changed)
	if err := flushAndReport(p, "", len(changed) == 0); err != nil {
		return err
	}
	if len(changed) > 0 {
		// As with verify: this usually runs under a timer, and a unit that
		// failed is seen where a line in its log is not.
		return somethingWrong
	}
	return nil
}

// flushAndReport ends a run that has looked at the drives. A drive that should be
// connected and isn't makes it exit 2, unless the caller has more to say first
// and will do that itself.
func flushAndReport(p *app.Pantry, only string, exit bool) error {
	if err := p.Flush(); err != nil {
		return err
	}
	gone, err := reportDisconnected(p, only)
	if err != nil {
		return err
	}
	if gone && exit {
		return somethingWrong
	}
	return nil
}

// printChanged reports copies that are no longer what the ledger recorded. Last,
// so that it is what is left on the screen.
func printChanged(p *app.Pantry, changed []app.Changed) {
	if len(changed) == 0 {
		return
	}
	fmt.Printf("\n  ✗ %d COPY/COPIES HAVE CHANGED SINCE THEY WERE RECORDED\n\n", len(changed))
	for _, c := range changed {
		where := "in the pantry"
		if c.TargetID != p.LocalTargetID {
			where = "on " + c.TargetID
		}
		fmt.Printf("  %s, %s at %s\n", c.Item, where, c.Path)
		fmt.Printf("    was  %9s  %s\n", render.Bytes(c.RecordedSize), c.Recorded)
		found := c.Found
		if found == "" {
			found = "not read: it is over the hash limit, and the size is wrong"
		}
		fmt.Printf("    now  %9s  %s\n", render.Bytes(c.NowSize), found)
		if c.TargetID != p.LocalTargetID {
			fmt.Println("    `place` puts back the pantry's copy.")
		} else {
			fmt.Printf("    If you changed it yourself: code-pantry scan -accept %s\n", c.Item)
		}
		fmt.Println()
	}
	fmt.Println("  The ledger keeps what it had. `place` will not copy a changed file from the")
	fmt.Println("  pantry to any drive. If you did not change it, it is damaged: look for a good")
	fmt.Println("  copy on another drive before accepting anything.")
}

func cmdSync(ctx context.Context, p *app.Pantry, item string) error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	if _, err := p.Init(); err != nil {
		return err
	}
	res := p.Sync(ctx, item)
	for _, r := range res.Results {
		if r.Err != nil {
			// One failure never fails the run. Whatever was already on the
			// shelf — a mirror, a previously downloaded release — is untouched
			// and still good.
			fmt.Printf("  %-10s %-28s %v\n", "FAILED", r.Name, r.Err)
			continue
		}
		size := ""
		if r.SizeBytes > 0 {
			size = render.Bytes(r.SizeBytes)
		}
		fmt.Printf("  %-10s %-28s %10s  %s\n", r.Action, r.Name, size, r.Duration.Round(1e6))
		if r.Note != "" {
			fmt.Printf("  %-10s   %s\n", "", r.Note)
		}
	}
	for _, s := range res.Skipped {
		fmt.Printf("  %-10s %s\n", "skipped", s)
	}
	scanned, err := p.Scan()
	if err != nil {
		return err
	}
	printChanged(p, scanned.Changed)
	return p.Flush()
}

func cmdList(p *app.Pantry) error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	rows, _, err := p.Rows()
	if err != nil {
		return err
	}
	for _, r := range rows {
		fmt.Printf("%s  %-30s %-14s %-34s %10s\n",
			r.CID, r.Name, r.Kind, r.Recoverability, render.Bytes(r.Size()))
	}
	return nil
}

func cmdDiscovered(p *app.Pantry) error {
	res, err := p.Scan()
	if err != nil {
		return err
	}
	printDiscoveries(res)
	return nil
}

func cmdExport(p *app.Pantry) error {
	if err := p.Export(); err != nil {
		return err
	}
	fmt.Println("wrote", p.IndexHTML())
	fmt.Println("  self-contained — opens with no server, no network and no code-pantry binary")
	return nil
}

func printDiscoveries(res app.ScanResult) {
	render.Discoveries(os.Stdout, res.DiscoveryViews())
}

// parseInterleaved lets flags appear anywhere among the command words, not only
// before them. It returns the non-flag words in order; the flags have been
// applied to the global flag set by the time it returns.
func parseInterleaved() ([]string, error) {
	var words []string
	rest := flag.Args()
	for len(rest) > 0 {
		// A bare "-" is a word, not a flag. Without this the loop below never
		// makes progress, because Parse declines to consume it and hands back
		// the same slice.
		if len(rest[0]) > 1 && strings.HasPrefix(rest[0], "-") {
			if err := flag.CommandLine.Parse(rest); err != nil {
				return nil, err
			}
			rest = flag.Args()
			continue
		}
		words = append(words, rest[0])
		rest = rest[1:]
	}
	return words, nil
}

// splitList turns a comma-separated flag into a slice, dropping blanks so that
// a trailing comma is not a label called "".
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// examplePath is one inventoried item's shelf path, to show where a copy has
// to sit on a medium for a scan to find it.
func examplePath(p *app.Pantry) string {
	for _, it := range p.Inventory.Items() {
		if rel := it.RelPath(); rel != "" {
			return rel
		}
	}
	return "<class>/<group>/<name>"
}

// cmdForget removes a ledger row the inventory no longer asks for.
//
// It is confirmed because it removes knowledge, not bytes: a copy recorded on
// a drive in a drawer is known only from this row, and once it is gone the
// pantry no longer knows that copy exists (absent is not missing — AGENTS.md
// principle 3 — but forgotten is). So every recorded copy is listed first.
func cmdForget(p *app.Pantry, name string, assumeYes bool) error {
	f, err := p.ForgetPlan(name)
	if err != nil {
		return err
	}
	fmt.Printf("forget %q (cid %s)\n", f.Name, f.CID)
	if len(f.Copies) == 0 {
		fmt.Println("  no copies recorded")
	}
	offline := 0
	for _, c := range f.Copies {
		state := "attached"
		if !c.TargetOnline {
			state = "not attached"
			offline++
		}
		fmt.Printf("  copy on %-14s %s   (%s)\n", c.TargetID, c.Path, state)
	}
	if offline > 0 {
		fmt.Printf("\n  %d of those copies are on media that are not attached. After this, the\n", offline)
		fmt.Println("  ledger no longer records that they exist.")
	}
	fmt.Println("\n  The ledger row goes; no files are touched anywhere. Bytes still under a")
	fmt.Println("  storage root come back as a discovery on the next scan.")
	if !assumeYes {
		if !isTTY(os.Stdin) {
			return errors.New("forget needs a terminal to confirm on, or -yes to say you have already decided")
		}
		fmt.Print("\nType yes to continue: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(line), "yes") {
			fmt.Println("nothing changed.")
			return nil
		}
	}
	if _, err := p.Forget(name); err != nil {
		return err
	}
	fmt.Printf("forgot %q\n", f.Name)
	return p.Flush()
}
