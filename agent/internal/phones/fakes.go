package phones

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zhangchedan000/prism-phone/agent/internal/phonecmd"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/fakefs"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 「内核层伪装」（不改内核）：开机完成后，把伪造的 /proc、/sys 文件 bind-mount 到容器里。
//
// 为什么等开机完成再挂：安卓 init 开机时会自己重新挂一遍 /proc，开机前挂的会被盖住。
// 伪造文件先放进容器里的临时中转目录 fakeMount，挂完就把中转目录删干净。
//
// 中转目录为什么用「拷普通文件」而不是开机只读 bind 挂载（踩坑 #238）：
// 安卓 zygote 开机后 unshare 出自己的挂载命名空间，fork 出的每个 App 都带一份它的挂载拷贝。开机时就存在
// 的那条 /data/.ppf bind 挂载会被复制进每个 App 的命名空间；之后管家在系统视角 umount+rmdir，删的只是
// 系统这边，App 命名空间里那份挂载还钉着挂载点 dentry——真 App 一 `access("/data/.ppf")` 就看到它存在。
// 内核模块 pp_mnt 只能把这些 bind 从 mountinfo 里滤掉，挡不住「按确切名字 stat」。
// 所以不再用 bind：开机后把伪造文件拷成 /data/.ppf 下的普通文件，bind 到各目标后直接 `rm -rf /data/.ppf`
// ——普通目录的 inode 删掉后在所有命名空间（含每个 App 的）里一起消失，不留痕迹。
// 放在 /data 下：/data 是 0771，App 列不了目录、但能按名字 stat 到 /data/.ppf，所以必须删干净。
// 拷的手段用 tar 管道而不是 docker cp：CPU 树里有 of_node 这类越界符号链接，docker cp 会校验链接目标直接
// 报 invalid symlink；tar 原样打包/解包、不校验，容器里的 toybox tar 能正常落地（见 applyFakes）。

const fakeMount = "/data/.ppf"

// fakeDirMount 目录型伪装（当前就 CPU 树 /sys/devices/system/cpu 一个）的中转目录。
// 不能和单文件一样走 /data/.ppf 的「挂完 rm」：目录 bind 的子文件没被单独挂载钉住，rm -rf /data/.ppf 会把
// 挂到 /sys 的目录连内容一起删空（回归自 #238，踩坑 #242b）。改放在 App 看不到的 /data/misc 下（01771，
// App 连 search 都进不去、按名 stat 一律 EACCES，和命令 socket 挪到 /data/misc/.ppc 同理，踩坑 #242），
// bind 过去后源目录不删。
const fakeDirMount = "/data/misc/.ppf"

// Runner 执行宿主机命令（测试时换成假的）。
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

type execRunner struct{}

// ExecRunner 真正执行宿主机命令的 Runner（main 里给别的包用）。
func ExecRunner() Runner { return execRunner{} }

func (execRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRunTimeout(name, args))
		defer cancel()
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// defaultRunTimeout 调用方没给超时时的兜底：安卓卡死（servicemanager / system_server 挂住）时
// docker exec 会永远等下去，协程泄漏、手机一直显示「开机中」。docker exec 给 5 分钟（够装大 APK），
// 其他宿主机命令（备份 tar / cp 大磁盘镜像）给 1 小时，只防永久卡死。
func defaultRunTimeout(name string, args []string) time.Duration {
	if name == "docker" && len(args) > 0 && args[0] == "exec" {
		return 5 * time.Minute
	}
	return time.Hour
}

// FakeStatus 一台设备伪造文件的挂载结果（给管理页看）。
type FakeStatus struct {
	State   string    `json:"state"` // pending / applied / failed
	Applied []string  `json:"applied,omitempty"`
	Skipped []string  `json:"skipped,omitempty"`
	Error   string    `json:"error,omitempty"`
	At      time.Time `json:"at"`
}

type fakeTracker struct {
	mu     sync.Mutex
	status map[string]FakeStatus
}

func (t *fakeTracker) set(id string, s FakeStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status == nil {
		t.status = map[string]FakeStatus{}
	}
	s.At = time.Now().UTC()
	t.status[id] = s
}

func (t *fakeTracker) get(id string) *FakeStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s, ok := t.status[id]; ok {
		return &s
	}
	return nil
}

func (s *Service) fakeDir(id string) string {
	return filepath.Join(s.cfg.DataDir, "phones", id, "fake")
}

// phoneBootID 这台固定的 boot_id：存了就用存的，老手机（空）按 id 派生一个固定的（各台唯一、同台不变）。
func phoneBootID(p store.Phone) string {
	if p.BootID != "" {
		return p.BootID
	}
	return stableUUID(p.ID)
}

// prepareFakes 开机前生成伪造文件。返回 false 表示这台设备没有可伪造的内容。
func (s *Service) prepareFakes(p store.Phone, st store.State) (bool, error) {
	byKey := map[string]any{}
	for _, r := range s.resolve(p, st) {
		byKey[r.Key] = r.Value
	}
	spec := fakefs.Spec{
		KernelRelease: str(byKey["kernelRelease"]),
		KernelBuild:   str(byKey["kernelBuild"]),
		HostCPUInfo:   readHost("/proc/cpuinfo"),
		BootID:        phoneBootID(p), // 每台一个、固定不变（反复开关看着没重启过；老手机按 id 派生，踩坑 #79/#178）
	}
	_ = convert(byKey["cpuParts"], &spec.CPUParts)
	_ = convert(byKey["cpuMaxFreq"], &spec.CPUMaxFreqKHz)
	// 机型有真机 CPU 目录模板、核数和板子一样：整个 /sys/devices/system/cpu 换成真机的（踩坑 #147）。
	// 核数对不上（开发机核少）就不用，免得目录里 8 个核、实际只有 4 个
	if m := s.model(p.ModelID); m != nil && m.CPUTree != "" && s.cat != nil {
		if t := s.cat.CPUTrees[m.CPUTree]; t != nil && t.CPUs() == s.hostCPUs() {
			spec.CPUTree = t
		}
	}
	// 宿主机核数比机型少时（开发机 4 核，手机 8 核），只写宿主机有的核，
	// 否则 cpuinfo 里 8 个核、/sys/devices/system/cpu/online 只有 0-3，自相矛盾。
	spec.CPUParts, spec.CPUMaxFreqKHz = fitCPUs(spec.CPUParts, spec.CPUMaxFreqKHz, s.hostCPUs())
	// 设备树 model / compatible：盖住宿主机真板子名（Linux Q1 / rockchip,rk3588，踩坑 #157）。
	spec.DeviceTreeModel = str(byKey["marketName"])
	if spec.DeviceTreeModel == "" {
		spec.DeviceTreeModel = str(byKey["model"])
	}
	if soc := strings.ToLower(strings.TrimSpace(str(byKey["boardPlatform"]))); hwNameRe.MatchString(soc) && !strings.HasPrefix(soc, "rk3") {
		spec.DeviceTreeCompatible = socVendor(str(byKey["socManufacturer"]), soc) + "," + soc
	}
	// 显卡 gpuinfo：机型声称的显卡名（和 GL/Vulkan 转接库同一份 renderer），盖住板子真实的 Mali-G610 4 核（踩坑 #164）。
	// renderer 没带 MCn 核心数的机型，用板子真实核心数兜底（读板子 gpuinfo 的「N cores」；开发机没这文件就是 0、不兜底）。
	if m := s.model(p.ModelID); m != nil && m.GPU != nil {
		spec.GPURenderer = m.GPU.Renderer
		spec.GPUCoresFallback = boardGPUCores(readHost("/sys/class/misc/mali0/device/gpuinfo"))
	}
	// eMMC 硬件 ID：盖住板子真实 cid/serial（所有手机共用一块板子 eMMC → App 读到的全一样，多台被关联，踩坑 #197）。
	// 每台按 id 派生、固定不变；保留板子真 CID 的厂商/产品前缀、只换序列号+日期段。板子读不到这文件（开发机）就不伪造。
	spec.EMMCCID, spec.EMMCSerial = emmcFakeCID(readHost("/sys/block/mmcblk0/device/cid"), p.ID)
	files, err := fakefs.Build(spec)
	if err != nil {
		return false, err
	}
	if len(files) == 0 {
		return false, nil
	}
	if err := fakefs.Write(s.fakeDir(p.ID), files); err != nil {
		return false, err
	}
	// 记下每个文件对应容器里的路径（内容不重复存）。
	manifest := make([]fakefs.File, len(files))
	for i, f := range files {
		manifest[i] = fakefs.File{Name: f.Name, Target: f.Target}
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	return true, os.WriteFile(filepath.Join(s.fakeDir(p.ID), "..", "fake-targets.json"), raw, 0o644)
}

// boardGPUCores 从板子真实 gpuinfo（"Mali-G610 4 cores r0p0 0xA867"）里取核心数。取不到返回 0。
func boardGPUCores(gpuinfo string) int {
	if m := regexp.MustCompile(`(\d+)\s+cores`).FindStringSubmatch(gpuinfo); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

func (s *Service) hostCPUs() int {
	if s.cfg.HostCPUs > 0 {
		return s.cfg.HostCPUs
	}
	return runtime.NumCPU()
}

// fitCPUs 把机型的核心分组按比例缩到宿主机核数，每组至少留 1 个（核太少时优先留大核）。
// 以前从前往后截，8 核的天玑 / 骁龙在 4 核开发机上只剩 4 个 A55 小核，像一台低端机，和 SoC 型号对不上。
// freqs 按 CPU 序号排（和 parts 顺序一致），跟着每组一起缩。
func fitCPUs(parts []fakefs.CPUPart, freqs []int, host int) ([]fakefs.CPUPart, []int) {
	total := 0
	for _, p := range parts {
		total += p.Count
	}
	if total <= host || host <= 0 || len(parts) == 0 {
		return parts, freqs
	}
	counts := make([]int, len(parts))
	left := host
	// 核比组还少：从最后（大核）往前每组给 1 个
	if host < len(parts) {
		for i := len(parts) - 1; i >= 0 && left > 0; i-- {
			counts[i] = 1
			left--
		}
	} else {
		for i := range parts {
			counts[i] = 1
			left--
		}
		// 剩下的按原比例分，零头从大核往前补
		for left > 0 {
			best, bestScore := -1, -1.0
			for i := len(parts) - 1; i >= 0; i-- {
				if counts[i] >= parts[i].Count {
					continue
				}
				score := float64(parts[i].Count) / float64(counts[i]+1)
				if score > bestScore {
					best, bestScore = i, score
				}
			}
			if best < 0 {
				break
			}
			counts[best]++
			left--
		}
	}
	var out []fakefs.CPUPart
	var outFreqs []int
	start := 0
	for i, p := range parts {
		if counts[i] > 0 {
			q := p
			q.Count = counts[i]
			out = append(out, q)
			for j := 0; j < counts[i]; j++ {
				if start+j < len(freqs) {
					outFreqs = append(outFreqs, freqs[start+j])
				}
			}
		}
		start += p.Count
	}
	if len(freqs) == 0 {
		outFreqs = freqs
	}
	return out, outFreqs
}

// applyFakes 等安卓开机完成，再把伪造文件挂进去。在后台跑，结果记在 fakes 里。
func (s *Service) applyFakes(ctx context.Context, id string) {
	name := containerName(id)
	dir := s.fakeDir(id)
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.fakes.set(id, FakeStatus{State: "failed", Error: err.Error()})
		return
	}
	s.fakes.set(id, FakeStatus{State: "pending"})
	deadline := time.Now().Add(s.bootTimeout())
	for {
		out, _ := s.run.Run(ctx, "docker", "exec", name, "getprop", "sys.boot_completed")
		if out == "1" {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			s.fakes.set(id, FakeStatus{State: "failed", Error: "等开机超时"})
			return
		}
		time.Sleep(s.pollEvery())
	}
	// 把伪造文件以「普通文件」拷进容器的中转目录 /data/.ppf（踩坑 #238）：以前这里是开机时的只读 bind
	// 挂载，zygote 会把它复制进每个 App 自己的挂载命名空间，之后在系统视角 umount+删也删不掉 App 视角里
	// 的那一份——真 App 一 stat /data/.ppf 就露馅（内核模块 pp_mnt 只能从 mountinfo 里滤掉、挡不住按名
	// stat）。改成普通文件：挂到目标后直接 rm，普通目录的 inode 在所有命名空间里一起消失，不留痕迹。
	_, _ = s.run.Run(ctx, "docker", "exec", name, "rm", "-rf", fakeMount)
	if _, err := s.run.Run(ctx, "docker", "exec", name, "mkdir", "-p", fakeMount); err != nil {
		s.fakes.set(id, FakeStatus{State: "failed", Error: "建伪造中转目录失败：" + err.Error()})
		return
	}
	// 不能用 docker cp：CPU 树里有 of_node 这类指向 /sys/firmware/devicetree 的「越界」符号链接，
	// docker cp 会校验符号链接目标、直接拒绝（invalid symlink，踩坑 #238）。改用 tar 管道灌进去：
	// tar 原样保留符号链接、不校验目标，容器里的 toybox tar 能正常解包。set -o pipefail 让 tar 侧
	// 出错也能被 docker exec 的退出码之外发现（busybox sh 支持 pipefail）。
	cpCmd := "set -o pipefail; tar -C " + dir + " -cf - . | docker exec -i " + name + " sh -c 'cd " + fakeMount + " && tar -xf -'"
	if out, err := s.run.Run(ctx, "sh", "-c", cpCmd); err != nil {
		s.fakes.set(id, FakeStatus{State: "failed", Error: "拷伪造文件进容器失败：" + out})
		return
	}
	targets := map[string]string{}
	for _, f := range s.fakeTargets(id) {
		targets[f.Name] = f.Target
	}
	// 已经挂上的不重复挂（管家重启后补做时，可能有一部分在重启前就挂好了）。
	mounted := mountedTargets(ctx, s.run, name)
	// 开了真 SELinux 的手机：整棵 CPU 目录挂上去之前，让小助手在中转目录里亲手打好标签（踩坑 #147）。
	// 宿主机写的标签手机里不认（魔云腾每台手机一套 SELinux）；挂到 /sys/devices/system/cpu 以后魔云腾内核又让文件
	// 打不上标签。不打的话文件全是 unlabeled，谷歌服务等 App 读 possible / online 被拒
	sock := s.cmdSock(name)
	if sock != "" {
		for _, e := range entries {
			if e.IsDir() && !mounted[targets[e.Name()]] {
				if out, err := s.run.Run(ctx, s.cfg.InitHelper, "pp-cmdc", sock, "--", phonecmd.LabelTreeCmd, fakeMount, fakeMount+"/"+e.Name(), fakefs.CPUTreeLabel); err != nil {
					log.Printf("手机 %s：%s 打标签失败：%v %s", id, targets[e.Name()], err, strings.TrimSpace(out))
				}
			}
		}
	}
	var applied, skipped []string
	// 按容器内「真实路径」去重：/proc/device-tree 是指向 /sys/firmware/devicetree/base 的符号链接，
	// 所以 dt_*_proc 和 dt_*_sys 两个目标解析到同一个真实文件。对同一真实文件挂第二次时，因为 /data 是
	// shared 挂载，这次挂载会被反向传播回 /data/.ppf 下的那个源文件，把源文件变成挂载点——rm 删不掉它，
	// /data/.ppf 就删不干净、留下 App 能按名 stat 的破绽（踩坑 #238）。只挂第一次、同真实路径的后续跳过。
	boundReal := map[string]bool{}
	for _, e := range entries {
		target, ok := targets[e.Name()]
		if !ok {
			continue
		}
		if mounted[target] {
			applied = append(applied, target)
			continue
		}
		if _, err := s.run.Run(ctx, "docker", "exec", name, "ls", target); err != nil {
			skipped = append(skipped, target+"（容器里没有这个文件）")
			continue
		}
		realOut, _ := s.run.Run(ctx, "docker", "exec", name, "readlink", "-f", target)
		real := strings.TrimSpace(realOut)
		if real != "" && boundReal[real] {
			applied = append(applied, target) // 同一真实文件已伪造，跳过重复挂载（否则源文件被反向传播钉成挂载点）
			continue
		}
		src := fakeMount + "/" + e.Name()
		if e.IsDir() {
			// 目录型伪装（就 CPU 树一个）：源挪到 App 看不到的 /data/misc 下再 bind，bind 后不删——否则随
			// 下面 rm -rf /data/.ppf 一起删会把挂到 /sys 的目录连内容清空（回归自 #238，踩坑 #242b）。
			// 标签上面 __pp_labeltree 已在 /data/.ppf 里整棵打好，同一块盘上 mv 是 rename、保留 xattr 标签。
			src = fakeDirMount + "/" + e.Name()
			_, _ = s.run.Run(ctx, "docker", "exec", name, "rm", "-rf", src) // 清掉上次开机留下的旧源（新容器没挂它，删了无副作用）
			if _, err := s.run.Run(ctx, "docker", "exec", name, "mkdir", "-p", fakeDirMount); err != nil {
				skipped = append(skipped, target+"（建目录型中转失败）")
				continue
			}
			if out, err := s.run.Run(ctx, "docker", "exec", name, "mv", fakeMount+"/"+e.Name(), src); err != nil {
				skipped = append(skipped, fmt.Sprintf("%s（挪中转失败：%s）", target, out))
				continue
			}
		}
		if !e.IsDir() && sock != "" {
			// 单个文件：挂之前先打成目标真文件的标签，别让 App 在「挂上了、还没补标签」那一两秒里读被拒（踩坑 #263）。
			// 老版本小助手不认这个命令就报错，照旧靠下面挂完后的 relabelPhone 补。
			if out, err := s.run.Run(ctx, s.cfg.InitHelper, "pp-cmdc", sock, "--", phonecmd.LabelLikeCmd, src, target); err != nil {
				log.Printf("手机 %s：%s 挂前打标签失败：%v %s", id, target, err, strings.TrimSpace(out))
			}
		}
		if out, err := s.run.Run(ctx, "docker", "exec", name, "mount", "-o", "bind", src, target); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s（挂载失败：%s）", target, out))
			continue
		}
		if real != "" {
			boundReal[real] = true
		}
		applied = append(applied, target)
	}
	// 单文件伪装直接删干净：源文件已 bind 到各目标、inode 被挂载钉住，删名字不影响目标；名字没了，
	// 所有挂载命名空间（含每个 App 自己的）里一起看不到 /data/.ppf，不留按名可 stat 的痕迹（踩坑 #238）。
	// 目录型伪装（CPU 树）上面已挪到 /data/misc/.ppf 再 bind、不在 /data/.ppf 里了，这条 rm 删不到它（踩坑 #242b）。
	_, _ = s.run.Run(ctx, "docker", "exec", name, "rm", "-rf", fakeMount)
	s.relabelPhone(ctx, id, applied) // 开了真 SELinux 的手机：刚挂上的伪造文件补标签（踩坑 #135）
	s.relabelDataOnce(ctx, id)
	s.relabelSystemProductApp(ctx, id) // /system/product/app 目录标签被 add-oaid 残留弄成 unlabeled，补回去（踩坑 #229）
	s.fakes.set(id, FakeStatus{State: "applied", Applied: applied, Skipped: skipped})
}

var (
	fakeReapPoll   = 5 * time.Second  // 后台盯梢：每隔多久看一眼临时挂载点在不在
	fakeReapWindow = 10 * time.Minute // 后台盯梢总时长（盖过惰性卸载最坏落定时间）
)

// unmountAndRemove 卸掉临时挂载点，再把留下的空目录删干净，不在容器里留 App 能 stat 到的痕迹。
// 实测时序（踩坑 #238，在板子上逐秒观测得出）：umount -l 惰性卸载后 rmdir 很快能删掉空目录；但 /data
// 是 shared 挂载，惰性卸载要向对等挂载传播、过 1~几分钟才落定，落定那一下内核会把这个挂载点空目录
// 「重建一次」，之后它就是个普通空目录、没人再动——而 /data 0771，App 列不了目录却能按名字 stat 到它，
// 于是成了固定路径破绽。盯梢的难点：重建可能在 applyFakes 结束后好几分钟才发生，且时机飘忽，用「连续
// 探不到就收工」会在重建之前误判收工。所以：先立刻卸+删一次（常见情况就干净了），再甩个后台盯梢
// reapStagingLeftover，在足够长的窗口里只要它冒头就删，稳稳收掉落定后那一次重建。
func unmountAndRemove(ctx context.Context, run Runner, name, dir string) {
	_, _ = run.Run(ctx, "docker", "exec", name, "umount", "-l", dir)
	_, _ = run.Run(ctx, "docker", "exec", name, "rmdir", dir) // 立刻删一次（已卸载且空就删掉；没卸完 rmdir 自己报错，交给盯梢）
	go reapStagingLeftover(run, name, dir, "rmdir")
}

// reapStagingLeftover 后台盯着临时挂载点 dir：在 fakeReapWindow 内每隔 fakeReapPoll 看它在不在，
// 一冒头就用 removeArgs 删掉（目录传 "rmdir"、文件传 "rm","-f"；rmdir/rm 只删空的/文件，挂载还在时会
// 自己报错、不会误删）。专收惰性卸载落定后那一次重建（踩坑 #238）。用自己的 Background ctx、别被开机流程
// 取消；只读/删这一个路径，很轻。窗口到了还在就打日志，留给下次开机 resume 收尾。
func reapStagingLeftover(run Runner, name, dir string, removeArgs ...string) {
	if fakeReapWindow <= 0 { // 窗口 ≤0（只在单测里）：不盯梢、不发任何命令，直接收工
		return
	}
	ctx := context.Background()
	remove := func() { _, _ = run.Run(ctx, "docker", append(append([]string{"exec", name}, removeArgs...), dir)...) }
	exists := func() bool {
		_, err := run.Run(ctx, "docker", "exec", name, "sh", "-c", "[ -e "+dir+" ]")
		return err == nil
	}
	deadline := time.Now().Add(fakeReapWindow)
	for time.Now().Before(deadline) {
		if exists() {
			remove()
		}
		time.Sleep(fakeReapPoll)
	}
	if exists() {
		remove()
		if exists() {
			log.Printf("清理临时挂载点 %s：盯了 %v 还没删干净，留给下次开机 resume 收尾", dir, fakeReapWindow)
		}
	}
}

// fakeTargets 读伪造目录里每个文件对应容器里的哪个路径（生成时的映射，开机后要用）。
func (s *Service) fakeTargets(id string) []fakefs.File {
	raw, err := os.ReadFile(filepath.Join(s.fakeDir(id), "..", "fake-targets.json"))
	if err != nil {
		return nil
	}
	var files []fakefs.File
	_ = json.Unmarshal(raw, &files)
	return files
}

func (s *Service) bootTimeout() time.Duration {
	if s.cfg.BootTimeout > 0 {
		return s.cfg.BootTimeout
	}
	return 4 * time.Minute
}

// bootPollEvery 等开机完成（waitBooted）的检查间隔：默认 1 秒（以前跟 pollEvery 一样 3 秒，开机完成后平均多等 1.5 秒）。
// 每次只是 docker inspect + 一次 getprop（实测约 50ms），1 秒一次很轻。测试里配了 PollEvery 的照旧用它。
func (s *Service) bootPollEvery() time.Duration {
	if s.cfg.PollEvery > 0 {
		return s.cfg.PollEvery
	}
	return time.Second
}

func (s *Service) pollEvery() time.Duration {
	if s.cfg.PollEvery > 0 {
		return s.cfg.PollEvery
	}
	return 3 * time.Second
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func convert(in any, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func readHost(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// mountedTargets 容器里当前所有挂载点（读 mounts 第 2 列）。
// 要从宿主机这边读 /proc/<容器主进程>/mounts：在容器里 cat /proc/mounts 会被 pp_mnt 模块
// 删掉伪造文件那几行（它就是干这个的），看起来像没挂上（踩坑 #210）。拿不到 pid 才退回容器里读。
func mountedTargets(ctx context.Context, run Runner, name string) map[string]bool {
	var out string
	err := errors.New("no pid")
	if pid, e := run.Run(ctx, "docker", "inspect", "-f", "{{.State.Pid}}", name); e == nil {
		if n, e := strconv.Atoi(strings.TrimSpace(pid)); e == nil && n > 0 {
			out, err = run.Run(ctx, "cat", fmt.Sprintf("/proc/%d/mounts", n))
		}
	}
	if err != nil {
		out, err = run.Run(ctx, "docker", "exec", name, "cat", "/proc/mounts")
	}
	m := map[string]bool{}
	if err != nil {
		return m
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			m[f[1]] = true
		}
	}
	return m
}
