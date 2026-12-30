package app

import (
	"os"

	"golang.org/x/sys/unix"
)

// syncMedium writes everything the kernel still holds for a medium out to it.
//
// Flushing each file is not enough on FAT. A file is flushed under its .part
// name and then renamed, and the rename makes a new entry whose size is filled
// in some time later: a stick pulled out before that comes back with every file
// at 0 bytes, after each one had been read back whole.
func syncMedium(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Syncfs(int(f.Fd()))
}
