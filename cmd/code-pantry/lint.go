package main

import (
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/config"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/render"
	"gopkg.in/yaml.v3"
)

// cmdLint says everything there is to put right in the inventory, and changes
// nothing: not the file (ADR-0003), and not the ledger either.
//
// It reads the file for itself, because a key that doesn't exist stops every other
// command before it has looked at the rest.
func cmdLint(w io.Writer, opts app.Options) error {
	path := opts.InventoryPath
	inv, err := config.LoadInventory(path)
	var unread *yaml.TypeError
	if err != nil && (inv == nil || !errors.As(err, &unread)) {
		return err
	}
	opts.InventoryPath = "" // only the ledger is wanted
	p, err := app.Open(opts)
	if err != nil {
		return err
	}
	defer p.Close()

	wrong := false
	if unread != nil {
		wrong = true
		fmt.Fprintf(w, "\n  ✗ %d LINE(S) THAT CAN'T BE READ IN %s\n\n", len(unread.Errors), path)
		for _, line := range unread.Errors {
			fmt.Fprintf(w, "  %s\n", inWords(line))
		}
		fmt.Fprint(w, "\n  No other command that reads it runs until this is fixed.\n")
	}

	items, drift := inv.ItemsWithDrift()
	if len(drift) > 0 {
		wrong = true
		fmt.Fprintln(w)
		render.Drift(w, drift)
	}
	wrong = lintCIDs(w, p, inv, items) || wrong
	wrong = reportMistakes(w, path, inv.Mistakes()) || wrong
	if wrong {
		return somethingWrong
	}
	fmt.Fprintf(w, "%s: %d item(s), and nothing to put right.\n", path, len(items))
	return nil
}

var (
	noSuchField = regexp.MustCompile(`^(line \d+: )field (.+) not found in type \S+$`)
	wrongType   = regexp.MustCompile("^(line \\d+: )cannot unmarshal !!\\w+ (?:`(.*)` )?into (.+)$")
)

// inWords puts one of the YAML library's errors the way a person would.
func inWords(line string) string {
	if m := noSuchField.FindStringSubmatch(line); m != nil {
		return m[1] + "there is no field called " + m[2]
	}
	if m := wrongType.FindStringSubmatch(line); m != nil {
		belongs, ok := map[string]string{"int": "a whole number", "bool": "true or false", "[]string": "a list", "string": "text"}[m[3]]
		if !ok {
			belongs = "something else"
		}
		if m[2] == "" {
			return m[1] + belongs + " belongs here"
		}
		return m[1] + m[2] + " is given where " + belongs + " belongs"
	}
	return line
}

// lintCIDs offers a cid for each item that gives none. The ledger's own, when it
// has one: the item's copies are recorded under it, and a cid is forever.
func lintCIDs(w io.Writer, p *app.Pantry, inv *config.Inventory, items []model.Item) bool {
	given := map[string]bool{} // by any item, or already offered here
	gives := map[string]bool{} // by name: it has one, or a mistake is reported in it
	names := map[string]int{}
	for _, it := range items {
		names[it.Name]++
		if it.CIDDeclared {
			given[it.CID] = true
		}
	}
	for _, m := range inv.Mistakes() {
		if m.Field == "cid" {
			gives[m.Item], given[m.Value] = true, true
		}
	}
	var without []model.Item
	for _, it := range items {
		if it.CIDDeclared || gives[it.Name] || names[it.Name] > 1 {
			continue
		}
		if cid, ok := p.Store.FindByName(it.Name); ok && !given[cid] {
			it.CID = cid
		}
		given[it.CID] = true
		without = append(without, it)
	}
	if len(without) == 0 {
		return false
	}
	fmt.Fprintf(w, "\n  %d ITEM(S) WITH NO CID\n\n", len(without))
	for _, it := range without {
		fmt.Fprintf(w, "  %s\n    cid: %s\n", it.Name, it.CID)
	}
	fmt.Fprint(w, "\n  Paste each line into its item. Without one, an item that you rename is taken\n  for a new one.\n")
	if p.Ephemeral {
		fmt.Fprintf(w, "\n  These are newly made, because there is no ledger in %s.\n"+
			"  If your pantry is somewhere else, give -base or attach its drive and run this\n"+
			"  again before you paste: its ledger may have a cid for them already.\n", p.Settings.Base)
	}
	return true
}
