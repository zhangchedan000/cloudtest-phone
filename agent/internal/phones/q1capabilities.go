package phones

import (
	"github.com/zhangchedan000/prism-phone/agent/internal/sensors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Profile intent and Android package declarations are not a functional test.
type DeviceCapability struct {
	Requested string `json:"requested"`
	Declared  bool   `json:"declared"`
	Status    string `json:"status"`
	Evidence  string `json:"evidence"`
}

var noQ1Source = map[string]bool{
	"fingerprint": true, "biometrics.face": true, "telephony.satellite": true,
	"telephony.euicc": true, "telephony.euicc.mep": true,
	"nfc.ese": true, "nfc.uicc": true, "se.omapi.ese": true, "se.omapi.uicc": true,
	"bluetooth_le.channel_sounding": true,
	"telephony.ims":                 true, "telephony.ims.singlereg": true,
}

// The Q1 provider returns singleton concurrent sets. A profile cannot
// create a concurrent session, a physical USB bus or a low latency path.
// Keep any capabilities actually provided by the image itself.
var verifyBeforeAdding = map[string]bool{"camera.concurrent": true, "usb.host": true, "audio.pro": true, "audio.low_latency": true, "wifi.passpoint": true, "nfc.hce": true, "nfc.hcef": true}

func storeOnlyFeatures(add map[string]int) {
	for f := range verifyBeforeAdding {
		delete(add, "android.hardware."+f)
	}
	for f := range noQ1Source {
		delete(add, "android.hardware."+f)
	}
}
func (h *HardwareCheck) inventory(m *Model, got map[string]bool, nfc string) {
	h.CheckedAt = time.Now().Unix()
	h.Microphones = len(m.Audio.Mics)
	if len(m.Sensors) > 0 {
		for _, q := range []struct {
			t     int
			label string
		}{{1, "加速度"}, {2, "磁场"}, {4, "陀螺仪"}, {5, "光线"}, {8, "距离"}} {
			found := false
			for _, v := range m.Sensors {
				if v.Type == q.t {
					found = true
					break
				}
			}
			if !found {
				h.Defaults = append(h.Defaults, q.label+"采用基础配置")
			}
		}
	}
	h.Capabilities = map[string]DeviceCapability{}
	want := parseFeatureList(m.Features)
	for _, k := range strings.Fields("fingerprint biometrics.face hardware_keystore strongbox_keystore camera.any camera.concurrent camera.capability.raw camera.capability.manual_sensor camera.capability.manual_post_processing camera.flash camera.autofocus camera.level.full audio.low_latency audio.pro microphone bluetooth_le bluetooth_le.channel_sounding location.gps usb.host wifi.passpoint telephony.ims telephony.ims.singlereg telephony.euicc telephony.euicc.mep telephony.satellite nfc nfc.any nfc.hce nfc.hcef nfc.ese nfc.uicc se.omapi.ese se.omapi.uicc") {
		_, asked := want["android.hardware."+k]
		item := DeviceCapability{Requested: "unlisted", Declared: got[k], Status: "unverified", Evidence: "pm"}
		if len(m.Features) == 0 {
			item.Requested = "unknown"
		} else if asked {
			item.Requested = "listed"
		}
		if !got[k] {
			item.Status = "undeclared"
			if asked && verifyBeforeAdding[k] {
				item.Status = "pending_validation"
				item.Evidence = "profile only"
			}
		}
		if noQ1Source[k] {
			item.Status = "no_backend"
			item.Evidence = "Q1 R5"
		}
		if got[k] {
			switch k {
			case "nfc":
				if strings.Contains(nfc, "mState=") {
					item.Status = "virtual_service"
					item.Evidence = "NfcService only"
				}
			case "camera.any":
				if h.Cameras > 0 {
					item.Status = "virtual_service"
					item.Evidence = "CameraService IDs"
				}
			case "microphone":
				item.Status = "virtual_path"
				item.Evidence = "shared mono PCM"
			case "location.gps":
				item.Status = "virtual_path"
				item.Evidence = "test provider"
			case "bluetooth_le":
				item.Status = "virtual_path"
				item.Evidence = "virtual controller"
			}
		}
		h.Capabilities[k] = item
	}
}

type StorePower struct {
	Capacity int `json:"designCapacityMah,omitempty"`
	Health   int `json:"healthPercent,omitempty"`
	Cycles   int `json:"cycles,omitempty"`
}

func rated(m *Model) (int, string) {
	if m != nil {
		if n := m.BatteryDesignMah; n >= 100 && n <= 50000 {
			return n, "机型参数"
		}
		if n := m.StorePower.Capacity; n >= 100 && n <= 50000 {
			return n, "商店版采集值"
		}
		if ref := m.Reference; ref != nil && ref.Typical >= 100 && ref.Typical <= 50000 {
			return ref.Typical, "规格典型值（未采集设计容量）"
		}
	}
	return 0, "测试默认值"
}
func fullCharge(n, h int) int {
	if h > 0 && h <= 100 {
		return n * h / 100
	}
	return n
}
func configurePower(m *Model, b *sensors.Battery, dir string) {
	n, _ := rated(m)
	if n == 0 {
		n = 5000
	}
	b.DesignUAh = n * 1000
	if m != nil {
		if h := m.StorePower.Health; h > 0 && h <= 100 {
			b.SoH = h
		}
		if c := m.StorePower.Cycles; c > 0 && c <= 100000 {
			b.Cycles = c
		}
	}
	b.Average = sensors.BatteryMicroamps(b.Level, b.Charging)
	if dir != "" {
		raw, err := os.ReadFile(filepath.Join(dir, "battery", "current_avg"))
		if err == nil {
			if last, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && last >= -5000000 && last <= 5000000 {
				b.Average = (last*3 + b.Average) / 4
			}
		}
	}
}
