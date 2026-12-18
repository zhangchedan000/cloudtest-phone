package sensors

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// 电池的 sysfs（踩坑 #78 / #243）：容器里 /sys/class/power_supply 要么空、要么是内核真电池节点。安卓的电池读数
// 走健康 HAL（hal_health_default 域），而这个域在镜像策略里只认 sysfs_batteryinfo 类型的电源目录。
//   - 本板 myt 内核自带 test_power：/sys/class/power_supply 下有 test_battery（type=Battery、technology=Li-ion、
//     present=1），但节点标签是普通 sysfs，HAL 读不了（dontaudit 悄悄拒）→ present=false、technology 空。
//   - 容器里改不动这个标签：pp-init 在策略加载前跑，context= 挂载直接 EINVAL；安卓 init 虽有 MAC_ADMIN，但 init
//     域挂 context=sysfs_batteryinfo 的 tmpfs 也被静默拒（on post-fs / on boot 实测都挂不上）。
//   - 真正改得动的是宿主机：开机后管家在宿主侧把真电池节点的 SELinux 标签改成 sysfs_batteryinfo
//     （phones/batterylabel.go，走 /proc/<容器pid>/root），HAL 就读到真电池，technology=Li-ion。
// 所以这里：内核已有真电池节点时「什么都不做」，把真节点留给 HAL + 宿主机打标签；只有老内核/镜像（没真电池）才退回
// 盖一块普通 tmpfs 造出 battery/usb/ac 目录（HAL 仍读不到，但不比以前差）。电量/温度后面由 dumpsys 覆盖。

// PowerSupplyDir 测试时换掉。
var PowerSupplyDir = "/sys/class/power_supply"

// Battery 起始电池状态（管家按机型档案的随机值给）。
type Battery struct {
	Health    int    `json:"health,omitempty"`
	Private   bool   `json:"private,omitempty"`
	Level     int    `json:"level"`
	TempDeci  int    `json:"temp"`   // 0.1℃
	Charging  string `json:"charge"` // ac / usb / none
	Tech      string `json:"tech,omitempty"`
	Average   int    `json:"average,omitempty"`
	SoH       int    `json:"soh,omitempty"`
	Cycles    int    `json:"cycles,omitempty"`
	DesignUAh int    `json:"design,omitempty"` // 设计容量（微安时）
}

// BatteryStatus 充电状态写进 status 文件的字样。
func BatteryStatus(level int, charging string) string {
	switch {
	case charging != "ac" && charging != "usb":
		return "Discharging"
	case level >= 100:
		return "Full"
	}
	return "Charging"
}

// hasRealBattery 内核的 /sys/class/power_supply 下是否已经有一个 type=Battery 的真电池节点
// （myt 内核的 test_power 会提供 test_battery）。有的话就别拿 tmpfs 盖掉它，直接交给健康 HAL 读。
func hasRealBattery(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		t, err := os.ReadFile(filepath.Join(dir, e.Name(), "type"))
		if err == nil && strings.TrimSpace(string(t)) == "Battery" {
			return true
		}
	}
	return false
}

// SetupPowerSupply 挂 tmpfs 并写电池文件。出错只返回错误，不影响开机。
func SetupPowerSupply(b Battery) error {
	if err := os.MkdirAll(PowerSupplyDir, 0o755); err != nil {
		return err
	}
	if PowerSupplyDir == "/sys/class/power_supply" {
		// 内核已有真电池节点（myt test_power）时什么都不做：留给健康 HAL + 宿主机打标签（见文件顶注释、踩坑 #243）。
		if b.Private {
			const dir = "/vendor/etc/q1-power"
			if _, err := os.Stat(dir + "/battery/virtual_source"); err != nil {
				return err
			}
			// Leave the board directories intact. Only mount files in this guest's private namespace.
			for _, kind := range []string{"battery", "ac", "usb"} {
				root := filepath.Join(dir, kind)
				files, err := os.ReadDir(root)
				if err != nil {
					return err
				}
				dst := filepath.Join("/sys/devices/virtual/power_supply", "test_"+kind)
				for _, f := range files {
					if f.Name() == "type" || f.Name() == "technology" || f.Name() == "present" || f.Name() == "health" {
						continue
					}
					if !f.Type().IsRegular() {
						continue
					}
					target := filepath.Join(dst, f.Name())
					if x, e := os.Lstat(target); e != nil || !x.Mode().IsRegular() {
						continue
					}
					if err := syscall.Mount(filepath.Join(root, f.Name()), target, "", syscall.MS_BIND, ""); err != nil {
						return fmt.Errorf("%s %w", target, err)
					}
				}
			}
			return nil
		}
		if hasRealBattery(PowerSupplyDir) {
			return nil
		}
		// 没有真电池节点才退回老办法：盖一块普通 tmpfs 造出目录（HAL 读不到，但不比以前差）。
		if err := syscall.Mount("tmpfs", PowerSupplyDir, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, "mode=755,size=1m"); err != nil {
			return fmt.Errorf("挂 tmpfs：%w", err)
		}
	}
	return WriteSupply(PowerSupplyDir, b)
}

// WriteSupply writes a private per-instance battery tree. The guest only reads it.
func WriteSupply(dirPath string, b Battery) error {
	if err := os.MkdirAll(dirPath, 0755); err != nil {
		return err
	}
	if err := os.Chmod(dirPath, 0755); err != nil {
		return err
	}
	tech := b.Tech
	if tech == "" {
		tech = "Li-poly"
	}
	design := b.DesignUAh
	if design <= 0 {
		design = 5000000
	}
	online := func(kind string) string {
		if b.Charging == kind {
			return "1"
		}
		return "0"
	}
	// 电压按电量大致估（3.5V~4.4V）
	volt := 3500000 + b.Level*9000
	files := map[string]map[string]string{
		"battery": {
			"type": "Battery", "present": "1", "status": BatteryStatus(b.Level, b.Charging), "health": "Good",
			"technology": tech, "capacity": fmt.Sprint(b.Level), "temp": fmt.Sprint(b.TempDeci),
			"voltage_now": fmt.Sprint(volt), "current_now": "-310000", "charge_full_design": fmt.Sprint(design),
			"charge_full": fmt.Sprint(design * 96 / 100), "charge_counter": fmt.Sprint(design * b.Level / 100), "cycle_count": "37",
		},
		"usb": {"type": "USB", "online": online("usb"), "present": "1", "voltage_max": "5000000", "current_max": "500000"},
		"ac":  {"type": "Mains", "online": online("ac"), "present": "1"},
	}
	if b.Private {
		// Private mount only, never update shared board power_supply nodes.
		bat := files["battery"]
		full := design
		if b.SoH > 0 && b.SoH <= 100 {
			full = design * b.SoH / 100
		}
		bat["charge_full"] = fmt.Sprint(full)
		bat["charge_counter"] = fmt.Sprint(full * b.Level / 100)
		bat["cycle_count"] = fmt.Sprint(b.Cycles)
		if b.Health == 3 {
			bat["health"] = "Overheat"
		} else if b.Health == 7 {
			bat["health"] = "Cold"
		}
		bat["current_now"] = fmt.Sprint(BatteryMicroamps(b.Level, b.Charging))
		bat["current_avg"] = fmt.Sprint(b.Average)
		bat["capacity_level"] = "Normal"
		files["ac"]["voltage_max"] = "5000000"
		files["ac"]["current_max"] = "2000000"
		files["battery"]["virtual_source"] = "per-instance"
	}
	for dir, kv := range files {
		d := filepath.Join(dirPath, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		if err := os.Chmod(d, 0755); err != nil {
			return err
		}
		for k, v := range kv {
			// 电池驱动要能改（root 写），App 只读
			path := filepath.Join(d, k)
			if prev, err := os.ReadFile(path); err == nil && string(prev) == v+"\n" {
				continue
			}
			if err := os.WriteFile(path, []byte(v+"\n"), 0644); err != nil {
				return err
			}
			if err := os.Chmod(path, 0644); err != nil {
				return err
			}
		}
	}
	return nil
}

func BatteryMicroamps(level int, plug string) int {
	if plug == "ac" || plug == "usb" {
		if level >= 100 {
			return 0
		}
		if plug == "ac" {
			return 1500000
		}
		return 450000
	}
	return -310000
}
