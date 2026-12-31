package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

// connectedUnit is what `make install-connected` installs: it runs the check.
const connectedUnit = "code-pantry-connected.service"

// cmdConnected checks the drives that are meant to stay plugged in, and nothing
// else. With notify it says so on the desktop: once when a drive goes, once a
// day while it is away, and once when it is back. The caller holds the alerts' lock
// then.
func cmdConnected(p *app.Pantry, notify bool) error {
	all, gone, others, err := lookAtConnected(p)
	if err != nil {
		if notify {
			alertUnchecked(err)
		}
		return err
	}
	if notify {
		alertFor("pantry").clear("The pantry can be read again", "Its drives are being checked.")
		for _, t := range others {
			clearUnneeded(p, t) // when no desktop could be told as the setting was turned off
		}
	}
	if len(all) == 0 {
		fmt.Println("no drive is set to be always connected. To set one:")
		fmt.Println("  code-pantry target set -always-connected /media/you/DRIVE")
		return nil
	}
	away := map[string]bool{}
	for _, d := range gone {
		away[d.ID] = true
		if notify {
			driveAlert(p, d.CID).raise(d.Name()+" is not connected",
				"It should always be. "+upperFirst(d.Why)+". Last seen "+lastSeen(d.Target)+".")
			watchMount(d.Target, false)
		}
	}
	for _, t := range all {
		if away[t.ID] {
			continue
		}
		fmt.Printf("%s is connected, at %s\n", t.ID, t.Root)
		if notify {
			driveAlert(p, t.CID).clear(app.Disconnected{Target: t}.Name()+" is connected again", "It is at "+t.Root+".")
			watchMount(t, true)
		}
	}
	if printDisconnected(os.Stdout, gone) {
		return somethingWrong
	}
	return nil
}

// lookAtConnected lists the drives that should always be connected, those of them
// that are not, and the other drives.
func lookAtConnected(p *app.Pantry) (all []ledger.Target, gone []app.Disconnected, others []ledger.Target, err error) {
	if p.Ephemeral {
		return nil, nil, nil, fmt.Errorf("there is no pantry at %s (from %s), so its drives cannot be checked",
			p.Settings.Base, p.ConfigSource)
	}
	if all, err = p.AlwaysConnected(); err != nil {
		return
	}
	if gone, err = p.Disconnected(); err != nil {
		return
	}
	known, err := p.Store.Targets()
	for _, t := range known {
		if !t.AlwaysConnected {
			others = append(others, t)
		}
	}
	return
}

// reportDisconnected is the last thing a run prints, so that it is what is left
// on the screen. It reports whether there was anything to say. only limits it to
// one drive, for a run that was about one.
func reportDisconnected(p *app.Pantry, only string) (bool, error) {
	gone, err := p.Disconnected()
	if err != nil {
		return false, err
	}
	if only != "" {
		kept := gone[:0]
		for _, d := range gone {
			if d.ID == only {
				kept = append(kept, d)
			}
		}
		gone = kept
	}
	return printDisconnected(os.Stdout, gone), nil
}

func printDisconnected(w io.Writer, gone []app.Disconnected) bool {
	if len(gone) == 0 {
		return false
	}
	what := "A DRIVE THAT SHOULD ALWAYS BE CONNECTED IS NOT"
	if len(gone) > 1 {
		what = fmt.Sprintf("%d DRIVES THAT SHOULD ALWAYS BE CONNECTED ARE NOT", len(gone))
	}
	fmt.Fprintf(w, "\n  ✗ %s\n\n", what)
	for _, d := range gone {
		fmt.Fprintf(w, "  %s", d.ID)
		if d.Label != "" {
			fmt.Fprintf(w, "  %s", d.Label)
		}
		fmt.Fprintf(w, "\n    %s\n    last seen %s\n", d.Why, lastSeen(d.Target))
		fmt.Fprintf(w, "    If it is gone for good: code-pantry target set -always-connected=false %s\n\n", d.ID)
	}
	fmt.Fprintln(w, "  What the ledger has for it is kept.")
	return true
}

func lastSeen(t ledger.Target) string {
	if t.LastSeen.IsZero() {
		return "never"
	}
	return t.LastSeen.Local().Format("2 Jan 2006 15:04")
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// alert is one notification that should not be repeated at every check. What it
// remembers lives where the login session does, so a new session is told again.
type alert struct{ file string }

func alertFor(key string) alert {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return alert{} // nowhere to remember, so it is said every time
	}
	return alert{filepath.Join(dir, "code-pantry", "alert-"+key)}
}

// driveAlert is the alert for a drive of this pantry. Another pantry may know the
// same drive and not mind it being away.
func driveAlert(p *app.Pantry, cid string) alert {
	return alertFor(fmt.Sprintf("%.8x-%s", sha256.Sum256([]byte(p.Settings.Base)), fileName(cid)))
}

// lockAlerts keeps two runs from raising the same alert, of which only one would
// be remembered and taken down again. It waits for the other, but not for ever: an
// alert too many is better than none.
func lockAlerts() (unlock func()) {
	file := alertFor("").file
	if file == "" {
		return func() {}
	}
	dir := filepath.Dir(file)
	if os.MkdirAll(dir, 0o700) != nil {
		return func() {}
	}
	return app.LockFile(filepath.Join(dir, "lock"), 30*time.Second)
}

// fileName is a drive's cid as part of the name of a file or a unit. The cid is
// read off the drive, so it may be anything, "../" included.
func fileName(cid string) string {
	if model.ValidCID(cid) == nil {
		return cid
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(cid)))[:26]
}

const repeatAlert = 24 * time.Hour

func (a alert) raise(title, body string) {
	last, when := a.shown()
	if !when.IsZero() && time.Since(when) < repeatAlert {
		return
	}
	id, ok := tellDesktop(0, true, title, body)
	if !ok {
		// Nobody saw it, so the next check tries again.
		fmt.Fprintln(os.Stderr, "note: the alert could not be shown: no desktop here took it")
		return
	}
	if last != 0 {
		// A new one, and not the old one changed, which most desktops do without
		// showing it again. The old one would stay up after the drive is back.
		closeOnDesktop(last)
	}
	if a.file == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(a.file), 0o700); err == nil {
		_ = os.WriteFile(a.file, []byte(strconv.Itoa(id)), 0o600)
	}
}

func (a alert) clear(title, body string) {
	id, when := a.shown()
	if when.IsZero() {
		return
	}
	if _, ok := tellDesktop(id, false, title, body); !ok {
		// The old one may still be up, so it is kept in mind for the next check to
		// clear. It counts as long past, so that it doesn't silence a new loss.
		_ = os.Chtimes(a.file, time.Unix(0, 0), time.Unix(0, 0))
		return
	}
	_ = os.Remove(a.file)
}

// shown is the notification that is up, or was until it was dismissed, and since
// when.
func (a alert) shown() (id int, when time.Time) {
	fi, err := os.Stat(a.file)
	if err != nil {
		return 0, time.Time{}
	}
	b, _ := os.ReadFile(a.file)
	id, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	return id, fi.ModTime()
}

// alertUnchecked is for when the check itself could not be made. A deadman's
// switch that fails in silence is worse than none.
func alertUnchecked(err error) {
	alertFor("pantry").raise("code-pantry cannot check its drives", upperFirst(err.Error()))
}

// watchMount has systemd run the check again the moment a drive's mount goes
// away or comes back. Going away is noticed by a unit that does nothing but
// belong to the mount, and that starts the check when it is stopped. Without
// systemd, or if this fails, the timer is what notices.
func watchMount(t ledger.Target, here bool) {
	at := t.Root // where it was, for one that is away
	if here {
		at = app.MountPoint(t.Root)
	}
	if at == "" || at == "/" {
		return // a folder, and not a drive that can leave
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	say := func(args ...string) string {
		out, _ := exec.CommandContext(ctx, args[0], args[1:]...).Output()
		return strings.TrimSpace(string(out))
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil || say(systemctl, "--user", "show", "-P", "LoadState", connectedUnit) != "loaded" {
		return
	}
	unit := "code-pantry-gone-" + strings.ToLower(fileName(t.CID)) + ".service"
	mount := say("systemd-escape", "--path", "--suffix=mount", at)
	if mount == "" {
		return
	}
	if link := returnLink(mount); link != "" {
		// The link fails when it is there already, and then there is nothing to tell.
		if os.MkdirAll(filepath.Dir(link), 0o755) == nil && os.Symlink(say(systemctl, "--user", "show", "-P", "FragmentPath", connectedUnit), link) == nil {
			say(systemctl, "--user", "daemon-reload")
		}
	}
	if !here || say(systemctl, "--user", "is-active", unit) == "active" {
		return
	}
	out, err := exec.CommandContext(ctx, "systemd-run", "--user", "--quiet", "--collect", "--unit="+unit,
		"--description=code-pantry — notice when "+t.ID+" is disconnected", "--remain-after-exit",
		"-p", "BindsTo="+mount, "-p", "After="+mount,
		"-p", "ExecStop="+systemctl+" --user start --no-block "+connectedUnit, "true").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "note: %s going away will be noticed by the timer, and not at once: %v: %s\n",
			t.ID, err, strings.TrimSpace(string(out)))
	}
}

// returnLink makes a mount want the check, so that systemd starts it whenever the
// mount appears. Without it, a drive that came back and went again between two
// checks would look as if it had never been back, and its second loss would be
// covered by the alert for the first. It lasts as long as the login session.
func returnLink(mount string) string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "systemd", "user", mount+".wants", connectedUnit)
}

// checkConnectedSoon starts the installed check, if there is one, so that a drive
// that has just come back is watched again at once.
func checkConnectedSoon(p *app.Pantry, id string) {
	all, err := p.AlwaysConnected()
	if err != nil {
		return
	}
	for _, t := range all {
		if t.ID == id {
			ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_ = exec.CommandContext(ctx, "systemctl", "--user", "start", "--no-block", connectedUnit).Run()
		}
	}
}

// setAlwaysConnected is `target set` when that is all it changes. It is not
// confirmed: nothing on the drive changes, and nothing can be lost by it.
func setAlwaysConnected(p *app.Pantry, id string, on bool) error {
	defer lockAlerts()()
	if err := p.SetAlwaysConnected(id, on); err != nil {
		return err
	}
	if on {
		fmt.Printf("%s should always be connected. When it isn't, runs report it as an error.\n", id)
		if !checkInstalled() {
			fmt.Println("  For an alert on screen as well: make install-connected INVENTORY=/path/to/inventory.yaml")
		}
	} else {
		fmt.Printf("%s may be unplugged again. When it is, runs skip it.\n", id)
		if t, found, err := p.Store.TargetByID(id); err == nil && found {
			// Turned on again later, it starts afresh.
			clearUnneeded(p, t)
		}
	}
	checkConnectedSoon(p, id)
	return p.Flush()
}

// clearUnneeded takes down the alert for a drive that may be unplugged again.
func clearUnneeded(p *app.Pantry, t ledger.Target) {
	driveAlert(p, t.CID).clear(app.Disconnected{Target: t}.Name()+" no longer has to be connected", "Runs skip it while it is away.")
}

func checkInstalled() bool {
	dir, err := os.UserConfigDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, "systemd", "user", connectedUnit))
	return !errors.Is(err, os.ErrNotExist)
}
