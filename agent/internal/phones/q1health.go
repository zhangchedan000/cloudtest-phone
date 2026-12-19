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
	GoogleRestarts     int               `json:"googleRestarts"`
	HomeFreezes        int               `json:"homeFreezes"`
	State              string            `json:"state"`
	Checked            int64             `json:"checkedAt"`
	Samples            int               `json:"samples"`
	Pids               map[string]string `json:"pids"`
	Crash              int               `json:"crashes"`
	ANR                int               `json:"anr"`
	Fatal              int               `json:"fatal"`
	Restarts           int               `json:"restarts"`
	Issues             []string          `json:"issues,omitempty"`
	Notes              []string          `json:"notes,omitempty"`
	Media              string            `json:"media"`
	Audio              string            `json:"audio"`
	GPU                string            `json:"gpu"`
}

const storeProbe = `echo "boot $(getprop sys.boot_completed)"
for p in system_server surfaceflinger audioserver cameraserver com.android.phone com.android.nfc com.android.bluetooth; do
 echo "pid $p $(pidof $p)"
done
if test -c /dev/mali0 || test -c /dev/dri/renderD128; then echo gpu; fi
service check media.audio_flinger | grep -q ': found' && echo audio
service list | grep -Eq 'media.codec|media.player|media.extractor' && echo media
logcat -b events -d -v brief -t 2400 2>/dev/null | awk '/\/am_crash *\(/{c++}/\/am_anr *\(/{a++} END{print "events",NR,c+0,a+0}'
logcat -b crash -d -v brief -t 800 2>/dev/null | awk '/FATAL EXCEPTION|Fatal signal/{f++} END{print "fatal",f+0}'
echo google $(pidof com.google.android.gms)
logcat -d -b events -v brief -t 2400 2>/dev/null | awk '/am_proc_died.*[0-9],com[.]google[.]android[.]gms,/ {n++} END{print "gdied",n+0}'
logcat -d -b system -v brief -t 1500 2>/dev/null | awk '/Package com[.]android[.]launcher3 is currently frozen/ {n++} END{print "homefreeze",n+0}'
echo end`

func evalStore(raw string, h *HardwareCheck, prev *StoreHealth, nfc bool) *StoreHealth {
	t := &StoreHealth{State: "ok", Checked: time.Now().Unix(), Samples: 1, Pids: map[string]string{}, GPU: "待确认", Audio: "待确认", Media: "待确认"}
	if prev != nil {
		t.Samples += prev.Samples
		t.Restarts = prev.Restarts
		t.GoogleRestarts = prev.GoogleRestarts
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
			if len(f) == 4 {
				events = f[1] != "0"
				t.Crash, _ = strconv.Atoi(f[2])
				t.ANR, _ = strconv.Atoi(f[3])
			}
		case "fatal":
			if len(f) == 2 {
				t.Fatal, _ = strconv.Atoi(f[1])
			}
		}
	}
	if prev != nil && prev.Pids["com.google.android.gms"] != "" && t.Pids["com.google.android.gms"] != "" && prev.Pids["com.google.android.gms"] != t.Pids["com.google.android.gms"] {
		t.GoogleRestarts = max(t.GoogleRestarts, prev.GoogleRestarts+1)
	}
	const pending = "Google 服务未运行，等待启动或更新后恢复"
	if t.Pids["com.google.android.gms"] == "" {
		t.googleMissingSince = t.Checked
		if prev != nil && prev.googleMissingSince > 0 {
			t.googleMissingSince = prev.googleMissingSince
		}
		t.Issues = append(t.Issues, pending)
	} else if t.GoogleRestarts > 0 {
		t.Notes = append(t.Notes, "曾观察到 Google 服务进程退出，当前进程在运行")
	}
	if t.HomeFreezes > 0 {
		t.Notes = append(t.Notes, "日志中出现过桌面包临时冻结")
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
	if t.Crash+t.ANR+t.Fatal > 0 {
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
		nfc := false
		if m != nil {
			_, nfc = parseFeatureList(m.Features)["android.hardware.nfc"]
		}
		r.mu.Lock()
		v := evalStore(raw, r.hardware, r.health, nfc)
		r.health = v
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
