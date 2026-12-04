package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func aiReq(t *testing.T, method, url, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer admin-token-0123456789")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`

func TestAISettingsTokenAndSwitch(t *testing.T) {
	dir := t.TempDir()
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = dir
	s.SetAIToken("ai-token-abcdefghijkl")
	ts := httptestServer(t, s)

	// 换钥匙：旧的失效、新的能用，存进文件
	code, m := aiReq(t, http.MethodPost, ts+"/api/ai/token", "")
	newTok, _ := m["token"].(string)
	if code != 200 || len(newTok) < 16 {
		t.Fatalf("new token: %d %v", code, m)
	}
	if c, _ := mcpPost(t, ts+"/mcp", "ai-token-abcdefghijkl", initBody); c != http.StatusUnauthorized {
		t.Fatalf("旧钥匙应失效：%d", c)
	}
	if c, _ := mcpPost(t, ts+"/mcp", newTok, initBody); c != 200 {
		t.Fatalf("新钥匙应能用：%d", c)
	}

	// 关掉 AI 控制：管理口令也进不了 /mcp
	if c, _ := aiReq(t, http.MethodPut, ts+"/api/ai", `{"enabled":false}`); c != 200 {
		t.Fatalf("关 AI：%d", c)
	}
	for _, tok := range []string{newTok, "admin-token-0123456789"} {
		if c, _ := mcpPost(t, ts+"/mcp", tok, initBody); c != http.StatusForbidden {
			t.Fatalf("关了之后应拒绝：%d", c)
		}
	}
	_, m = aiReq(t, http.MethodGet, ts+"/api/ai", "")
	if m["enabled"] != false || m["token"] != newTok {
		t.Fatalf("GET /api/ai：%v", m)
	}

	// 重启后读回
	s2 := New(nil, nil, nil, "admin-token-0123456789", nil)
	s2.aiDirOverride = dir
	s2.SetAIToken("ai-token-abcdefghijkl") // 环境变量里的旧口令
	s2.LoadAISettings()
	if tok, off := s2.aiState(); tok != newTok || !off {
		t.Fatalf("重启后应以存的为准：%q %v", tok, off)
	}
	if fi, err := os.Stat(filepath.Join(dir, "ai-settings.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("设置文件权限应 600：%v %v", fi, err)
	}
}

func TestAINoTokenDoesNotLockOut(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	ts := httptestServer(t, s)
	for i := 0; i < 30; i++ {
		mcpPost(t, ts+"/mcp", "", initBody) // 管理页测外网通不通：不带口令敲门
	}
	if c, _ := mcpPost(t, ts+"/mcp", "admin-token-0123456789", initBody); c != 200 {
		t.Fatalf("不带口令的敲门不该把人锁住：%d", c)
	}
}

func TestAILogNewestFirstAndClear(t *testing.T) {
	dir := t.TempDir()
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = dir
	ts := httptestServer(t, s)
	s.mcpAudit("1.2.3.4", "tap", map[string]any{"x": 1}, nil, 0)
	s.mcpAudit("1.2.3.4", "launch_app", map[string]any{"app": "微信"}, nil, 0)

	req, _ := http.NewRequest(http.MethodGet, ts+"/api/ai/log", nil)
	req.Header.Set("Authorization", "Bearer admin-token-0123456789")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list) != 2 || list[0]["tool"] != "launch_app" {
		t.Fatalf("应新的在前：%v", list)
	}
	if c, _ := aiReq(t, http.MethodDelete, ts+"/api/ai/log", ""); c != 200 {
		t.Fatalf("清空：%d", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "ai-actions.log")); !os.IsNotExist(err) {
		t.Fatal("清空后文件应没了")
	}
}

func TestAITunnelSwitch(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "tunnel.conf")
	_ = os.WriteFile(conf, []byte("PP_TUNNEL_HOST=\"1.2.3.4\"\nPP_AI_PUBLIC_URL=\"https://ai.example.com/\"  # 外网\n"), 0o600)
	oldConf, oldCmd := aiTunnelConf, aiTunnelCmd
	defer func() { aiTunnelConf, aiTunnelCmd = oldConf, oldCmd }()
	aiTunnelConf = conf
	var mu sync.Mutex
	var calls []string
	running := false
	aiTunnelCmd = func(_ context.Context, args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		c := strings.Join(args, " ")
		calls = append(calls, c)
		switch c {
		case "rc-service prism-phone-ai-tunnel start":
			running = true
		case "rc-service prism-phone-ai-tunnel stop":
			running = false
		case "rc-service prism-phone-ai-tunnel status":
			if !running {
				return "stopped", os.ErrNotExist
			}
		}
		return "", nil
	}
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	ts := httptestServer(t, s)

	_, m := aiReq(t, http.MethodGet, ts+"/api/ai", "")
	if m["publicUrl"] != "https://ai.example.com/mcp" {
		t.Fatalf("外网地址：%v", m["publicUrl"])
	}
	_, m = aiReq(t, http.MethodPost, ts+"/api/ai/tunnel", `{"on":true}`)
	if m["running"] != true {
		t.Fatalf("开隧道：%v", m)
	}
	_, m = aiReq(t, http.MethodPost, ts+"/api/ai/tunnel", `{"on":false}`)
	if m["running"] != false {
		t.Fatalf("关隧道：%v", m)
	}
	joined := strings.Join(calls, "\n")
	for _, want := range []string{"rc-update add prism-phone-ai-tunnel default", "rc-update del prism-phone-ai-tunnel default"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺 %q：\n%s", want, joined)
		}
	}

	aiTunnelConf = filepath.Join(dir, "nope")
	if c, _ := aiReq(t, http.MethodPost, ts+"/api/ai/tunnel", `{"on":true}`); c != http.StatusBadRequest {
		t.Fatalf("没配外网入口应报错：%d", c)
	}
}

func TestMCPOnlyHandler(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	ts := httptest.NewServer(s.MCPHandler())
	defer ts.Close()
	for _, path := range []string{"/api/phones", "/api/ai", "/", "/index.html"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer admin-token-0123456789")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("AI 专用口不该有 %s：%d", path, resp.StatusCode)
		}
	}
	if c, _ := mcpPost(t, ts.URL+"/mcp", "admin-token-0123456789", initBody); c != 200 {
		t.Fatalf("/mcp 应能用：%d", c)
	}
}
