//go:build !unix

package cache

import "os"

// ACL-based platforms must provision a private cache directory.
func privateOwner(os.FileInfo) bool { return true }
