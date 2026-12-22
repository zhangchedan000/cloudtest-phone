package phones

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// HardwareCheck observes framework services. It never opens a camera, registers
// a sensor listener or installs an app on the user's phone.
type HardwareCheck struct {
	Readings         RuntimeReadings             `json:"readings"`
	ReferenceMissing []string                    `json:"referenceMissing,omitempty"`
	Capabilities     map[string]DeviceCapability `json:"capabilities"`
	CheckedAt        int64                       `json:"checkedAt"`
	Microphones      int                         `json:"microphones"`
	Design           int                         `json:"designMah"`
	DesignSource     string                      `json:"designSource"`
	HealthPercent    int                         `json:"healthPercent,omitempty"`
	Cycles           int                         `json:"cycles,omitempty"`

	Motion                []MotionChannel `json:"motion,omitempty"`
	Hinge                 float64         `json:"hingeMax,omitempty"`
	State                 string          `json:"state"`
	Cameras               int             `json:"cameras"`
	Expected              int             `json:"expectedCameras"`
	Steps                 bool            `json:"steps"`
	Proximity             bool            `json:"proximity"`
	Level                 int             `json:"level"`
	Counter               int             `json:"chargeUah"`
	Voltage               int             `json:"voltageMv"`
	Issues                []string        `json:"issues,omitempty"`
	Defaults              []string        `json:"defaults,omitempty"`
	MissingDynamicManager bool            `json:"missingDynamicManager,omitempty"`
	Unsupported           []int           `json:"unsupportedTypes,omitempty"`
}

func (r *gmsRun) hardwareView() *HardwareCheck {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hardware
}

var cameraTotal = regexp.MustCompile("Number of camera devices: +([0-9]+)")

func deviceReading(text, key string) int {
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && k == key {
			n, e := strconv.Atoi(strings.TrimSpace(v))
			if e == nil {
				return n
			}
		}
	}
	return -1
}

// Compare individual reporting modes, not just the presence of a type.
var reportLine = regexp.MustCompile(`type:\s+[^\s(]+\(([0-9]+)\).*flags:\s+0x([a-fA-F0-9]+)`)

func checkMotionChannels(v virtualPlan, raw string) []string {
	desired := map[MotionChannel]bool{}
	for _, c := range v.Channels {
		desired[c] = true
	}
	if v.Hinge > 0 {
		desired[MotionChannel{36, 3}] = true
	}
	present := map[MotionChannel]int{}
	for _, l := range strings.Split(raw, "\n") {
		if !strings.Contains(l, "Q1 Virtual ") || !strings.Contains(l, "perm:") {
			continue
		}
		a := reportLine.FindStringSubmatch(l)
		if len(a) != 3 {
			continue
		}
		t, _ := strconv.Atoi(a[1])
		f, _ := strconv.ParseUint(a[2], 16, 32)
		present[MotionChannel{t, int(f & 7)}]++
	}
	var failures []string
	for c := range desired {
		if present[c] != 1 {
			failures = append(failures, fmt.Sprintf("虚拟传感器 %d 模式 %d 注册 %d 个，应为 1 个", c.Type, c.Flags, present[c]))
		}
	}
	for c := range present {
		if !desired[c] {
			failures = append(failures, fmt.Sprintf("非预期的虚拟传感器 %d 模式 %d", c.Type, c.Flags))
		}
	}
	sort.Strings(failures)
	return failures
}
func assessDevice(m *Model, features, sensorList, camera, battery, nfc string) *HardwareCheck {
	h := &HardwareCheck{State: "ok", Expected: 2, Cameras: -1}
	if m == nil {
		m = &Model{}
	}
	if len(m.Cameras) > 0 {
		h.Expected = len(m.Cameras)
	} else {
		h.Defaults = append(h.Defaults, "前后摄模板")
	}
	if len(m.Sensors) == 0 {
		h.Defaults = append(h.Defaults, "基础传感器")
	}
	if len(m.Features) == 0 {
		h.Defaults = append(h.Defaults, "镜像特性")
	}
	design, src := rated(m)
	h.DesignSource = src
	h.Cycles = m.StorePower.Cycles
	h.HealthPercent = m.StorePower.Health
	if design < 100 || design > 50000 {
		design = 5000
		h.Defaults = append(h.Defaults, "测试容量 5000 mAh")
	}
	if a := cameraTotal.FindStringSubmatch(camera); a != nil {
		h.Cameras, _ = strconv.Atoi(a[1])
	}
	if h.Cameras != h.Expected {
		h.Issues = append(h.Issues, fmt.Sprintf("相机目标 %d 个，系统报告 %d 个", h.Expected, h.Cameras))
	}
	got := map[string]bool{}
	h.Design = design
	for _, line := range strings.Split(features, "\n") {
		key, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "feature:android.hardware."), "=")
		got[key] = true
	}
	has := func(typ string) bool { return strings.Contains(sensorList, "android.sensor."+typ+"(") }
	h.Proximity = got["sensor.proximity"] && has("proximity")
	h.Steps = got["sensor.stepcounter"] && got["sensor.stepdetector"] && has("step_counter") && has("step_detector")
	if wantsSteps(m) != h.Steps {
		h.Issues = append(h.Issues, "计步注册与档案不一致")
	}
	if !got["camera.any"] {
		h.Issues = append(h.Issues, "通用相机声明缺失")
	}
	enabled := sensorFeatures(sensorMask(m))
	for _, x := range [][2]string{{"accelerometer", "accelerometer"}, {"gyroscope", "gyroscope"}, {"compass", "magnetic_field"}, {"light", "light"}, {"proximity", "proximity"}, {"barometer", "pressure"}} {
		want := enabled["android.hardware.sensor."+x[0]]
		if want != got["sensor."+x[0]] || want != has(x[1]) {
			h.Issues = append(h.Issues, "传感器与声明不一致 "+x[0])
		}
	}
	seen := map[int]bool{}
	for _, sensor := range m.Sensors {
		t := sensor.Type
		if t < 1 || t >= 65536 || seen[t] {
			continue
		}
		seen[t] = true
		if !strings.Contains(sensorList, "("+strconv.Itoa(t)+") | perm:") {
			if t == 32 {
				h.MissingDynamicManager = true
				continue
			}
			h.Unsupported = append(h.Unsupported, t)
		}
	}
	sort.Ints(h.Unsupported)
	v := motionPlan(m)
	h.Defaults = append(h.Defaults, v.Notes...)
	h.Motion = v.Channels
	h.Hinge = v.Hinge
	if (v.Hinge > 0) != got["sensor.hinge_angle"] || (v.Hinge > 0) != has("hinge_angle") {
		h.Issues = append(h.Issues, "铰链角度服务或特性与档案不一致")
	}
	h.Issues = append(h.Issues, checkMotionChannels(v, sensorList)...)
	if _, ok := parseFeatureList(m.Features)["android.hardware.nfc"]; (ok || (m.NFC && len(m.Features) == 0)) && (!got["nfc"] || !strings.Contains(nfc, "mState=")) {
		h.Issues = append(h.Issues, "NFC 服务未确认")
	}
	h.Level = deviceReading(battery, "level")
	h.Voltage = deviceReading(battery, "voltage")
	h.Counter = deviceReading(battery, "Charge counter")
	if h.Level < 1 || h.Level > 100 || h.Voltage != 3500+9*h.Level || h.Counter != fullCharge(design*1000, h.HealthPercent)*h.Level/100 || !strings.Contains(battery, "present: true") {
		h.Issues = append(h.Issues, "电池电量、电压或电荷计数与容量不符")
	}
	h.inventory(m, got, nfc)
	if m.Reference != nil {
		for _, key := range m.Reference.Features {
			if !got[key] {
				h.ReferenceMissing = append(h.ReferenceMissing, key)
			}
		}
	}
	if len(h.Issues) > 0 {
		h.State = "warning"
	}
	return h
}
func (s *Service) checkHardware(r *gmsRun, p store.Phone) {
	if !managed(p) {
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 35*time.Second)
	defer cancel()
	get := func(cmd ...string) string {
		if ctx.Err() != nil {
			return ""
		}
		text, err := s.run.Run(ctx, "docker", append([]string{"exec", containerName(p.ID)}, cmd...)...)
		if err != nil {
			return ""
		}
		return text
	}
	m := s.model(p.ModelID)
	for i := 0; i < 3; i++ {
		if !waitGMS(ctx, time.Duration(1+i*2)*time.Second) {
			return
		}
		nfc := ""
		if m != nil {
			if _, ok := parseFeatureList(m.Features)["android.hardware.nfc"]; ok {
				nfc = get("dumpsys", "nfc")
			}
		}
		report := assessDevice(m, get("pm", "list", "features"), get("dumpsys", "sensorservice"), get("dumpsys", "media.camera"), get("dumpsys", "battery"), nfc)
		report.auditStoreNFC(p.AndroidVersion)
		report.Readings = parseReadings(get("sh", "-c", runtimeProbe))
		if r.ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		r.hardware = report
		r.mu.Unlock()
		if report.State == "ok" || i == 2 {
			log.Printf("设备检查 %s %s %v", p.ID, report.State, report.Issues)
			return
		}
	}
}
