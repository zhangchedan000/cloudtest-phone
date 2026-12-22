package phones

import (
	"sort"
	"strings"
)

const (
	q1NFC    = "android.hardware.nfc"
	q1AnyNFC = q1NFC + ".any"
	q1HCE    = q1NFC + ".hce"
)

// wantsNFC 这个机型的真机有没有 NFC：录了真机特性的看特性，没录的看资料里的 nfc 标记（踩坑 #282）。
// 开机声明、开机自检、运行监测都用这一个判断。
func wantsNFC(m *Model) bool {
	if m == nil {
		return false
	}
	if len(m.Features) == 0 {
		return m.NFC
	}
	_, ok := parseFeatureList(m.Features)[q1NFC]
	return ok
}

// The Q1 Android 16 NFC module unconditionally calls CardEmulationManager
// during enableInternal. The virtual controller needs the framework HCE
// interface for initialization, even for an NFC-only inventory. This does
// not enable HCE-F, secure elements, payment or physical card I/O.
func planStoreNFC(version int, gms, virtual bool, features []string, img, add map[string]int, remove []string) []string {
	if !gms || (version != 15 && version != 16) || !virtual || len(features) == 0 {
		return remove
	}
	want := parseFeatureList(features)
	if _, ok := want[q1NFC]; !ok {
		// A lone child feature (including nfc.any) is not a request for NFC.
		for name := range add {
			if strings.HasPrefix(name, q1NFC+".") {
				delete(add, name)
			}
		}
		for k := range img {
			if strings.HasPrefix(k, q1NFC+".") && !contains(remove, k) {
				remove = append(remove, k)
			}
		}
		sort.Strings(remove)
		return remove
	}
	// The NFC process on both images is gated on nfc.any.
	required := []string{q1NFC, q1AnyNFC}
	if version == 16 {
		required = append(required, q1HCE)
	}
	for _, k := range required {
		if _, provided := img[k]; provided {
			delete(add, k)
		} else {
			add[k] = 0
		}
	}
	out := remove[:0]
	for _, k := range remove {
		if k != q1NFC && k != q1AnyNFC && (version != 16 || k != q1HCE) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Separate the runtime compatibility dependency from the imported request.
// A working service does not by itself certify RF or payment operations.
func (h *HardwareCheck) auditStoreNFC(version int) {
	if version != 15 && version != 16 {
		return
	}
	n := h.Capabilities["nfc"]
	c := h.Capabilities["nfc.hce"]
	if n.Requested != "listed" {
		return
	}
	anyNFC := h.Capabilities["nfc.any"]
	if !n.Declared || !anyNFC.Declared {
		h.Issues = append(h.Issues, "虚拟 NFC 缺少基础声明或 nfc.any")
		h.State = "warning"
	} else if anyNFC.Requested != "listed" {
		h.Defaults = append(h.Defaults, "按基础 NFC 补充 nfc.any")
	}
	if version != 16 {
		return
	}
	if !c.Declared {
		h.Issues = append(h.Issues, "Android 16 虚拟 NFC 缺少 HCE 依赖")
		h.State = "warning"
		return
	}
	if n.Status == "virtual_service" {
		c.Status = "virtual_service"
		c.Evidence = "Android 16 NFC startup dependency; RF and payment untested"
		h.Capabilities["nfc.hce"] = c
	}
	if c.Requested != "listed" {
		h.Defaults = append(h.Defaults, "Android 16 虚拟 NFC 服务需要 HCE 接口")
	}
}
