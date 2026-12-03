//go:build windows

package cmd

import "os"

// canTightenDir is always false on Windows: POSIX mode bits do not
// describe access there, so the warning is not shown.
func canTightenDir(os.FileInfo) bool { return false }
