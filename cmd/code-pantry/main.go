// Command code-pantry keeps and reports an offline readiness inventory.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/render"
)

// version is stamped at build time from `git describe --tags` via ldflags.
// house conventions §1: never a literal in source. A build outside the release
// path reads "dev".
var version = "dev"

const usage = `code-pantry — an offline readiness inventory

  What do I actually have on hand, where is each copy, and which of it could I
  never make again?

Usage:
  code-pantry [flags] <command>

Commands:
  init         create the pantry root and its directories
  status       what is on the shelf, and what needs deciding
  scan         walk the pantry and find unknown commitments of disk space
  sync         fetch or refresh what the inventory asks for
  list         one line per item
  discovered   unreviewed items found by the last scan
  drift        uses of superseded field names in inventory.yaml
  export       write the self-contained static index
  version      print the version

Flags:
  -inventory   path to the curated inventory (default ./inventory.yaml)
  -settings    path to settings.yaml (default <base>/settings.yaml)
  -base        pantry root, overriding settings
  -item        limit sync to one item

The tool never writes inventory.yaml. It is your decision record; `+"`review`"+`
emits YAML for you to paste. See docs/adr/0003.
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "code-pantry:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		inventory = flag.String("inventory", "inventory.yaml", "curated inventory path")
		settings  = flag.String("settings", "", "settings.yaml path")
		base      = flag.String("base", "", "pantry root, overriding settings")
		item      = flag.String("item", "", "limit to one item")
	)
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()

	cmd := flag.Arg(0)
	if cmd == "" || cmd == "help" {
		flag.Usage()
		return nil
	}
	if cmd == "version" {
		fmt.Println("code-pantry", version)
		return nil
	}

	settingsPath := *settings
	if settingsPath == "" && *base != "" {
		settingsPath = filepath.Join(*base, "settings.yaml")
	}

	// Commands that persist anything must be allowed to create the manifests
	// directory. The rest stay read-only so that pointing at an unmounted
	// medium reports that it is offline rather than silently creating an empty
	// pantry on the mountpoint.
	//
	// scan belongs here: it records discoveries in the ledger, and a scan whose
	// findings evaporate is worse than no scan at all.
	writes := map[string]bool{"init": true, "sync": true, "scan": true, "export": true}[cmd]

	p, err := app.Open(app.Options{
		SettingsPath:  settingsPath,
		InventoryPath: *inventory,
		Base:          *base,
		CreateDirs:    writes,
	})
	if err != nil {
		return err
	}
	defer p.Close()
	reportRootNotes(p)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "init":
		return cmdInit(p)
	case "status":
		return cmdStatus(p)
	case "scan":
		return cmdScan(p)
	case "sync":
		return cmdSync(ctx, p, *item)
	case "list":
		return cmdList(p)
	case "discovered":
		return cmdDiscovered(p)
	case "drift":
		render.Drift(os.Stdout, p.Drift)
		return nil
	case "export":
		return cmdExport(p)
	default:
		flag.Usage()
		return fmt.Errorf("unknown command %q", cmd)
	}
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

func cmdInit(p *app.Pantry) error {
	made, err := p.Init()
	if err != nil {
		return err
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
	return nil
}

func cmdScan(p *app.Pantry) error {
	if _, err := p.Reconcile(); err != nil {
		return err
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
	fmt.Println("  wrote", p.DiscoveredYAML())
	render.Misplacements(os.Stdout, res.MisplacementViews())
	fmt.Println()
	printDiscoveries(res)
	return p.Flush()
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
	if _, err := p.Scan(); err != nil {
		return err
	}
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
	if _, err := p.Reconcile(); err != nil {
		return err
	}
	rows, sum, err := p.Rows()
	if err != nil {
		return err
	}
	f, err := os.Create(p.IndexHTML())
	if err != nil {
		return err
	}
	defer f.Close()
	if err := render.HTML(f, rows, sum, p.Store.Generation()); err != nil {
		return err
	}
	fmt.Println("wrote", p.IndexHTML())
	fmt.Println("  self-contained — opens with no server, no network and no code-pantry binary")
	return nil
}

func printDiscoveries(res app.ScanResult) {
	render.Discoveries(os.Stdout, res.DiscoveryViews())
}
