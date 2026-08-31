//go:build unix

package app

import "syscall"

// fsSpace asks the filesystem under path how big it is and how much is left.
//
// Bavail rather than Bfree, deliberately: Bavail is what an unprivileged
// writer can actually use, which is the honest figure for "will the next copy
// fit" — root's reserved blocks are not space the pantry can spend.
func fsSpace(path string) (capacity, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := int64(st.Bsize)
	return int64(st.Blocks) * bsize, int64(st.Bavail) * bsize, nil
}
