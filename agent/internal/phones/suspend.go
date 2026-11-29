package phones

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// 待机（暂停）：把一台跑着的手机瞬间冻住（docker pause），再把它占的**页缓存**丢掉腾内存（只丢干净的
// 文件页，不碰匿名页/GPU 显存——见 reclaimPaused），物理内存从 ~1.3GB 降到 ~0.7GB 让给别的手机。
// 恢复（docker unpause）也是瞬间，手机原样醒来（状态、登录、app 都在，不重启、boot_id 不变）。
// 实测（2026-11-29）：暂停/恢复各 0.04 秒；恢复后管家点击 ok、滑屏投屏正常出帧（图形完好）。
//
// 为什么能多开轮流：待机的手机 isActive=false，不算进「同时运行台数」和「内存预算」（service.go / memory.go），
// 所以不用的待机掉就能腾名额开别的。
//
// 注意：① 冻结期间内核时钟还在走，恢复时手机看到时间跳变——短暂停没问题（实测），很长的暂停可能触发
// 安卓看门狗 / token 过期，恢复时补一次 TIME_SET 广播缓解；② 冻结期间网络断，恢复后 app 自己重连。

// Suspend 把一台跑着的手机转入待机：docker pause + 挤出内存。
func (s *Service) Suspend(ctx context.Context, id string) error {
	st := s.store.Snapshot()
	if _, err := st.Phone(id); err != nil {
		return err
	}
	switch s.State(ctx, id) {
	case "suspended":
		return nil // 已经在待机
	case "stopped":
		return ErrNotRunning
	}
	name := containerName(id)
	if out, err := s.run.Run(ctx, "docker", "pause", name); err != nil {
		return fmt.Errorf("待机失败（暂停容器）：%v %s", err, strings.TrimSpace(out))
	}
	// 冻住后把内存挤出来；挤不动也不回滚（至少 CPU 冻了、也不占运行名额）。
	s.reclaimPaused(ctx, id)
	return nil
}

// Resume 从待机恢复：先确认运行名额 / 内存够（待机时让出去了，可能被别人占了），再 docker unpause。
func (s *Service) Resume(ctx context.Context, id string) error {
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
	if err := s.checkMemoryBudget(ctx, id, mem, 0, nil); err != nil {
		return err
	}
	name := containerName(id)
	if out, err := s.run.Run(ctx, "docker", "unpause", name); err != nil {
		return fmt.Errorf("恢复失败（解冻容器）：%v %s", err, strings.TrimSpace(out))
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

// reclaimPaused 把一台已暂停的手机占的**页缓存**挤出来腾内存——只丢干净的文件页（镜像/库，要用
// 再从磁盘读回，安全），**不碰匿名页**。为什么不刷匿名页：GPU/图形的显存是匿名/DMA 内存，强刷到
// swap 后物理页被挪走、换回来位置变了，而 GPU 硬件还按旧物理地址读 → 渲染崩坏（2026-11-29 实测：
// 狠压到 180MB 刷了匿名页后，恢复的手机 screencap/投屏都坏了；只丢缓存则图形完好、滑屏投屏正常）。
// 实测一台约腾出 ~600MB~1GB 缓存，匿名页（~0.6GB）留着；配合内存预算把待机的排除，足够轮流多开。
func (s *Service) reclaimPaused(ctx context.Context, id string) {
	info, err := s.docker.InspectContainer(ctx, containerName(id))
	if err != nil || info.State.Pid <= 0 {
		return
	}
	dir := cgroupMemDir(info.State.Pid)
	if dir == "" {
		return // cgroup v2 或找不到路径：跳过内存挤出，只保留 docker pause 的 CPU 冻结
	}
	// 这个 cgroup 不许换出匿名页（swappiness=0），保护 GPU 显存；全程留着也无妨（恢复后也不该换 GPU 内存）。
	_ = os.WriteFile(dir+"/memory.swappiness", []byte("0"), 0o644)
	limitFile := dir + "/memory.limit_in_bytes"
	orig, err := os.ReadFile(limitFile)
	if err != nil {
		return
	}
	usage := readCgroupInt(dir + "/memory.usage_in_bytes")
	rss := cgroupStat(dir+"/memory.stat", "total_rss") // 匿名页（要保住的）
	if usage <= 0 || rss <= 0 || rss+128<<20 >= usage {
		return // 没多少缓存可挤
	}
	// 上限压到「匿名页 + 128MB 余量」：干净缓存被丢掉、匿名页/GPU 显存保住。压完还原（冻着的进程不会
	// 马上把缓存读回来，内存一直是省的）。swappiness=0 保证压的时候也只回收缓存、不会误刷匿名页。
	_ = os.WriteFile(limitFile, []byte(strconv.FormatInt(rss+128<<20, 10)), 0o644)
	time.Sleep(2 * time.Second)
	_ = os.WriteFile(limitFile, []byte(strings.TrimSpace(string(orig))), 0o644)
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
