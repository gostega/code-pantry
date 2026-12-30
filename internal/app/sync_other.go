//go:build !linux

package app

import "os"

// syncMedium has no equivalent for one filesystem here; the files themselves
// are still flushed one by one.
func syncMedium(*os.Root) error { return nil }
