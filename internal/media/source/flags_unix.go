//go:build unix

package source

import "syscall"

// Never block opening a FIFO substituted for a page between discovery and read.
const nonblock = syscall.O_NONBLOCK
