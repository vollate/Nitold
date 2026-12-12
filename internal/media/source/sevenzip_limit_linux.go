package source

import (
	"fmt"
	"os"
	"syscall"
)

// Bound additional mappings after Go (and, in race builds, TSAN) has made
// its startup reservations. This is a hard kernel limit, not a GC target.
func limitSevenZipMemory() error {
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{}); err != nil {
		return err
	}
	f, err := os.Open("/proc/self/statm")
	if err != nil {
		return err
	}
	defer f.Close()
	var virtual, data, unused uint64
	if _, err := fmt.Fscan(f, &virtual, &unused, &unused, &unused, &unused, &data); err != nil {
		return err
	}
	for resource, pages := range map[int]uint64{syscall.RLIMIT_AS: virtual, syscall.RLIMIT_DATA: data} {
		var r syscall.Rlimit
		if err := syscall.Getrlimit(resource, &r); err != nil {
			return err
		}
		r.Cur = min(r.Cur, pages*uint64(os.Getpagesize())+(256<<20))
		r.Max = r.Cur
		if err := syscall.Setrlimit(resource, &r); err != nil {
			return err
		}
	}
	return nil
}
