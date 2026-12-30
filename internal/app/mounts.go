package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// mountsUnder lists where other filesystems are mounted below root, as paths
// from it. A bind mount of the same disk has the same device number as its
// surroundings, so asking each folder is not enough. Off Linux there is no such
// file, and the device number is what there is.
func mountsUnder(root string) map[string]bool {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return mountsIn(string(b), root)
}

func mountsIn(mountinfo, root string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(mountinfo, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		if at := unescapeMount(f[4]); hasPrefixDir(at, root) {
			out[at[len(root)+1:]] = true
		}
	}
	return out
}

// unescapeMount undoes the kernel's octal escapes: a space is \040.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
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
