package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/target"
)

// Disconnected is a medium that is set to be always connected and is not.
//
// It is an error about the medium and never about what is on it: its copies stay
// recorded, and nothing is fetched or removed for its absence (AGENTS.md
// principle 3, ADR-0012).
type Disconnected struct {
	ledger.Target
	Why string
}

// Name is what its owner calls it.
func (d Disconnected) Name() string {
	if d.Label != "" {
		return d.Label
	}
	return d.ID
}

// AlwaysConnected lists the media that are set to be, connected or not.
func (p *Pantry) AlwaysConnected() ([]ledger.Target, error) {
	all, err := p.Store.Targets()
	if err != nil {
		return nil, err
	}
	var out []ledger.Target
	for _, t := range all {
		if t.AlwaysConnected && t.ID != p.LocalTargetID {
			out = append(out, t)
		}
	}
	return out, nil
}

// Disconnected lists those of them that are not here now. It writes nothing, so
// that asking every few minutes does not keep a disk awake.
func (p *Pantry) Disconnected() ([]Disconnected, error) {
	all, err := p.AlwaysConnected()
	if err != nil {
		return nil, err
	}
	var out []Disconnected
	for _, t := range all {
		if why := whyGone(t); why != "" {
			out = append(out, Disconnected{t, why})
		}
	}
	return out, nil
}

// SetAlwaysConnected changes the setting. It is kept in the ledger and not in
// the medium's marker, so that it can be read, and turned off, while the medium
// is away.
func (p *Pantry) SetAlwaysConnected(id string, on bool) error {
	if id == p.LocalTargetID {
		return fmt.Errorf("%q is the pantry itself. Without it there is nothing to check from", id)
	}
	if _, found, err := p.Store.TargetByID(id); err != nil {
		return err
	} else if !found {
		return fmt.Errorf("no target with id %q — `code-pantry targets` lists them", id)
	}
	return p.Store.SetAlwaysConnected(id, on)
}

// whyGone says why a medium does not count as connected, or "" when it does.
func whyGone(t ledger.Target) string {
	m, err := target.Read(t.Root)
	switch {
	case err == nil && m.CID == t.CID:
		if diskGone(t.Root) {
			// Pulled out without being unmounted. What the kernel remembers of
			// it can still be read, the marker included.
			return "its disk has gone, although it is still mounted at " + t.Root
		}
		return ""
	case err == nil:
		return "another medium is at " + t.Root
	case !errors.Is(err, target.ErrNoMarker):
		return "it cannot be read: " + err.Error()
	}
	if at := mountedMedium(t.CID); at != "" {
		return fmt.Sprintf("it is at %s now, and not at %s. To tell the pantry: code-pantry target add %s", at, t.Root, at)
	}
	return "it is not at " + t.Root
}

// mount is one line of /proc/self/mountinfo.
type mount struct{ at, source, device string }

func readMounts() []mount {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	return parseMounts(string(b))
}

func parseMounts(mountinfo string) []mount {
	var out []mount
	for _, line := range strings.Split(mountinfo, "\n") {
		before, after, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(before), strings.Fields(after)
		if ok && len(f) >= 5 && len(g) >= 2 {
			out = append(out, mount{at: unescapeMount(f[4]), source: unescapeMount(g[1]), device: f[2]})
		}
	}
	return out
}

// mountOf is the mount a folder is on. Of two at one place, the later one hides
// the earlier.
func mountOf(mounts []mount, dir string) (mount, bool) {
	var best mount
	found := false
	for _, m := range mounts {
		if (m.at == dir || m.at == "/" || hasPrefixDir(dir, m.at)) && len(m.at) >= len(best.at) {
			best, found = m, true
		}
	}
	return best, found
}

// MountPoint is where the filesystem that holds a folder is mounted, or "" when
// that is not known.
func MountPoint(dir string) string {
	m, _ := mountOf(readMounts(), realPath(dir))
	return m.at
}

func realPath(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return dir
}

func diskGone(dir string) bool {
	m, ok := mountOf(readMounts(), realPath(dir))
	return ok && deviceGone(m, func(p string) bool {
		_, err := os.Stat(p)
		return !errors.Is(err, os.ErrNotExist)
	})
}

// deviceGone asks two ways. Some mounts name a device that never had a file,
// like /dev/root, and btrfs gives a number that is not a disk's.
func deviceGone(m mount, exists func(string) bool) bool {
	return strings.HasPrefix(m.source, "/dev/") && !exists(m.source) && !exists("/sys/dev/block/"+m.device)
}

func mountedMedium(cid string) string {
	for _, m := range readMounts() {
		if !strings.HasPrefix(m.source, "/dev/") {
			continue
		}
		if found, err := target.Read(m.at); err == nil && found.CID == cid {
			return m.at
		}
	}
	return ""
}
