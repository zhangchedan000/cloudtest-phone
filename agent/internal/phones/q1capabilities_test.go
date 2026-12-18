package phones

import (
	"github.com/zhangchedan000/prism-phone/agent/internal/sensors"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreHeatIsolation(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	defer dropZones(d1)
	defer dropZones(d2)
	if resetZones(d1, 1, 304) != nil || resetZones(d2, 2, 260) != nil {
		t.Fatal("init")
	}
	if syncZones(d1, 337) != nil {
		t.Fatal("update")
	}
	for k, v := range map[string]string{d1: "033700", d2: "026000"} {
		b, err := os.ReadFile(filepath.Join(k, "zone6"))
		if err != nil || strings.TrimSpace(string(b)) != v {
			t.Fatal(string(b), err)
		}
	}
}
func TestQ1R5Gate(t *testing.T) {
	for v := 12; v <= 17; v++ {
		for _, g := range []bool{true, false} {
			p := store.Phone{AndroidVersion: v, Gapps: g}
			if managed(p) != (g && (v == 15 || v == 16)) {
				t.Fatal(v, g)
			}
		}
	}
	c := TestMotion{Action: "still"}
	m := &Model{Sensors: []SensorInfo{{Type: 29, Flags: 4}, {Type: 29, Flags: 5}}}
	if !c.allowed(motionPlan(m)) || c.allowed(motionPlan(nil)) || len(motionPlan(m).Channels) != 2 {
		t.Fatal("29")
	}
	b := sensors.Battery{Level: 50, Charging: "ac", Private: true}
	m.StorePower = StorePower{4200, 90, 105}
	d := t.TempDir()
	configurePower(m, &b, "")
	if sensors.WriteSupply(d, b) != nil || writePowerRecord(d, b) != nil {
		t.Fatal("supply")
	}
	raw, _ := os.ReadFile(filepath.Join(d, "health.conf"))
	if !strings.HasSuffix(string(raw), "090 000105\n") {
		t.Fatal(string(raw))
	}
	old := b.Average
	b.Charging = "none"
	configurePower(m, &b, d)
	if b.Average != (old*3-310000)/4 {
		t.Fatal(b)
	}
	val, _ := os.ReadFile(filepath.Join(d, "battery", "charge_counter"))
	if strings.TrimSpace(string(val)) != "1890000" {
		t.Fatal(string(val))
	}
	attrs := map[string]int{"android.hardware.fingerprint": 0, "android.hardware.camera.concurrent": 0, "android.hardware.nfc.hce": 0, "android.hardware.camera": 0}
	storeOnlyFeatures(attrs)
	if len(attrs) != 1 {
		t.Fatal(attrs)
	}
}
