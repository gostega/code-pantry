package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestLint(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "code-pantry")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	base, inv := filepath.Join(dir, "pantry"), filepath.Join(dir, "inventory.yaml")
	write := func(text string) { os.WriteFile(inv, []byte(text), 0o644) }
	cp := func(wantExit int, args ...string) string {
		t.Helper()
		before, _ := os.ReadFile(inv)
		cmd := exec.Command(bin, append([]string{"-inventory", inv, "-base", base, "-config", filepath.Join(dir, "settings.yaml")}, args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != wantExit {
			t.Errorf("%v: exit %d, want %d\n%s", args, code, wantExit, out)
		}
		if after, _ := os.ReadFile(inv); string(after) != string(before) {
			t.Errorf("%v changed the inventory", args)
		}
		return string(out)
	}
	has := func(out string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Errorf("should say %q:\n%s", want, out)
			}
		}
	}
	const a, b = "01M0V7S977GGHYB36KX006K988", "01M0V7S977GGHYB36KX006K989"

	cp(1, "lint") // there is no such file, which is not the same as nothing wrong

	// Before there is a pantry: a new one, and a warning that it is new.
	write("assets:\n  - name: tool\n")
	has(cp(2, "lint"), "1 ITEM(S) WITH NO CID", "  tool\n    cid: ", "there is no ledger in "+base)
	if _, err := os.Stat(base); err == nil {
		t.Error("lint made the pantry")
	}

	// After that, the one the ledger has for it. Its copies are recorded under it.
	cp(0, "init")
	own := regexp.MustCompile(`(\S{26})  tool`).FindStringSubmatch(cp(0, "list"))[1]
	out := cp(2, "lint")
	has(out, "  tool\n    cid: "+own+"\n")
	if strings.Contains(out, "no ledger") {
		t.Errorf("there is one:\n%s", out)
	}
	write("assets:\n  - name: tool\n    cid: " + own + "\n")
	has(cp(0, "lint"), "1 item(s), and nothing to put right")

	// Renamed, and its old name given to something new. That one's cid is taken.
	write("assets:\n  - name: old tool\n    cid: " + own + "\n  - name: tool\n")
	out = cp(2, "lint")
	has(out, "1 ITEM(S) WITH NO CID", "  tool\n    cid: ")
	if strings.Contains(out, own) {
		t.Errorf("offered the cid of another item:\n%s", out)
	}

	// Everything at once, though one of them stops every other command.
	write("assets:\n  - {naem: x, name: map, cid: " + a + "}\n  - {name: book, cid: " + b + ", copies: lots}\n" +
		"  - {name: disc, kind: asset, class: iso, cid: " + b + "}\n  - {name: song, recoverability: never}\n")
	has(cp(2, "lint"),
		"line 2: there is no field called naem",
		"line 3: lots is given where a whole number belongs",
		"2 uses of superseded vocabulary",
		"1 ITEM(S) WITH NO CID\n\n  song\n",
		"3 MISTAKES", "book\n    cid: "+b, "disc\n    cid: "+b, "song\n    recoverability: never")
	cp(1, "status")
}
