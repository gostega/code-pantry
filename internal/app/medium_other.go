//go:build !(linux && (amd64 || arm64))

package app

import "os"

func dropCache(*os.File) {}

func maxFileSize(string) int64 { return 0 }
