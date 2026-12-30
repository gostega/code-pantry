package app

import (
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
