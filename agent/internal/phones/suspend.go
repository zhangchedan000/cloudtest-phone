package phones

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// 待机（暂停）：把一台跑着的手机瞬间冻住（docker pause），再把它占的内存挤出来——丢掉页缓存、把匿名页
// 换到 swap，物理内存从 ~1.3GB 压到 ~256MB 让给别的手机。恢复（docker unpause）也是瞬间，手机原样醒来
// （状态、登录、app 都在，不重启、boot_id 不变），换出的页从 swap 读回（板子 swap 在 NVMe 上，快）。
//
// 实测（2026-11-29 梯度压测）：压到 160MB、换出 508MB 匿名页，恢复后滑屏投屏正常出帧（~100KB）、能起
// App、无崩溃无 OOM，图形完好。所以狠压是安全的（早先「180MB 坏图形」是用 docker-exec screencap 判断的
// 误判——那玩意儿对全新手机也段错误，见踩坑 #177）。取 256MB 当常驻目标，留足安全余量。
//
// 为什么能挂很多轮流：待机的手机 isActive=false，不算进「同时运行台数」和「内存预算」（service.go /
// memory.go），不用的待机掉就能腾名额开别的。一台待机只占 ~256MB 内存 + ~400MB swap，板子 40G swap /
// 24G 内存能挂 ~60-80 台（同时活跃仍是 ~8 台上限）。
//
// 注意：① 冻结期间内核时钟还在走，恢复时手机看到时间跳变——短暂停没问题（实测），很长的暂停可能触发
// 安卓看门狗 / token 过期，恢复时补一次 TIME_SET 广播缓解；② 冻结期间网络断，恢复后 app 自己重连；
// ③ swap 有限，reclaimPaused 会按剩余 swap 决定压多狠，不够就少压，绝不把 swap 用满触发 OOM。

// Suspend 把一台跑着的手机转入待机：docker pause + 挤出内存。
// 拿着这台的锁：不会和开机 / 关机 / 恢复同时进行，挤内存（reclaimPaused）时也不会被恢复插进来。
func (s *Service) Suspend(ctx context.Context, id string) error {
	defer s.plocks.lock(id)()
	return s.suspendLocked(ctx, id)
}
func (s *Service) suspendLocked(ctx context.Context, id string) error {
	st := s.store.Snapshot()
	if _, err := st.Phone(id); err != nil {
		return err
	}
	switch s.State(ctx, id) {
	case "suspended":
		return nil // 已经在待机
	case "stopped":
		return ErrNotRunning
	case "starting":
		// 开机还没完成（或开机后设置还在做）就冻住，开机流程 / 设置会卡在冻住的容器上
		return fmt.Errorf("%w：这台还在开机，等开机完成再待机", ErrInvalid)
	}
	name := containerName(id)
	if err := s.endGMS(id); err != nil {
		return err
	}
	if out, err := s.run.Run(ctx, "docker", "pause", name); err != nil {
		if p, e := st.Phone(id); e == nil && managed(*p) && s.async {
			s.beginGMS(*p, false)
		}
		return fmt.Errorf("待机失败（暂停容器）：%v %s", err, strings.TrimSpace(out))
	}
	_ = s.markStandby(id, "warm") // 标成待机池（UI 显示「待机」，秒开）
	// 冻住后把内存挤出来；挤不动也不回滚（至少 CPU 冻了、也不占运行名额）。
	s.reclaimPaused(ctx, id)
	return nil
}

// Hibernate 把一台转「休眠」：停掉容器（0 内存、0 binder、数据留固态），下次开机造假成「一直在线」
// （开机时长从创建算、boot_id 不变、电池按时长接着走，见 service.go/battery.go）。约 45 秒冷开（踩坑 #178）。
func (s *Service) Hibernate(ctx context.Context, id string) error {
	s.clearNetFrozen(id) // 用户自己操作了：断网自动待机不再替它做主
	defer s.plocks.lock(id)()
	st := s.store.Snapshot()
	if _, err := st.Phone(id); err != nil {
		return err
	}
	_ = s.markStandby(id, "cold")
	return s.stopLocked(ctx, id) // 会先 unpauseIfPaused，再停容器
}

// Resume 从待机恢复：先确认运行名额 / 内存够（待机时让出去了，可能被别人占了），再 docker unpause。
// 拿着这台的锁（腾位置 makeRoom 对别的台只 tryLock，不会互相等死）。
func (s *Service) Resume(ctx context.Context, id string) error {
	defer s.plocks.lock(id)()
	err := s.resumeLocked(ctx, id)
	if err == nil {
		s.clearNetFrozen(id)
	}
	return err
}
func (s *Service) resumeLocked(ctx context.Context, id string) error {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil {
		return err
	}
	if s.State(ctx, id) != "suspended" {
		return nil // 不在待机，当作已恢复
	}
	byKey := map[string]any{}
	for _, r := range s.resolve(*p, st) {
		byKey[r.Key] = r.Value
	}
	mem := s.memLimitMB(byKey)
	if s.cfg.MaxRunning > 0 {
		active := 0
		for _, other := range st.Phones {
			if other.ID != id && s.isActive(ctx, other.ID) {
				active++
			}
		}
		if active >= s.cfg.MaxRunning {
			return fmt.Errorf("%w：同时最多运行 %d 台，先把别的待机或关一台，再恢复这台", ErrBlocked, s.cfg.MaxRunning)
		}
	}
	// 恢复前先腾位置：这台要从待机变活跃、多吃内存，不够就自动把别的待机台下沉休眠（防憋爆，踩坑 #178）。
	// 不要 binder 槽（它待机时一直占着自己那组），只看内存。
	s.makeRoom(ctx, id, mem, false)
	if err := s.checkMemoryBudget(ctx, id, mem, 0, nil); err != nil {
		return err
	}
	name := containerName(id)
	if out, err := s.run.Run(ctx, "docker", "unpause", name); err != nil {
		return fmt.Errorf("恢复失败（解冻容器）：%v %s", err, strings.TrimSpace(out))
	}
	s.touchActive(id)
	if managed(*p) && s.async {
		s.beginGMS(*p, false)
	}
	// 冻结期间时间跳了一大截，补一次时间广播，减少 app 因时间跳变出问题（尽力而为，不卡主流程）。
	go func() {
		c, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = s.run.Run(c, "docker", "exec", name, "sh", "-c", "am broadcast -a android.intent.action.TIME_SET >/dev/null 2>&1")
	}()
	return nil
}

// unpauseIfPaused 容器在待机（暂停）就先解冻——关机 / 删除前调用，不然对冻住的容器 exec 会卡死。
func (s *Service) unpauseIfPaused(ctx context.Context, name string) {
	if info, err := s.docker.InspectContainer(ctx, name); err == nil && info.State.Status == "paused" {
		_, _ = s.run.Run(ctx, "docker", "unpause", name)
	}
}

// suspendFloorMB 待机后想把一台压到的常驻内存（MiB）。实测压到 160MB 图形都正常，取 256 留足余量。
const suspendFloorMB = 256

// reclaimPaused 把一台已暂停的手机内存挤出来腾给别的：压低 cgroup 内存上限，逼内核丢页缓存、把匿名页
// 换到 swap，物理内存压到 ~256MB。挤完还原上限（冻着的进程不会马上把页读回来，内存一直省着）。
// 安全：实测滑屏投屏正常、能起 App、图形完好（踩坑 #177）。防 OOM：按剩余 swap 决定压多狠，要换出的
// 匿名页得有 swap 装下（留 1GB 余量），swap 不够就少压点（极端只丢缓存）。
// 调用方必须拿着这台的锁（目前只有 Suspend 调），不然挤到一半被 Resume 解冻、内存上限还压着。
func (s *Service) reclaimPaused(ctx context.Context, id string) {
	info, err := s.docker.InspectContainer(ctx, containerName(id))
	if err != nil || info.State.Pid <= 0 {
		return
	}
	dir := cgroupMemDir(info.State.Pid)
	if dir == "" {
		return // cgroup v2 或找不到路径：跳过内存挤出，只保留 docker pause 的 CPU 冻结
	}
	limitFile := dir + "/memory.limit_in_bytes"
	orig, err := os.ReadFile(limitFile)
	if err != nil {
		return
	}
	usage := readCgroupInt(dir + "/memory.usage_in_bytes")
	rss := cgroupStat(dir+"/memory.stat", "total_rss") // 匿名页（超过 floor 的部分要换到 swap）
	if usage <= 0 {
		return
	}
	floor := int64(suspendFloorMB) << 20
	// 防 OOM：rss 超过 floor 的部分要换 swap，swap 得装得下（留 1GB 余量）；不够就抬高 floor、少换点。
	if need := rss - floor; need > 0 {
		if free := freeSwapBytes(); free < need+1<<30 {
			floor = rss - (free - 1<<30)
		}
	}
	if floor < 128<<20 {
		floor = 128 << 20
	}
	if floor >= usage {
		return // 没多少可压，或 swap 太少不值当
	}
	_ = os.WriteFile(limitFile, []byte(strconv.FormatInt(floor, 10)), 0o644)
	time.Sleep(2 * time.Second)
	_ = os.WriteFile(limitFile, []byte(strings.TrimSpace(string(orig))), 0o644)
}

// freeSwapBytes /proc/meminfo 的 SwapFree（字节）；读不到返回 0。
func freeSwapBytes() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "SwapFree:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb * 1024
		}
	}
	return 0
}

// cgroupStat 从 cgroup v1 的 memory.stat 里取某个计数（字节）。读不到返回 0。
func cgroupStat(path, key string) int64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if f := strings.Fields(ln); len(f) == 2 && f[0] == key {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n
		}
	}
	return 0
}

// cgroupMemDir 容器主进程 pid 的 memory cgroup 目录（cgroup v1）。读不到或 v2 返回 ""。
func cgroupMemDir(pid int) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return ""
	}
	rel := ""
	for _, ln := range strings.Split(string(data), "\n") {
		f := strings.SplitN(ln, ":", 3)
		if len(f) == 3 && f[1] != "" && strings.Contains(","+f[1]+",", ",memory,") {
			rel = f[2]
		}
	}
	if rel == "" {
		return ""
	}
	for _, base := range memCgroupBases() {
		if _, err := os.Stat(base + rel + "/memory.limit_in_bytes"); err == nil {
			return base + rel
		}
	}
	return ""
}

// memCgroupBases memory 控制器可能的挂载点：先从 /proc/mounts 找带 memory 的 cgroup 挂载，
// 再兜底常见路径（标准 /sys/fs/cgroup/memory；魔云腾板子是 /sys/fs/cgroup/memcg）。
func memCgroupBases() []string {
	var bases []string
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		for _, ln := range strings.Split(string(b), "\n") {
			f := strings.Fields(ln)
			if len(f) >= 4 && f[2] == "cgroup" {
				for _, o := range strings.Split(f[3], ",") {
					if o == "memory" {
						bases = append(bases, f[1])
					}
				}
			}
		}
	}
	return append(bases, "/sys/fs/cgroup/memcg", "/sys/fs/cgroup/memory")
}

func readCgroupInt(path string) int64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}
