package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/target"
)

// MountWait is how long FindMedium waits for a device to be mounted. A desktop
// takes a second or two, and a drive that needs a check or a password takes
// longer. One that nobody mounts is not for us.
var MountWait = 2 * time.Minute

// ErrNotMounted is a device that was not mounted, or went away, in that time.
var ErrNotMounted = errors.New("not mounted")

// FindMedium reads the marker of what has just been attached: a folder, or a
// device under /dev, which udev announces before anything has mounted it. No
// marker is target.ErrNoMarker, and means it is none of our business.
//
// It needs no pantry, so that a stranger's drive is passed over in silence even
// on a machine whose pantry is unplugged or set up wrongly.
func FindMedium(ctx context.Context, where string) (target.Marker, error) {
	if !strings.HasPrefix(where, "/dev/") {
		abs, err := filepath.Abs(where)
		if err != nil {
			return target.Marker{}, err
		}
		if fi, err := os.Stat(abs); err != nil {
			return target.Marker{}, err
		} else if !fi.IsDir() {
			return target.Marker{}, fmt.Errorf("%s is not a folder", abs)
		}
		return target.Read(abs)
	}

	ctx, stop := context.WithTimeout(ctx, MountWait)
	defer stop()
	for {
		dev, err := os.Stat(where)
		if err != nil {
			return target.Marker{}, ErrNotMounted // unplugged again
		}
		if at := mountedAt(dev); len(at) > 0 {
			// Mounted in several places, the one with a marker is the medium.
			var m target.Marker
			var err error
			for _, root := range at {
				if m, err = target.Read(root); err == nil {
					return m, nil
				}
			}
			return m, err
		}
		select {
		case <-ctx.Done():
			return target.Marker{}, ErrNotMounted
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func mountedAt(dev os.FileInfo) []string {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	return mountsOf(string(b), func(source string) bool {
		fi, err := os.Stat(source)
		return err == nil && sameDevice(fi, dev)
	})
}

// mountsOf lists where the device is says yes to is mounted. The source is asked
// about, and not the device number beside it, because btrfs gives a number of
// its own and a disk is known by several names.
func mountsOf(mountinfo string, is func(source string) bool) []string {
	var out []string
	for _, line := range strings.Split(mountinfo, "\n") {
		before, after, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(before), strings.Fields(after)
		if !ok || len(f) < 5 || len(g) < 2 || !strings.HasPrefix(g[1], "/dev/") {
			continue
		}
		if is(unescapeMount(g[1])) {
			out = append(out, unescapeMount(f[4]))
		}
	}
	return out
}

// NotOurs is a medium this pantry must leave alone, and why.
type NotOurs struct{ Why string }

func (e NotOurs) Error() string { return e.Why }

// Attach notes where a medium of this pantry is mounted now.
//
// Only a medium the ledger knows by its cid counts. A marker says what a drive
// takes, and not from whom: somebody else's may be armed to delete whatever
// their pantry does not hold, and ours is not theirs.
func (p *Pantry) Attach(m target.Marker) error {
	if p.Ephemeral {
		return fmt.Errorf("there is no pantry at %s (from %s), so there is nothing to copy from",
			p.Settings.Base, p.ConfigSource)
	}
	if _, err := os.Stat(p.InventoryPath); err != nil {
		// Elsewhere a missing inventory is an empty one. Unattended, that would
		// report a drive as complete when nothing had been asked for.
		return fmt.Errorf("no inventory: %w", err)
	}
	if m.ID == p.LocalTargetID {
		return NotOurs{"this is a pantry itself, and not a medium to fill"}
	}
	known, err := p.Store.Targets()
	if err != nil {
		return err
	}
	for _, t := range known {
		if t.CID != m.CID {
			continue
		}
		if t.Root != m.Root {
			if was, err := target.Read(t.Root); err == nil && was.CID == m.CID && !sameMarker(t.Root, m.Root) {
				return NotOurs{fmt.Sprintf("%s carries the same marker as %s, which is attached too. One is a copy of the other; "+
					"nothing was changed on either", m.Root, t.Root)}
			}
		}
		return p.RegisterTarget(m)
	}
	return NotOurs{fmt.Sprintf("%q is set up for a pantry, but this one has no record of it. If it is yours: code-pantry target add %s", m.ID, m.Root)}
}

func sameMarker(a, b string) bool {
	x, err := os.Stat(target.MarkerPath(a))
	if err != nil {
		return false
	}
	y, err := os.Stat(target.MarkerPath(b))
	return err == nil && os.SameFile(x, y)
}

// oneAtATime holds the pantry's place lock until release is called. Two drives
// plugged in together start two copies of this program, and one removing what is
// extra must not meet another half way through writing.
//
// The lock goes with the process, so a crash leaves nothing to clear up.
func (p *Pantry) oneAtATime(ctx context.Context, waiting func()) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(p.Roots.Manifests, ".place.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	for told := false; ; {
		held, err := tryLock(f)
		if err != nil || held {
			// A filesystem that has no locks is no reason not to copy.
			return func() { f.Close() }, nil
		}
		if !told && waiting != nil {
			waiting()
			told = true
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// LockFile waits until no other run has the file locked, and locks it. It gives up
// after patience, and at once where files can't be locked, and then the caller goes
// on without. The file itself stays: removing one that others wait for would let
// two in.
func LockFile(path string, patience time.Duration) (unlock func()) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	for end := time.Now().Add(patience); ; time.Sleep(20 * time.Millisecond) {
		if held, err := tryLock(f); held || err != nil || time.Now().After(end) {
			return func() { f.Close() }
		}
	}
}
