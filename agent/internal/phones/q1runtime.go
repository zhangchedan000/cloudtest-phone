package phones

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// Output is restricted to numeric metrics, package availability and the
// configured timezone. Never return log lines, URLs or network addresses.
const runtimeProbe = `
echo sdk $(getprop ro.build.version.sdk)
echo zone $(getprop persist.sys.timezone)
echo slot $(getevent -pl 2>/dev/null | awk '/ABS_MT_SLOT/ {for(i=1;i<NF;i++)if($i=="max"){print $(i+1)+1;exit}}')
dumpsys display | awk '/mActiveSfDisplayMode=.*peakRefreshRate=/ && !p++ {split($0,s,"peakRefreshRate=");print "peak",s[2]+0} /DisplayDeviceInfo.*renderFrameRate / && !r++ {split($0,s,"renderFrameRate ");print "render",s[2]+0}'
echo disk $(stat -f -c '%b %S' /data)
`

type RuntimeReadings struct {
	SDK    int     `json:"sdk,omitempty"`
	Slots  int     `json:"slots,omitempty"`
	Peak   float64 `json:"peakHz,omitempty"`
	Render float64 `json:"renderHz,omitempty"`
	Bytes  int64   `json:"dataBytes,omitempty"`
	Zone   string  `json:"zone,omitempty"`
}

func parseReadings(raw string) RuntimeReadings {
	var a RuntimeReadings
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "sdk":
			a.SDK, _ = strconv.Atoi(f[1])
		case "zone":
			a.Zone = f[1]
		case "slot":
			a.Slots, _ = strconv.Atoi(f[1])
		case "peak":
			a.Peak, _ = strconv.ParseFloat(f[1], 64)
		case "render":
			a.Render, _ = strconv.ParseFloat(f[1], 64)
		case "disk":
			if len(f) == 3 {
				blocks, _ := strconv.ParseInt(f[1], 10, 64)
				size, _ := strconv.ParseInt(f[2], 10, 64)
				a.Bytes = blocks * size
			}
		}
	}
	return a
}

func (s *Service) explainStore(view *PhoneView, st store.State) {
	h := view.StoreHealth
	hw := view.HardwareCheck
	if h == nil || hw == nil {
		return
	}
	a := hw.Readings
	note := func(msg string) {
		h.Notes = append(h.Notes, msg)
		if h.State == "ok" {
			h.State = "notice"
		}
	}
	m := s.model(view.ModelID)
	if m != nil && !hasCapturedVersion(m, view.AndroidVersion) {
		note("跨版本档案，按实际商店版校验")
	}
	if px := st.Proxy(view.ProxyID); px != nil && px.Check != nil && px.Check.OK {
		h.Region = px.Check.Country
		h.ProxyZone = px.Check.Timezone
		if h.ProxyZone != "" && a.Zone != "" && h.ProxyZone != a.Zone {
			note("节点登记时区与系统时区不同，请核对测试地区")
		}
	}
	for i := range view.Resolved {
		f := &view.Resolved[i]
		switch f.Key {
		case "androidVersion":
			f.Applied = a.SDK == view.AndroidVersion+20
			f.Reason = fmt.Sprintf("系统实读 SDK %d", a.SDK)
			if a.SDK == 0 {
				f.Reason = "系统版本待采样"
			} else if !f.Applied {
				note("系统版本与目标不符")
			}
		case "touchPoints":
			n, _ := toInt(f.Value)
			f.Applied = n > 0 && n == a.Slots
			f.Reason = "触控槽位待采样"
			if a.Slots > 0 {
				f.Reason = fmt.Sprintf("实读 %d 个触控槽位，未测手势", a.Slots)
				if n > 0 && !f.Applied {
					note("触控槽位与目标不符")
				}
			}
		case "storageTotal":
			target := storageBytes(map[string]any{"storageTotal": f.Value}, m)
			img, err := os.Stat(s.dataImage(view.ID))
			f.Applied = target > 0 && err == nil && img.Size() == target+target*215/10000 && a.Bytes > 0 && a.Bytes >= target*95/100 && a.Bytes <= target*105/100
			f.Reason = "数据分区待核实"
			if a.Bytes > 0 {
				f.Reason = fmt.Sprintf("/data 实读 %.1f GB（已扣除系统预留）", float64(a.Bytes)/1e9)
				if !f.Applied {
					note("数据分区与配置待核对")
				}
			}
		case "refreshRate":
			n := redroidFPS(f.Value)
			f.Applied = f.Value != nil && a.Peak > float64(n)-1 && a.Peak < float64(n)+1
			f.Reason = fmt.Sprintf("启动目标 %d Hz，显示模式 %.1f Hz，当前渲染 %.1f Hz", n, a.Peak, a.Render)
			if a.Peak == 0 || a.Render == 0 {
				f.Reason = "显示模式或渲染率待采样"
			} else if !f.Applied {
				note("显示模式与启动目标不符")
			}
		case "timezone":
			if z, ok := f.Value.(string); ok && a.Zone != "" {
				f.Applied = z == a.Zone
				f.Reason = "系统时区 " + a.Zone
				if !f.Applied {
					note("配置时区尚未生效")
				}
			}
		}
	}
}

func hasCapturedVersion(m *Model, v int) bool {
	for _, a := range m.AndroidVersions {
		if a == v {
			return true
		}
	}
	return false
}

// PackageManager can resolve HOME before it can be used during a package swap.
// Check the actual HOME process and wait for a bounded, stable interval.
const storeReadyProbe = `
home=$(cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tail -1)
case "$home" in */*) home=${home%%/*};; *) home=;; esac
# 装了第二个桌面又没选默认：HOME 解析成系统的选择框（android）。这时认正在运行的那个桌面，
# 不把「没选默认桌面」当成桌面没起来（否则打开商店一直报未恢复）。设置里的 FallbackHome 不算。
if [ -z "$home" ] || [ "$home" = android ]; then
  home=
  for c in $(cmd package query-activities --brief -a android.intent.action.MAIN -c android.intent.category.HOME | tr ' ' '\n' | grep /); do
    p=${c%%/*}
    case "$p" in android|com.android.settings|*[!a-zA-Z0-9_.]*) continue;; esac
    pidof "$p" >/dev/null && { home=$p; break; }
  done
fi
case "$home" in ""|android|*[!a-zA-Z0-9_.]*) exit 1;; esac
service check activity | grep -q ': found' || exit 1
g=$(pidof com.google.android.gms)
h=$(pidof "$home")
echo "$g|$h"
`

type stableServices struct {
	last             string
	samples, changes int
}

var readyPair = regexp.MustCompile(`^[1-9][0-9]*[|][1-9][0-9]*$`)

func (s *stableServices) observe(raw string) (bool, string) {
	pair := strings.TrimSpace(raw)
	if !readyPair.MatchString(pair) {
		s.samples = 0
		if strings.HasPrefix(pair, "|") || pair == "" {
			return false, "等待 Google 服务及桌面启动"
		}
		return false, "等待桌面启动或恢复"
	}
	if pair != s.last {
		if s.last != "" {
			s.changes++
		}
		s.last = pair
		s.samples = 0
	}
	s.samples++
	return s.samples >= 3, fmt.Sprintf("Google 服务和桌面连续就绪 %d/3", s.samples)
}
