package phones

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestStoreFaultAttribution(t *testing.T) {
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("awk not installed")
	}
	const base = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\ngoogle 6400\ngdied 3\ngproof module 1314 4377\ngproof package 4377 5921\ngproof module 5921 6400\nend\n"
	const crash = "I/am_crash(  458): [7267,0,com.aurora.store,550026820,java.lang.IllegalArgumentException,private]"
	const fatal = "E/AndroidRuntime( 7267): FATAL EXCEPTION: main\nE/AndroidRuntime( 7267): Process: com.aurora.store, PID: 7267"
	const anr = "I/am_anr  ( 458): [0,1104,com.google.android.gms,0,Broadcast]"
	for _, tc := range []struct {
		name, events, fatal string
		confirmed           bool
	}{
		{"aurora", crash, fatal, true},
		{"chrome", strings.ReplaceAll(crash, "com.aurora.store", "com.android.chrome"), strings.ReplaceAll(fatal, "com.aurora.store", "com.android.chrome"), true},
		{"youtube", strings.ReplaceAll(crash, "com.aurora.store", "com.google.android.youtube"), strings.ReplaceAll(fatal, "com.aurora.store", "com.google.android.youtube"), true},
		{"system-ui", strings.ReplaceAll(crash, "com.aurora.store", "com.android.systemui"), "", false},
		{"other-anr", strings.Replace(anr, "com.google.android.gms", "test.example.app:worker", 1), "", true},
		{"google-anr", anr, "", false},
		{"mixed", crash + "\n" + anr, fatal, false},
		{"gms-child", crash, strings.Replace(fatal, "com.aurora.store", "com.google.android.gms:persistent", 1), false},
		{"missing-process", crash, strings.Split(fatal, "\n")[0], false},
		{"wrong-pid", crash, strings.Replace(fatal, "PID: 7267", "PID: 7667", 1), false},
		{"native", crash, "F/libc( 1234): Fatal signal 11", false},
		{"unknown", "I/am_crash( 458): malformed", fatal, false},
		{"system", strings.Replace(crash, "com.aurora.store", "com.android.vending", 1), fatal, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", `logcat(){ if test "$2" = events; then echo "$EVENTS"; else echo "$CRASH";fi; }
`+faultProbe)
			cmd.Env = append(os.Environ(), "EVENTS="+tc.events, "CRASH="+tc.fatal)
			out, err := cmd.CombinedOutput()
			if err != nil || strings.Contains(string(out), "private") || strings.Contains(string(out), "com.") {
				t.Fatalf("probe: %s %v", out, err)
			}
			raw := base + string(out)
			first := evalStore(raw, &HardwareCheck{}, nil, false)
			h := evalStore(raw, &HardwareCheck{}, first, false)
			if tc.confirmed {
				if h.State != "notice" || h.GoogleReloads != 2 || h.GoogleUpdates != 1 || h.ANR+h.Crash != 1 {
					t.Fatal(string(out), h)
				}
				if tc.name == "aurora" && (h.Crash != 1 || h.Fatal != 1 || h.OtherAppCrash != 1 || h.OtherAppFatal != 1) {
					t.Fatal(h)
				}
			} else if h.State != "error" || h.GoogleReloads+h.GoogleUpdates != 0 {
				t.Fatal(string(out), h)
			}
		})
	}
}
