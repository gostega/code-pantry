//go:build linux && (amd64 || arm64)

package app

import (
	"os"
	"syscall"
)

// dropCache asks the kernel to forget its in-memory copy of a file, so that the
// next read comes from the medium. The file has to have been flushed first. It
// is advice: a filesystem that ignores it leaves the read-back weaker, not wrong.
func dropCache(f *os.File) {
	const dontNeed = 4 // POSIX_FADV_DONTNEED
	syscall.Syscall6(syscall.SYS_FADVISE64, f.Fd(), 0, 0, dontNeed, 0, 0)
}

// maxFileSize is the largest file the filesystem under path can hold, or 0 when
// there is no limit worth checking. FAT32 stops one byte short of 4 GiB, and
// finding that out by writing 4 GiB to a USB stick first takes minutes.
func maxFileSize(path string) int64 {
	const fat = 0x4d44 // MSDOS_SUPER_MAGIC; exFAT has its own number
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Type != fat {
		return 0
	}
	return 1<<32 - 1
}
