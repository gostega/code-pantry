// Package install has no code. It holds the tests for `make install`, which is
// a Makefile and two shell scripts — the suite's first install convention, and
// therefore the one the other seven repos will copy. Something has to assert it
// keeps its promises.
package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(wd))
}

// goEnv reads one value out of `go env`, so a test that moves HOME can keep the
// caches where they already are.
func goEnv(t *testing.T, key string) string {
	t.Helper()
	out, err := exec.Command("go", "env", key).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func run(t *testing.T, dir string, env []string, name string, args ...string) (string, error) {
	t.Helper()
	// HOME is a temporary one, but there is only one systemd to talk to: an
	// uninstall in here would stop the units of whoever runs the tests.
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH")), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// AC #1 and AC #4 together, plus the property that makes the convention safe to
// copy: install puts one file somewhere it names, and uninstall takes back
// exactly that file and nothing else.
func TestInstallPlacesOneBinaryAndUninstallTakesItBack(t *testing.T) {
	root := repoRoot(t)
	prefix := t.TempDir()
	pantry := t.TempDir()

	out, err := run(t, root, nil, "make", "install", "FORCE=1",
		"PREFIX="+prefix, "PANTRY="+pantry)
	if err != nil {
		t.Fatalf("make install: %v\n%s", err, out)
	}
	bin := filepath.Join(prefix, "bin", "code-pantry")
	fi, err := os.Stat(bin)
	if err != nil {
		t.Fatalf("nothing installed at %s: %v\n%s", bin, err, out)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Error("the installed binary is not executable")
	}
	if !strings.Contains(out, bin) {
		t.Errorf("install should print where it put things:\n%s", out)
	}

	// The installed binary must actually run, and must know its own version —
	// the whole reason the stamp exists.
	ver, err := run(t, root, nil, bin, "version")
	if err != nil {
		t.Fatalf("the installed binary does not run: %v\n%s", err, ver)
	}
	if !strings.Contains(ver, "code-pantry") || strings.Contains(ver, "dev") {
		t.Errorf("installed binary reports %q — it should carry a stamped version", strings.TrimSpace(ver))
	}

	if out, err = run(t, root, nil, "make", "uninstall", "PREFIX="+prefix, "PANTRY="+pantry); err != nil {
		t.Fatalf("make uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Error("uninstall left the binary behind")
	}
	// ...and only that. The prefix itself, and anything else in it, is not ours.
	if _, err := os.Stat(filepath.Join(prefix, "bin")); err != nil {
		t.Error("uninstall removed the bin directory, which it did not create")
	}
}

// AC #2. A -dirty build claims a version nobody can get back to, which defeats
// the point of stamping it at all.
func TestInstallRefusesADirtyTreeUnlessForced(t *testing.T) {
	root := repoRoot(t)

	// Make the tree dirty in a way that is certainly ours to clean up.
	scratch := filepath.Join(root, ".install-test-scratch")
	if err := os.WriteFile(scratch, []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(scratch) })

	prefix, pantry := t.TempDir(), t.TempDir()
	out, err := run(t, root, nil, "make", "install", "PREFIX="+prefix, "PANTRY="+pantry)
	if err == nil {
		t.Fatalf("install should refuse a dirty tree:\n%s", out)
	}
	if !strings.Contains(out, "FORCE=1") {
		t.Errorf("the refusal should name the override:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "code-pantry")); !os.IsNotExist(err) {
		t.Error("nothing may be installed when the check refuses")
	}

	// And FORCE=1 gets through, with a warning rather than silence.
	out, err = run(t, root, nil, "make", "install", "FORCE=1", "PREFIX="+prefix, "PANTRY="+pantry)
	if err != nil {
		t.Fatalf("FORCE=1 should install: %v\n%s", err, out)
	}
	if !strings.Contains(out, "warning") {
		t.Errorf("forcing a dirty install should say so:\n%s", out)
	}
}

// The staging half of `make install`, decided 2026-08-30. The pantry holds
// its own reader, because a bootstrap drive should carry the register AND the
// means to propagate it again.
func TestInstallStagesTheBinaryIntoThePantry(t *testing.T) {
	root := repoRoot(t)
	prefix, pantry := t.TempDir(), t.TempDir()

	out, err := run(t, root, nil, "make", "install", "FORCE=1",
		"PREFIX="+prefix, "PANTRY="+pantry)
	if err != nil {
		t.Fatalf("make install: %v\n%s", err, out)
	}

	dir := filepath.Join(pantry, "critical-assets", "code-pantry")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("nothing staged into the pantry: %v\n%s", err, out)
	}
	if len(entries) < 2 {
		t.Errorf("expected the stamped binary and a 'latest' link, got %d entries", len(entries))
	}
	latest := filepath.Join(dir, "code-pantry-latest")
	if _, err := os.Stat(latest); err != nil {
		t.Errorf("expected a stable 'latest' name: %v", err)
	}
	// The staged copy has to be the thing you can actually run off the disk.
	if ver, err := run(t, root, nil, latest, "version"); err != nil {
		t.Errorf("the staged binary does not run: %v\n%s", err, ver)
	}

	// ADR-0003: staging prints a fragment to paste and never writes the
	// curated inventory. This is the surface most likely to be tempted.
	if !strings.Contains(out, "does not write that file") {
		t.Errorf("staging should say it will not write inventory.yaml:\n%s", out)
	}
	for _, want := range []string{"kind: release", "bootstrap_role: essential", "recoverability: not_recoverable_offline"} {
		if !strings.Contains(out, want) {
			t.Errorf("the fragment should carry %q:\n%s", want, out)
		}
	}

	// uninstall must NOT take the staged copy back. It is pantry content, and
	// one code path removes pantry content (AGENTS.md principle 4).
	if out, err = run(t, root, nil, "make", "uninstall", "PREFIX="+prefix, "PANTRY="+pantry); err != nil {
		t.Fatalf("make uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(latest); err != nil {
		t.Error("uninstall removed pantry content — it must only take back what it installed")
	}
}

// No pantry is a normal state. Failing an install over it would be the tail
// wagging the dog.
func TestStagingWithNoPantryIsNotAnError(t *testing.T) {
	root := repoRoot(t)
	missing := filepath.Join(t.TempDir(), "no-pantry-here")

	out, err := run(t, root, nil, "make", "stage", "PANTRY="+missing)
	if err != nil {
		t.Fatalf("staging with no pantry must not fail: %v\n%s", err, out)
	}
	if !strings.Contains(out, "init") {
		t.Errorf("it should say how to get a pantry:\n%s", out)
	}
}

// AC #3, and the separation that is the point of it: installing the tool must
// never quietly enrol the machine in a nightly job.
func TestTimerIsSeparateAndStartsNothing(t *testing.T) {
	root := repoRoot(t)
	prefix, pantry, home := t.TempDir(), t.TempDir(), t.TempDir()

	// HOME moves so the unit files land somewhere disposable — but Go's module
	// cache must NOT follow it, or the build repopulates a read-only cache into
	// the temp dir and the test cannot clean up after itself.
	env := []string{"HOME=" + home, "GOMODCACHE=" + goEnv(t, "GOMODCACHE"), "GOCACHE=" + goEnv(t, "GOCACHE")}

	// A plain install must leave no unit files anywhere.
	if out, err := run(t, root, env, "make", "install", "FORCE=1",
		"PREFIX="+prefix, "PANTRY="+pantry); err != nil {
		t.Fatalf("make install: %v\n%s", err, out)
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if _, err := os.Stat(unitDir); !os.IsNotExist(err) {
		t.Fatal("make install must not write systemd units — install-timer is a separate target")
	}

	out, err := run(t, root, env, "make", "install-timer",
		"PREFIX="+prefix, "PANTRY="+pantry)
	if err != nil {
		t.Fatalf("make install-timer: %v\n%s", err, out)
	}
	for _, unit := range []string{"code-pantry-scan.service", "code-pantry-scan.timer"} {
		if _, err := os.Stat(filepath.Join(unitDir, unit)); err != nil {
			t.Errorf("expected %s: %v\n%s", unit, err, out)
		}
	}
	// Written, not started. Enrolling the machine is a second, explicit act.
	if !strings.Contains(out, "not running yet") {
		t.Errorf("install-timer should say it has started nothing:\n%s", out)
	}

	svc, err := os.ReadFile(filepath.Join(unitDir, "code-pantry-scan.service"))
	if err != nil {
		t.Fatal(err)
	}
	// It must invoke the installed binary, not whatever happens to be on PATH.
	if !strings.Contains(string(svc), filepath.Join(prefix, "bin", "code-pantry")) {
		t.Errorf("the unit should name the installed binary:\n%s", svc)
	}
}

func TestInstallAttachWritesTheUnitAndLeavesTheRuleToYou(t *testing.T) {
	root := repoRoot(t)
	home := t.TempDir()
	bin := filepath.Join(home, "my bin", "code-pantry")
	inv := filepath.Join(home, "50% done", "inventory.yaml")
	for _, f := range []string{bin, inv} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home}
	unit := filepath.Join(home, ".config", "systemd", "user", "code-pantry-attach@.service")
	script := filepath.Join(root, "scripts", "install-attach.sh")

	if out, err := run(t, root, env, "bash", script, "install", bin, ""); err == nil || !strings.Contains(out, "INVENTORY=") {
		t.Errorf("with no inventory it should say what it needs: %v\n%s", err, out)
	}
	if _, err := os.Stat(unit); err == nil {
		t.Error("and write nothing")
	}
	out, err := run(t, root, env, "bash", script, "install", bin, inv)
	if err != nil || !strings.Contains(out, "Nothing happens on plug-in yet") || !strings.Contains(out, "sudo install") {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	want := `ExecStart="` + bin + `" -inventory "` + strings.ReplaceAll(inv, "%", "%%") + `" attach -notify /dev/%i`
	if !strings.Contains(string(b), want+"\n") {
		t.Errorf("want %s\n%s", want, b)
	}
	if out, err := run(t, root, env, "bash", script, "uninstall"); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := os.Stat(unit); err == nil {
		t.Error("uninstall left the unit")
	}
}

func TestInstallConnectedWritesAUnitAndATimerAndStartsNeither(t *testing.T) {
	root, home := repoRoot(t), t.TempDir()
	bin, inv := filepath.Join(home, "my bin", "code-pantry"), filepath.Join(home, "50% done", "inventory.yaml")
	for _, f := range []string{bin, inv} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	session := filepath.Join(home, "run")
	env := []string{"HOME=" + home, "XDG_RUNTIME_DIR=" + session}
	units := filepath.Join(home, ".config", "systemd", "user")
	script := filepath.Join(root, "scripts", "install-connected.sh")

	if out, err := run(t, root, env, "bash", script, "install", bin, ""); err == nil || !strings.Contains(out, "INVENTORY=") {
		t.Errorf("with no inventory it should say what it needs: %v\n%s", err, out)
	}
	if _, err := os.Stat(units); err == nil {
		t.Error("and write nothing")
	}
	out, err := run(t, root, env, "bash", script, "install", bin, inv, inv)
	if err != nil || !strings.Contains(out, "It is not running yet") {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(units, "code-pantry-connected.service"))
	if err != nil {
		t.Fatal(err)
	}
	quoted := `"` + strings.ReplaceAll(inv, "%", "%%") + `"`
	if want := `ExecStart="` + bin + `" -inventory ` + quoted + ` -config ` + quoted + ` connected -notify`; !strings.Contains(string(b), want+"\n") {
		t.Errorf("want %s\n%s", want, b)
	}
	if !strings.Contains(string(b), "\nStartLimitIntervalSec=0\n") {
		t.Errorf("a drive that comes and goes would use up its starts, and then go in silence:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(units, "code-pantry-connected.timer")); err != nil {
		t.Error(err)
	}
	link := filepath.Join(session, "systemd", "user", "media-desk.mount.wants", "code-pantry-connected.service")
	os.MkdirAll(filepath.Dir(link), 0o755)
	os.Symlink(filepath.Join(units, "code-pantry-connected.service"), link)
	if out, err := run(t, root, env, "bash", script, "uninstall"); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error("a returning drive would still ask for the check")
	}
	if left, _ := os.ReadDir(units); len(left) != 0 {
		t.Errorf("uninstall left %v", left)
	}
}
