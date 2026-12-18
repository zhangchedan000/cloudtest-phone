package phones

import (
	"github.com/zhangchedan000/prism-phone/agent/internal/sensors"
	"os"
	"path/filepath"
	"testing"
)

func TestQ1StepOptIn(t *testing.T) {
	if wantsSteps(nil) || wantsSteps(&Model{}) {
		t.Fatal("unexpected steps")
	}
	if !wantsSteps(&Model{Sensors: []SensorInfo{{Type: 19}}}) || !wantsSteps(&Model{Features: []string{"android.hardware.sensor.stepdetector"}}) {
		t.Fatal("step profile not enabled")
	}
}
func TestQ1PowerRecord(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "health.conf")
	for _, tt := range []struct {
		lv             int
		plug, expected string
	}{
		{55, "usb", "055 +00327 2 04200000 3995 +00450000 2\n"},
		{100, "ac", "100 +00327 1 04200000 4400 +00000000 2\n"},
		{12, "none", "012 +00327 0 04200000 3608 -00310000 2\n"},
	} {
		old, _ := os.Stat(f)
		err := writePowerRecord(dir, sensors.Battery{TempDeci: 327, Level: tt.lv, Charging: tt.plug, DesignUAh: 4200000})
		if err != nil {
			t.Fatal(err)
		}
		info, _ := os.Stat(f)
		b, _ := os.ReadFile(f)
		if string(b) != tt.expected || old != nil && !os.SameFile(info, old) {
			t.Fatalf("bad battery %q", b)
		}
	}
}
func TestQ1AuditEmpty(t *testing.T) {
	if r := assessDevice(nil, "", "", "", "", ""); r.State != "warning" || r.Level != -1 || len(r.Issues) < 3 {
		t.Fatal(r)
	}
}

func TestQ1CameraSmallScene(t *testing.T) {
	const scene = "android.control.availableExtendedSceneModeMaxSizes"
	base := map[string][]string{
		scene: {"0", "0", "0", "1", "1856", "1392", "64", "1856", "1392"},
		"android.scaler.availableStreamConfigurations": {"35", "1856", "1392", "OUTPUT", "35", "1280", "720", "OUTPUT", "35", "640", "480", "OUTPUT"},
	}
	cfg := cameraConfig(base, CameraInfo{Width: 1920, Height: 1080, Facing: "back"})
	v := cfg[scene]
	if v[4] != "1280" || v[5] != "720" || v[7] != "1280" || v[8] != "720" || v[2] != "0" || base[scene][5] != "1392" {
		t.Fatal(v)
	}
	cfg = cameraConfig(base, CameraInfo{Width: 4000, Height: 3000, Facing: "front"})
	if cfg[scene][5] != "1392" {
		t.Fatal(cfg[scene])
	}
}
