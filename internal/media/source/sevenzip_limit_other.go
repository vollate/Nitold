//go:build !linux

package source

import "errors"

func limitSevenZipMemory() error { return errors.New("bounded 7z decoding requires Linux") }
