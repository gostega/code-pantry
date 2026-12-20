// Package docs holds only a test: the guard on what this repository says to
// someone who has nothing but the repository.
package docs

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The reader-facing files are written for someone who has only this
// repository: a person setting up a pantry, reading the README, copying the
// example inventory. They pick up the voice of the session that wrote them
// instead: a private host, a path into private notes, a decision quoted by its
// author. Nothing errors, and the reader can follow none of it.
//
// The repository is public, so every text file is reader-facing: the docs,
// the decision record (spec, design notes, ADRs, agent instructions), the
// source and its comments, the scripts and the build files. A new file is
// checked until someone decides otherwise, which is the safe way round. The
// only exemption is this file, which has to spell out the shapes it looks for.
var internalDocs = []string{
	"internal/docs/public_docs_test.go",
}

// The repository root, from internal/docs.
const root = "../.."

type docRule struct {
	re  *regexp.Regexp
	why string
}

// Leaks by their shape, whoever's machine it is. These run everywhere, CI
// included.
var shapeRules = []docRule{
	{regexp.MustCompile(`(?i)\bvault\b`), "points into private notes"},
	{regexp.MustCompile(`(?i)\.ts\.net\b`), "names a host on a private tailnet"},
	{regexp.MustCompile(`\b100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.[0-9]{1,3}\.[0-9]{1,3}\b`), "is a tailnet (100.64/10) address"},
}

// Leaks that are only leaks because of who wrote the repository: a name, a
// host, the layout of a private notes tree. Writing those here would publish
// the very thing the test exists to keep out, so they are read from a file
// outside the repository, and only where it exists:
//
//	$PRIVATE_DOC_TERMS, else ~/.config/private-doc-terms
//
// One RE2 expression per line; blank lines and lines starting with # are
// ignored. The file is data, never code: nothing in it is executed, and RE2
// matches in linear time, so a bad line can fail the test and do nothing else.
func privateRules(t *testing.T) ([]docRule, string) {
	path := os.Getenv("PRIVATE_DOC_TERMS")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, ""
		}
		path = filepath.Join(home, ".config", "private-doc-terms")
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, ""
	}
	if err != nil {
		t.Fatalf("private term list %s: %v", path, err)
	}
	defer f.Close()
	var rules []docRule
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		re, err := regexp.Compile(line)
		if err != nil {
			t.Fatalf("%s:%d: %v", path, n, err)
		}
		rules = append(rules, docRule{re, "is on the private term list (" + path + ")"})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rules, path
}

func isInternalDoc(rel string) bool {
	for _, p := range internalDocs {
		if rel == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p)) {
			return true
		}
	}
	return false
}

// textExt are the file types that carry prose a reader sees; binaries and test
// fixtures captured from elsewhere (testdata/) are not ours to word.
var textExt = []string{".md", ".go", ".sh", ".yaml", ".yml", ".json", ".txt", ".html", ".mjs", ".py"}

func readerFacing(rel string) bool {
	if strings.Contains(rel, "/testdata/") {
		return false
	}
	base := filepath.Base(rel)
	if base == "Makefile" || base == ".gitignore" {
		return true
	}
	for _, e := range textExt {
		if strings.HasSuffix(rel, e) {
			return true
		}
	}
	return false
}

func checkReaderFacingFiles(t *testing.T, rules []docRule) {
	t.Helper()
	skipDirs := map[string]bool{".git": true, ".claude": true, "bin": true, "dist": true, "backlog": true, "node_modules": true}
	var checked []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (skipDirs[d.Name()] || isInternalDoc(rel+"/")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !readerFacing(rel) || isInternalDoc(rel) {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked = append(checked, rel)
		for i, line := range strings.Split(string(b), "\n") {
			for _, r := range rules {
				if m := r.re.FindString(line); m != "" {
					t.Errorf("%s:%d: %q %s", rel, i+1, m, r.why)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A walk that silently found nothing would pass, and prove nothing.
	for _, want := range []string{"README.md", "CHANGELOG.md", "AGENTS.md", "spec.md", "docs/design.md",
		"docs/adr/0001-go-single-static-binary.md", "Makefile", "cmd/code-pantry/main.go",
		"inventory.yaml", "examples/inventory.yaml", ".github/workflows/release.yml"} {
		found := false
		for _, c := range checked {
			found = found || c == want
		}
		if !found {
			t.Errorf("%s was not checked; the walk is not finding the reader-facing files (checked %v)", want, checked)
		}
	}
}

func TestAReaderFacingFilePointsNowhereTheReaderCannotGo(t *testing.T) {
	checkReaderFacingFiles(t, shapeRules)
}

func TestAReaderFacingFileCarriesNoPrivateTerm(t *testing.T) {
	rules, path := privateRules(t)
	if path == "" {
		t.Skip("no private term list (PRIVATE_DOC_TERMS or ~/.config/private-doc-terms); only the shape rules ran")
	}
	if len(rules) == 0 {
		t.Fatalf("%s holds no expressions; an empty list checks nothing", path)
	}
	checkReaderFacingFiles(t, rules)
}
