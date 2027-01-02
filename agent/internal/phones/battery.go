package phones

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/sensors"
)

// 电池漂移 + 自动充放电循环：真机电池一直在变，固定一个值反而是差异项。
// 开机时按机型档案的随机值播种（applyBattery），之后后台每隔几分钟推一下：
//   - 没插电（放电）：电量慢慢往下掉，掉到这台自己的「阈值」（每台不同，15~35%）就自动插上电；
//   - 插着电（充电）：电量慢慢往上爬，爬到满（100%）就自动拔线，重新开始放电，下一轮换个阈值。
// 这样每台手机自己循环，永远不会一直显示「没电」，又像真人白天用、晚上插着充的节奏。
// dumpsys battery set 会把电池冻在设定值（包括插口状态），所以要靠这个循环持续更新。

const batteryFile = "battery" // phones/<id>/battery：电池连续性缓存

type batteryState struct {
	Level    int    // 电量 %
	TempDeci int    // 温度，0.1℃
	Charging string // 当前显示的插口：ac / usb / none（由循环自动切换）
	LowAt    int    // 放电掉到这个电量就自动开始充电（每轮随机，让各台不同步）
}

// nextLowAt 下一轮「掉到多少就插电」的阈值，每台/每轮随机，避免所有手机同时充电。
func nextLowAt() int { return randInt(15, 35) }

// seedBattery 开机后记下这台的起始电池状态（之后由漂移循环接着走）。
func (s *Service) seedBattery(id string, b batteryState) {
	if b.LowAt <= 0 {
		b.LowAt = nextLowAt()
	}
	s.batt.put(id, b)
}

// driftBattery 把一台运行中手机的电池推一小步并写进容器。没在运行就清掉状态。
func (s *Service) driftBattery(ctx context.Context, id string) {
	if s.State(ctx, id) != "running" {
		s.batt.drop(id)
		return
	}
	cur := s.batt.get(id)
	if cur == nil {
		// 没有内存状态：要么这台没电池字段，要么 agent 刚重启丢了状态。
		// 后者要自愈——按档案（或存盘）重新播种并应用一次。applyBattery 会接着上次的相位
		// （掉到阈值的会在这里就翻成「充电」），顺手存一次盘，这样重启后一个周期内就能看出回血，
		// 不用等到下一轮才写盘（agent 重启不会重跑开机设置）。
		if v := s.batteryValues(id); len(v) > 0 {
			s.applyBattery(ctx, id, containerName(id), v)
			if b := s.batt.get(id); b != nil {
				s.persistBattery(id, *b)
			}
		}
		return
	}
	next := *cur
	if next.LowAt <= 0 {
		next.LowAt = nextLowAt()
	}
	charging := next.Charging == "ac" || next.Charging == "usb"
	if charging {
		next.Level += randInt(1, 3) // 充电：慢慢往上爬
		if next.Level >= 100 {
			next.Level = 100
			next.Charging = "none"   // 充满自动拔线，开始放电
			next.LowAt = nextLowAt() // 下一轮换个阈值再充
		}
	} else {
		next.Level -= randInt(0, 1) // 放电：慢慢往下掉
		if next.Level <= next.LowAt {
			next.Charging = pick([]string{"ac", "usb"}) // 掉到阈值自动插上电
		}
		if next.Level < 2 {
			next.Level = 2 // 保险底线：正常循环到不了这儿（阈值前就充了）
		}
	}
	next.TempDeci += randInt(-3, 3) // ±0.3℃ 抖动
	if charging {
		next.TempDeci += randInt(0, 2) // 充电时略偏热一点点
	}
	if next.TempDeci < 230 {
		next.TempDeci = 230
	}
	if next.TempDeci > 430 {
		next.TempDeci = 430
	}
	name := containerName(id)
	if ok, err := s.pushVirtualBattery(ctx, id, name, next); ok {
		if err != nil {
			log.Printf("设备 %s 电池同步失败 %v", id, err)
			return
		}
		s.batt.put(id, next)
		s.persistBattery(id, next)
		return
	}
	// 插口状态变了（自动插上/拔下）要同步给 dumpsys，否则会「电量在涨但 status 还是放电中」自相矛盾。
	if next.Charging != cur.Charging {
		s.setPlug(ctx, name, next.Charging)
	}
	_, _ = s.run.Run(ctx, "docker", "exec", name, "dumpsys", "battery", "set", "level", strconv.Itoa(next.Level))
	_, _ = s.run.Run(ctx, "docker", "exec", name, "dumpsys", "battery", "set", "temp", strconv.Itoa(next.TempDeci))
	s.syncBatteryFiles(ctx, name, next)
	s.batt.put(id, next)
	s.persistBattery(id, next) // 存盘：关机/休眠再开时从这儿接着走，电池不「跳回出厂值」（看着一直在用，踩坑 #178）
}

// setPlug 把插口状态（ac/usb/none）和对应的 status 一起设给 dumpsys，保持自洽
// （真机充电 status=2 充电中，拔了 status=3 放电中）。
func (s *Service) setPlug(ctx context.Context, name, charging string) {
	set := func(args ...string) {
		full := append([]string{"exec", name, "dumpsys", "battery"}, args...)
		_, _ = s.run.Run(ctx, "docker", full...)
	}
	switch charging {
	case "ac":
		set("set", "ac", "1")
		set("set", "usb", "0")
		set("set", "status", "2")
	case "usb":
		set("set", "usb", "1")
		set("set", "ac", "0")
		set("set", "status", "2")
	default:
		set("unplug")
		set("set", "status", "3")
	}
}

// persistBattery 把电池状态存进 phones/<id>/battery（level temp charging 时间戳 阈值）。
// 只是个连续性缓存，丢了就按档案重播。
func (s *Service) persistBattery(id string, b batteryState) {
	line := fmt.Sprintf("%d %d %s %d %d", b.Level, b.TempDeci, b.Charging, s.now().Unix(), b.LowAt)
	_ = os.WriteFile(filepath.Join(s.phoneDir(id), batteryFile), []byte(line), 0o644)
}

// readBattery 读存盘的电池状态。格式：level temp charging timestamp [lowAt]（老格式没有 lowAt 也能读）。
func (s *Service) readBattery(id string) (b batteryState, savedAt int64, ok bool) {
	data, err := os.ReadFile(filepath.Join(s.phoneDir(id), batteryFile))
	if err != nil {
		return batteryState{}, 0, false
	}
	f := strings.Fields(string(data))
	if len(f) < 4 {
		return batteryState{}, 0, false
	}
	b.Level, _ = strconv.Atoi(f[0])
	b.TempDeci, _ = strconv.Atoi(f[1])
	b.Charging = f[2]
	savedAt, _ = strconv.ParseInt(f[3], 10, 64)
	if len(f) >= 5 {
		b.LowAt, _ = strconv.Atoi(f[4])
	}
	if b.Level <= 0 || savedAt <= 0 {
		return batteryState{}, 0, false
	}
	return b, savedAt, true
}

// continuedBattery 这台存过电池就接着上次的相位走：按「离线多久」推算现在该是多少电量
// （放电慢慢掉、充电慢慢满），再把充电相位和阈值一起带回来，让休眠/关机再开时电量看着连续。
// 没存过返回 ok=false，调用方改用档案起始值。
func (s *Service) continuedBattery(id string) (b batteryState, ok bool) {
	saved, savedAt, ok := s.readBattery(id)
	if !ok {
		return batteryState{}, false
	}
	hours := s.now().Sub(time.Unix(savedAt, 0)).Hours()
	if hours < 0 {
		hours = 0
	}
	lv := saved.Level
	switch saved.Charging {
	case "ac", "usb":
		lv += int(hours * 12) // 插着：慢慢充满（和在线速率大致相当）
	default:
		lv -= int(hours * 4) // 没插：慢慢掉
	}
	if saved.LowAt <= 0 {
		saved.LowAt = nextLowAt()
	}
	// 推算期间要是跨过了循环的边界，顺手把相位也翻过来，别出现「插着却是 2% / 拔着却 100% 不动」。
	if lv >= 100 {
		lv = 100
		saved.Charging, saved.LowAt = "none", nextLowAt()
	}
	if lv <= saved.LowAt && saved.Charging == "none" {
		lv = saved.LowAt
		saved.Charging = pick([]string{"ac", "usb"})
	}
	if lv < 2 {
		lv = 2
	}
	saved.Level = lv
	return saved, true
}

// syncBatteryFiles 电池 sysfs（小助手开机前造的，踩坑 #78）跟着改，App 直接读文件和读系统接口一致。老手机没有这个目录就跳过。
func (s *Service) syncBatteryFiles(ctx context.Context, name string, b batteryState) {
	cmd := fmt.Sprintf("d=/sys/class/power_supply/battery; [ -f $d/capacity ] && echo %d > $d/capacity && echo %d > $d/temp && echo %s > $d/status",
		b.Level, b.TempDeci, sensors.BatteryStatus(b.Level, b.Charging))
	_, _ = s.run.Run(ctx, "docker", "exec", name, "sh", "-c", cmd)
}

// batterySeed 机型档案里的起始电量和温度（0.1℃）；没填用 50% / 35℃，电量至少 1（0 且没插电安卓会马上关机，踩坑 #47）。
func batterySeed(v map[string]any) (level, tempDeci int) {
	level, tempDeci = 50, 350
	if lv, ok := toInt(v["batteryLevel"]); ok && lv >= 0 && lv <= 100 {
		level = lv
	}
	if t, ok := toFloat(v["batteryTemp"]); ok && t > -50 && t < 150 {
		tempDeci = int(t * 10)
	}
	if level < 1 {
		level = 1
	}
	return level, tempDeci
}

// batteryValues 从档案里取这台手机的电池字段值（agent 重启后重新播种用）。
func (s *Service) batteryValues(id string) map[string]any {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil {
		return nil
	}
	v := map[string]any{}
	for _, r := range s.resolve(*p, st) {
		if f, ok := s.cat.Field(r.Key); ok && f.Sink.Kind == "battery" && r.Value != nil {
			v[r.Key] = r.Value
		}
	}
	return v
}

// SampleBattery 把所有有电池状态的手机各推一步。
func (s *Service) SampleBattery(ctx context.Context) {
	for _, p := range s.store.Snapshot().Phones {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		s.driftBattery(c, p.ID)
		cancel()
	}
}

// RunBatteryDrift 一直漂移，直到 ctx 结束。
func (s *Service) RunBatteryDrift(ctx context.Context, every time.Duration) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
			s.SampleBattery(ctx)
		}
	}
}

func (s *Service) pushVirtualBattery(ctx context.Context, id, name string, b batteryState) (bool, error) {
	if s.store == nil {
		return false, nil
	}
	st := s.store.Snapshot()
	p, e := st.Phone(id)
	if e != nil || !virtualPower(*p) {
		return false, nil
	}
	spec := sensors.Battery{Level: b.Level, TempDeci: b.TempDeci, Charging: b.Charging, Private: true, Tech: "Li-ion"}
	spec.Health = healthValue(s.resolvedValues(*p, st)["batteryHealth"])
	configurePower(s.model(p.ModelID), &spec, filepath.Join(s.phoneDir(id), "q1-power"))
	if err := sensors.WriteSupply(filepath.Join(s.phoneDir(id), "q1-power"), spec); err != nil {
		return true, err
	}

	if err := syncZones(filepath.Join(s.phoneDir(id), "q1-power"), spec.TempDeci); err != nil {
		return true, err
	}
	return true, writePowerRecord(filepath.Join(s.phoneDir(id), "q1-power"), spec)
}
func healthValue(v any) int {
	switch fmt.Sprint(v) {
	case "overheat":
		return 3
	case "cold":
		return 7
	}
	return 2
}

// The record is read through a read-only vendor config bind. Keep the inode
// and record length fixed, so a running HAL observes the next sample.
func writePowerRecord(dir string, b sensors.Battery) error {
	design := b.DesignUAh
	if design == 0 {
		design = 5000000
	}
	plug := map[string]int{"ac": 1, "usb": 2}[b.Charging]
	health := b.Health
	if health == 0 {
		health = 2
	}
	line := fmt.Sprintf("%03d %+06d %d %08d %04d %+09d %d\n", b.Level, b.TempDeci, plug, design, 3500+9*b.Level, sensors.BatteryMicroamps(b.Level, b.Charging), health)
	if b.Private {
		line = fmt.Sprintf("%s %+09d %03d %06d\n", line[:len(line)-1], b.Average, b.SoH, b.Cycles)
	}
	f, err := os.OpenFile(filepath.Join(dir, "health.conf"), os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0644); err != nil {
		return err
	}
	_, err = f.WriteAt([]byte(line), 0)
	return err
}
func (s *Service) preparePower(dir string, b sensors.Battery) ([]string, error) {
	if s.cfg.Tools == nil {
		return nil, fmt.Errorf("缺少电池服务")
	}
	binary, err := fs.ReadFile(s.cfg.Tools, "q1-health")
	if err != nil {
		return nil, err
	}
	if err := writePowerRecord(dir, b); err != nil {
		return nil, err
	}
	exe := filepath.Join(dir, "q1-health")
	if err := os.WriteFile(exe, binary, 0755); err != nil {
		return nil, err
	}
	if err := os.Chmod(exe, 0755); err != nil {
		return nil, err
	}
	return []string{
		exe + ":/vendor/bin/hw/android.hardware.health-service.example:ro",
		filepath.Join(dir, "health.conf") + ":/vendor/etc/q1_health.conf:ro",
	}, nil
}
