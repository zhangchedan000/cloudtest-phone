package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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

type aiSettings struct {
	Token string `json:"token,omitempty"`
	Off   bool   `json:"off,omitempty"`
}

// aiDir AI 设置和操作记录放的目录（数据目录；测试时用 aiDirOverride）。
func (s *Server) aiDir() string {
	if s.aiDirOverride != "" || s.svc == nil {
		return s.aiDirOverride
	}
	return s.svc.Config().DataDir
}

func (s *Server) aiSettingsFile() string { return filepath.Join(s.aiDir(), "ai-settings.json") }

// LoadAISettings 启动时读回管理页改过的 AI 设置（有就覆盖环境变量里的口令）。
func (s *Server) LoadAISettings() {
	if s.aiDir() == "" {
		return
	}
	b, err := os.ReadFile(s.aiSettingsFile())
	if err != nil {
		return
	}
	var st aiSettings
	if json.Unmarshal(b, &st) != nil {
		return
	}
	s.aiMu.Lock()
	if len(st.Token) >= 16 && st.Token != s.token {
		s.aiToken = st.Token
	}
	s.aiOff = st.Off
	s.aiMu.Unlock()
}

func (s *Server) saveAISettings() error {
	if s.aiDir() == "" {
		return errors.New("没有数据目录")
	}
	tok, off := s.aiState()
	b, _ := json.Marshal(aiSettings{Token: tok, Off: off})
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
	Token     string       `json:"token"`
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
	tok, off := s.aiState()
	tun, pub := s.tunnelInfo(r.Context(), r.URL.Query().Get("probe") == "1")
	lan := s.lanURLs(r)
	first := ""
	if len(lan) > 0 {
		first = lan[0]
	}
	if pub != "" {
		pub += "/mcp"
	}
	writeJSON(w, http.StatusOK, aiInfo{Enabled: !off, Token: tok, LanURL: first, LanURLs: lan, PublicURL: pub, Tunnel: tun})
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

// POST /api/ai/token 换一把新的 AI 钥匙（旧的马上失效）。
func (s *Server) aiNewToken(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tok := "pp-ai-" + hex.EncodeToString(b)
	s.SetAIToken(tok)
	if err := s.saveAISettings(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": tok})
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

// GET /api/ai/log?n=100 最近的 AI 操作（新的在前）。
func (s *Server) aiLog(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	if n <= 0 || n > 500 {
		n = 100
	}
	s.mcp.logMu.Lock()
	b, err := os.ReadFile(s.aiLogFile())
	s.mcp.logMu.Unlock()
	out := []json.RawMessage{}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && json.Valid([]byte(l)) {
			out = append(out, json.RawMessage(l))
		}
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
