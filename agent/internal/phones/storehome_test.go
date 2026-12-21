package phones

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/docker"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func TestStoreHomeScope(t *testing.T) {
	root := t.TempDir()
	if !blankStoreData(root) || blankStoreData(filepath.Join(root, "missing")) {
		t.Fatal("unknown data")
	}
	if err := os.Mkdir(filepath.Join(root, "lost+found"), 0700); err != nil {
		t.Fatal(err)
	}
	if !blankStoreData(root) {
		t.Fatal("empty ext4")
	}
	if err := os.Mkdir(filepath.Join(root, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	if blankStoreData(root) {
		t.Fatal("existing data")
	}
	svc, _, _ := newTestService(t, true, "software")
	r := &markerRunner{}
	svc.run = r
	dir := svc.preinstallDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chrome.apk"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	if i, b := svc.installDefaults(context.Background(), "a", true, nil); len(i) != 1 || len(b) != 0 || r.relayouts != 0 {
		t.Fatal(i, b, r.relayouts)
	}
}

func TestReloadRequiresLiveEvidence(t *testing.T) {
	const g = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nfatal 0\nend\ngoogle 40\ngdied 1\n"
	init := GMSInit{State: "complete", readyPair: "40|50"}
	if !init.matchesLive("40|50\n") || init.matchesLive("41|50") || init.matchesLive("40|51") {
		t.Fatal("stale pair")
	}
	good := g + "gexit 100.123 27 40\n"
	h := evalStore(good, &HardwareCheck{}, nil, false)
	r := &gmsRun{health: h, since: time.Now()}
	if got := r.healthView(NetStatus{OK: true}, init); got.State != "ok" || got.GoogleReloads != 1 || got.GoogleRestarts != 1 {
		t.Fatal(got)
	}
	if got := r.healthView(NetStatus{OK: true}, GMSInit{State: "waiting"}); got.GoogleReloads != 0 || got.State != "checking" {
		t.Fatal(got)
	}
	if got := evalStore(good, &HardwareCheck{}, h, false); got.GoogleRestarts != 1 {
		t.Fatal(got)
	}
	for _, raw := range []string{g, g + "gexit 100.123 27 0", g + "gexit 100 27 42", good + "fatal 1", good + "events 3 1 1"} {
		v := evalStore(raw, &HardwareCheck{}, nil, false)
		if v.GoogleReloads != 0 || v.State == "ok" {
			t.Fatal(v)
		}
	}
	repeated := strings.Replace(good, "100.123", "120.123", 1)
	again := evalStore(repeated, &HardwareCheck{}, h, false)
	if again.GoogleRestarts != 2 || again.GoogleReloads != 0 || len(again.Issues) == 0 {
		t.Fatal(again)
	}
	if v := evalStore(repeated, &HardwareCheck{}, again, false); v.State != "error" {
		t.Fatal(v)
	}
}

func TestReloadEventOrdering(t *testing.T) {
	const base = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nend\ngoogle "
	const one = "\ngdied 1\ngexit 100.123 10 20"
	for _, middle := range []string{"10" + one, "20", "20" + one, ""} {
		var h *StoreHealth
		for _, p := range []string{"10", middle, "20" + one, "20" + one} {
			h = evalStore(base+p, &HardwareCheck{}, h, false)
		}
		if h.GoogleRestarts != 1 || h.GoogleReloads != 1 || h.State != "ok" {
			t.Fatal(middle, h)
		}
		h = evalStore(base+"30", &HardwareCheck{}, h, false)
		h = evalStore(base+"30\ngdied 1\ngexit 200.456 20 30", &HardwareCheck{}, h, false)
		if h.GoogleRestarts != 2 || h.GoogleReloads != 0 || h.State != "error" {
			t.Fatal("rolling log or delayed confirmation", h)
		}
	}
}

func TestStoreOfflineSettings(t *testing.T) {
	for _, version := range []int{15, 16} {
		svc, fd, st := newTestService(t, true, "software")
		if err := st.Update(func(s *store.State) error {
			s.Phones = append(s.Phones, store.Phone{ID: "a", ModelID: "imported", AndroidVersion: version, Gapps: true})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		n := containerName("a")
		if _, err := fd.CreateContainer(ctx, docker.ContainerSpec{Name: n}); err != nil {
			t.Fatal(err)
		}
		fd.running[n] = true
		r := &gmsRun{ctx: ctx, init: GMSInit{State: "timeout"}}
		svc.gmsRuns.putIf("a", r, func(*gmsRun) bool { return true })
		for _, pkg := range []string{"com.android.settings", "test.qphone.qa"} {
			if err := svc.LaunchApp(ctx, "a", pkg, ""); err != nil {
				t.Fatal(version, err)
			}
		}
		if err := svc.LaunchApp(ctx, "a", "com.google.android.gms", ""); err == nil {
			t.Fatal("Google startup was allowed despite timeout")
		}
	}
}

func TestStoreMaintenanceProof(t *testing.T) {
	const base = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nfatal 0\nend\ngoogle "
	const update = "gproof package 1030 4070\ngdied 1\ngexit 100.1 1030 0\n"
	const reload = "gproof module 4070 4942\ngdied 1\ngexit 120.1 4070 4942\n"
	h := evalStore(base+"1030", &HardwareCheck{}, nil, false)
	h = evalStore(base+"4070\n"+update, &HardwareCheck{}, h, false)
	if h.GoogleUpdates != 1 || h.GoogleRestarts != 1 || h.State != "ok" {
		t.Fatal(h)
	}
	h = evalStore(base+"4942\n"+reload, &HardwareCheck{}, h, false)
	if h.GoogleRestarts != 2 || h.GoogleReloads != 1 || h.GoogleUpdates != 1 || h.State != "ok" {
		t.Fatal(h)
	}
	r := &gmsRun{health: h}
	if v := r.healthView(NetStatus{OK: true}, GMSInit{State: "complete", readyPair: "4070|12"}); v.GoogleReloads+v.GoogleUpdates != 0 || v.State != "checking" {
		t.Fatal(v)
	}
	reverse := "gproof module 1030 4070\ngproof package 4070 4942\ngdied 2\ngexit 120.1 4070 0\n"
	for _, suffix := range []string{reverse, "gproof package 1030 4070\ngdied 2\n" + reload} {
		if v := evalStore(base+"4942\n"+suffix, &HardwareCheck{}, nil, false); v.State != "ok" || v.GoogleUpdates != 1 || v.GoogleReloads != 1 {
			t.Fatal(v)
		}
	}
	for _, suffix := range []string{reverse + "fatal 1", reverse + "events 2 0 1", reverse + "gdied 3",
		strings.Replace(reverse, "module 1030", "package 1030", 1), strings.Replace(reverse, "4070 4942", "999 4942", 1),
		strings.Replace(reverse, "4070 4942", "4070 5000", 1), strings.Replace(reverse, "package", "unknown", 1)} {
		v := evalStore(base+"4942\n"+suffix, &HardwareCheck{}, nil, false)
		if v.State != "checking" || v.GoogleUpdates+v.GoogleReloads != 0 {
			t.Fatal(suffix, v)
		}
	}
}

func TestStoreLogCorrelation(t *testing.T) {
	const events = `100.001 111 222 I ActivityManager: Force stopping com.google.android.gms appid=1001 user=-1: installPackageLI
100.010 111 222 I am_kill : [0,1030,com.google.android.gms,0,stop]
100.050 111 222 I am_proc_died: [0,1030,com.google.android.gms,0]
100.450 111 222 I am_proc_start: [0,4070,1001,com.google.android.gms,service]
118.003 4070 4071 I ChimeraModuleLdr: Module config changed, forcing restart due to module update
118.043 111 222 I am_proc_died: [0,4070,com.google.android.gms,0]
120.100 111 222 I am_proc_start: [0,4942,1001,com.google.android.gms,service]
`
	_, block, found := strings.Cut(storeProbe, "ActivityManager:I '*:S' 2>/dev/null | awk '")
	if !found {
		t.Fatal("no GMS parser")
	}
	parser, _, _ := strings.Cut(block, "\n'")
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("requires awk")
	}
	for _, in := range []string{events, strings.Replace(events, "installPackageLI", "other", 1)} {
		cmd := exec.Command("awk", parser)
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.CombinedOutput()
		got := string(out)
		if err != nil || !strings.Contains(got, "gdied 2") || !strings.Contains(got, "gproof module 4070 4942") ||
			strings.Contains(got, "gproof package 1030 4070") != (in == events) {
			t.Fatal(err, got)
		}
	}
}

func TestStoreModuleBeforeAndAfterUpdate(t *testing.T) {
	const base = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nfatal 0\nend\ngoogle "
	const first = "gproof module 1118 3673\n"
	const install = "gproof package 3673 5675\n"
	const last = "gproof module 5675 6124\n"
	const end = "gdied 3\ngexit 1797827896.300 5675 6124\n"
	var h *StoreHealth
	for _, raw := range []string{
		"3673\n" + first + "gdied 1\ngexit 1797827771.676 1118 3673",
		"\ngdied 2\ngexit 1797827829.291 3673 0",
		"5675\n" + install + "gdied 2\ngexit 1797827829.291 3673 0",
		"6124\n" + install + last + end,
		"6124\n" + first + install + last + end,
	} {
		h = evalStore(base+raw, &HardwareCheck{}, h, false)
	}
	if h.GoogleRestarts != 3 || h.GoogleUpdates != 1 || h.GoogleReloads != 2 || h.State != "ok" {
		t.Fatal(h)
	}
	for _, bad := range []string{
		first + last,
		first + install + "gproof module 1118 6124\n",
		first + "gproof module 3673 5675\n" + last,
		"gproof package 1118 3673\ngproof module 3673 5675\ngproof package 5675 6124\n",
		install + first + last,
		first + install + last + "events 3 1 0\n",
		first + install + last + "events 3 0 1\n",
		first + install + last + "fatal 1\n",
		first + install + last + "gdied 4\n",
	} {
		raw := base + "6124\n" + bad + end
		v := evalStore(raw, &HardwareCheck{}, nil, false)
		if evalStore(raw, &HardwareCheck{}, v, false).State != "error" || v.GoogleUpdates+v.GoogleReloads != 0 {
			t.Fatal(bad, v)
		}
	}
}

func TestGoogleExitBoundaries(t *testing.T) {
	const base = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nfatal 0\nend\ngoogle "
	_, block, _ := strings.Cut(storeProbe, "ActivityManager:I '*:S' 2>/dev/null | awk '")
	parser, _, _ := strings.Cut(block, "\n'")
	probe := func(events string) string {
		cmd := exec.Command("awk", parser)
		cmd.Stdin = strings.NewReader(events)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	const force = "100.001 111 222 I ActivityManager: Force stopping com.google.android.gms appid=1001 user=-1: installPackageLI\n100.010 111 222 I am_kill : [0,1030,com.google.android.gms,0,stop]\n"
	const death = "100.050 111 222 I am_proc_died: [0,1030,com.google.android.gms,0]\n100.450 111 222 I am_proc_start: [0,4070,1001,com.google.android.gms,service]\n"
	const reload = "100.481 4070 4071 I ChimeraModuleLdr: Module config changed, forcing restart due to module update\n100.551 111 222 I am_proc_died: [0,4070,com.google.android.gms,0]\n100.650 111 222 I am_proc_start: [0,4942,1001,com.google.android.gms,service]\n"
	both := probe(force + death + reload)
	original := probe(force + death)
	dropped := probe(death)
	type tc struct {
		label string
		seq   []string
		want  int
	}
	for _, c := range []tc{
		{"normal", []string{"1030", "4070\n" + original, "4942\n" + both, "4942\n" + both}, 2},
		{"log-crosses-two-PIDs", []string{"1030", "1030\n" + both, "4942\n" + both, "4942\n" + both}, 2},
		{"package-marker-evicted", []string{"1030", "4070\n" + original, "4070\n" + dropped, "4070\n" + dropped}, 1},
		{"gap-without-log", []string{"1030", "", "4070", "4070"}, 1},
		{"PID-first", []string{"1030", "4070", "4070\n" + original, "4070\n" + original}, 1},
	} {
		var h *StoreHealth
		for _, s := range c.seq {
			h = evalStore(base+s, &HardwareCheck{}, h, false)
		}
		t.Log(c.label, "want", c.want, "actual", h.GoogleRestarts, "modules", h.GoogleReloads, "updates", h.GoogleUpdates, "state", h.State)
		if h.GoogleRestarts != c.want {
			t.Errorf("%s: count mismatch", c.label)
		}
	}
}

// 谷歌服务反复退出后又稳定跑满 googleCalm 秒没再退出：从异常降成提示（12-21 复查第 5 条）。
func TestGoogleRestartsCalmDown(t *testing.T) {
	const base = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nend\ngoogle "
	var h *StoreHealth
	for _, p := range []string{"10", "20\ngdied 1\ngexit 100.1 10 20", "30\ngdied 1\ngexit 200.4 20 30"} {
		h = evalStore(base+p, &HardwareCheck{}, h, false)
	}
	if h.GoogleRestarts != 2 || !flapping(h) {
		t.Fatal("刚反复退出应算异常", h)
	}
	h.googleExitSeen -= googleCalm
	h = evalStore(base+"30\ngdied 1\ngexit 200.4 20 30", &HardwareCheck{}, h, false)
	if h.GoogleRestarts != 2 || flapping(h) {
		t.Fatal("稳定运行够久应降成提示", h)
	}
	h = evalStore(base+"40\ngdied 1\ngexit 300.7 30 40", &HardwareCheck{}, h, false)
	if h.GoogleRestarts != 3 || !flapping(h) {
		t.Fatal("又退出应重新算异常", h)
	}
}

func flapping(h *StoreHealth) bool {
	for _, s := range h.Issues {
		if strings.Contains(s, "反复退出") {
			return true
		}
	}
	return false
}
