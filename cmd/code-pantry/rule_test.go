package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/app"
)

func cidLine(marker []byte) string {
	for _, l := range strings.Split(string(marker), "\n") {
		if strings.HasPrefix(l, "cid:") {
			return l
		}
	}
	return ""
}

// A rule with a misspelt value in it no longer calls for what is on the drive,
// and a hard mirror removes what nothing calls for.
func TestAMisspeltRuleRemovesNothingAndCanBePutRight(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "code-pantry")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	base, drive, inv := filepath.Join(dir, "pantry"), filepath.Join(dir, "Lee's drive"), filepath.Join(dir, "inventory.yaml")
	os.MkdirAll(filepath.Join(base, "assets"), 0o755)
	os.Mkdir(drive, 0o755)
	os.WriteFile(inv, []byte(`assets:
  - {name: rescue.iso, kind: iso, driver: raw, storage_class: assets}
  - {name: notes.txt, kind: file, driver: raw, storage_class: assets}
`), 0o644)
	cp := func(wantExit int, args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-inventory", inv, "-base", base, "-config", filepath.Join(dir, "settings.yaml")}, args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != wantExit {
			t.Errorf("%v: exit %d, want %d\n%s", args, code, wantExit, out)
		}
		return string(out)
	}
	cp(0, "init")
	for _, name := range []string{"rescue.iso", "notes.txt"} {
		os.WriteFile(filepath.Join(base, "assets", name), []byte(name), 0o644)
	}
	cp(0, "scan")
	rule := `kind == iso || name == "notes.txt"`
	cp(0, "target", "add", "-yes", "-id", "desk", "-mode", "auto", "-fill", "mirror", "-mirror", "hard", "-where", rule, drive)
	cp(0, "place")
	marker, iso := filepath.Join(drive, ".code-pantry-target"), filepath.Join(drive, "assets", "rescue.iso")
	if _, err := os.Stat(iso); err != nil {
		t.Fatal(err)
	}

	sound, _ := os.ReadFile(marker)
	if out := cp(1, "target", "set", "-yes", "-where", strings.Replace(rule, "iso", "isoo", 1), drive); !strings.Contains(out, `"isoo" is not a valid kind`) {
		t.Errorf("refused, and not said why: %s", out)
	}
	if now, _ := os.ReadFile(marker); string(now) != string(sound) {
		t.Errorf("a refused rule was written: %s", now)
	}

	// Written by hand, or by a version that didn't check.
	os.WriteFile(marker, []byte(strings.Replace(string(sound), "kind == iso ", "kind == isoo ", 1)), 0o644)
	if out := cp(2, "place"); !strings.Contains(out, `"isoo" is not a valid kind`) || !strings.Contains(out, "target set "+app.ShellQuote(drive)+" -where") {
		t.Errorf("nothing says what is wrong and how to fix it: %s", out)
	}
	if _, err := os.Stat(iso); err != nil {
		t.Errorf("the drive's copy was removed over a typing mistake: %v", err)
	}
	cp(1, "target", "set", "-yes", "-label", "Desk", drive) // it would leave the rule as it is
	cp(0, "target", "set", "-yes", "-where", rule, drive)
	if now, _ := os.ReadFile(marker); !strings.Contains(string(now), "mirror_policy: hard") || !strings.Contains(string(now), "id: desk") {
		t.Errorf("putting the rule right changed something else: %s", now)
	}
	if out := cp(0, "place"); strings.Contains(out, "isoo") {
		t.Errorf("still wrong: %s", out)
	}

	// The same on the pantry's own disk, which otherwise stops every command.
	marker = filepath.Join(base, ".code-pantry-target")
	sound, _ = os.ReadFile(marker)
	os.WriteFile(marker, append(sound, "\naccepts: {where: kind == isoo}\n"...), 0o644)
	for _, args := range [][]string{{"targets"}, {"target", "set", "-yes", "-label", "x", base}, {"target", "set", "-yes", "-where", rule, drive},
		{"target", "set", "-yes", "-where", "kind == isooo", base}} {
		if out := cp(1, args...); !strings.Contains(out, "is not a valid kind") {
			t.Errorf("%v: %s", args, out)
		}
	}
	broken, _ := os.ReadFile(marker)
	for _, by := range []string{"local", base} {
		os.WriteFile(marker, broken, 0o644)
		cp(0, "target", "set", "-yes", "-where", rule, by)
		cp(0, "targets")
		if now, _ := os.ReadFile(marker); !strings.Contains(string(now), "kind == iso ") || cidLine(now) != cidLine(sound) {
			t.Errorf("by %s: want the same marker with another rule: %s", by, now)
		}
	}

	// A folder called what a drive's id is: the folder is meant.
	t.Chdir(dir)
	os.Rename(drive, filepath.Join(dir, "local"))
	os.WriteFile(marker, broken, 0o644)
	cp(1, "target", "set", "-yes", "-where", rule, "local")
}
