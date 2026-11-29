//go:build unix

package scratch

import (
	"os"
	"syscall"
)

func privateOwner(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && uint32(os.Geteuid()) == s.Uid && st.Mode().Perm()&0022 == 0
}
