package phones

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 内存（2026-11-16 用户定：每台手机的内存上限按机型来，例如 8GB）：
//   - 容器内存上限 = 机型档案的 memTotal（GB，十进制，和厂商标的一样；8GB ≈ 7629 MiB，真机 MemTotal 也是 7.x GiB）。
//     这个上限就是 docker 的 --memory（docker/client.go）。板子的 myt 内核会把它一字节不差地反映进
//     手机里的 /proc/meminfo（MemTotal = cgroup 上限，实测 7999586304 字节 ÷1024 = 7812096 kB 完全吻合），
//     App 看到的就是机型内存，不是宿主机 24GB——不用做任何额外伪造。
//   - 不用 lxcfs：它在本板子（SELinux enforcing）下用 FUSE 盖 /proc/meminfo，会让 system_server 读不到
//     /proc/meminfo（Permission denied）、框架死循环起不来，还在 /data 留个 .ppl 同类痕迹（踩坑 #240）。
//   - 开机前按「正在运行的手机上限之和 + 这台 ≤ 宿主机内存 - 预留」把关，内存不够就不让开，
//     不会把宿主机挤爆（阿什本 24GB：8GB 的手机同时 2 台）。
//   - -mem-follow-model=false 退回固定的 -mem-mb。换了不按 cgroup 反映 meminfo 的内核时 /proc/meminfo
//     会显示宿主机内存，那要另想办法（不能用 lxcfs，见踩坑 #240），属板级层后续事。
// 改不了的：sysinfo() 系统调用（部分原生代码用）仍返回宿主机内存，见踩坑 #54。

const hostReserveMB = 3072 // 给宿主机自己（系统、mihomo、管家、Docker）留的

// memLimitMB 这台手机的容器内存上限（MiB）。
func (s *Service) memLimitMB(byKey map[string]any) int64 {
	limit := s.cfg.MemoryMB
	if s.cfg.MemFollowModel {
		if gb, ok := toInt(byKey["memTotal"]); ok && gb > 0 && gb <= 64 {
			limit = int64(gb) * 1_000_000_000 / (1 << 20)
		}
	}
	if host := s.hostMB(); host > 0 && limit > host-hostReserveMB {
		limit = host - hostReserveMB
	}
	return limit
}

func (s *Service) hostMB() int64 {
	if s.cfg.HostMemMB > 0 {
		return s.cfg.HostMemMB
	}
	return hostMemMB()
}

// hostMemMB 宿主机总内存（MiB）；读不到返回 0。
func hostMemMB() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if fields := strings.Fields(sc.Text()); len(fields) >= 2 && fields[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(fields[1], 10, 64)
			return kb / 1024
		}
	}
	return 0
}

// checkMemoryBudget 开机前把关：正在运行的手机内存上限之和 + 这台，不能超过宿主机内存 - 预留。
// skip：正在开机、已经算进 mine 里的手机（不再按运行中重复算）。
// pending = 同时正在开机的其他手机（skip 里那些）的上限之和，单独列出来，报错时不和「这台」混在一起。
func (s *Service) checkMemoryBudget(ctx context.Context, id string, mine, pending int64, skip map[string]bool) error {
	host := s.hostMB()
	if host <= 0 || !s.cfg.MemFollowModel {
		return nil
	}
	st := s.store.Snapshot()
	used := int64(0)
	for _, other := range st.Phones {
		if other.ID == id || skip[other.ID] || !s.isActive(ctx, other.ID) {
			continue // 待机（暂停）的手机已把内存让出来，不算进运行预算
		}
		byKey := map[string]any{}
		for _, r := range s.resolve(other, st) {
			byKey[r.Key] = r.Value
		}
		used += s.memLimitMB(byKey)
	}
	factor := s.cfg.MemOvercommit
	if factor < 1 {
		factor = 1
	}
	budget := int64(float64(host-hostReserveMB) * factor)
	if used+pending+mine > budget {
		extra := ""
		if factor > 1 {
			extra = fmt.Sprintf("（已按 %.1f 倍超卖算）", factor)
		}
		starting := ""
		if pending > 0 {
			starting = fmt.Sprintf("，同时正在开机的 %d 台 %.1f GB", len(skip), float64(pending)/1024)
		}
		return fmt.Errorf("%w：内存不够——正在运行的手机上限加起来 %.1f GB%s，这台要 %.1f GB，这台机器能给手机用的一共 %.1f GB%s（总 %.1f GB，留 %.1f GB 给系统）。先关掉一台再开",
			ErrBlocked, float64(used)/1024, starting, float64(mine)/1024, float64(budget)/1024, extra, float64(host)/1024, float64(hostReserveMB)/1024)
	}
	// 超卖时上限加起来可以超过物理内存（手机平时只用 1~2GB），所以还要看机器实际还剩多少：
	// 新开一台至少要留出 minFreeForStartMB，不够就不开，免得大家一起被内核杀进程。
	if factor > 1 {
		if avail := availableMB(); avail >= 0 && avail < minFreeForStartMB {
			return fmt.Errorf("%w：内存不够——机器实际只剩 %.1f GB 可用（开一台至少要 %.1f GB）。先关掉一台再开", ErrBlocked, float64(avail)/1024, float64(minFreeForStartMB)/1024)
		}
	}
	return nil
}

// minFreeForStartMB 超卖时新开一台手机前，机器至少还要剩这么多可用内存（开机过程要 1.5GB 左右，再留点余量）。
const minFreeForStartMB = 3072

// availableMB 机器实际可用内存（/proc/meminfo 的 MemAvailable）；读不到返回 -1。
var availableMB = func() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemAvailable:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb / 1024
		}
	}
	return -1
}
