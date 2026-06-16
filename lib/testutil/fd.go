package testutil

import (
	"os"
	"testing"
	"time"
)

// CheckNoFDLeaks records the current number of file descriptors and registers
// a cleanup check that fails the test if the count does not return to that
// baseline. It is Linux-specific; on systems without /proc/self/fd it logs and
// becomes a no-op.
func CheckNoFDLeaks(t *testing.T) {
	t.Helper()

	start, err := openFDCount()
	if err != nil {
		t.Logf("file descriptor leak check unavailable: %v", err)
		return
	}

	t.Cleanup(func() {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		var got int
		for time.Now().Before(deadline) {
			got, err = openFDCount()
			if err != nil {
				t.Fatalf("file descriptor leak check failed: %v", err)
			}
			if got == start {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("file descriptor leak: started with %d open fds, finished with %d", start, got)
	})
}

func openFDCount() (int, error) {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, err
	}
	return len(entries), nil
}
