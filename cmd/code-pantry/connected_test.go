package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gostega/code-pantry/internal/app"
)

// A pantry that opens and then can't be read is not being checked either.
func TestAnAlertWhenTheLedgerCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	base, log := filepath.Join(dir, "pantry"), filepath.Join(dir, "log")
	os.MkdirAll(base, 0o755)
	inv := filepath.Join(dir, "inventory.yaml")
	os.WriteFile(inv, []byte("assets: []\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "busctl"), []byte("#!/bin/sh\necho \"$*\" >> "+log+"\necho 'u 1'\n"), 0o755)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run"))
	p, err := app.Open(app.Options{ConfigPath: filepath.Join(dir, "settings.yaml"), InventoryPath: inv, Base: base, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	if err := cmdConnected(p, true); err == nil {
		t.Fatal("a closed ledger was read")
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "cannot check its drives") {
		t.Errorf("nothing on the screen: %q", b)
	}
}

// The command as systemd runs it, with a stand-in for the desktop.
func TestTheAlertForADriveThatShouldBeConnected(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "code-pantry")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	fake, log, screen := filepath.Join(dir, "path"), filepath.Join(dir, "log"), filepath.Join(dir, "screen")
	os.Mkdir(fake, 0o755)
	os.Mkdir(screen, 0o755)
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(fake, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	desktop := func(up bool) {
		if up {
			// It gives each new notification an id of its own, and keeps what is on
			// the screen in a folder.
			script("busctl", `up=`+screen+`
{ printf '%s|' "$@"; echo; } >> `+log+`
if [ "$7" = CloseNotification ]; then rm "$up/$9/title"; exit; fi
id=${10}
if [ "$id" = 0 ]; then
  sleep 0.1
  id=1; while ! mkdir "$up/$id" 2>/dev/null; do id=$((id+1)); done
fi
echo "${12}" > "$up/$id/title"
echo "u $id"
`)
		} else {
			script("busctl", "exit 1\n")
		}
	}
	onScreen := func(want ...string) {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(screen, "*", "title"))
		var got []string
		for _, f := range files {
			b, _ := os.ReadFile(f)
			got = append(got, strings.TrimSpace(string(b)))
		}
		if !slices.Equal(got, want) {
			t.Errorf("on the screen: %q, want %q", got, want)
		}
	}
	const gone, back, off = "Desk disk is not connected", "Desk disk is connected again", "Desk disk no longer has to be connected"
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
	if a := alerts(); len(a) != 2 || !strings.Contains(a[0], "|Notify|") || !strings.Contains(a[1], "|CloseNotification|u|1|") {
		t.Errorf("a day later, again, and the old one taken down: %q", a)
	}
	onScreen(gone)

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

	// Back and gone again while no desktop could be told of either.
	os.Rename(drive+"-away", drive)
	desktop(false)
	cp(0, "connected", "-notify")
	desktop(true)
	os.Rename(drive, drive+"-away")
	cp(2, "connected", "-notify")
	if a := alerts(); len(a) != 2 || !strings.Contains(a[0], "is not connected") || !strings.Contains(a[1], "|CloseNotification|u|2|") {
		t.Errorf("a new loss is a new alert: %q", a)
	}
	onScreen(gone)
	os.Rename(drive+"-away", drive)
	desktop(false)
	cp(0, "connected", "-notify")
	desktop(true)
	cp(0, "connected", "-notify")
	if a := alerts(); len(a) != 1 || !strings.Contains(a[0], "|3|drive-removable-media|Desk disk is connected again|") {
		t.Errorf("want the alert replaced: %q", a)
	}
	onScreen(back)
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

	// Turned off while no desktop can be told, and that drive is not looked at again.
	desktop(false)
	cp(0, "target", "set", "-always-connected=false", "desk")
	desktop(true)
	cp(0, "status")
	cp(0, "connected", "-notify")
	onScreen(back, off, off)
	cp(0, "connected", "-notify")
	if a := alerts(); len(a) != 1 {
		t.Errorf("told once: %q", a)
	}

	// Several checks at the same moment.
	cp(0, "target", "set", "-always-connected", "desk")
	together := func(want int) {
		var all sync.WaitGroup
		for range 5 {
			all.Go(func() { cp(want, "connected", "-notify") })
		}
		all.Wait()
	}
	together(2)
	onScreen(back, off, off, gone)

	// Another pantry knows the drive too, and there it may be unplugged.
	first := base
	base = filepath.Join(dir, "other pantry")
	os.Mkdir(base, 0o755)
	cp(0, "init")
	os.Rename(drive+"-away", drive)
	cp(0, "target", "add", "-yes", drive)
	os.Rename(drive, drive+"-away")
	cp(0, "connected", "-notify")
	onScreen(back, off, off, gone)
	base = first

	// A check that fails while another holds the alerts says what is so when it
	// gets its turn, and not what was so before.
	unlock := app.LockFile(filepath.Join(run, "code-pantry", "lock"), time.Second)
	os.WriteFile(inv, []byte("assets: [\n"), 0o644)
	var late sync.WaitGroup
	late.Go(func() { cp(2, "connected", "-notify") })
	time.Sleep(500 * time.Millisecond)
	os.WriteFile(inv, []byte("assets: []\n"), 0o644)
	unlock()
	late.Wait()
	onScreen(back, off, off, gone)
	os.Rename(drive+"-away", drive)
	together(0)
	onScreen(back, off, off, back)
	os.Rename(drive, drive+"-away")
	cp(0, "target", "set", "-always-connected=false", "desk")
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

	// The setting goes to the drive at the path, with or without something else
	// in the command that turns out to change nothing.
	os.Rename(moved+"-away", drive)
	cp(0, "target", "set", "-label", "Desk disk", "-always-connected", drive)
	if out := cp(0, "connected"); !strings.Contains(out, "connected, at "+drive) {
		t.Errorf("it is looked for where it is now: %s", out)
	}
	cp(0, "target", "add", "-always-connected=false", drive)
	if out := cp(0, "connected"); !strings.Contains(out, "no drive is set") {
		t.Errorf("turned off by target add: %s", out)
	}
	cp(0, "target", "add", "-always-connected", drive)
	double := filepath.Join(dir, "double")
	os.Mkdir(double, 0o755)
	os.WriteFile(filepath.Join(double, ".code-pantry-target"), []byte("cid: 01JQ8ZM4P8QRSTVWXYZ0123456\nid: desk\nlabel: Desk disk\n"), 0o644)
	if out := cp(1, "target", "set", "-label", "Desk disk", "-always-connected=false", double); !strings.Contains(out, "already belongs") {
		t.Errorf("another drive with the same id changed the setting: %s", out)
	}
	cp(0, "target", "set", "-always-connected=false", "desk")

	// A cid is read off the drive, and may be written to reach another file.
	crafted, mine := filepath.Join(dir, "crafted"), filepath.Join(dir, "mine.txt")
	os.Mkdir(crafted, 0o755)
	os.WriteFile(mine, []byte("7"), 0o644)
	os.MkdirAll(filepath.Join(run, "code-pantry"), 0o700)
	os.WriteFile(filepath.Join(crafted, ".code-pantry-target"), []byte("cid: x/../../../mine.txt\nid: crafted\n"), 0o644)
	cp(0, "target", "add", "-always-connected", crafted)
	cp(0, "connected", "-notify")
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("a drive's cid had a file outside the alerts removed: %v", err)
	}
	cp(0, "target", "set", "-always-connected=false", "crafted")
	alerts()

	// The check itself cannot be made, which must not pass for good news.
	os.Rename(base, base+"-away")
	cp(1, "connected", "-notify")
	cp(1, "connected", "-notify")
	if a := alerts(); len(a) != 1 || !strings.Contains(a[0], "cannot check its drives") {
		t.Errorf("%q", a)
	}
}
