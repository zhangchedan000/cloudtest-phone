package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zhangchedan000/prism-phone/agent/internal/events"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 管理页「API」页（AI 接入）用的接口：看连接地址、换 AI 钥匙、开关 AI 控制、开关外网隧道、看 AI 操作记录。
// 设置存在 数据目录/ai-settings.json，比 /etc/conf.d 里的 PP_AI_TOKEN 优先（管理页换过钥匙后以这里为准）。

// 外网隧道（OpenRC 服务 prism-phone-ai-tunnel）的设置文件和控制命令；测试时换掉。
var (
	aiTunnelConf = "/etc/conf.d/prism-phone-ai-tunnel"
	aiTunnelCmd  = func(ctx context.Context, args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	aiProbeClient = &http.Client{Timeout: 8 * time.Second}
)

// 一把 AI 钥匙：有自己的备注名、口令、权限（能操作哪些手机 + 能做哪些动作）和有效期。
// 多把钥匙存在 ai-settings.json 的 keys 里；日志按备注名分组显示。
type aiKey struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`                // 备注名（秘钥1、秘钥2……），日志按它分组
	Secret    string   `json:"secret"`              // 口令本身（pp-ai-...）
	Phones    []string `json:"phones,omitempty"`    // 能操作哪些手机的 ID；和 Groups 都空 = 所有手机
	Groups    []string `json:"groups,omitempty"`    // 能操作哪些分组（分组里以后新加的手机也算）
	Actions   []string `json:"actions,omitempty"`   // 能做哪些动作：view 看 / control 控制 / power 开关机
	ExpiresAt string   `json:"expiresAt,omitempty"` // 到期时间（RFC3339）；空 = 永久
	Disabled  bool     `json:"disabled,omitempty"`  // 手动停用
	CreatedAt string   `json:"createdAt,omitempty"`
	LastUsed  string   `json:"lastUsed,omitempty"` // 最近一次用（节流落盘，不必精确到每次）
}

// 细分权限（2026-12-11 用户要求：AI 接口把能做的都做成工具，一次接好连接器；每把钥匙实际能做什么在管理页勾，改了马上生效）。
// mcp.go 的 mcpToolCategory 把每个工具映射到其中一项。两个预设：「只能操作」= opActions，「能编辑」= editActions（手机相关 12 项）；管理类默认不给。
const (
	actView    = "view"    // 查看：手机列表 / 详情、截图、读屏幕、应用列表、剪贴板
	actControl = "control" // 操作屏幕：点、滑、打字、按键、打开应用、写剪贴板
	actPower   = "power"   // 开关机：开机、关机、重启、待机、休眠
	actSim     = "sim"     // 模拟：虚拟定位、收短信、摇一摇
	actApps    = "apps"    // 装卸应用：从网址装 APK、卸载
	actFiles   = "files"   // 传文件：从网址下载到手机
	actProxy   = "proxy"   // 代理：看代理列表、给手机换代理
	actEdit    = "edit"    // 改手机信息：名字、备注、分组、置顶
	actCreate  = "create"  // 新建手机
	actReset   = "reset"   // 一键新机 / 重置 / 刷机
	actDelete  = "delete"  // 删除手机
	actBackup  = "backup"  // 备份和恢复

	// 管理类（2026-12-11 用户要求：先全接上，默认都不给，要用时在钥匙里勾，免得以后加权限要重新加连接器）
	actLogs       = "logs"        // 看日志：手机系统日志、管家日志
	actProxyAdmin = "proxy_admin" // 管理代理：新增、导入订阅、修改、删除、检测
	actGroups     = "groups"      // 管理分组：新建、改名、删除
	actParams     = "params"      // 改机型参数：参数、机型、谷歌服务、ADB、导入真机参数
	actMedia      = "media"       // 摄像头画面：给手机摄像头放一张图
	actCleanup    = "cleanup"     // 删备份和回收站
	actModels     = "models"      // 导入机型
	actSystem     = "system"      // 主机和系统：主机名、正面小屏、断网冻结、自动降级、在线升级、多台服务器
	actAIAdmin    = "ai_admin"    // 管理 API 和钥匙：开关 AI、外网入口、钥匙增删改、看 AI 操作日志
)

// editActions「能编辑」预设：手机相关的 12 项（不含管理类）。
func editActions() []string {
	return []string{actView, actControl, actPower, actSim, actApps, actFiles, actProxy, actEdit, actCreate, actReset, actDelete, actBackup}
}

// adminActions 管理类：默认都不给。
func adminActions() []string {
	return []string{actLogs, actProxyAdmin, actGroups, actParams, actMedia, actCleanup, actModels, actSystem, actAIAdmin}
}

func allActionList() []string { return append(editActions(), adminActions()...) }

// opActions「只能操作」预设：看、点、开关机、模拟；新建、改信息、换代理、删除这些都会被拒。
func opActions() []string { return []string{actView, actControl, actPower, actSim} }

var actionLabels = map[string]string{actView: "查看", actControl: "控制屏幕", actPower: "开关机", actSim: "模拟（定位 / 短信 / 摇一摇）",
	actApps: "装卸应用", actFiles: "传文件", actProxy: "换代理", actEdit: "改手机信息", actCreate: "新建手机", actReset: "重置 / 一键新机",
	actDelete: "删除手机", actBackup: "备份和恢复",
	actLogs: "看日志", actProxyAdmin: "管理代理", actGroups: "管理分组", actParams: "改机型参数", actMedia: "摄像头画面",
	actCleanup: "删备份和回收站", actModels: "导入机型", actSystem: "主机和系统", actAIAdmin: "管理 API 和钥匙"}

// allows 这把钥匙有没有某类动作权限（空类别 = 不需要权限，比如 wait）。
func (k *aiKey) allows(cat string) bool {
	if cat == "" {
		return true
	}
	for _, a := range k.Actions {
		if a == cat {
			return true
		}
	}
	return false
}

// canPhone 这把钥匙能不能操作这台手机：Phones 和 Groups 都空 = 不限；否则手机在列表里，或者它所在的分组在列表里。
func (k *aiKey) canPhone(id, group string) bool {
	if len(k.Phones) == 0 && len(k.Groups) == 0 {
		return true
	}
	for _, p := range k.Phones {
		if p == id {
			return true
		}
	}
	for _, g := range k.Groups {
		if group != "" && g == group {
			return true
		}
	}
	return false
}

// limited 这把钥匙限了手机范围（新建的手机它就不一定管得到）。
func (k *aiKey) limited() bool { return len(k.Phones) > 0 || len(k.Groups) > 0 }

// expired 到期了没（空 ExpiresAt = 永久不过期；解析不了按没过期算，不误伤）。
func (k *aiKey) expired() bool {
	if k.ExpiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, k.ExpiresAt)
	if err != nil {
		return false
	}
	return time.Now().After(t)
}

func randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newKeyID() string  { h, _ := randHex(6); return "k-" + h }
func newSecret() string { h, _ := randHex(16); return "pp-ai-" + h }

// normActions 只留合法动作、去重，固定按 看/控制/开关机 顺序。
func normActions(in []string) []string {
	seen := map[string]bool{}
	for _, x := range in {
		seen[strings.TrimSpace(x)] = true
	}
	var out []string
	for _, a := range allActionList() {
		if seen[a] {
			out = append(out, a)
		}
	}
	return out
}

// normPhones 去空去重；带 "*" 表示不限 → 返回 nil（所有手机）。
func normPhones(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if p == "*" {
			return nil
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// resolveExpiry 把前端给的有效期（固定天数 days 或自选到期日期 expiresAt）算成 RFC3339 到期时间；都空 = 永久。
func resolveExpiry(expiresAt string, days *int) (string, error) {
	if days != nil {
		if *days <= 0 {
			return "", nil // 永久
		}
		return time.Now().Add(time.Duration(*days) * 24 * time.Hour).Format(time.RFC3339), nil
	}
	e := strings.TrimSpace(expiresAt)
	if e == "" {
		return "", nil
	}
	if t, err := time.Parse(time.RFC3339, e); err == nil {
		return t.Format(time.RFC3339), nil
	}
	// 纯日期（自选到期日）：算到那天结束
	if t, err := time.ParseInLocation("2006-01-02", e, time.Local); err == nil {
		return t.Add(24*time.Hour - time.Second).Format(time.RFC3339), nil
	}
	return "", fmt.Errorf("到期时间看不懂：%s", e)
}

type aiSettings struct {
	Token string  `json:"token,omitempty"` // 旧版单钥匙，仅用于迁移；新版写空
	Off   bool    `json:"off,omitempty"`
	Keys  []aiKey `json:"keys,omitempty"`
}

// aiDir AI 设置和操作记录放的目录（数据目录；测试时用 aiDirOverride）。
func (s *Server) aiDir() string {
	if s.aiDirOverride != "" || s.svc == nil {
		return s.aiDirOverride
	}
	return s.svc.Config().DataDir
}

func (s *Server) aiSettingsFile() string { return filepath.Join(s.aiDir(), "ai-settings.json") }

// keysCopy 当前所有钥匙的一份快照（拿出来读/返回，不持锁）。
func (s *Server) keysCopy() []aiKey {
	s.aiMu.RLock()
	defer s.aiMu.RUnlock()
	return append([]aiKey(nil), s.aiKeys...)
}

// LoadAISettings 启动时读回管理页改过的 AI 设置（钥匙 + 开关）。
// 迁移：旧版只有一把 token（文件里的，或环境变量 PP_AI_TOKEN）→ 转成一把全权钥匙「默认钥匙」。
func (s *Server) LoadAISettings() {
	if s.aiDir() == "" {
		return
	}
	var st aiSettings
	if b, err := os.ReadFile(s.aiSettingsFile()); err == nil {
		if json.Unmarshal(b, &st) != nil {
			return
		}
	}
	migrated := false
	s.aiMu.Lock()
	s.aiOff = st.Off
	s.aiKeys = st.Keys
	if len(s.aiKeys) == 0 {
		old := ""
		if len(st.Token) >= 16 && st.Token != s.token {
			old = st.Token
		} else if len(s.aiToken) >= 16 && s.aiToken != s.token {
			old = s.aiToken // 环境变量 PP_AI_TOKEN（main 先 SetAIToken 再 LoadAISettings）
		}
		if old != "" {
			s.aiKeys = []aiKey{{ID: newKeyID(), Name: "默认钥匙", Secret: old, Actions: editActions(), CreatedAt: time.Now().Format(time.RFC3339)}}
			migrated = true
		}
	}
	s.aiMu.Unlock()
	if migrated {
		_ = s.saveAISettings() // 把旧 token 落成 keys 结构
	}
}

func (s *Server) saveAISettings() error {
	if s.aiDir() == "" {
		return errors.New("没有数据目录")
	}
	s.aiMu.RLock()
	st := aiSettings{Off: s.aiOff, Keys: append([]aiKey(nil), s.aiKeys...)}
	s.aiMu.RUnlock()
	b, _ := json.Marshal(st)
	s.aiSaveMu.Lock()
	defer s.aiSaveMu.Unlock()
	p := s.aiSettingsFile()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// tunnelConf 读隧道设置文件（shell 变量格式）。没有这个文件 = 没配外网入口。
func tunnelConf() (map[string]string, bool) {
	f, err := os.Open(aiTunnelConf)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if i := strings.Index(v, " #"); i >= 0 {
			v = v[:i]
		}
		m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return m, true
}

type aiTunnelInfo struct {
	Configured bool   `json:"configured"`          // 配过外网入口
	Running    bool   `json:"running"`             // 隧道在跑
	Reachable  string `json:"reachable,omitempty"` // 从外网敲门的结果：ok / offline / error
	Detail     string `json:"detail,omitempty"`
}

type aiInfo struct {
	Enabled   bool         `json:"enabled"`
	Keys      []aiKey      `json:"keys"`
	LanURL    string       `json:"lanUrl"`
	LanURLs   []string     `json:"lanUrls"`
	PublicURL string       `json:"publicUrl,omitempty"`
	Tunnel    aiTunnelInfo `json:"tunnel"`
}

// lanURLs 局域网里能连的地址：先放管理页现在用的地址，再补本机网卡上的局域网 IP。
func (s *Server) lanURLs(r *http.Request) []string {
	port := "8099"
	if _, p, err := net.SplitHostPort(s.plainListen); err == nil && p != "" {
		port = p
	}
	var out []string
	seen := map[string]bool{}
	add := func(host string) {
		u := "http://" + net.JoinHostPort(host, port) + "/mcp"
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		if ip := net.ParseIP(h); ip != nil && ip.IsPrivate() {
			add(h)
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || !ipn.IP.IsPrivate() {
				continue
			}
			// 跳过 docker / 手机网段（10.x、172.16-31.x）：电脑连不到
			if ip := ipn.IP.To4(); ip[0] == 192 && ip[1] == 168 {
				add(ip.String())
			}
		}
	}
	return out
}

func (s *Server) tunnelInfo(ctx context.Context, probe bool) (aiTunnelInfo, string) {
	conf, ok := tunnelConf()
	if !ok {
		return aiTunnelInfo{}, ""
	}
	info := aiTunnelInfo{Configured: true}
	if _, err := aiTunnelCmd(ctx, "rc-service", "prism-phone-ai-tunnel", "status"); err == nil {
		info.Running = true
	}
	pub := strings.TrimRight(conf["PP_AI_PUBLIC_URL"], "/")
	if pub != "" && probe {
		info.Reachable, info.Detail = probePublic(ctx, pub)
	}
	return info, pub
}

// probePublic 不带口令敲一下外网地址：回 401 说明一路通到了本机管家；503 是服务器在、隧道断了。
func probePublic(ctx context.Context, pub string) (string, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pub+"/mcp", strings.NewReader("{}"))
	if err != nil {
		return "error", err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := aiProbeClient.Do(req)
	if err != nil {
		return "error", "连不上外网入口：" + err.Error()
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed:
		return "ok", ""
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return "offline", "服务器那头在，但板子的隧道没连上"
	default:
		return "error", "外网入口返回 " + strconv.Itoa(resp.StatusCode)
	}
}

// MCPHandler 只有 /mcp 的处理器：给外网隧道专用的口（main 的 -mcp-listen）。
// 隧道在服务器那头的端口，同一个 docker 网络里的别的容器也连得到；接这里的话它们也只能用 /mcp（还得有钥匙），碰不到 /api 和管理页。
func (s *Server) MCPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.mcpHandler)
	mux.HandleFunc("/mcp/{token}", s.mcpHandler)
	return mux
}

// GET /api/ai[?probe=1]
func (s *Server) aiGet(w http.ResponseWriter, r *http.Request) {
	off := s.aiOffNow()
	s.pruneGonePhones()
	keys := s.keysCopy()
	if keys == nil {
		keys = []aiKey{}
	}
	tun, pub := s.tunnelInfo(r.Context(), r.URL.Query().Get("probe") == "1")
	lan := s.lanURLs(r)
	first := ""
	if len(lan) > 0 {
		first = lan[0]
	}
	if pub != "" {
		pub += "/mcp"
	}
	writeJSON(w, http.StatusOK, aiInfo{Enabled: !off, Keys: keys, LanURL: first, LanURLs: lan, PublicURL: pub, Tunnel: tun})
}

// PUT /api/ai {"enabled":bool}
func (s *Server) aiSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(r, &body); err != nil || body.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "要给 enabled")
		return
	}
	s.aiMu.Lock()
	s.aiOff = !*body.Enabled
	s.aiMu.Unlock()
	if err := s.saveAISettings(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": *body.Enabled})
}

const aiMaxKeys = 100

var (
	errKeyNotFound = errors.New("找不到这把钥匙")
	errKeySave     = errors.New("保存失败")
)

// withKey 找到钥匙、改它、落盘；返回改完的副本。
func (s *Server) withKey(id string, fn func(*aiKey) error) (aiKey, error) {
	s.aiMu.Lock()
	idx := -1
	for i := range s.aiKeys {
		if s.aiKeys[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.aiMu.Unlock()
		return aiKey{}, errKeyNotFound
	}
	if fn != nil {
		if err := fn(&s.aiKeys[idx]); err != nil {
			s.aiMu.Unlock()
			return aiKey{}, err
		}
	}
	k := s.aiKeys[idx]
	s.aiMu.Unlock()
	if err := s.saveAISettings(); err != nil {
		return aiKey{}, fmt.Errorf("%w：%v", errKeySave, err)
	}
	return k, nil
}

// keyErr 按错误类型回合适的状态码。
func (s *Server) keyErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errKeyNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errKeySave):
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		writeErr(w, http.StatusBadRequest, err.Error())
	}
}

func checkKeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("钥匙名字不能空")
	}
	if len([]rune(name)) > 40 {
		return "", errors.New("备注名最多 40 个字")
	}
	return name, nil
}

var keySeqRe = regexp.MustCompile(`^钥匙 (\d+)$`)

// nextKeyNameLocked 下一个默认名「钥匙 N」（N = 现有「钥匙 N」里最大的 + 1）。调用方持锁。
func nextKeyNameLocked(keys []aiKey) string {
	max := 0
	for _, k := range keys {
		if m := keySeqRe.FindStringSubmatch(k.Name); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > max {
				max = n
			}
		}
	}
	return fmt.Sprintf("钥匙 %d", max+1)
}

// POST /api/ai/keys/next 「接入说明」第二步要显示的那把：还没被 AI 用过的最新一把；都用过了就新建一把，
// 手机范围和权限照最近一把抄（2026-12-11 用户要求：钥匙用过一次就换新的，每个连接一把，看得出谁是谁；用过的留着一直能用）。
func (s *Server) aiNextKey(w http.ResponseWriter, _ *http.Request) {
	s.aiMu.Lock()
	for i := len(s.aiKeys) - 1; i >= 0; i-- {
		k := s.aiKeys[i]
		if k.LastUsed == "" && !k.Disabled && !k.expired() {
			s.aiMu.Unlock()
			writeJSON(w, http.StatusOK, k)
			return
		}
	}
	if len(s.aiKeys) >= aiMaxKeys {
		s.aiMu.Unlock()
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("钥匙太多了（最多 %d 把），先在「钥匙管理」里删掉不用的", aiMaxKeys))
		return
	}
	k := aiKey{ID: newKeyID(), Name: nextKeyNameLocked(s.aiKeys), Secret: newSecret(), Actions: opActions(), CreatedAt: time.Now().Format(time.RFC3339)}
	if n := len(s.aiKeys); n > 0 {
		last := s.aiKeys[n-1]
		k.Phones = append([]string(nil), last.Phones...)
		k.Groups = append([]string(nil), last.Groups...)
		k.Actions = append([]string(nil), last.Actions...)
	}
	s.aiKeys = append(s.aiKeys, k)
	s.aiMu.Unlock()
	if err := s.saveAISettings(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	events.Add(events.Event{Cat: events.CatOp, Msg: "上一把钥匙已被 AI 用过，自动准备了新钥匙「" + k.Name + "」"})
	writeJSON(w, http.StatusCreated, k)
}

// POST /api/ai/keys 新建一把钥匙（备注名 + 能操作哪些手机 + 能做哪些动作 + 有效期）。
func (s *Server) aiCreateKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string   `json:"name"`
		Phones    []string `json:"phones"`
		Groups    []string `json:"groups"`
		Actions   []string `json:"actions"`
		ExpiresAt string   `json:"expiresAt"`
		Days      *int     `json:"days"`
	}
	if err := decode(r, &body); err != nil {
		fail(w, err)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		s.aiMu.RLock()
		body.Name = nextKeyNameLocked(s.aiKeys) // 没起名就按序号：钥匙 1、钥匙 2……
		s.aiMu.RUnlock()
	}
	name, err := checkKeyName(body.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	actions := normActions(body.Actions)
	if body.Actions == nil {
		actions = opActions() // 没给就按「只能操作」
	}
	if len(actions) == 0 {
		writeErr(w, http.StatusBadRequest, "至少选一种权限")
		return
	}
	exp, err := resolveExpiry(body.ExpiresAt, body.Days)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	k := aiKey{ID: newKeyID(), Name: name, Secret: newSecret(), Phones: normPhones(body.Phones), Groups: normPhones(body.Groups),
		Actions: actions, ExpiresAt: exp, CreatedAt: time.Now().Format(time.RFC3339)}
	s.aiMu.Lock()
	if len(s.aiKeys) >= aiMaxKeys {
		s.aiMu.Unlock()
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("钥匙太多了（最多 %d 把），先删掉不用的", aiMaxKeys))
		return
	}
	s.aiKeys = append(s.aiKeys, k)
	s.aiMu.Unlock()
	if err := s.saveAISettings(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, k)
}

// PUT /api/ai/keys/{id} 改钥匙：备注名 / 手机范围 / 动作权限 / 有效期 / 停用（只改传来的字段）。
func (s *Server) aiUpdateKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      *string   `json:"name"`
		Phones    *[]string `json:"phones"`
		Groups    *[]string `json:"groups"`
		Actions   *[]string `json:"actions"`
		ExpiresAt *string   `json:"expiresAt"`
		Days      *int      `json:"days"`
		Disabled  *bool     `json:"disabled"`
	}
	if err := decode(r, &body); err != nil {
		fail(w, err)
		return
	}
	k, err := s.withKey(r.PathValue("id"), func(k *aiKey) error {
		if body.Name != nil {
			n, err := checkKeyName(*body.Name)
			if err != nil {
				return err
			}
			k.Name = n
		}
		if body.Phones != nil {
			k.Phones = normPhones(*body.Phones)
		}
		if body.Groups != nil {
			k.Groups = normPhones(*body.Groups)
		}
		if body.Actions != nil {
			a := normActions(*body.Actions)
			if len(a) == 0 {
				return errors.New("至少选一种权限")
			}
			k.Actions = a
		}
		if body.Days != nil || body.ExpiresAt != nil {
			exp := ""
			if body.ExpiresAt != nil {
				exp = *body.ExpiresAt
			}
			e, err := resolveExpiry(exp, body.Days)
			if err != nil {
				return err
			}
			k.ExpiresAt = e
		}
		if body.Disabled != nil {
			k.Disabled = *body.Disabled
		}
		return nil
	})
	if err != nil {
		s.keyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, k)
}

// POST /api/ai/keys/{id}/rotate 给这把钥匙单独换一个新口令（备注名、权限、有效期都不变）。
func (s *Server) aiRotateKey(w http.ResponseWriter, r *http.Request) {
	k, err := s.withKey(r.PathValue("id"), func(k *aiKey) error { k.Secret = newSecret(); return nil })
	if err != nil {
		s.keyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, k)
}

// DELETE /api/ai/keys/{id} 删掉一把钥匙（它马上失效）。
func (s *Server) aiDeleteKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.aiMu.Lock()
	idx := -1
	for i := range s.aiKeys {
		if s.aiKeys[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.aiMu.Unlock()
		writeErr(w, http.StatusNotFound, errKeyNotFound.Error())
		return
	}
	s.aiKeys = append(s.aiKeys[:idx], s.aiKeys[idx+1:]...)
	s.aiMu.Unlock()
	if err := s.saveAISettings(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// POST /api/ai/tunnel {"on":bool} 开 / 关外网入口（板子自己那条隧道；开机是否自动连也跟着改）。
func (s *Server) aiTunnel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On *bool `json:"on"`
	}
	if err := decode(r, &body); err != nil || body.On == nil {
		writeErr(w, http.StatusBadRequest, "要给 on")
		return
	}
	if _, ok := tunnelConf(); !ok {
		writeErr(w, http.StatusBadRequest, "这台板子没配外网入口")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var steps [][]string
	if *body.On {
		steps = [][]string{{"rc-update", "add", "prism-phone-ai-tunnel", "default"}, {"rc-service", "prism-phone-ai-tunnel", "start"}}
	} else {
		steps = [][]string{{"rc-update", "del", "prism-phone-ai-tunnel", "default"}, {"rc-service", "prism-phone-ai-tunnel", "stop"}}
	}
	for _, st := range steps {
		if out, err := aiTunnelCmd(ctx, st...); err != nil && st[0] == "rc-service" {
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("%s 失败：%v %s", strings.Join(st, " "), err, out))
			return
		}
	}
	info, _ := s.tunnelInfo(ctx, false)
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) aiLogFile() string { return filepath.Join(s.aiDir(), "ai-actions.log") }

// GET /api/ai/log?n=100[&key=<钥匙ID>] 最近的 AI 操作（新的在前，最多 3000 条，含滚动出去的 .1）；给了 key 就只看这把钥匙的。
func (s *Server) aiLog(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	if n <= 0 || n > 3000 {
		n = 100
	}
	keyFilter := strings.TrimSpace(r.URL.Query().Get("key"))
	// 日志满了会滚到 .1：先读旧的再读新的，按钥匙看历史时不会因为刚滚过一次就少一半
	s.mcp.logMu.Lock()
	old, _ := os.ReadFile(s.aiLogFile() + ".1")
	b, err := os.ReadFile(s.aiLogFile())
	s.mcp.logMu.Unlock()
	out := []json.RawMessage{}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	b = append(append(old, '\n'), b...)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || !json.Valid([]byte(l)) {
			continue
		}
		if keyFilter != "" {
			var rec struct {
				KeyID string `json:"keyId"`
			}
			_ = json.Unmarshal([]byte(l), &rec)
			if rec.KeyID != keyFilter {
				continue
			}
		}
		out = append(out, json.RawMessage(l))
	}
	writeJSON(w, http.StatusOK, out)
}

// DELETE /api/ai/log 清空 AI 操作记录。
func (s *Server) aiClearLog(w http.ResponseWriter, r *http.Request) {
	s.mcp.logMu.Lock()
	defer s.mcp.logMu.Unlock()
	p := s.aiLogFile()
	_ = os.Remove(p + ".1")
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// pruneGonePhones 手机删掉后，从各把钥匙的「能用的手机」里去掉它（2026-12-11：删掉的临时手机 ID 还挂在钥匙上）。
// 去掉后这把钥匙一台手机、一个分组都不剩时不去：空列表 = 全部手机，那样限了范围的钥匙反而变成能管全部。
// 留着那个 ID 也不匹配任何手机，等于这把钥匙暂时管不到手机，管理页显示「已删除的手机」。
func (s *Server) pruneGonePhones() {
	if s.store == nil {
		return
	}
	exists := map[string]bool{}
	for _, p := range s.store.Snapshot().Phones {
		exists[p.ID] = true
	}
	changed := false
	s.aiMu.Lock()
	for i := range s.aiKeys {
		k := &s.aiKeys[i]
		if len(k.Phones) == 0 {
			continue
		}
		var keep []string
		for _, id := range k.Phones {
			if exists[id] {
				keep = append(keep, id)
			}
		}
		if len(keep) == len(k.Phones) || (len(keep) == 0 && len(k.Groups) == 0) {
			continue
		}
		k.Phones = keep
		changed = true
	}
	s.aiMu.Unlock()
	if changed {
		_ = s.saveAISettings()
	}
}
