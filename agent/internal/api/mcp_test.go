package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/phones"
)

func mcpPost(t *testing.T, url, auth, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestMCPAuthAndList(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.SetAIToken("ai-token-abcdefghijkl")
	ts := httptestServer(t, s)

	if code, _ := mcpPost(t, ts+"/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := mcpPost(t, ts+"/mcp", "wrong-token-xxxxxxxx", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
	code, m := mcpPost(t, ts+"/mcp", "ai-token-abcdefghijkl", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if code != 200 || m["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize: %d %v", code, m)
	}
	// 口令放在地址里也行
	code, m = mcpPost(t, ts+"/mcp/ai-token-abcdefghijkl", "", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if code != 200 {
		t.Fatalf("tools/list: %d", code)
	}
	tools := m["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, x := range tools {
		names[x.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"list_phones", "screenshot", "ui_elements", "tap", "type_text", "launch_app"} {
		if !names[want] {
			t.Fatalf("missing tool %s", want)
		}
	}
	for _, bad := range []string{"delete_phone", "reset", "update"} {
		if names[bad] {
			t.Fatalf("dangerous tool exposed: %s", bad)
		}
	}
	// 通知没有回复
	req, _ := http.NewRequest(http.MethodPost, ts+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	req.Header.Set("Authorization", "Bearer ai-token-abcdefghijkl")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification: %d", resp.StatusCode)
	}
	// AI 口令不能用管理接口
	req, _ = http.NewRequest(http.MethodGet, ts+"/api/phones", nil)
	req.Header.Set("Authorization", "Bearer ai-token-abcdefghijkl")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ai token on /api: %d", resp.StatusCode)
	}
}

func TestMCPLockoutAfterFails(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	ts := httptestServer(t, s)
	for i := 0; i < 20; i++ {
		mcpPost(t, ts+"/mcp", "bad-token-zzzzzzzzzz", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	}
	if code, _ := mcpPost(t, ts+"/mcp", "bad-token-yyyyyyyyyy", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); code != http.StatusTooManyRequests {
		t.Fatalf("want lockout, got %d", code)
	}
	// 共用出口 IP 的情况：被锁住时口令对照样能用
	if code, _ := mcpPost(t, ts+"/mcp", "admin-token-0123456789", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); code != http.StatusOK {
		t.Fatalf("锁住时对的口令应放行，got %d", code)
	}
	s.mcp.failMu.Lock()
	n := len(s.mcp.fails)
	s.mcp.failMu.Unlock()
	mcpPost(t, ts+"/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	s.mcp.failMu.Lock()
	defer s.mcp.failMu.Unlock()
	if len(s.mcp.fails) != n {
		t.Fatalf("不带口令的请求不该留记录")
	}
}

func TestFormatUIScales(t *testing.T) {
	scr := phones.UIScreen{Package: "p", Width: 1080, Height: 2400, Elements: []phones.UIElement{{Text: "登录", Class: "Button", Clickable: true, Bounds: [4]int{100, 1800, 980, 1950}}}}
	out := formatUI(scr, 2)
	if !strings.Contains(out, "中心(270,937)") || !strings.Contains(out, "540x1200") || !strings.Contains(out, "可点") {
		t.Fatal(out)
	}
}

func httptestServer(t *testing.T, s *Server) string {
	t.Helper()
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts.URL
}
