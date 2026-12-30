package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Every command that reads the inventory says when it cannot be meant as it is
// written, last, and exits with 2. What it was asked for still happens.
func TestEveryCommandReportsAMistakeInTheInventory(t *testing.T) { // gh #24
	dir := t.TempDir()
	bin := filepath.Join(dir, "code-pantry")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	base, drive, inv := filepath.Join(dir, "pantry"), filepath.Join(dir, "drive"), filepath.Join(dir, "inventory.yaml")
	os.MkdirAll(filepath.Join(base, "critical-assets"), 0o755)
	os.Mkdir(drive, 0o755)
	os.WriteFile(filepath.Join(base, "critical-assets", "photos"), []byte("1998"), 0o644)
	entry := "assets:\n  - name: photos\n    storage_class: critical_assets\n    recoverability: "
	write := func(value string) {
		if err := os.WriteFile(inv, []byte(entry+value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cp := func(wantExit int, args ...string) (stdout, stderr string) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-inventory", inv, "-base", base, "-config", filepath.Join(dir, "settings.yaml")}, args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		cmd.Run()
		if code := cmd.ProcessState.ExitCode(); code != wantExit {
			t.Errorf("%v: exit %d, want %d\n%s%s", args, code, wantExit, &o, &e)
		}
		return o.String(), e.String()
	}
	const mistake = "photos\n    recoverability: not_recoverable_ofline\n"

	write("not_recoverable_offline")
	cp(0, "init")
	cp(0, "scan")
	cp(0, "target", "add", "-yes", "-id", "stick", "-where", "size >= 0", drive)
	for _, args := range [][]string{{"status"}, {"place"}, {"list"}} {
		if _, e := cp(0, args...); strings.Contains(e, "MISTAKE") {
			t.Errorf("%v: there is none: %s", args, e)
		}
	}

	write("not_recoverable_ofline")
	for _, args := range [][]string{
		{}, {"init"}, {"status"}, {"scan"}, {"list"}, {"discovered"}, {"review"}, {"drift"}, {"export"}, {"targets"},
		{"devices"}, {"place", "-dry-run"}, {"place"}, {"place", "-paths", "-id", "stick"}, {"replicate"}, {"verify"},
		{"attach", drive}, {"target", "show", drive},
	} {
		if _, e := cp(2, args...); !strings.Contains(e, mistake) {
			t.Errorf("%v does not name the mistake: %q", args, e)
		}
	}
	if o, _ := cp(2, "status"); !strings.Contains(o, "INVESTIGATE  photos") {
		t.Errorf("status should say it needs looking into:\n%s", o)
	}
	if o, _ := cp(2, "place", "-paths", "-id", "stick"); o != "critical-assets/photos\n" {
		t.Errorf("the paths go to rsync, and nothing else may be among them: %q", o)
	}
	// This one only looks at whether drives are there, and alerts when they are not.
	if _, e := cp(0, "connected"); strings.Contains(e, "MISTAKE") {
		t.Errorf("connected: %s", e)
	}
	// An error of its own still comes last, with its own exit code.
	if _, e := cp(1, "place", "-id", "nope"); !strings.Contains(e, mistake) || !strings.Contains(e[strings.Index(e, mistake):], "nope") {
		t.Errorf("both should be reported: %s", e)
	}
	page, err := os.ReadFile(filepath.Join(drive, "manifests", "index.html"))
	if err != nil || !strings.Contains(string(page), "not decided") || strings.Contains(string(page), "might be remade") {
		t.Errorf("the page on the drive should not say it might be remade (%v)", err)
	}
}
