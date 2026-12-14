package phones

import (
	"os"
	"testing"
)

func TestShutdownIsolation(t *testing.T) {
	if err := checkSysrqTarget("/dev/null"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/dev/zero", "/proc/self/status"} {
		if checkSysrqTarget(path) == nil {
			t.Errorf("错误接受 %s", path)
		}
	}
	for _, pid := range []int{-1, 0, 1, os.Getpid()} {
		if ensureShutdownIsolation(pid) == nil {
			t.Errorf("错误接受 PID %d", pid)
		}
	}
}
