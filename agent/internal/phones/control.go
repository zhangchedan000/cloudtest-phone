package phones

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// 远程画面和操作：截一张屏、点一下、划一下、输入文字、按键。
// 都在容器里用安卓自带的 screencap / input 命令完成，宿主机不需要 ADB。

// RawRunner 执行命令并原样返回标准输出（截图是二进制 PNG，不能和报错混在一起）。
type RawRunner interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execRaw struct{}

func (execRaw) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

// ErrNotRunning 设备没开机时不能截屏或操作；ErrNotReady 容器起来了但安卓还没开机完成。
var (
	ErrNotRunning = errors.New("设备没有开机")
	ErrNotReady   = errors.New("还在开机，等开机完成再操作")
	ErrSuspended  = errors.New("设备在待机中，先「恢复」再操作")
)

// bootTracker 记住哪次开机已经完成（按容器的启动时间区分），不用每次都进容器问。
type bootTracker struct {
	mu     sync.Mutex
	booted map[string]string // 设备 ID → 已开机完成的那次容器启动时间
}

func (b *bootTracker) done(id, startedAt string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return startedAt != "" && b.booted[id] == startedAt
}

func (b *bootTracker) forget(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.booted, id)
}

func (b *bootTracker) mark(id, startedAt string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.booted == nil {
		b.booted = map[string]string{}
	}
	b.booted[id] = startedAt
}

// readyProbe 在容器里问：开机完成没有。
// 只认 getprop sys.boot_completed（读属性，不走 binder，exec 上下文里可靠）。
// 踩坑 #185：原来还要求 `service check input` 返回 found，但这些镜像的 exec 上下文里
// servicemanager 连不通，所有 service check 都返回 not found（手机其实完全正常），
// 导致管家一重启、内存里的「已开机」缓存清空后重新探针就永远过不了、手机卡在「开机中」。
// 语言切换那段框架会重启、input 短暂不在的窗口，已由 State() 里「设置 pending → starting」盖住。
const readyProbe = "getprop sys.boot_completed"

func readyOutput(out string) bool {
	return strings.TrimSpace(out) == "1"
}

// State 设备的真实状态：stopped（容器没在跑）/ starting（容器在跑，安卓还没开机完成，
// 或者开机后设置还没做完——设置语言会重启一次安卓框架）/ running。
func (s *Service) State(ctx context.Context, id string) string {
	st := s.androidState(ctx, id)
	if st == "running" {
		if set := s.settings.get(id); set != nil && set.State == "pending" {
			return "starting"
		}
	}
	return st
}

// androidState 只看安卓本身有没有就绪（不管开机后设置）。
func (s *Service) androidState(ctx context.Context, id string) string {
	info, err := s.docker.InspectContainer(ctx, containerName(id))
	if err != nil || !info.State.Running {
		return "stopped"
	}
	if info.State.Status == "paused" {
		return "suspended" // 待机：docker pause 冻住了，内存已让出来（suspend.go）
	}
	if s.boots.done(id, info.State.StartedAt) {
		return "running"
	}
	// 实测（踩坑 #15）：sys.boot_completed=1 之后安卓框架还可能重启（例如改了语言），
	// 这段时间 input 服务不在，操作会失败。这个窗口由 State() 里「设置 pending → starting」盖住；
	// 探针本身只认 sys.boot_completed=1（踩坑：exec 里 service check 永远 not found）。
	out, _ := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", readyProbe)
	if !readyOutput(out) {
		return "starting"
	}
	s.boots.mark(id, info.State.StartedAt)
	return "running"
}

// requireRunning 截屏只要容器在跑（开机画面也能看）；操作要等安卓开机完成（ready）。
func (s *Service) requireRunning(ctx context.Context, id string, ready bool) error {
	st := s.store.Snapshot()
	if _, err := st.Phone(id); err != nil {
		return err
	}
	switch s.State(ctx, id) {
	case "stopped":
		return ErrNotRunning
	case "suspended":
		return ErrSuspended // 待机中，先「恢复」再操作（冻着的容器 exec 会卡死）
	case "starting":
		if ready {
			return ErrNotReady
		}
	}
	return nil
}

// Screenshot 返回设备当前画面（PNG）。
func (s *Service) Screenshot(ctx context.Context, id string) ([]byte, error) {
	if err := s.requireRunning(ctx, id, false); err != nil {
		return nil, err
	}
	png, err := s.raw.Output(ctx, "docker", "exec", containerName(id), "screencap", "-p")
	if err != nil {
		return nil, fmt.Errorf("截屏失败：%w", err)
	}
	if len(png) < 8 || string(png[1:4]) != "PNG" {
		return nil, errors.New("截屏失败：没有拿到图片（可能还在开机）")
	}
	return png, nil
}

// ScreenshotRaw 返回设备当前画面的原始像素（screencap 不加 -p：头 12/16 字节 + 每像素 4 字节，格式见 api/thumb.go 的 rawToJPEG）。
// 给「缩小成 JPEG」的截图用（管理页卡片小图、投屏前的第一张）：省掉手机里压 PNG（实测 Q1 1080×2460：PNG 约 340ms，
// 原始约 180ms）和管家这边再解 PNG。调用方解不开就退回 Screenshot（PNG），功能不变。
func (s *Service) ScreenshotRaw(ctx context.Context, id string) ([]byte, error) {
	if err := s.requireRunning(ctx, id, false); err != nil {
		return nil, err
	}
	raw, err := s.raw.Output(ctx, "docker", "exec", containerName(id), "screencap")
	if err != nil {
		return nil, fmt.Errorf("截屏失败：%w", err)
	}
	return raw, nil
}

// InputRequest 一次操作。坐标是安卓屏幕上的像素。
type InputRequest struct {
	Kind     string `json:"kind"` // tap / swipe / text / key / rotate（rotate 由 API 直接调 Rotate）
	X        int    `json:"x"`
	Y        int    `json:"y"`
	X2       int    `json:"x2"`
	Y2       int    `json:"y2"`
	Duration int    `json:"durationMs"`
	Text     string `json:"text"`
	// Points 实时跟手（touchmove / touchup）经过的点：[离按下多少毫秒, x, y]，见 liveTouch。
	Points [][3]int `json:"points,omitempty"`
	// Human 电脑键盘打字（管理页手机窗口里直接打）：英文一个字一个字按人的节奏发，中文粘贴后把手机原来的剪贴板放回去。
	Human bool   `json:"human,omitempty"`
	Key   string `json:"key"` // back / home / recents / power / enter / delete / volume_up / volume_down / tab / up … / select_all / copy …
}

var keyCodes = map[string]string{
	"back": "KEYCODE_BACK", "home": "KEYCODE_HOME", "recents": "KEYCODE_APP_SWITCH", "power": "KEYCODE_POWER",
	"enter": "KEYCODE_ENTER", "delete": "KEYCODE_DEL", "volume_up": "KEYCODE_VOLUME_UP", "volume_down": "KEYCODE_VOLUME_DOWN",
	// 电脑键盘直接打字用（2026-11-16 用户要求）
	"forward_delete": "KEYCODE_FORWARD_DEL", "tab": "KEYCODE_TAB", "escape": "KEYCODE_ESCAPE",
	"up": "KEYCODE_DPAD_UP", "down": "KEYCODE_DPAD_DOWN", "left": "KEYCODE_DPAD_LEFT", "right": "KEYCODE_DPAD_RIGHT",
	"move_home": "KEYCODE_MOVE_HOME", "move_end": "KEYCODE_MOVE_END", "page_up": "KEYCODE_PAGE_UP", "page_down": "KEYCODE_PAGE_DOWN",
}

// keyCombos Ctrl+字母组合键（input keycombination，安卓 13 起有）。
var keyCombos = map[string]string{
	"select_all": "KEYCODE_A", "copy": "KEYCODE_C", "cut": "KEYCODE_X", "undo": "KEYCODE_Z", "redo": "KEYCODE_Y",
}

// inputArgs 把一次操作变成 `input …` 的参数；参数不对返回 ErrInvalid。
func inputArgs(req InputRequest) ([]string, error) {
	coord := func(v int) error {
		if v < 0 || v > 10000 {
			return fmt.Errorf("%w：坐标超出范围", ErrInvalid)
		}
		return nil
	}
	switch req.Kind {
	case "tap":
		if err := errors.Join(coord(req.X), coord(req.Y)); err != nil {
			return nil, err
		}
		return []string{"tap", strconv.Itoa(req.X), strconv.Itoa(req.Y)}, nil
	case "swipe":
		if err := errors.Join(coord(req.X), coord(req.Y), coord(req.X2), coord(req.Y2)); err != nil {
			return nil, err
		}
		d := req.Duration
		if d <= 0 {
			d = 300
		}
		if d > 5000 {
			d = 5000
		}
		return []string{"swipe", strconv.Itoa(req.X), strconv.Itoa(req.Y), strconv.Itoa(req.X2), strconv.Itoa(req.Y2), strconv.Itoa(d)}, nil
	case "drag":
		// 「按住再拖」：安卓 input draganddrop 会先在起点按住（长按拎起），再拖到终点——
		// 用来把 App 图标从抽屉拖到桌面、挪图标。时长要够长才拎得起来（踩坑 #184）。
		if err := errors.Join(coord(req.X), coord(req.Y), coord(req.X2), coord(req.Y2)); err != nil {
			return nil, err
		}
		d := req.Duration
		if d < 700 {
			d = 1000 // 起手按住不够久拎不起来
		}
		if d > 5000 {
			d = 5000
		}
		return []string{"draganddrop", strconv.Itoa(req.X), strconv.Itoa(req.Y), strconv.Itoa(req.X2), strconv.Itoa(req.Y2), strconv.Itoa(d)}, nil
	case "text":
		if req.Text == "" || len(req.Text) > 500 {
			return nil, fmt.Errorf("%w：文字为空或太长", ErrInvalid)
		}
		if !isPlainASCII(req.Text) {
			// Input 会先把这种文字改走剪贴板；走到这里说明调用方式不对
			return nil, fmt.Errorf("%w：安卓 input 命令只能输入英文、数字和常用符号", ErrInvalid)
		}
		// input text 把空格写成 %s；其余特殊字符交给 shell 前要整体加引号。
		return []string{"text", shellQuote(strings.ReplaceAll(req.Text, " ", "%s"))}, nil
	case "key":
		if letter, ok := keyCombos[req.Key]; ok {
			return []string{"keycombination", "KEYCODE_CTRL_LEFT", letter}, nil
		}
		code, ok := keyCodes[req.Key]
		if !ok {
			return nil, fmt.Errorf("%w：不认识的按键 %q", ErrInvalid, req.Key)
		}
		return []string{"keyevent", code}, nil
	}
	return nil, fmt.Errorf("%w：不认识的操作 %q", ErrInvalid, req.Kind)
}

// shellQuote 安卓的 input 由 sh 解释，单引号包起来最稳。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isPlainASCII 安卓 input text 能直接打的文字（英文、数字、常用符号）。
func isPlainASCII(text string) bool {
	for _, r := range text {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// Input 在设备上执行一次操作。
// 中文等 input text 打不了的文字：放进手机剪贴板再按「粘贴」（见 clipboard.go）。
func (s *Service) Input(ctx context.Context, id string, req InputRequest) error {
	// 文字优先走手机输入法（commitText，和真人按软键盘一条路，比 input text 注入更真实）——
	// 仅当这台手机已把我们的极简输入法设成默认时才走；没设默认的手机退回下面的老路（input text / 剪贴板粘贴）。
	if req.Kind == "text" && req.Text != "" && s.imeReady(ctx, id) {
		if len(req.Text) > 5000 {
			return fmt.Errorf("%w：文字太长（发送文字最多 5000 字节，长文请用「放进手机剪贴板」）", ErrInvalid)
		}
		if err := s.requireRunning(ctx, id, true); err != nil {
			return err
		}
		cmd := imeBroadcastCmd(req.Text)
		if req.Human && len([]rune(req.Text)) <= 500 { // 电脑键盘打字：一个字一个字按人的节奏发
			cmd = imeTypeScript(req.Text, rand.New(rand.NewSource(time.Now().UnixNano())))
		}
		if out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", cmd); err != nil {
			return fmt.Errorf("打字失败：%v %s", err, out)
		}
		return nil
	}
	if req.Kind == "text" && req.Text != "" && !isPlainASCII(req.Text) {
		if len(req.Text) > 5000 {
			return fmt.Errorf("%w：文字太长（发送文字最多 5000 字节，长文请用「放进手机剪贴板」）", ErrInvalid)
		}
		if req.Human {
			return s.pasteKeepClipboard(ctx, id, req.Text)
		}
		return s.SetClipboard(ctx, id, req.Text, true)
	}
	// 实时拖拽（dobox 那样鼠标跟手，踩坑 #186）：右键按下/移动/松开分别走 drag.go 的会话。
	switch req.Kind {
	case "dragstart":
		return s.dragStart(ctx, id, req.X, req.Y)
	case "dragmove":
		return s.dragMove(id, req.X, req.Y)
	case "dragend":
		return s.dragEnd(id, req.X, req.Y)
	case "touchwarm", "touchdown", "touchmove", "touchup", "touchcancel": // 左键实时跟手（踩坑 #284）
		return s.liveTouch(ctx, id, req)
	}
	if req.Kind == "text" && req.Human && req.Text != "" && len(req.Text) <= 500 && isPlainASCII(req.Text) {
		if err := s.requireRunning(ctx, id, true); err != nil {
			return err
		}
		if out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", humanTypeScript(req.Text, rand.New(rand.NewSource(time.Now().UnixNano())))); err != nil {
			return fmt.Errorf("打字失败：%v %s", err, out)
		}
		return nil
	}
	args, err := inputArgs(req)
	if err != nil {
		return err
	}
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	// 点击走手机里的虚拟触摸屏（像真手指，见 internal/touch）；没有触摸屏（老镜像、没开传感器）再用 input 命令。
	if req.Kind == "tap" && s.cfg.Sensors {
		if err := s.touchInput(ctx, id, req); err == nil {
			return nil
		}
	}
	// 滑动走注入小程序：像真手指（FINGER、压力/面积抖动、人手曲线、来源设备号顶成 fts_ts），和点击对齐，
	// 又因为是框架注入、不碰 #181 谷歌桌面误判长按的坑（swipeinject.go）。跑不起来（老镜像/个别版本）退回下面的 input swipe。
	if req.Kind == "swipe" && s.cfg.Sensors {
		if err := s.swipeInject(ctx, id, req); err == nil {
			return nil
		}
	}
	cmd := "input " + strings.Join(args, " ")
	if out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", cmd); err != nil {
		return fmt.Errorf("操作失败：%v %s", err, out)
	}
	return nil
}

// Logs 最近的安卓日志（logcat），排查开不了机、App 闪退用。level：V/D/I/W/E，默认 W 只看警告和错误。
func (s *Service) Logs(ctx context.Context, id string, lines int, level string) (string, error) {
	if err := s.requireRunning(ctx, id, false); err != nil {
		return "", err
	}
	if lines <= 0 || lines > 2000 {
		lines = 300
	}
	switch level {
	case "V", "D", "I", "W", "E":
	default:
		level = "W"
	}
	out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "logcat", "-d", "-t", strconv.Itoa(lines), "*:"+level)
	if err != nil {
		return "", fmt.Errorf("读日志失败：%v %s", err, out)
	}
	return out, nil
}

// humanTypeScript 一个字一个字打，字与字之间隔 70~220 毫秒（空格后、标点后再多停一下），像人打字的节奏。
// 安卓 12 起 input 是 cmd input 的壳，单次只要十几毫秒，节奏由 sleep 决定。
// 以前整串一次 input text，几毫秒打完几十个字，统计打字节奏的 App 一看就不是人（踩坑 #62）。
func humanTypeScript(text string, r *rand.Rand) string {
	var b strings.Builder
	for i, ch := range text {
		if i > 0 {
			ms := 70 + r.Intn(150)
			if strings.ContainsRune(" ,.;:!?", rune(text[i-1])) {
				ms += 60 + r.Intn(160)
			}
			fmt.Fprintf(&b, "sleep 0.%03d; ", ms)
		}
		if ch == ' ' {
			b.WriteString("input keyevent KEYCODE_SPACE; ")
		} else {
			b.WriteString("input text " + shellQuote(string(ch)) + "; ")
		}
	}
	return strings.TrimSuffix(b.String(), "; ")
}

// 原生 AOSP 键盘（com.android.inputmethod.latin）：每台手机镜像里本来就有、本来就是默认输入法，
// App 查「当前默认输入法」只会看到这个真·系统键盘，不留自定义输入法的痕迹（旧的 PpIme 空壳已删）。
// 我们把一个「隐蔽喂字接收器」烤进它的 dex 里（见 host/build-ime-image.sh）：开机时 LatinIME 在
// onCreate 里动态 registerReceiver（动态注册，不进 manifest、PackageManager 枚举组件时看不到），
// 收到广播就用输入法框架的 commitText / sendKeyEvent 把文字喂进当前输入框，和真人按软键盘同一条路
// （editor-facing 的 InputConnection），比 adb `input text` 注入更真实。
const (
	imePkg        = "com.android.inputmethod.latin"
	imeActionText = imePkg + ".SYNC"      // 喂字广播动作（接收器读 --es b64 解 base64 后 commitText）
	imeID         = imePkg + "/.LatinIME" // 输入法组件名（ime enable/set 要用这个）
)

// imeReadyEntry 「这台手机默认输入法是不是我们的」缓存项（带过期时间，省得每次打字都进手机问一遍）。
type imeReadyEntry struct {
	ok  bool
	exp time.Time
}

// imeReady 这台手机当前默认输入法是不是原生键盘（带我们的喂字接收器）——是才能用 commitText 提交文字，
// 不是就退回老路（input text / 剪贴板粘贴）。结果缓存：是缓存 60 秒，不是缓存 15 秒（设完默认能较快生效）。
func (s *Service) imeReady(ctx context.Context, id string) bool {
	if v, ok := s.imeDefault.Load(id); ok {
		if e := v.(imeReadyEntry); time.Now().Before(e.exp) {
			return e.ok
		}
	}
	out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "settings", "get", "secure", "default_input_method")
	ok := err == nil && strings.HasPrefix(strings.TrimSpace(out), imePkg+"/")
	ttl := 15 * time.Second
	if ok {
		ttl = 60 * time.Second
	}
	s.imeDefault.Store(id, imeReadyEntry{ok: ok, exp: time.Now().Add(ttl)})
	return ok
}

// ensureDefaultIME 开机后确保默认输入法是原生键盘（带我们烤进去的隐蔽喂字接收器），
// 之后电脑键盘打的字就走 commitText（见 Input）。幂等、尽力而为、且不越界：
//   - 已经是原生键盘（全新镜像出厂就是）：只刷新缓存，不动系统；
//   - 当前没设默认（空/null/none）：enable + set 成原生键盘；
//   - 当前默认是别的输入法（例如还没重建、留着旧 PpIme 的老机器）：不去抢，保持原样——
//     打字自动退回 input text / 剪贴板兜底（imeReady 认不出就不走 SYNC 广播），免得把老机器打字弄坏。
func (s *Service) ensureDefaultIME(ctx context.Context, id string) {
	name := containerName(id)
	// 原生键盘是系统应用，正常都在；拿不到包列表或真没有就跳过。
	if pkgs, err := s.run.Run(ctx, "docker", "exec", name, "pm", "list", "packages", imePkg); err != nil || !strings.Contains(pkgs, "package:"+imePkg) {
		return
	}
	cur, _ := s.run.Run(ctx, "docker", "exec", name, "settings", "get", "secure", "default_input_method")
	cur = strings.TrimSpace(cur)
	switch {
	case strings.HasPrefix(cur, imePkg+"/"):
		s.imeDefault.Store(id, imeReadyEntry{ok: true, exp: time.Now().Add(60 * time.Second)})
		return
	case cur == "" || cur == "null" || cur == "none":
		// 没设默认：设成原生键盘
	default:
		return // 当前是别的输入法（老机器），不抢
	}
	_, _ = s.run.Run(ctx, "docker", "exec", name, "ime", "enable", imeID)
	if _, err := s.run.Run(ctx, "docker", "exec", name, "ime", "set", imeID); err == nil {
		s.imeDefault.Store(id, imeReadyEntry{ok: true, exp: time.Now().Add(60 * time.Second)})
	}
}

// imeBroadcastCmd 一条广播：把整段文字（UTF-8 转 base64，避开 am 的空格/utf-8 坑）交给键盘里的接收器一次提交。
// 中文整串一次提交，正好像选词把一个词一次上屏；英文长串（粘贴式）也一次提交。
func imeBroadcastCmd(text string) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	return "am broadcast -a " + imeActionText + " --es b64 " + shellQuote(b64)
}

// imeTypeScript 一个字一个字广播给输入法 commitText，节奏和 humanTypeScript 一样（70~220 毫秒，
// 空格/标点后再多停一下），像人打字（踩坑 #62：整串一次上屏，统计打字节奏的 App 一看就不是人）。
func imeTypeScript(text string, r *rand.Rand) string {
	var b strings.Builder
	runes := []rune(text)
	for i, ch := range runes {
		if i > 0 {
			ms := 70 + r.Intn(150)
			if strings.ContainsRune(" ,.;:!?", runes[i-1]) {
				ms += 60 + r.Intn(160)
			}
			fmt.Fprintf(&b, "sleep 0.%03d; ", ms)
		}
		b.WriteString(imeBroadcastCmd(string(ch)) + "; ")
	}
	return strings.TrimSuffix(b.String(), "; ")
}
