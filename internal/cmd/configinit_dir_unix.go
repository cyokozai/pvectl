//go:build !windows

package cmd

import (
	"os"
	"syscall"
)

// canTightenDir reports whether chmod 700 is sensible advice: the
// directory belongs to the current user and is not a sticky shared
// directory such as /tmp.
func canTightenDir(st os.FileInfo) bool {
	if st.Mode()&os.ModeSticky != 0 {
		return false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int(sys.Uid) == os.Getuid()
}
