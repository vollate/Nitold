package source

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestSevenZipMemoryLimits(t *testing.T) {
	// Never change the main test process' rlimits.
	if os.Getenv("NITOLD_TEST_7Z_RLIMIT") == "1" {
		if err := limitSevenZipMemory(); err != nil {
			t.Fatal(err)
		}
		for _, resource := range []int{syscall.RLIMIT_AS, syscall.RLIMIT_DATA} {
			var r syscall.Rlimit
			if err := syscall.Getrlimit(resource, &r); err != nil {
				t.Fatal(err)
			}
			if r.Cur == ^uint64(0) || r.Max != r.Cur {
				t.Fatal("missing hard limit", resource, r)
			}
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSevenZipMemoryLimits$")
	cmd.Env = append(os.Environ(), "NITOLD_TEST_7Z_RLIMIT=1", "GORACE=atexit_sleep_ms=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
}
