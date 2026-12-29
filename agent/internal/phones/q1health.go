package phones

import (
	"context"
	"fmt"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
	"strconv"
	"strings"
	"time"
)

type StoreHealth struct {
	Region             string `json:"nodeRegion,omitempty"`
	ProxyZone          string `json:"nodeZone,omitempty"`
	googleMissingSince int64
	googleLastPID      string
	googleExits        [8]googleExit
	googleExitCount    int
	googleExitSeen     int64 // 最近一次新增谷歌服务退出的采样时间（秒）
	googleProof        [3]googleTransition
	googleOverflow     bool
	GoogleUpdates      int               `json:"googleUpdates,omitempty"`
	GoogleReloads      int               `json:"googleReloads,omitempty"`
	GoogleRestarts     int               `json:"googleRestarts"`
	HomeFreezes        int               `json:"homeFreezes"`
	State              string            `json:"state"`
	Checked            int64             `json:"checkedAt"`
	Samples            int               `json:"samples"`
	Pids               map[string]string `json:"pids"`
	Crash              int               `json:"crashes"`
	ANR                int               `json:"anr"`
	Fatal              int               `json:"fatal"`
	OtherAppCrash      int               `json:"otherAppCrashes,omitempty"`
	OtherAppANR        int               `json:"otherAppAnr,omitempty"`
	OtherAppFatal      int               `json:"otherAppFatal,omitempty"`
	Restarts           int               `json:"restarts"`
	Issues             []string          `json:"issues,omitempty"`
	Notes              []string          `json:"notes,omitempty"`
	Media              string            `json:"media"`
	Audio              string            `json:"audio"`
	GPU                string            `json:"gpu"`
}

// Classify by process, not by publisher. Core services, native crashes
// and malformed records remain conservative. Do not export
// package names, exception messages or stack traces from the device.
const appFaultClassifier = `
function other(p) {
 if (p !~ /^[a-zA-Z_][a-zA-Z0-9_]*([.][a-zA-Z_][a-zA-Z0-9_]*)+(:[a-zA-Z0-9_.]+)?$/) return 0
 return p !~ /^(com[.]google[.]android[.](gms|gsf)|com[.]android[.](phone|systemui|nfc|bluetooth|vending|providers|networkstack|permissioncontroller)|android)([.:]|$)/
}
`

const faultProbe = `logcat -b events -d -v brief -t 2400 2>/dev/null | awk '` + appFaultClassifier + `
/^[A-Z]\/am_(crash|anr) *\(/ {
 crash=($0 ~ /\/am_crash *\(/)
 if(crash)c++;else a++
 if(!sub(/^[^:]+: *\[/,""))next
 if(split($0,f,",")<4 || f[1]!~/^[0-9]+$/ || f[2]!~/^[0-9]+$/ || !other(f[3]))next
 if(crash)oc++;else oa++
}
END{print "events",NR,c+0,a+0; print "other_events",oc+0,oa+0}'
logcat -b crash -d -v brief -t 800 2>/dev/null | awk '` + appFaultClassifier + `
/FATAL EXCEPTION|Fatal signal/ {
 f++
 if($0 ~ /^E\/AndroidRuntime\( *[0-9]+\): FATAL EXCEPTION:/) {
  sub(/^[^(]+\( */,""); sub(/\).*/,""); pending[$0]++
 }
 next
}
/^E\/AndroidRuntime\( *[0-9]+\): Process: / {
 pid=$0; sub(/^[^(]+\( */,"",pid); sub(/\).*/,"",pid)
 if(!pending[pid])next
 pending[pid]--
 sub(/^.*\): Process: /,"")
 if(split($0,a,", PID: ")==2 && a[2] ~ /^[0-9]+$/ && a[2]==pid && other(a[1]))o++
}
END{print "fatal",f+0;print "other_fatal",o+0}'`

const storeProbe = `echo "boot $(getprop sys.boot_completed)"
for p in system_server surfaceflinger audioserver cameraserver com.android.phone com.android.nfc com.android.bluetooth; do
 echo "pid $p $(pidof $p)"
done
if test -c /dev/mali0 || test -c /dev/dri/renderD128; then echo gpu; fi
service check media.audio_flinger | grep -q ': found' && echo audio
service list | grep -Eq 'media.codec|media.player|media.extractor' && echo media
` + faultProbe + `
echo google $(pidof com.google.android.gms)
# Join by main PID, event time and the next process start. Do not return raw logs.
logcat -d -b events -b main -b system -v epoch -s ChimeraModuleLdr:V am_proc_died:V am_proc_start:V am_kill:V ActivityManager:I '*:S' 2>/dev/null | awk '
/ChimeraModuleLdr *: Module config changed, forcing restart due to module / {reload[$2]=$1+0}
/ActivityManager *: Force stopping com[.]google[.]android[.]gms .*: (installPackage|package replaced)/ {install=$1+0}
/am_kill *: \[0,[0-9]+,com[.]google[.]android[.]gms,/ {
 if ($0 !~ /,installPackage|,package replaced/ && !(install && $1-install>=0 && $1-install<=2)) next
 split($0,a,","); old=a[2]; at=$1; fresh=0; n++; times[n%8]=at; dead[n%8]=old; kind="package"; install=0
}
/am_proc_died *: \[0,[0-9]+,com[.]google[.]android[.]gms,/ {
 split($0,a,",")
 if (kind=="package" && old==a[2] && $1-at>=0 && $1-at<=4) next
 old=a[2]; at=$1; fresh=0; n++; times[n%8]=at; dead[n%8]=old
 kind=(old in reload && at-reload[old]>=0 && at-reload[old]<=4 ? "module" : "unknown")
 delete reload[old]
}
/am_proc_start *: \[0,[0-9]+,[0-9]+,com[.]google[.]android[.]gms,/ {
 if (n && !fresh) {
  split($0,a,","); fresh=a[2]; started=$1
  if (old!=fresh && $1-at>=0 && $1-at<=120 && kind!="unknown") print "gproof",kind,old,fresh
 }
}
END {
 for (i=(n>8?n-7:1);i<n;i++) print "gdeath",times[i%8],dead[i%8]
 print "gdied",n+0;if(n) print "gexit",at,old,(kind=="module" && fresh && started-at>=0 && started-at<=120 ? fresh : 0)}
'
logcat -d -b system -v brief -t 1500 2>/dev/null | awk '/Package com[.]android[.]launcher3 is currently frozen/ {n++} END{print "homefreeze",n+0}'
echo end`

// Keep a bounded, per-boot chain. Rolling log buffers may drop the first
// module message by the time Android finishes upgrading the package.
type googleTransition struct{ kind, from, to string }

func (t *StoreHealth) rememberGoogle(kind, from, to string) {
	if kind != "module" && kind != "package" {
		return
	}
	for _, pid := range []string{from, to} {
		if n, err := strconv.Atoi(pid); err != nil || n <= 0 {
			return
		}
	}
	step := googleTransition{kind, from, to}
	for i, known := range t.googleProof {
		if known == step {
			return
		}
		if known.kind == "" {
			t.googleProof[i] = step
			return
		}
	}
	t.googleOverflow = true
}

func (t *StoreHealth) confirmedGoogle(pid string) bool {
	if t.googleOverflow || t.GoogleRestarts < 1 || t.GoogleRestarts > len(t.googleProof) {
		return false
	}
	seen := make(map[string]bool)
	previous, lastKind := "", ""
	updates, reloads := 0, 0
	for i, step := range t.googleProof {
		if i >= t.GoogleRestarts {
			if step.kind != "" {
				return false
			}
			break
		}
		if step.kind == "" || step.kind == lastKind || (i > 0 && step.from != previous) {
			return false
		}
		seen[step.from] = true
		if seen[step.to] {
			return false
		}
		previous, lastKind = step.to, step.kind
		if step.kind == "package" {
			updates++
		} else {
			reloads++
		}
	}
	// Only one package update, with at most one module reload per version.
	if updates > 1 || previous != pid {
		return false
	}
	t.GoogleUpdates, t.GoogleReloads = updates, reloads
	return true
}

// A missing sample is not evidence of continuity. Keep the last live PID
// and reconcile late logs with the same per-boot transition, even when
// several processes changed between pidof and logcat.
type googleExit struct {
	pid string
	at  float64 // zero until a PID-only observation is confirmed
}

func (t *StoreHealth) recordExit(pid string, at float64) {
	if n, err := strconv.Atoi(pid); err != nil || n <= 0 {
		return
	}
	for i, e := range t.googleExits {
		if e.pid != pid {
			continue
		}
		if e.at == 0 {
			t.googleExits[i].at = at
			return
		}
		// A package kill and its death notification may straddle log eviction.
		if at == 0 || (at >= e.at-4 && at <= e.at+4) {
			return
		}
	}
	t.googleExits[t.googleExitCount%len(t.googleExits)] = googleExit{pid, at}
	t.googleExitCount++
}

// googleCalm 谷歌服务最后一次退出后，连续这么久（秒）没再退出就不再算异常。
const googleCalm = 600

func evalStore(raw string, h *HardwareCheck, prev *StoreHealth, nfc bool) *StoreHealth {
	t := &StoreHealth{State: "ok", Checked: time.Now().Unix(), Samples: 1, Pids: map[string]string{}, GPU: "待确认", Audio: "待确认", Media: "待确认"}
	if prev != nil {
		t.Samples += prev.Samples
		t.Restarts = prev.Restarts
		t.GoogleRestarts = prev.GoogleRestarts
		t.googleLastPID = prev.googleLastPID
		t.googleExits, t.googleExitCount = prev.googleExits, prev.googleExitCount
		t.googleExitSeen = prev.googleExitSeen
		t.googleProof, t.googleOverflow = prev.googleProof, prev.googleOverflow
		t.HomeFreezes = prev.HomeFreezes
	}
	boot, done, events := false, false, false
	for _, l := range strings.Split(raw, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "pid":
			if len(f) >= 3 {
				t.Pids[f[1]] = f[2]
			}
		case "google":
			if len(f) == 2 {
				if pid, err := strconv.Atoi(f[1]); err == nil && pid > 0 {
					t.Pids["com.google.android.gms"] = f[1]
				}
			}
		case "gproof":
			if len(f) == 4 {
				t.rememberGoogle(f[1], f[2], f[3])
			}
		case "gdeath", "gexit":
			if len(f) >= 3 {
				if at, err := strconv.ParseFloat(f[1], 64); err == nil && at > 0 {
					t.recordExit(f[2], at)
				}
				if len(f) == 4 && f[3] != f[2] && f[3] != "0" {
					t.rememberGoogle("module", f[2], f[3])
				}
			}
		case "gdied", "homefreeze":
			if len(f) == 2 {
				n, _ := strconv.Atoi(f[1])
				if f[0] == "gdied" {
					t.GoogleRestarts = max(t.GoogleRestarts, n)
				} else {
					t.HomeFreezes = max(t.HomeFreezes, n)
				}
			}
		case "boot":
			boot = len(f) == 2 && f[1] == "1"
		case "end":
			done = true
		case "gpu":
			t.GPU = "设备节点存在"
		case "audio":
			t.Audio = "音频服务已注册"
		case "media":
			t.Media = "媒体服务已注册"
		case "events":
			t.OtherAppCrash, t.OtherAppANR = 0, 0
			if len(f) == 4 {
				events = f[1] != "0"
				t.Crash, _ = strconv.Atoi(f[2])
				t.ANR, _ = strconv.Atoi(f[3])
			}
		case "fatal":
			t.OtherAppFatal = 0
			if len(f) == 2 {
				t.Fatal, _ = strconv.Atoi(f[1])
			}
		case "other_events":
			if len(f) == 3 {
				t.OtherAppCrash, _ = strconv.Atoi(f[1])
				t.OtherAppANR, _ = strconv.Atoi(f[2])
			}
		case "other_fatal":
			if len(f) == 2 {
				t.OtherAppFatal, _ = strconv.Atoi(f[1])
			}
		}
	}
	const google = "com.google.android.gms"
	if live := t.Pids[google]; live != "" {
		if t.googleLastPID != "" && live != t.googleLastPID {
			t.recordExit(t.googleLastPID, 0)
		}
		t.googleLastPID = live
	}
	t.GoogleRestarts = max(t.GoogleRestarts, t.googleExitCount)
	if t.GoogleRestarts > 0 && (prev == nil || t.GoogleRestarts > prev.GoogleRestarts) {
		t.googleExitSeen = t.Checked
	}
	const pending = "Google 服务未运行，等待启动或更新后恢复"
	if t.Pids["com.google.android.gms"] == "" {
		t.googleMissingSince = t.Checked
		if prev != nil && prev.googleMissingSince > 0 {
			t.googleMissingSince = prev.googleMissingSince
		}
		t.Issues = append(t.Issues, pending)
	} else if t.GoogleRestarts > 0 {
		unresolved := t.ANR != t.OtherAppANR || t.Crash != t.OtherAppCrash || t.Fatal != t.OtherAppFatal
		confirmed := !unresolved && boot && done && events && t.confirmedGoogle(t.Pids[google])
		// 反复退出后又稳定跑了 googleCalm 没再退出（如板子忙时被系统回收过两次），降成提示，
		// 不让这台一直显示异常到重启（12-21 复查第 5 条）。
		calm := t.googleExitSeen > 0 && t.Checked-t.googleExitSeen >= googleCalm
		if unresolved && t.GoogleRestarts > 1 && !calm {
			t.Issues = append(t.Issues, "启动期间有核心服务或未归属故障，Google 服务恢复待核实")
		} else if !confirmed && t.GoogleRestarts > 1 && !calm {
			t.Issues = append(t.Issues, "Google 服务在本次启动中反复退出")
		} else if !confirmed && t.GoogleRestarts > 1 {
			t.Notes = append(t.Notes, "Google 服务曾反复退出，之后已稳定运行")
		} else if !confirmed {
			t.Notes = append(t.Notes, "Google 服务退出后已重新运行，原因未确认")
		}
	}
	if t.HomeFreezes > 0 {
		t.Notes = append(t.Notes, "系统曾在桌面包冻结期间拒绝启动，请核对首页恢复情况")
	}
	if !boot || !done {
		t.Issues = append(t.Issues, "启动或服务采样未完成")
	}
	if !events {
		t.Notes = append(t.Notes, "事件日志未确认")
	}
	if t.GPU == "待确认" || t.Media == "待确认" || t.Audio == "待确认" {
		t.Notes = append(t.Notes, "图形或音视频服务待确认")
	}
	core := []string{"system_server", "surfaceflinger", "audioserver", "cameraserver", "com.android.phone"}
	if nfc {
		core = append(core, "com.android.nfc")
	}
	for _, k := range core {
		v := t.Pids[k]
		if v == "" {
			t.Issues = append(t.Issues, k+" 未就绪")
			continue
		}
		if prev != nil && prev.Pids[k] != "" && prev.Pids[k] != v {
			t.Restarts++
			t.Notes = append(t.Notes, k+" 进程变化")
		}
	}
	if t.Restarts > 0 {
		t.Notes = append(t.Notes, fmt.Sprintf("本轮核心进程号变化 %d 次", t.Restarts))
	}
	if t.OtherAppCrash+t.OtherAppANR+t.OtherAppFatal > 0 {
		t.Notes = append(t.Notes, "其他应用出现崩溃或无响应，已单独记录")
	}
	if t.Crash != t.OtherAppCrash || t.ANR != t.OtherAppANR || t.Fatal != t.OtherAppFatal {
		t.Notes = append(t.Notes, "日志窗口出现崩溃或无响应，需核对所属应用")
	}
	if h == nil {
		t.Issues = append(t.Issues, "设备自检未返回")
	} else {
		t.Issues = append(t.Issues, h.Issues...)
		if len(h.Defaults) > 0 {
			t.Notes = append(t.Notes, fmt.Sprintf("设备参数有 %d 项使用模板或兼容配置", len(h.Defaults)))
		}
		if h.MissingDynamicManager {
			t.Notes = append(t.Notes, "动态传感器管理器（类型 32）未枚举，未验证外接传感器热插拔")
		}
		if len(h.Unsupported) > 0 {
			t.Notes = append(t.Notes, fmt.Sprintf("未枚举传感器类型 %v", h.Unsupported))
		}
		if len(h.ReferenceMissing) > 0 {
			t.Notes = append(t.Notes, "规格参考中系统未声明的项目 "+strings.Join(h.ReferenceMissing, "、"))
		}
	}
	if len(t.Notes) > 0 {
		t.State = "notice"
	}
	if len(t.Issues) > 0 {
		t.State = "checking"
		if prev != nil && len(prev.Issues) > 0 {
			for _, a := range prev.Issues {
				for _, b := range t.Issues {
					if a == b && (a != pending || t.Checked-t.googleMissingSince >= 120) {
						t.State = "error"
					}
				}
			}
		}
	}
	return t
}
func (r *gmsRun) healthView(net NetStatus, i GMSInit) *StoreHealth {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.health == nil {
		return nil
	}
	t := *r.health
	t.Issues = append([]string{}, t.Issues...)
	t.Notes = append([]string{}, t.Notes...)
	if t.GoogleReloads+t.GoogleUpdates > 0 && (i.State != "complete" || !strings.HasPrefix(i.readyPair, t.Pids["com.google.android.gms"]+"|")) {
		t.GoogleReloads, t.GoogleUpdates = 0, 0
		if t.State != "error" {
			t.State = "checking"
		}
	}
	if i.State == "timeout" || (!net.OK && net.State != "checking" && net.State != "unknown" && time.Since(r.since) > 90*time.Second) {
		t.State = "error"
		t.Issues = append(t.Issues, "联网或商店初始化异常")
	} else if (!net.OK || i.State != "complete") && t.State != "error" {
		t.State = "checking"
	}
	return &t
}
func (s *Service) RecheckStore(id string) error {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil || !managed(*p) {
		return ErrInvalid
	}
	r := s.currentGMS(id)
	if r == nil || r.ctx.Err() != nil {
		return ErrInvalid
	}
	select {
	case r.recheck <- struct{}{}:
	default:
	}
	r.signal()
	return nil
}
func (s *Service) monitorStore(r *gmsRun, p store.Phone) {
	if !managed(p) {
		return
	}
	for {
		s.checkHardware(r, p)
		if r.ctx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.ctx, 15*time.Second)
		raw, e := s.run.Run(ctx, "docker", "exec", containerName(p.ID), "sh", "-c", storeProbe)
		cancel()
		if e != nil {
			raw = ""
		}
		m := s.model(p.ModelID)
		nfc := wantsNFC(m)
		r.mu.Lock()
		v := evalStore(raw, r.hardware, r.health, nfc)
		r.health = v
		if r.init.State == "complete" && (v.Pids["com.google.android.gms"] == "" || !strings.HasPrefix(r.init.readyPair, v.Pids["com.google.android.gms"]+"|")) {
			select {
			case r.verify <- struct{}{}:
			default:
			}
		}
		r.mu.Unlock()
		delay := 5 * time.Minute
		if v.Samples <= 3 || v.State == "checking" || v.googleMissingSince > 0 {
			delay = 12 * time.Second
		} else if v.State == "error" {
			delay = time.Minute
		}
		timer := time.NewTimer(delay)
		select {
		case <-r.ctx.Done():
			timer.Stop()
			return
		case <-r.recheck:
			timer.Stop()
		case <-timer.C:
		}
	}
}

type StoreValidation struct {
	Targets  []int    `json:"targets"`
	Blocked  []string `json:"blocked"`
	Warnings []string `json:"warnings"`
	Limits   []string `json:"limits"`
}

func storeProfileGate(m *Model) error {
	if m != nil && m.Validation != nil && len(m.Validation.Blocked) > 0 {
		return fmt.Errorf("%w：商店版档案校验未通过 %s", ErrBlocked, strings.Join(m.Validation.Blocked, "、"))
	}
	return nil
}
