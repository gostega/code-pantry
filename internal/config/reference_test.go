package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/model"
)

// docs/inventory.md is made from what is below and from the model's own lists of
// values. Run `make docs` after a change to either.

func listed[T ~string](values []T) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = "`" + string(v) + "`"
	}
	return strings.Join(out, ", ")
}

// driversHere is the drivers this build has, or the ones it only knows by name.
func driversHere(implemented bool) string {
	var out []model.Driver
	for _, d := range model.Drivers {
		if d.Implemented() == implemented {
			out = append(out, d)
		}
	}
	return listed(out)
}

// fieldDoc says what a field is for, and what it can be.
type fieldDoc struct{ what, values string }

var itemDocs = map[string]fieldDoc{
	"cid":                    {"What keeps the item the same one after you rename or move it. Never change it, and never give it to a second item. `code-pantry lint` prints one for an item that has none.", "26 letters and digits"},
	"name":                   {"What the item is called, and its file or folder name in the pantry. Required, and different for every item.", "text"},
	"kind":                   {"What it is. Left out: `source` for a git repository, otherwise `file`.", listed(model.Kinds)},
	"driver":                 {"How it is fetched. Left out: `git` under `repos:` and for a `url` that ends in `.git`, otherwise `raw`.", driversHere(true) + ". Known, but not fetched by this version: " + driversHere(false)},
	"source":                 {"Where it comes from. See below.", "the fields below"},
	"group":                  {"A folder for it inside its storage class. A `/` makes folders inside folders.", "text"},
	"storage_class":          {"Which part of the pantry it is kept in. Left out: `critical_assets` if it can't be made again, `source` for source code, otherwise `assets`.", listed(model.StorageClasses)},
	"priority":               {"How much it matters, in your own words. A drive's rule can use it.", "text"},
	"bootstrap_role":         {"How badly you need it to get a machine running at all.", listed(model.BootstrapRoles)},
	"recoverability":         {"Whether you could make it again with what you have offline. Left out: `unknown`.", listed(model.Recoverabilities)},
	"labels":                 {"Words of your own. A drive that accepts one of them takes the item.", "a list"},
	"copies":                 {"How many places it should be in, with the pantry counted as one. `place` says when too few drives take it. It doesn't send it to more of them.", "a whole number"},
	"pin":                    {"Drives it always goes on, by id, whatever their rules say.", "a list"},
	"spread":                 {"What its copies have to differ in, so that one accident can't take them all. Needs `copies: 2` or more.", "a list of " + listed(model.SpreadFields)},
	"requires":               {"What it needs to be of use. Read, but nothing uses it yet.", "a list"},
	"provides":               {"What it gives to others. Read, but nothing uses it yet.", "a list"},
	"source_repo":            {"The name of the item whose source it is built from. An item with no `url` uses that one's.", "text"},
	"checksum":               {"The SHA-256 its publisher gives for it. `sync` refuses a download that doesn't match. Only for an item that is one file.", "`sha256:` and 64 digits, or the digits alone"},
	"classification":         {"Whether it is looked after. Left out: `managed`.", listed(model.Classifications)},
	"notes":                  {"Why you keep it, for whoever reads this in a hurry.", "text"},
	"expected_asset_classes": {"A reminder to yourself of what it needs beside it. Nothing uses it.", "a list"},
}

var sourceDocs = map[string]fieldDoc{
	"url":          {"The repository, the file itself, or a GitHub release page (`…/releases/latest` or `…/releases/tag/<tag>`).", "an address"},
	"file_pattern": {"With a release page: which of its files to take.", "a pattern, such as `tool-*-linux.tar.gz`"},
	"files":        {"With a release page: the exact names to take, in place of a pattern.", "a list"},
	"image":        {"A container image. Read, but this version doesn't fetch images.", "text"},
}

var ignoreDocs = map[string]fieldDoc{
	"path":      {"The file, from its storage class's folder (`iso/old.iso`, not `assets/iso/old.iso`) or in full.", "a path"},
	"sha256":    {"The file with these contents, wherever it is. Instead of a path.", "64 digits"},
	"recursive": {"Everything in the folder that `path` gives. Needs a full path.", "`true` or `false`"},
	"reason":    {"Why. Required.", "text"},
}

var rootDocs = map[string]fieldDoc{
	"source":          {"Where `source` items are kept.", "a full path"},
	"assets":          {"Where `assets` items are kept.", "a full path"},
	"critical_assets": {"Where `critical_assets` items are kept.", "a full path"},
	"manifests":       {"Not obeyed: the ledger is always in `manifests/` inside the pantry.", "leave it out"},
}

// Old spellings. They are still read, and `lint` says what to write instead.
var oldFields = []string{"destination", "class", "url", "file_pattern", "files", "image", "build_recipe", "reason"}

// keys is every key the loader takes for a struct, in the order it declares them.
func keys(t *testing.T, of any) (out []string) {
	typ := reflect.TypeOf(of)
	for i := range typ.NumField() {
		f := typ.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		switch {
		case name == "-":
		case strings.Contains(opts, "inline"):
			out = append(out, keys(t, reflect.Zero(f.Type).Interface())...)
		case name == "":
			t.Errorf("%s.%s has no yaml name", typ, f.Name)
		default:
			out = append(out, name)
		}
	}
	return out
}

func table(t *testing.T, b *strings.Builder, of any, docs map[string]fieldDoc, old ...string) {
	b.WriteString("| Field | What it is for | What it can be |\n|---|---|---|\n")
	left := map[string]bool{}
	for k := range docs {
		left[k] = true
	}
	for _, k := range old {
		left[k] = true
	}
	for _, k := range keys(t, of) {
		if d, ok := docs[k]; ok {
			fmt.Fprintf(b, "| `%s` | %s | %s |\n", k, d.what, d.values)
		} else if !left[k] {
			t.Errorf("%T takes %q, and nothing here says what it is for", of, k)
		}
		delete(left, k)
	}
	for k := range left {
		t.Errorf("%T has no field %q any more", of, k)
	}
}

func TestTheFieldReferenceIsUpToDate(t *testing.T) {
	var b strings.Builder
	b.WriteString(`# The fields of inventory.yaml

<!-- Made by internal/config/reference_test.go. Change it there, then run: make docs -->

` + "`inventory.yaml`" + ` is your list of what to keep, and why. The program reads it and
never writes it. ` + "`code-pantry lint`" + ` says what there is to put right in it. To start
one, copy [` + "`examples/inventory.yaml`" + `](../examples/inventory.yaml).

It has four parts, and every one can be left out:

`)
	parts := map[string]string{
		"repos":   "git repositories, each an item",
		"assets":  "everything else, each an item",
		"ignore":  "files in the pantry that `scan` shouldn't ask about",
		"storage": "where the pantry's three folders are, if not inside it",
	}
	for _, k := range keys(t, Inventory{}) {
		if parts[k] == "" {
			t.Errorf("nothing here says what %q is for", k)
		}
		fmt.Fprintf(&b, "- `%s:` %s\n", k, parts[k])
		delete(parts, k)
	}
	for k := range parts {
		t.Errorf("there is no part %q any more", k)
	}
	b.WriteString("\n## An item\n\nOnly `name` is required.\n\n")
	table(t, &b, model.Item{}, itemDocs, oldFields...)
	b.WriteString("\nThe older names " + listed(oldFields) + ",\nwritten directly in an item, are still read. " +
		"`lint` names the old words that have a new\none.\n")
	b.WriteString("\n## source\n\n")
	table(t, &b, model.Source{}, sourceDocs)
	b.WriteString("\n## ignore\n\nEach rule needs a `reason`, and a `path` or a `sha256`.\n\n")
	table(t, &b, IgnoreRule{}, ignoreDocs)
	b.WriteString("\n## storage\n\nThese go under `roots:`. `-base` on the command line overrides them all.\n\n")
	if got := keys(t, Storage{}); len(got) != 1 || got[0] != "roots" {
		t.Errorf("storage: has %q, and only roots is described", got)
	}
	table(t, &b, Roots{}, rootDocs)

	path := filepath.Join("..", "..", "docs", "inventory.md")
	if os.Getenv("WRITE_DOCS") != "" && !t.Failed() {
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != b.String() {
		t.Errorf("docs/inventory.md is out of date (%v): run make docs", err)
	}
}
