//go:build unix

package app

import (
	"errors"
	"os"
	"syscall"
)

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

// fsBlock is the smallest piece of space the filesystem under path hands out. A
// 2 KB file on a large exFAT stick takes 128 KiB.
func fsBlock(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Bsize <= 0 {
		return 1
	}
	return int64(st.Bsize)
}

// deviceOf is which filesystem a file is on.
func deviceOf(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}

// sameDevice reports whether two device files are the same device.
func sameDevice(a, b os.FileInfo) bool {
	x, ok := a.Sys().(*syscall.Stat_t)
	y, ok2 := b.Sys().(*syscall.Stat_t)
	return ok && ok2 && a.Mode()&os.ModeDevice != 0 && b.Mode()&os.ModeDevice != 0 && x.Rdev == y.Rdev
}

// tryLock takes an exclusive lock on f, or says that somebody else has it.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}
