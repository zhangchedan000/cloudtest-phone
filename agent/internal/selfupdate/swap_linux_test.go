package selfupdate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// No host service tools are visible in PATH. Only regular fixture files move.
func TestSwapMustObserveNewProcess(t *testing.T) {
	for _, scenario := range []string{"backup", "restart", "stale200", "unhealthy", "rollback", "success"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			for _, tool := range []string{"cp", "mv", "date"} {
				path, err := exec.LookPath(tool)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink(path, filepath.Join(dir, tool)); err != nil {
					t.Fatal(err)
				}
			}
			put := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			put("timeout", "shift; exec \"$@\"")
			put("rc-service", "test \"$CASE\" != restart")
			put("sleep", "exit 0")
			put("curl", "if [ \"$CASE\" = unhealthy ]; then printf 503; else printf 200; fi")
			if scenario != "backup" {
				put("agent", "echo previous")
			}
			put("next", "echo candidate")
			script := swapScript
			if scenario == "success" || scenario == "rollback" {
				script = strings.Replace(script, "live_binary() {", "live_binary() { return 0;\n", 1)
			}
			target := "candidate"
			if scenario == "rollback" {
				target = "mismatch"
			}
			cmd := exec.Command("/bin/sh", "-c", script, "probe", "./agent", "./next", "fixture", "log", strconv.Itoa(os.Getpid()), target)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + dir, "CASE=" + scenario}
			err := cmd.Run()
			logs, _ := os.ReadFile(filepath.Join(dir, "log"))
			body, _ := os.ReadFile(filepath.Join(dir, "agent"))
			if (err == nil) != (scenario == "success") || (scenario != "success" && scenario != "backup" && !strings.Contains(string(body), "previous")) {
				t.Fatal(fmt.Sprint(err), string(logs))
			}
			if scenario == "rollback" && !strings.Contains(string(logs), "已回退") {
				t.Fatal(string(logs))
			}
		})
	}
}
