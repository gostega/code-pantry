//go:build !unix

package app

import (
	"errors"
	"os"
)

// fsSpace has no answer off unix. Returning an error, not zeros: a zero
// capacity would render as an empty drive, and "I cannot measure" and "there
// is nothing there" must never share a value.
func fsSpace(path string) (capacity, free int64, err error) {
	return 0, 0, errors.New("filesystem space is not measurable on this platform")
}

func fsBlock(string) int64 { return 1 }

func deviceOf(os.FileInfo) uint64 { return 0 }

func sameDevice(a, b os.FileInfo) bool { return false }

func tryLock(f *os.File) (bool, error) { return false, errors.New("no file locks here") }
