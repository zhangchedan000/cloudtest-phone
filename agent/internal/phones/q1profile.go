package phones

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Public product specifications are references, not a captured HAL inventory.
// Never pass a partial list to planFeatures or assume a region-specific option.
type StoreReference struct {
	Typical  int      `json:"typicalMah"`
	Source   string   `json:"source"`
	Features []string `json:"features"`
}

// Only use a reviewed reference for an exact model match. Measured values
// take priority in rated(). A local profile cannot supply a trusted reference.
func storeReference(m *Model) *StoreReference {
	model, _ := m.Values["model"].(string)
	switch strings.ToUpper(strings.TrimSpace(model)) {
	case "PIXEL 9 PRO":
		return &StoreReference{Typical: 4700, Source: "https://support.google.com/pixelphone/answer/7158570?hl=en"}
	case "SM-W7025":
		return &StoreReference{Typical: 4000, Source: "https://www.samsung.com.cn/smartphones/samsung-w25-flip/"}
	case "RMX5010":
		return &StoreReference{Typical: 6500, Source: "https://www.realme.com/cn/realme-gt-7-pro/specs"}
	case "SM-F7660":
		return &StoreReference{Typical: 4300, Source: "https://www.samsung.com/hk/business/smartphones/galaxy-z/galaxy-z-flip7-coralred-256gb-sm-f7660zratgy/"}
	}
	return nil
}

// Preserve field presence when reading older JSON. Zero is different from
// absent for health and capacity. Work on the in-memory store model only.
func readStorePower(m *Model, bad func(string)) {
	var fields map[string]json.RawMessage
	if len(m.Raw) != 0 {
		if err := json.Unmarshal(m.Raw, &fields); err != nil {
			bad("无法读取容量档案")
			return
		}
	}
	var top map[string]any
	for _, key := range []string{"batteryDesignMah", "gmsPower", "battery", "designCapacityMah", "chargeFullDesignUah", "charge_full_design"} {
		if b, ok := fields[key]; ok {
			if top == nil {
				top = make(map[string]any)
			}
			var v any
			if json.Unmarshal(b, &v) == nil {
				top[key] = v
			}
		}
	}
	for _, obj := range []map[string]any{top, m.Values} {
		battery, _ := obj["battery"].(map[string]any)
		g, _ := obj["gmsPower"].(map[string]any)
		if _, ok := obj["gmsPower"]; ok && g == nil {
			bad("gmsPower 应为对象")
		}
		if x, ok := g["healthPercent"]; ok {
			n, valid := x.(float64)
			if !valid || n < 1 || n > 100 || n != math.Trunc(n) {
				bad("电池健康超出范围")
			} else if m.StorePower.Health == 0 {
				m.StorePower.Health = int(n)
			} else if m.StorePower.Health != int(n) {
				bad("电池健康数据冲突")
			}
		}
		for _, src := range []map[string]any{obj, battery, g} {
			for _, key := range []string{"batteryDesignMah", "designCapacityMah", "chargeFullDesignUah", "charge_full_design"} {
				x, ok := src[key]
				if !ok {
					continue
				}
				scale := 1
				if key == "chargeFullDesignUah" || key == "charge_full_design" {
					scale = 1000
				}
				var n int
				var err error
				switch value := x.(type) {
				case float64:
					if math.Trunc(value) == value && value > 0 && value <= 50000*float64(scale) {
						n = int(value)
					}
				case string:
					n, err = strconv.Atoi(strings.TrimSpace(value))
				}
				if err != nil || n < 100*scale || n > 50000*scale {
					bad("设计容量超出范围 " + key)
					continue
				}
				n = (n + scale/2) / scale
				if m.BatteryDesignMah != 0 && m.BatteryDesignMah != n || m.StorePower.Capacity != 0 && m.StorePower.Capacity != n {
					bad("商店版设计容量冲突")
				} else if m.BatteryDesignMah == 0 {
					m.StorePower.Capacity = n
				}
			}
		}
	}
}

// Re-evaluate pre-existing profiles in memory. Preserve explicit import failures
// and the source Android versions. Only the managed start/create path gates on it.
func validateStoreModel(m *Model) {
	v := m.Validation
	if v == nil {
		v = &StoreValidation{}
	}
	v.Targets = nil
	for _, target := range []int{15, 16} {
		if modelMinVersion(m) <= target {
			v.Targets = append(v.Targets, target)
		}
	}
	if len(v.Targets) == 0 {
		return
	}
	add := func(dst *[]string, msg string) {
		if !contains(*dst, msg) {
			*dst = append(*dst, msg)
		}
	}
	bad := func(msg string) { add(&v.Blocked, msg) }
	warn := func(msg string) { add(&v.Warnings, msg) }
	if m.Reference == nil {
		m.Reference = storeReference(m)
	}
	readStorePower(m, bad)
	family := strings.TrimSpace(m.GPUFamily)
	if family == "" && m.GPU != nil {
		family = strings.TrimSpace(m.GPU.Renderer)
	}
	if family == "" || strings.EqualFold(family, "unknown") {
		warn("缺 GPU 型号，需运行图形验收")
	}
	if m.GPU == nil || m.GPU.GLParams == nil || m.GPU.GLParams.MaxTextureSize == nil {
		warn("缺纹理上限，按运行时实测记录")
	} else if n := *m.GPU.GLParams.MaxTextureSize; n <= 0 || n > math.MaxInt32 {
		bad("MAX_TEXTURE_SIZE 需要正整数且不超过 2147483647")
	}
	for _, version := range m.AndroidVersions {
		if version < 1 {
			bad("安卓版本必须为正整数")
		}
	}
	if len(m.AndroidVersions) == 0 {
		warn("未记录采集安卓版本，需实机确认")
	}
	if len(m.Features) == 0 {
		warn("缺系统特性清单，使用镜像配置")
	}
	if len(m.Sensors) == 0 {
		warn("缺传感器清单，使用基础配置")
	}
	if len(m.Audio.Mics) == 0 {
		warn("未提供麦克风参数")
	}
	for _, k := range []string{"dpi", "refreshRate"} {
		x, ok := m.Values[k]
		if !ok || x == nil {
			warn(k + " 缺失，使用默认值")
			continue
		}
		n, ok := x.(float64)
		if !ok || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			bad(k + " 必须为正数")
		}
	}
	if x := m.Values["resolution"]; x == nil {
		warn("缺分辨率，沿用系统配置")
	} else {
		size, _ := x.(map[string]any)
		for _, k := range []string{"w", "h"} {
			n, ok := size[k].(float64)
			if !ok || n <= 0 || math.Trunc(n) != n {
				bad("分辨率需要正整数 w、h")
			}
		}
	}
	for _, n := range []int{m.BatteryDesignMah, m.StorePower.Capacity} {
		if n != 0 && (n < 100 || n > 50000) {
			bad("设计容量超出范围")
		}
	}
	if m.BatteryDesignMah > 0 && m.StorePower.Capacity > 0 && m.BatteryDesignMah != m.StorePower.Capacity {
		bad("商店版设计容量冲突")
	}
	if n, _ := rated(m); n == 0 {
		warn("设计容量未采集，采用 5000 mAh")
	}
	if m.StorePower.Health < 0 || m.StorePower.Health > 100 || m.StorePower.Cycles < 0 || m.StorePower.Cycles > 100000 {
		bad("电池健康或循环数超出范围")
	}
	if len(m.Cameras) > 32 {
		bad("相机数超过 32")
	}
	for _, s := range m.Sensors {
		if s.Type <= 0 || s.Flags < 0 || int64(s.Flags) > 4294967295 || s.Resolution < 0 || s.MaxRange < 0 {
			bad(fmt.Sprintf("无效的传感器标记、量程或精度 type=%d", s.Type))
		}
		if s.Type == 36 && s.MaxRange > 360 {
			bad("铰链角度超出范围")
		}
	}
	seen := map[string]string{}
	for _, f := range m.Features {
		k, n, _ := strings.Cut(f, "=")
		if prev, ok := seen[k]; ok && prev != n {
			bad("系统特性版本冲突 " + k)
		}
		seen[k] = n
	}
	m.Validation = v
}
