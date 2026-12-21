package phones

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStoreLegacyTargets(t *testing.T) {
	var m Model
	err := json.Unmarshal([]byte(`{"id":"legacy","androidVersions":[14],"values":{"dpi":420,"refreshRate":120,"resolution":{"w":1080,"h":2412}},"gmsPower":{"designCapacityMah":4600}}`), &m)
	if err != nil {
		t.Fatal(err)
	}
	validateStoreModel(&m)
	if len(m.Validation.Targets) != 2 || storeProfileGate(&m) != nil || m.AndroidVersions[0] != 14 {
		t.Fatal(m.Validation)
	}
	m.BatteryDesignMah = 4800
	validateStoreModel(&m)
	if storeProfileGate(&m) == nil {
		t.Fatal("conflict")
	}
	m = Model{AndroidVersions: []int{16}, Values: map[string]any{"dpi": float64(0)}}
	validateStoreModel(&m)
	if len(m.Validation.Targets) != 1 || m.Validation.Targets[0] != 16 || storeProfileGate(&m) == nil {
		t.Fatal(m.Validation)
	}
}
func TestReadStoreTelemetry(t *testing.T) {
	m := &Model{Reference: &StoreReference{Typical: 5080}}
	if v, s := rated(m); v != 5080 || !strings.Contains(s, "典型") {
		t.Fatal(v, s)
	}
	m.StorePower.Capacity = 4900
	if v, _ := rated(m); v != 4900 {
		t.Fatal(v)
	}
	a := parseReadings("slot 10\nsdk 36\nzone Asia/Singapore\npeak 120.00001\nrender 60\ndisk 10 4096")
	if a.Slots != 10 || a.SDK != 36 || a.Zone != "Asia/Singapore" || a.Bytes != 40960 || a.Render != 60 || a.Peak < 120 {
		t.Fatal(a)
	}
}
func TestStoreStability(t *testing.T) {
	var w stableServices
	for _, s := range []string{"", "45|", "45|1", "45|1", "46|1", "46|", "46|1", "46|1"} {
		if ok, _ := w.observe(s); ok {
			t.Fatal(s)
		}
	}
	if ok, _ := w.observe("46|1"); !ok || w.changes != 1 {
		t.Fatal(w)
	}
	raw := "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nhomefreeze 5\ngdied 1\ngoogle 32\nend"
	h := evalStore(raw, &HardwareCheck{}, nil, false)
	if h.State != "notice" || h.GoogleRestarts != 1 || h.HomeFreezes != 5 || h.Restarts != 0 {
		t.Fatal(h)
	}
	b := evalStore(raw, &HardwareCheck{}, h, false)
	if b.GoogleRestarts != 1 || b.HomeFreezes != 5 {
		t.Fatal(b)
	}
}

func TestStorePackageSwapWithoutExitLog(t *testing.T) {
	const good = "boot 1\npid system_server 1\npid surfaceflinger 2\npid cameraserver 3\npid audioserver 4\npid com.android.phone 5\ngpu\naudio\nmedia\nevents 3 0 0\nend\ngoogle "
	old := evalStore(good+"27", &HardwareCheck{}, nil, false)
	lost := evalStore(good, &HardwareCheck{}, old, false)
	wait := evalStore(good, &HardwareCheck{}, lost, false)
	if old.State != "ok" || lost.State != "checking" || wait.State != "checking" {
		t.Fatal(old, lost, wait)
	}
	wait.googleMissingSince -= 121
	if evalStore(good, &HardwareCheck{}, wait, false).State != "error" {
		t.Fatal("persistent service loss was ignored")
	}
	if h := evalStore(good+"32", &HardwareCheck{}, wait, false); h.State != "notice" || h.GoogleRestarts != 1 || h.GoogleReloads != 0 || h.googleMissingSince != 0 {
		t.Fatal(h)
	}
}

func TestStoreArchiveFields(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		bad  bool
		want int
	}{
		{`{"values":{"batteryDesignMah":4700}}`, false, 4700},
		{`{"values":{"battery":{"charge_full_design":"4750000"}}}`, false, 4750},
		{`{"values":{"model":"Pixel 9 Pro"}}`, false, 4700},
		{`{"values":{"model":"Pixel 9 Pro XL"}}`, false, 0},
		{`{"values":{"model":"SM-W7025"}}`, false, 4000},
		{`{"values":{"model":"SM-F7660"}}`, false, 4300},
		{`{"values":{"model":"RMX5010"}}`, false, 6500},
		{`{"values":{"model":"RMX5010"},"batteryDesignMah":6210}`, false, 6210},
		{`{"batteryDesignMah":0}`, true, 0},
		{`{"gmsPower":{"designCapacityMah":0}}`, true, 0},
		{`{"gmsPower":{"healthPercent":0}}`, true, 0},
		{`{"androidVersions":[-4]}`, true, 0},
		{`{"values":{"batteryDesignMah":4900},"batteryDesignMah":4500}`, true, 0},
	} {
		var m Model
		if err := json.Unmarshal([]byte(tc.raw), &m); err != nil {
			t.Fatal(err)
		}
		m.Raw = []byte(tc.raw)
		validateStoreModel(&m)
		if got, _ := rated(&m); (storeProfileGate(&m) != nil) != tc.bad || !tc.bad && got != tc.want {
			t.Fatal(tc.raw, got, m.Validation)
		}
	}
}

func TestStoreTextureLimit(t *testing.T) {
	for _, version := range []int{15, 16} {
		for _, limit := range []int64{-1, 0, 16384, 1 << 31} {
			m := Model{AndroidVersions: []int{version}, GPU: &GPUInfo{GLParams: &GLParams{MaxTextureSize: &limit}}}
			validateStoreModel(&m)
			if (storeProfileGate(&m) == nil) != (limit == 16384) {
				t.Fatalf("A%d limit %d: %v", version, limit, m.Validation)
			}
		}
		m := Model{AndroidVersions: []int{version}}
		validateStoreModel(&m)
		if storeProfileGate(&m) != nil || !contains(m.Validation.Warnings, "缺纹理上限，按运行时实测记录") {
			t.Fatal(m.Validation)
		}
	}
}
