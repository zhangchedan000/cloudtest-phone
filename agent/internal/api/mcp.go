package api

// AI 控制入口（MCP，2026-12-04 用户要求「让 AI 调用然后控制」）。
//
// MCP（Model Context Protocol）是 AI 工具通用的接法：Claude、ChatGPT 等云端 AI 和本地 AI 工具填上地址就能用。
// 这里实现最简单的「Streamable HTTP」形式：POST /mcp，一个 JSON-RPC 请求进、一个 JSON 回复出（不用 SSE）。
//
// 安全：
//   - 只认口令：请求头 Authorization: Bearer <口令>，或把口令放在地址里 /mcp/<口令>（有的云端 AI 不能自定义请求头）。
//     可用口令 = AI 专用口令（PP_AI_TOKEN）或管理口令（PP_TOKEN）。两个都没设就整个关掉。
//   - 能做的事只有下面这些工具：看手机、开关机、截图、读屏幕元素、点击/滑动/打字/按键、列出/打开 App。
//     删除、重置、改代理、备份恢复、升级等一律没有——AI 口令泄露了也只能「操作手机」。
//   - 口令错太多次（同一来源 10 分钟 20 次）先拒绝一阵；同时最多 8 个操作在跑。
//   - 每一步都记到 数据目录/ai-actions.log（时间、来源、工具、参数、结果）。
//
// 坐标：AI 看到的截图是缩小过的（宽 ≤ 720），点击 / 滑动 / 屏幕元素里的坐标都用「截图上的坐标」，
// 管家自己换算回手机真实像素（换算倍数按这台手机最近一次截图 / 读屏时的分辨率）。

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/phones"
)

const (
	mcpImageWidth  = 720 // 给 AI 的截图最大宽度
	mcpMaxInflight = 8
	mcpLogMax      = 5 << 20 // 操作日志超过 5MB 换新文件（留一份 .1）
)

var mcpProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// mcpState MCP 用的运行时状态（放在 Server 上，懒初始化）。
type mcpState struct {
	once     sync.Once
	inflight chan struct{}
	scaleMu  sync.Mutex
	scale    map[string]int // 手机 id -> 截图缩小倍数（AI 坐标 × 倍数 = 手机像素）
	failMu   sync.Mutex
	fails    map[string][]time.Time // 来源 -> 最近口令错误的时间
	logMu    sync.Mutex
}

func (m *mcpState) init() {
	m.once.Do(func() {
		m.inflight = make(chan struct{}, mcpMaxInflight)
		m.scale = map[string]int{}
		m.fails = map[string][]time.Time{}
	})
}

// SetAIToken 设置环境变量里的 AI 专用口令（main 启动时调）；它只作为「迁移成默认钥匙」的来源，鉴权走 keys。
func (s *Server) SetAIToken(t string) {
	s.aiMu.Lock()
	s.aiToken = strings.TrimSpace(t)
	s.aiMu.Unlock()
}

// aiOffNow AI 控制是不是被管理页关掉了。
func (s *Server) aiOffNow() bool {
	s.aiMu.RLock()
	defer s.aiMu.RUnlock()
	return s.aiOff
}

// aiConfigured 有没有可用的 /mcp 入口：有钥匙，或设了管理口令（管理口令也能连 /mcp）。
func (s *Server) aiConfigured() bool {
	s.aiMu.RLock()
	defer s.aiMu.RUnlock()
	return len(s.aiKeys) > 0 || s.token != ""
}

// mcpToolCategory 每个工具属于哪一类动作（按钥匙权限放行）；不在表里的（wait）谁都能用。
var mcpToolCategory = map[string]string{
	"list_phones": actView, "screenshot": actView, "ui_elements": actView, "list_apps": actView,
	"tap": actControl, "long_press": actControl, "swipe": actControl, "type_text": actControl, "press_key": actControl, "launch_app": actControl,
	"phone_start": actPower, "phone_stop": actPower,
}

// touchKey 记一把钥匙的「最近使用」时间；节流落盘（最多每分钟写一次），别每次操作都重写设置文件。
func (s *Server) touchKey(id string) {
	if id == "" {
		return // 管理口令，不是列表里的钥匙
	}
	now := time.Now()
	s.aiMu.Lock()
	found, first := false, false
	for i := range s.aiKeys {
		if s.aiKeys[i].ID == id {
			first = s.aiKeys[i].LastUsed == "" // 第一次用：马上落盘（「接入说明」靠它换新钥匙，重启也不能丢）
			s.aiKeys[i].LastUsed = now.Format(time.RFC3339)
			found = true
			break
		}
	}
	save := found && (first || now.Sub(s.aiLastUsedSaved) > time.Minute)
	if save {
		s.aiLastUsedSaved = now
	}
	s.aiMu.Unlock()
	if save {
		_ = s.saveAISettings()
	}
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcErr         `json:"error,omitempty"`
}

// clientIP 来源地址：经本机反代 / 隧道进来的（127.0.0.1）才信 X-Real-IP。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if x := strings.TrimSpace(r.Header.Get("X-Real-IP")); x != "" {
			return x
		}
	}
	return host
}

// mcpAuth 校验口令并找出是哪把钥匙。
// status："ok" 放行 / "bad" 口令不对 / "disabled" 停用 / "expired" 过期（后两种说明口令本身对，是真主人）。
// 管理口令（PP_TOKEN）算一把全权虚拟钥匙「管理口令」（ID 为空，不在列表里）。
func (s *Server) mcpAuth(got string) (aiKey, string) {
	if got == "" {
		return aiKey{}, "bad"
	}
	if s.token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1 {
		return aiKey{Name: "管理口令", Actions: allActionList()}, "ok"
	}
	s.aiMu.RLock()
	defer s.aiMu.RUnlock()
	for i := range s.aiKeys {
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.aiKeys[i].Secret)) == 1 {
			k := s.aiKeys[i]
			switch {
			case k.Disabled:
				return k, "disabled"
			case k.expired():
				return k, "expired"
			default:
				return k, "ok"
			}
		}
	}
	return aiKey{}, "bad"
}

func (s *Server) mcpTooManyFails(ip string) bool {
	s.mcp.failMu.Lock()
	defer s.mcp.failMu.Unlock()
	cut := time.Now().Add(-10 * time.Minute)
	l := s.mcp.fails[ip][:0]
	for _, t := range s.mcp.fails[ip] {
		if t.After(cut) {
			l = append(l, t)
		}
	}
	if len(l) == 0 {
		delete(s.mcp.fails, ip) // 没错过的 IP 不留记录，防内存被刷大
		return false
	}
	s.mcp.fails[ip] = l
	return len(l) >= 20
}

func (s *Server) mcpFail(ip string) {
	s.mcp.failMu.Lock()
	defer s.mcp.failMu.Unlock()
	s.mcp.fails[ip] = append(s.mcp.fails[ip], time.Now())
	if len(s.mcp.fails) > 10000 { // 防被刷爆内存：先删 10 分钟前的旧记录，还多才整个清空
		cut := time.Now().Add(-10 * time.Minute)
		for k, l := range s.mcp.fails {
			if len(l) == 0 || !l[len(l)-1].After(cut) {
				delete(s.mcp.fails, k)
			}
		}
		if len(s.mcp.fails) > 10000 {
			s.mcp.fails = map[string][]time.Time{}
		}
	}
}

// mcpHandler POST /mcp 或 /mcp/{token}。
func (s *Server) mcpHandler(w http.ResponseWriter, r *http.Request) {
	s.mcp.init()
	w.Header().Set("Cache-Control", "no-store")
	if !s.aiConfigured() {
		writeErr(w, http.StatusNotFound, "AI 接口没开（还没有钥匙）")
		return
	}
	if s.aiOffNow() {
		writeErr(w, http.StatusForbidden, "AI 控制已在管理页关掉")
		return
	}
	ip := clientIP(r)
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if p := r.PathValue("token"); p != "" {
		got = p
	}
	k, status := s.mcpAuth(got)
	// 被锁的 IP：口令对（哪怕过期/停用）照样放行。Claude 云端连接器是很多人共用出口 IP，别人乱试不能把真主人也锁在外面；
	// 锁住时错的口令直接拒、不再计数（钥匙是 128 位随机数，靠猜猜不中）。
	if s.mcpTooManyFails(ip) && status == "bad" {
		writeErr(w, http.StatusTooManyRequests, "口令错误太多次，稍后再试")
		return
	}
	if status != "ok" {
		if status == "bad" {
			if got != "" { // 没带口令不算猜错（管理页测外网通不通就是不带口令来敲门）
				s.mcpFail(ip)
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="prism-phone"`)
			writeErr(w, http.StatusUnauthorized, "口令不对")
			return
		}
		// 口令本身对，但这把钥匙被停用 / 过期：不计失败、不锁，明确说原因
		msg := "这把钥匙已停用"
		if status == "expired" {
			msg = "这把钥匙已过期，到管理页续期后再用"
		}
		writeErr(w, http.StatusForbidden, msg)
		return
	}
	if r.Method == http.MethodGet {
		// 不提供服务端主动推送（SSE）
		w.Header().Set("Allow", "POST")
		writeErr(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusOK) // 结束会话：无状态，直接成功
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求太大或读不出来")
		return
	}
	trim := strings.TrimSpace(string(body))
	if strings.HasPrefix(trim, "[") { // 老版本协议的批量请求
		var reqs []rpcReq
		if err := json.Unmarshal(body, &reqs); err != nil {
			writeJSON(w, http.StatusOK, rpcResp{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcErr{-32700, "JSON 解析失败"}})
			return
		}
		var out []rpcResp
		for _, q := range reqs {
			if resp, ok := s.mcpDispatch(r.Context(), ip, k, q); ok {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	var q rpcReq
	if err := json.Unmarshal(body, &q); err != nil {
		writeJSON(w, http.StatusOK, rpcResp{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcErr{-32700, "JSON 解析失败"}})
		return
	}
	resp, ok := s.mcpDispatch(r.Context(), ip, k, q)
	if !ok {
		w.WriteHeader(http.StatusAccepted) // 通知类消息没有回复
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// mcpDispatch 处理一条 JSON-RPC；第二个返回值 false = 是通知、不用回复。k 是这次用的钥匙（按它校验权限、记日志）。
func (s *Server) mcpDispatch(ctx context.Context, ip string, k aiKey, q rpcReq) (rpcResp, bool) {
	if len(q.ID) == 0 || string(q.ID) == "null" {
		return rpcResp{}, false // 通知（notifications/initialized 等）
	}
	resp := rpcResp{JSONRPC: "2.0", ID: q.ID}
	switch q.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(q.Params, &p)
		ver := mcpProtocolVersions[0]
		for _, v := range mcpProtocolVersions {
			if v == p.ProtocolVersion {
				ver = v
			}
		}
		resp.Result = map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "prism-phone", "title": "云测机", "version": s.version},
			"instructions":    mcpInstructions,
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": mcpTools}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(q.Params, &p); err != nil {
			resp.Error = &rpcErr{-32602, "参数不对"}
			break
		}
		select {
		case s.mcp.inflight <- struct{}{}:
		default:
			resp.Result = toolErr("同时进行的操作太多了，稍后再试")
			return resp, true
		}
		start := time.Now()
		res, err := s.mcpCall(ctx, k, p.Name, p.Arguments)
		<-s.mcp.inflight
		s.touchKey(k.ID)
		s.mcpAudit(ip, k, p.Name, p.Arguments, err, time.Since(start))
		if err != nil {
			resp.Result = toolErr(err.Error())
		} else {
			resp.Result = res
		}
	case "resources/list":
		resp.Result = map[string]any{"resources": []any{}}
	case "prompts/list":
		resp.Result = map[string]any{"prompts": []any{}}
	default:
		resp.Error = &rpcErr{-32601, "不支持的方法：" + q.Method}
	}
	return resp, true
}

const mcpInstructions = `云测机（安卓云手机）控制。工具很多，但这把钥匙能用哪些由主人在管理页设定，没给的会返回「没有某某权限」，遇到就告诉用户去管理页开。一般步骤：list_phones 看有哪些手机 → 没开机就 phone_start → screenshot 看画面、ui_elements 读屏幕上的按钮文字和位置 → tap / swipe / type_text / press_key 操作 → 再 screenshot 确认结果。
坐标一律用截图上的坐标（截图宽度不超过 720），ui_elements 给的位置也是同一套坐标，直接拿来点。
操作后画面要一点时间变化，看结果前最好等一下（动作工具可带 then_screenshot=true，自动等一会儿再截图）。`

func toolErr(msg string) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": msg}}, "isError": true}
}

func toolText(text string) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var (
	pPhone   = map[string]any{"type": "string", "description": "手机 ID 或名字（list_phones 里的）"}
	pThenImg = map[string]any{"type": "boolean", "description": "做完后等一会儿自动截图返回（省一次 screenshot 调用）"}
	pInt     = func(d string) map[string]any { return map[string]any{"type": "integer", "description": d} }
)

func mcpKeyNames() []string {
	l := []string{"back", "home", "recents", "power", "enter", "delete", "volume_up", "volume_down",
		"forward_delete", "tab", "escape", "up", "down", "left", "right", "move_home", "move_end", "page_up", "page_down",
		"select_all", "copy", "cut", "undo", "redo"}
	return l
}

var mcpTools = []map[string]any{
	{"name": "list_phones", "title": "列出手机", "description": "列出所有手机：ID、名字、状态（running 运行中 / stopped 关机 / starting 开机中 / suspended 待机）、安卓版本。",
		"inputSchema": schema(map[string]any{}), "annotations": map[string]any{"readOnlyHint": true}},
	{"name": "phone_start", "title": "开机", "description": "把一台手机开机（待机中的就唤醒）。开机约 30~60 秒，之后用 list_phones 看状态变成 running 再操作。",
		"inputSchema": schema(map[string]any{"phone": pPhone}, "phone")},
	{"name": "phone_stop", "title": "关机", "description": "把一台手机关机（数据保留）。",
		"inputSchema": schema(map[string]any{"phone": pPhone}, "phone")},
	{"name": "screenshot", "title": "截图", "description": "截取手机当前画面（JPEG，宽度不超过 720）。后续点击坐标就用这张图上的坐标。",
		"inputSchema": schema(map[string]any{"phone": pPhone}, "phone"), "annotations": map[string]any{"readOnlyHint": true}},
	{"name": "ui_elements", "title": "读屏幕元素", "description": "列出当前屏幕上的按钮、文字、输入框等控件和中心点坐标（截图坐标），比看图估坐标准。约 2 秒。部分页面（游戏、视频、安全页）读不到，就看截图。",
		"inputSchema": schema(map[string]any{"phone": pPhone}, "phone"), "annotations": map[string]any{"readOnlyHint": true}},
	{"name": "tap", "title": "点击", "description": "点一下屏幕上的某个点（截图坐标）。",
		"inputSchema": schema(map[string]any{"phone": pPhone, "x": pInt("截图上的 x"), "y": pInt("截图上的 y"), "then_screenshot": pThenImg}, "phone", "x", "y")},
	{"name": "long_press", "title": "长按", "description": "在某个点按住一会儿（默认 800 毫秒）。",
		"inputSchema": schema(map[string]any{"phone": pPhone, "x": pInt("截图上的 x"), "y": pInt("截图上的 y"), "duration_ms": pInt("按住多久（毫秒），默认 800"), "then_screenshot": pThenImg}, "phone", "x", "y")},
	{"name": "swipe", "title": "滑动", "description": "从一点滑到另一点（截图坐标）。往上滑看下面的内容：从下往上滑。",
		"inputSchema": schema(map[string]any{"phone": pPhone, "x1": pInt("起点 x"), "y1": pInt("起点 y"), "x2": pInt("终点 x"), "y2": pInt("终点 y"),
			"duration_ms": pInt("滑动用时（毫秒），默认 300"), "then_screenshot": pThenImg}, "phone", "x1", "y1", "x2", "y2")},
	{"name": "type_text", "title": "输入文字", "description": "往当前获得焦点的输入框里输入文字（支持中文）。先 tap 点中输入框再输入。",
		"inputSchema": schema(map[string]any{"phone": pPhone, "text": map[string]any{"type": "string", "description": "要输入的文字（最多 2000 字）"}, "then_screenshot": pThenImg}, "phone", "text")},
	{"name": "press_key", "title": "按键", "description": "按一个键：back 返回、home 回桌面、recents 最近任务、enter 回车、delete 删除前一个字等。",
		"inputSchema": schema(map[string]any{"phone": pPhone, "key": map[string]any{"type": "string", "enum": mcpKeyNames()}, "then_screenshot": pThenImg}, "phone", "key")},
	{"name": "list_apps", "title": "列出应用", "description": "列出手机上有桌面图标的应用（名字和包名）。",
		"inputSchema": schema(map[string]any{"phone": pPhone}, "phone"), "annotations": map[string]any{"readOnlyHint": true}},
	{"name": "launch_app", "title": "打开应用", "description": "按包名打开一个应用（包名从 list_apps 里拿）。",
		"inputSchema": schema(map[string]any{"phone": pPhone, "package": map[string]any{"type": "string"}, "require_network": map[string]any{"type": "boolean", "description": "联网任务需等手机内 HTTPS 和默认网络验证通过"}, "then_screenshot": pThenImg}, "phone", "package")},
	{"name": "wait", "title": "等待", "description": "等几秒（等页面加载、动画结束），最多 30 秒。",
		"inputSchema": schema(map[string]any{"seconds": map[string]any{"type": "number"}}, "seconds"), "annotations": map[string]any{"readOnlyHint": true}},
}

// resolvePhone 按 ID 或名字找手机。
func (s *Server) resolvePhone(ctx context.Context, arg any) (phones.PhoneView, error) {
	key, _ := arg.(string)
	key = strings.TrimSpace(key)
	if key == "" {
		return phones.PhoneView{}, errors.New("要指定手机（phone：ID 或名字）")
	}
	list := s.svc.List(ctx)
	for _, p := range list {
		if p.ID == key {
			return p, nil
		}
	}
	var hit []phones.PhoneView
	for _, p := range list {
		if strings.EqualFold(p.Name, key) {
			hit = append(hit, p)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	if len(hit) > 1 {
		return phones.PhoneView{}, fmt.Errorf("有 %d 台手机都叫「%s」，请用 ID", len(hit), key)
	}
	return phones.PhoneView{}, fmt.Errorf("找不到手机「%s」（先用 list_phones 看看）", key)
}

func argInt(a map[string]any, k string, def int) (int, error) {
	v, ok := a[k]
	if !ok || v == nil {
		if def >= 0 {
			return def, nil
		}
		return 0, fmt.Errorf("缺少参数 %s", k)
	}
	switch n := v.(type) {
	case float64:
		return int(n), nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, fmt.Errorf("参数 %s 要是数字", k)
		}
		return i, nil
	}
	return 0, fmt.Errorf("参数 %s 要是数字", k)
}

// scaleOf 这台手机 AI 坐标的换算倍数（没截过图就按竖屏宽度估）。
func (s *Server) scaleOf(id string) int {
	s.mcp.scaleMu.Lock()
	defer s.mcp.scaleMu.Unlock()
	if f, ok := s.mcp.scale[id]; ok && f > 0 {
		return f
	}
	return 0
}

func (s *Server) setScale(id string, width int) int {
	f := 1
	if width > mcpImageWidth {
		f = (width + mcpImageWidth - 1) / mcpImageWidth // 和 shrinkToJPEG 的取整一致
	}
	s.mcp.scaleMu.Lock()
	s.mcp.scale[id] = f
	s.mcp.scaleMu.Unlock()
	return f
}

// ensureScale 没有换算倍数就先截一张图定下来（不返回给 AI）。
func (s *Server) ensureScale(ctx context.Context, id string) (int, error) {
	if f := s.scaleOf(id); f > 0 {
		return f, nil
	}
	png, err := s.svc.Screenshot(ctx, id)
	if err != nil {
		return 0, err
	}
	cfg, err := pngConfig(png)
	if err != nil {
		return 0, fmt.Errorf("截图解不开：%w", err)
	}
	return s.setScale(id, cfg.Width), nil
}

func (s *Server) mcpScreenshot(ctx context.Context, id string) (map[string]any, error) {
	png, err := s.svc.Screenshot(ctx, id)
	if err != nil {
		return nil, err
	}
	jpg, w, h, err := shrinkToJPEG(png, mcpImageWidth, 70)
	if err != nil {
		return nil, fmt.Errorf("截图处理失败：%w", err)
	}
	f := s.setScale(id, w)
	return map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(jpg), "mimeType": "image/jpeg",
		"_note": fmt.Sprintf("%dx%d", w/f, h/f)}, nil
}

// withShot 动作做完按需等一下再截图，一起返回。
func (s *Server) withShot(ctx context.Context, id string, a map[string]any, msg string) (map[string]any, error) {
	if b, _ := a["then_screenshot"].(bool); !b {
		return toolText(msg), nil
	}
	select {
	case <-time.After(900 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	img, err := s.mcpScreenshot(ctx, id)
	if err != nil {
		return toolText(msg + "（截图失败：" + err.Error() + "）"), nil
	}
	note := img["_note"]
	delete(img, "_note")
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("%s。当前画面（%v）：", msg, note)}, img}}, nil
}

func (s *Server) mcpCall(ctx context.Context, k aiKey, name string, a map[string]any) (map[string]any, error) {
	if a == nil {
		a = map[string]any{}
	}
	// 动作权限：这把钥匙能不能做这一类动作（wait 不在表里，谁都能用）。
	if cat := mcpToolCategory[name]; cat != "" && !k.allows(cat) {
		return nil, fmt.Errorf("这把钥匙没有「%s」权限", actionLabels[cat])
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	switch name {
	case "install_apk_url", "push_file_url", "reset_phone", "batch_install_apk_url", "batch_push_file_url", "import_model_url", "set_camera_image", "do_update": // 下大文件、重置、升级要久一点
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Minute)
	}
	defer cancel()
	if res, ok, err := s.mcpExtra(ctx, k, name, a); ok {
		return res, err
	}
	if res, ok, err := s.mcpAdmin(ctx, k, name, a); ok {
		return res, err
	}
	switch name {
	case "list_phones":
		list := s.svc.List(ctx)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		var shown []phones.PhoneView
		for _, p := range list {
			if k.canPhone(p.ID, p.GroupID) { // 只给这把钥匙管得到的手机
				shown = append(shown, p)
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "共 %d 台：\n", len(shown))
		for _, p := range shown {
			fmt.Fprintf(&b, "- ID %s｜%s｜%s｜安卓 %d\n", p.ID, p.Name, p.Status, p.AndroidVersion)
		}
		return toolText(b.String()), nil
	case "wait":
		sec, _ := a["seconds"].(float64)
		if sec <= 0 {
			sec = 1
		}
		if sec > 30 {
			sec = 30
		}
		select {
		case <-time.After(time.Duration(sec * float64(time.Second))):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return toolText(fmt.Sprintf("等了 %.1f 秒", sec)), nil
	}

	p, err := s.resolvePhone(ctx, a["phone"])
	if err != nil {
		return nil, err
	}
	if !k.canPhone(p.ID, p.GroupID) {
		return nil, fmt.Errorf("这把钥匙不能操作手机「%s」（权限里没给这台）", p.Name)
	}
	id := p.ID
	if (name == "phone_start" || name == "phone_stop") && s.svc.JobRunning(id) {
		return nil, fmt.Errorf("「%s」正在备份或恢复，等它做完再开关机", p.Name)
	}
	switch name {
	case "phone_start":
		if p.Status == "suspended" {
			if err := s.svc.Resume(ctx, id); err != nil {
				return nil, err
			}
			return toolText(fmt.Sprintf("「%s」已从待机唤醒", p.Name)), nil
		}
		if p.Status == "running" {
			return toolText(fmt.Sprintf("「%s」已经在运行", p.Name)), nil
		}
		if err := s.svc.Start(ctx, id); err != nil {
			return nil, err
		}
		s.mcp.scaleMu.Lock()
		delete(s.mcp.scale, id)
		s.mcp.scaleMu.Unlock()
		return toolText(fmt.Sprintf("「%s」开机了（安卓完全起来还要几十秒，用 list_phones 看到 running 再操作）", p.Name)), nil
	case "phone_stop":
		if err := s.svc.Stop(ctx, id); err != nil {
			return nil, err
		}
		return toolText(fmt.Sprintf("「%s」已关机", p.Name)), nil
	case "screenshot":
		img, err := s.mcpScreenshot(ctx, id)
		if err != nil {
			return nil, err
		}
		note := img["_note"]
		delete(img, "_note")
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("「%s」当前画面，图片尺寸 %v（坐标就按这张图）：", p.Name, note)}, img}}, nil
	case "ui_elements":
		scr, err := s.svc.UIElements(ctx, id)
		if err != nil {
			return nil, err
		}
		f := s.setScale(id, scr.Width)
		return toolText(formatUI(scr, f)), nil
	case "tap", "long_press":
		f, err := s.ensureScale(ctx, id)
		if err != nil {
			return nil, err
		}
		x, err1 := argInt(a, "x", -1)
		y, err2 := argInt(a, "y", -1)
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		req := phones.InputRequest{Kind: "tap", X: x * f, Y: y * f}
		if name == "long_press" {
			d, _ := argInt(a, "duration_ms", 800)
			req = phones.InputRequest{Kind: "swipe", X: x * f, Y: y * f, X2: x * f, Y2: y * f, Duration: d}
		}
		if err := s.svc.Input(ctx, id, req); err != nil {
			return nil, err
		}
		return s.withShot(ctx, id, a, fmt.Sprintf("已%s (%d,%d)", map[string]string{"tap": "点击", "long_press": "长按"}[name], x, y))
	case "swipe":
		f, err := s.ensureScale(ctx, id)
		if err != nil {
			return nil, err
		}
		var v [4]int
		var errs []error
		for i, k := range []string{"x1", "y1", "x2", "y2"} {
			n, e := argInt(a, k, -1)
			v[i] = n * f
			errs = append(errs, e)
		}
		if err := errors.Join(errs...); err != nil {
			return nil, err
		}
		d, _ := argInt(a, "duration_ms", 300)
		if err := s.svc.Input(ctx, id, phones.InputRequest{Kind: "swipe", X: v[0], Y: v[1], X2: v[2], Y2: v[3], Duration: d}); err != nil {
			return nil, err
		}
		return s.withShot(ctx, id, a, "已滑动")
	case "type_text":
		text, _ := a["text"].(string)
		if text == "" {
			return nil, errors.New("text 不能为空")
		}
		if n := len([]rune(text)); n > 2000 {
			return nil, fmt.Errorf("文字太长（%d 字，最多 2000）", n)
		}
		req := phones.InputRequest{Kind: "text", Text: text}
		if len(text) > 500 && !strings.ContainsFunc(text, func(r rune) bool { return r > 127 }) {
			// 英文太长 input 命令发不了，改走剪贴板粘贴
			if err := s.svc.SetClipboard(ctx, id, text, true); err != nil {
				return nil, err
			}
		} else if err := s.svc.Input(ctx, id, req); err != nil {
			return nil, err
		}
		return s.withShot(ctx, id, a, fmt.Sprintf("已输入 %d 个字", len([]rune(text))))
	case "press_key":
		key, _ := a["key"].(string)
		ok := false
		for _, k := range mcpKeyNames() {
			if k == key {
				ok = true
			}
		}
		if !ok {
			return nil, fmt.Errorf("不认识的按键「%s」", key)
		}
		if err := s.svc.Input(ctx, id, phones.InputRequest{Kind: "key", Key: key}); err != nil {
			return nil, err
		}
		return s.withShot(ctx, id, a, "已按 "+key)
	case "list_apps":
		apps, err := s.svc.Apps(ctx, id, false)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "「%s」上的应用（%d 个，自己装的在前）：\n", p.Name, len(apps))
		for _, ap := range apps {
			tag := ""
			if !ap.User {
				tag = "（系统）"
			}
			fmt.Fprintf(&b, "- %s：%s%s\n", ap.Name, ap.Package, tag)
		}
		return toolText(b.String()), nil
	case "launch_app":
		pkg, _ := a["package"].(string)
		if need, _ := a["require_network"].(bool); need && strings.TrimSpace(pkg) != "com.android.vending" {
			if err := s.svc.WaitOnline(ctx, id); err != nil {
				return nil, err
			}
		}
		if err := s.svc.LaunchApp(ctx, id, strings.TrimSpace(pkg), ""); err != nil {
			return nil, err
		}
		return s.withShot(ctx, id, a, "已打开 "+pkg)
	}
	return nil, fmt.Errorf("没有这个工具：%s", name)
}

// formatUI 把控件列表写成 AI 好读的文字（坐标换成截图坐标）。
func formatUI(scr phones.UIScreen, f int) string {
	if f < 1 {
		f = 1
	}
	var b strings.Builder
	fmt.Fprintf(&b, "前台应用：%s；屏幕（截图坐标）%dx%d；共 %d 个控件。格式：[编号] 类型 \"文字\" (描述) 中心(x,y) 范围[左,上,右,下] 属性\n",
		scr.Package, scr.Width/f, scr.Height/f, len(scr.Elements))
	for i, e := range scr.Elements {
		cx, cy := e.Center()
		fmt.Fprintf(&b, "[%d] %s", i+1, e.Class)
		if e.Text != "" {
			fmt.Fprintf(&b, " %q", truncRunes(e.Text, 80))
		}
		if e.Desc != "" {
			fmt.Fprintf(&b, " (%s)", truncRunes(e.Desc, 80))
		}
		if e.ResID != "" {
			fmt.Fprintf(&b, " id=%s", e.ResID)
		}
		fmt.Fprintf(&b, " 中心(%d,%d) 范围[%d,%d,%d,%d]", cx/f, cy/f, e.Bounds[0]/f, e.Bounds[1]/f, e.Bounds[2]/f, e.Bounds[3]/f)
		var attrs []string
		for _, kv := range []struct {
			on bool
			s  string
		}{{e.Clickable, "可点"}, {e.LongClick, "可长按"}, {e.Scrollable, "可滚动"}, {e.Editable, "输入框"}, {e.Password, "密码"},
			{e.Checkable && e.Checked, "已勾选"}, {e.Checkable && !e.Checked, "未勾选"}, {e.Focused, "有焦点"}, {e.Selected, "已选中"}, {e.Disabled, "不可用"}} {
			if kv.on {
				attrs = append(attrs, kv.s)
			}
		}
		if len(attrs) > 0 {
			b.WriteString(" " + strings.Join(attrs, ","))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func truncRunes(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// mcpAudit 记一笔 AI 操作（输入的文字只记前 50 个字）；带上是哪把钥匙（备注名 + ID），日志按备注名分组。
func (s *Server) mcpAudit(ip string, key aiKey, tool string, args map[string]any, err error, took time.Duration) {
	if s.aiDir() == "" {
		return
	}
	safe := map[string]any{}
	for k, v := range args {
		if str, ok := v.(string); ok && k == "text" {
			v = truncRunes(str, 50)
		}
		safe[k] = v
	}
	rec := map[string]any{"time": time.Now().Format(time.RFC3339), "ip": ip, "key": key.Name, "keyId": key.ID, "tool": tool, "args": safe, "ms": took.Milliseconds(), "ok": err == nil}
	if err != nil {
		rec["error"] = err.Error()
	}
	line, _ := json.Marshal(rec)
	s.mcp.logMu.Lock()
	defer s.mcp.logMu.Unlock()
	p := s.aiLogFile()
	if fi, e := os.Stat(p); e == nil && fi.Size() > mcpLogMax {
		_ = os.Rename(p, p+".1")
	}
	f, e := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if e != nil {
		log.Printf("AI 操作日志写不进去：%v", e)
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}
