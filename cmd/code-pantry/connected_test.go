package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The command as systemd runs it, with a stand-in for the desktop.
func TestTheAlertForADriveThatShouldBeConnected(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "code-pantry")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	fake, log := filepath.Join(dir, "path"), filepath.Join(dir, "log")
	os.Mkdir(fake, 0o755)
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(fake, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	desktop := func(up bool) {
		if up {
			script("busctl", `printf '%s|' "$@" >> `+log+"\necho >> "+log+"\necho 'u 7'\n")
		} else {
			script("busctl", "exit 1\n")
		}
	}
	script("systemctl", "exit 1\n") // no units on this machine
	run := filepath.Join(dir, "run")
	os.Mkdir(run, 0o700)
	base, drive := filepath.Join(dir, "pantry"), filepath.Join(dir, "drive")
	os.MkdirAll(base, 0o755)
	os.MkdirAll(drive, 0o755)
	inv := filepath.Join(dir, "inventory.yaml")
	os.WriteFile(inv, []byte("assets: []\n"), 0o644)
	cp := func(wantExit int, args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"-inventory", inv, "-base", base, "-config", filepath.Join(dir, "settings.yaml")}, args...)...)
		cmd.Env = []string{"PATH=" + fake + ":/usr/bin:/bin", "HOME=" + dir, "XDG_RUNTIME_DIR=" + run}
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != wantExit {
			t.Errorf("%v: exit %d, want %d\n%s", args, code, wantExit, out)
		}
		return string(out)
	}
	alerts := func() []string {
		b, _ := os.ReadFile(log)
		os.Remove(log)
		return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
	}

	desktop(true)
	cp(0, "init")
	cp(0, "target", "add", "-yes", "-id", "desk", "-label", "Desk disk", "-always-connected", drive)
	cp(0, "connected", "-notify")
	if a := alerts(); len(a) != 0 {
		t.Fatalf("nothing is wrong: %q", a)
	}

	os.Rename(drive, drive+"-away")
	desktop(false)
	if out := cp(2, "connected", "-notify"); !strings.Contains(out, "could not be shown") {
		t.Errorf("nobody saw it, and nothing says so: %s", out)
	}
	desktop(true)
	cp(2, "connected", "-notify") // nobody saw the first one
	a := alerts()
	if len(a) != 1 || !strings.Contains(a[0], "|0|drive-removable-media|Desk disk is not connected|") || !strings.Contains(a[0], "|urgency|y|2|0|") {
		t.Fatalf("want one that stays until it is dismissed: %q", a)
	}
	cp(2, "connected", "-notify")
	if a := alerts(); len(a) != 0 {
		t.Errorf("not at every check: %q", a)
	}
	files, _ := filepath.Glob(filepath.Join(run, "code-pantry", "alert-*"))
	if len(files) != 1 {
		t.Fatalf("%q", files)
	}
	old := time.Now().Add(-25 * time.Hour)
	os.Chtimes(files[0], old, old)
	desktop(false)
	cp(2, "connected", "-notify")
	desktop(true)
	cp(2, "connected", "-notify")
	if a := alerts(); len(a) != 1 {
		t.Errorf("a day later, again: %q", a)
	}

	// Every run that looks at the drives.
	for _, args := range [][]string{{"status"}, {"scan"}, {"place"}, {"verify"}, {"verify", "-deep"}, {"replicate"}} {
		out := cp(2, args...)
		if !strings.Contains(out, "SHOULD ALWAYS BE CONNECTED IS NOT") || strings.Contains(out, "skipped desk") {
			t.Errorf("%v: %s", args, out)
		}
	}
	if out := cp(0, "place", "-dry-run"); !strings.Contains(out, "SHOULD ALWAYS BE CONNECTED IS NOT") {
		t.Error(out)
	}
	if out := cp(0, "targets"); !strings.Contains(out, "NOT CONNECTED") {
		t.Error(out)
	}
	if out := cp(0); !strings.Contains(out, "NOT CONNECTED, and should always be: desk") {
		t.Error(out)
	}
	if out := cp(1, "target", "set", "-yes", "-label", "x", "desk"); !strings.Contains(out, "not attached") {
		t.Error(out)
	}

	os.Rename(drive+"-away", drive)
	cp(0, "connected", "-notify")
	if a := alerts(); len(a) != 1 || !strings.Contains(a[0], "|7|drive-removable-media|Desk disk is connected again|") {
		t.Errorf("want the alert replaced: %q", a)
	}
	cp(0, "scan")

	// Gone for good.
	os.Rename(drive, drive+"-away")
	cp(2, "status")
	cp(2, "connected", "-notify")
	alerts()
	if out := cp(1, "target", "set", "-always-connected=false", drive); !strings.Contains(out, "-always-connected=false desk") {
		t.Errorf("the pantry knows which drive that was: %s", out)
	}
	cp(0, "target", "set", "-always-connected=false", "desk")
	if a := alerts(); len(a) != 1 || !strings.Contains(a[0], "no longer has to be connected") {
		t.Errorf("the alert that is up is out of date: %q", a)
	}
	cp(0, "target", "set", "-always-connected", "desk")
	cp(2, "connected", "-notify")
	if a := alerts(); len(a) != 1 || !strings.Contains(a[0], "is not connected") {
		t.Errorf("turned on again, it starts afresh: %q", a)
	}
	cp(0, "target", "set", "-always-connected=false", "desk")
	cp(0, "status")
	cp(0, "connected", "-notify")
	alerts()

	// Somewhere else, under a name with a space in it. What is printed can be pasted.
	moved := filepath.Join(dir, "DESK 1")
	os.Rename(drive+"-away", moved)
	if out := cp(0, "target", "add", moved); !strings.Contains(out, `is target "desk"`) {
		t.Error(out)
	}
	if out := cp(1, "target", "add", "-yes", "-label", "New", moved); !strings.Contains(out, "target set '"+moved+"'") {
		t.Errorf("what was asked for was not done: %s", out)
	}

	// With the units installed, each check sees to it that the drive's return
	// starts the next one.
	started := filepath.Join(dir, "started")
	script("systemctl", `case "$*" in
*LoadState*) echo loaded;;
*FragmentPath*) echo /units/code-pantry-connected.service;;
*daemon-reload*|*start*) echo "$*" >> `+started+`;;
*) exit 1;;
esac
`)
	script("systemd-run", "exit 0\n")
	script("systemd-escape", "echo media-desk.mount\n")
	cp(0, "target", "set", "-always-connected", "desk")
	cp(0, "target", "add", moved)
	if b, _ := os.ReadFile(started); strings.Count(string(b), "start --no-block code-pantry-connected.service") != 2 {
		t.Errorf("a drive that has moved is to be watched there at once: %q", b)
	}
	os.Remove(started)
	os.Rename(moved, moved+"-away")
	cp(2, "connected", "-notify")
	cp(2, "connected", "-notify")
	link := filepath.Join(run, "systemd", "user", "media-desk.mount.wants", "code-pantry-connected.service")
	if to, err := os.Readlink(link); to != "/units/code-pantry-connected.service" {
		t.Errorf("%q, %v", to, err)
	}
	if b, _ := os.ReadFile(started); string(b) != "--user daemon-reload\n" {
		t.Errorf("systemd is told once: %q", b)
	}
	cp(0, "target", "set", "-always-connected=false", "desk")
	alerts()

	// The check itself cannot be made, which must not pass for good news.
	os.Rename(base, base+"-away")
	cp(1, "connected", "-notify")
	cp(1, "connected", "-notify")
	if a := alerts(); len(a) != 1 || !strings.Contains(a[0], "cannot check its drives") {
		t.Errorf("%q", a)
	}
}
