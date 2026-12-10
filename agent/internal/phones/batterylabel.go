package phones

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// 电池 technology（踩坑 #243）：健康 HAL（hal_health_default 域）只对 SELinux 类型 sysfs_batteryinfo 的电源目录有
// 读权限。本板 myt 内核自带 test_power 真电池节点（test_battery，type=Battery、technology=Li-ion、present=1），但
// 节点标签是普通 sysfs，HAL 读不了（dontaudit 悄悄拒）→ present=false、technology 空。
//
// 容器里改不动这个标签：pp-init 在策略加载前跑、context= 挂载 EINVAL；安卓 init 虽有 MAC_ADMIN，挂
// context=sysfs_batteryinfo 的 tmpfs 也被静默拒。真正改得动的是宿主机——宿主进程在 kernel 域（本策略里 permissive）
// 且带 CAP_MAC_ADMIN，能通过 /proc/<容器 init pid>/root 直接给容器里的 sysfs 节点 setxattr 打上 sysfs_batteryinfo。
//
// 时机：容器一 start 就起个后台 goroutine 轮询，等安卓把 SELinux 策略加载好（setxattr 成功即说明好了，早于健康 HAL
// 启动好几秒），把 /sys/class/power_supply 这棵树打上标签。HAL 第一次读就读到真电池，technology=Li-ion；每台的动态
// 电量/温度/充电仍由开机后 dumpsys battery set 覆盖（settings.go / battery.go），technology 被覆盖时冻结成 Li-ion。

const batterySysfsLabel = "u:object_r:sysfs_batteryinfo:s0"

// labelPowerSupply 开机后在宿主侧把容器的电源 sysfs 打上 sysfs_batteryinfo 标签（尽力而为，失败只记日志）。
func (s *Service) labelPowerSupply(ctx context.Context, id string) {
	go s.labelPowerSupplyLoop(id)
}

func (s *Service) labelPowerSupplyLoop(id string) {
	name := containerName(id)
	// 等策略加载：轮询到对 class 目录 setxattr 成功为止（策略没加载时标签无法校验，直接报错）。
	deadline := time.Now().Add(40 * time.Second)
	for {
		pid := s.containerPID(name)
		if pid > 0 {
			cps := filepath.Join("/proc", strconv.Itoa(pid), "root", "sys/class/power_supply")
			if setSELinux(cps, batterySysfsLabel) == nil {
				n := relabelTree(cps)
				// class 目录里是指向真设备树的软链接，解析后把真节点也打上标签（HAL 会跟着软链接读真设备）。
				n += relabelClassLinks(cps)
				log.Printf("手机 %s：电源 sysfs 打标签 sysfs_batteryinfo（%d 个节点，健康 HAL 可读 technology）", id, n)
				return
			}
		}
		if time.Now().After(deadline) {
			log.Printf("手机 %s：等电源 sysfs 可打标签超时（电池 technology 可能仍为空）", id)
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// containerPID 取容器 init 进程在宿主机上的 PID（docker inspect）。
func (s *Service) containerPID(name string) int {
	out, err := s.run.Run(context.Background(), "docker", "inspect", "-f", "{{.State.Pid}}", name)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(out))
	return pid
}

// setSELinux 给一个节点写 security.selinux（宿主机权限够，permissive + CAP_MAC_ADMIN）。标签串要带结尾 NUL。
func setSELinux(path, label string) error {
	return syscall.Setxattr(path, "security.selinux", append([]byte(label), 0), 0)
}

// relabelTree 把一棵目录树（跟随顶层本身、但不跟子软链接）每个节点都打上 sysfs_batteryinfo，返回成功数。
func relabelTree(root string) int {
	n := 0
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 读不到就跳过，别中断
		}
		if setSELinux(p, batterySysfsLabel) == nil {
			n++
		}
		return nil
	})
	return n
}

// relabelClassLinks 把 /sys/class/power_supply 里每个软链接指向的真设备子树也打上标签。
func relabelClassLinks(cps string) int {
	ents, err := os.ReadDir(cps)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		p := filepath.Join(cps, e.Name())
		target, err := os.Readlink(p)
		if err != nil {
			continue // 不是软链接（如老办法盖的 tmpfs 子目录）：已被 relabelTree(cps) 覆盖
		}
		real := target
		if !filepath.IsAbs(real) {
			real = filepath.Join(filepath.Dir(p), target)
		}
		n += relabelTree(real)
	}
	return n
}
