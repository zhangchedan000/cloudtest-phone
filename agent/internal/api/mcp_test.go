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

// seedKey 直接往内存里塞一把钥匙（测试用，免得走文件迁移）。
func seedKey(s *Server, k aiKey) {
	if k.ID == "" {
		k.ID = newKeyID()
	}
	if len(k.Actions) == 0 {
		k.Actions = allActionList()
	}
	s.aiMu.Lock()
	s.aiKeys = append(s.aiKeys, k)
	s.aiMu.Unlock()
}

func TestMCPAuthAndList(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	seedKey(s, aiKey{Name: "默认钥匙", Secret: "ai-token-abcdefghijkl"})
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
	// 2026-12-11 起所有工具都列出来（连接器接一次就够），能不能用按钥匙的细分权限，见 TestMCPKeyActionPermission
	for _, want := range []string{"create_phone", "delete_phone", "reset_phone", "switch_proxy", "install_apk_url", "backup_phone"} {
		if !names[want] {
			t.Fatalf("missing tool %s", want)
		}
		if mcpToolCategory[want] == "" {
			t.Fatalf("tool %s 没归到任何权限类别（谁都能用，不行）", want)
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

// TestMCPKeyAuthStates 钥匙的停用 / 过期 / 正常三种状态走 /mcp 的结果。
func TestMCPKeyAuthStates(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	seedKey(s, aiKey{Name: "停用的", Secret: "disabled-key-aaaaaaaa", Disabled: true})
	seedKey(s, aiKey{Name: "过期的", Secret: "expired-key-bbbbbbbb", ExpiresAt: "2000-01-01T00:00:00Z"})
	seedKey(s, aiKey{Name: "永久的", Secret: "good-key-cccccccccc"})
	ts := httptestServer(t, s)

	if c, _ := mcpPost(t, ts+"/mcp", "disabled-key-aaaaaaaa", initBody); c != http.StatusForbidden {
		t.Fatalf("停用的钥匙应 403：%d", c)
	}
	if c, _ := mcpPost(t, ts+"/mcp", "expired-key-bbbbbbbb", initBody); c != http.StatusForbidden {
		t.Fatalf("过期的钥匙应 403：%d", c)
	}
	if c, _ := mcpPost(t, ts+"/mcp", "good-key-cccccccccc", initBody); c != 200 {
		t.Fatalf("好的钥匙应能用：%d", c)
	}
	// 永久钥匙过期日留空
	if (&aiKey{}).expired() {
		t.Fatal("空 ExpiresAt 不该算过期")
	}
}

// TestMCPKeyActionPermission 只有「查看」权限的钥匙，tap（控制类）应被拒；拒绝发生在碰 svc 之前。
func TestMCPKeyActionPermission(t *testing.T) {
	dir := t.TempDir()
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = dir
	seedKey(s, aiKey{Name: "只读", Secret: "view-only-dddddddddd", Actions: []string{actView}})
	ts := httptestServer(t, s)
	_, m := mcpPost(t, ts+"/mcp", "view-only-dddddddddd",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tap","arguments":{"phone":"x","x":1,"y":2}}}`)
	res, _ := m["result"].(map[string]any)
	if res == nil || res["isError"] != true {
		t.Fatalf("只读钥匙 tap 应报错：%v", m)
	}
	txt := ""
	if cs, ok := res["content"].([]any); ok && len(cs) > 0 {
		txt, _ = cs[0].(map[string]any)["text"].(string)
	}
	if !strings.Contains(txt, "控制") {
		t.Fatalf("应提示没有控制权限：%q", txt)
	}
	// 只读钥匙删手机：在查手机之前就按权限拒掉
	_, m = mcpPost(t, ts+"/mcp", "view-only-dddddddddd",
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_phone","arguments":{"phone":"x"}}}`)
	res, _ = m["result"].(map[string]any)
	txt = ""
	if cs, ok := res["content"].([]any); ok && len(cs) > 0 {
		txt, _ = cs[0].(map[string]any)["text"].(string)
	}
	if res["isError"] != true || !strings.Contains(txt, "删除手机") {
		t.Fatalf("只读钥匙删手机应被拒：%q", txt)
	}
}

// 每个列出来的工具（除了 wait）都必须归到一个权限类别里，免得新加工具忘了设权限变成谁都能用。
func TestEveryToolHasCategory(t *testing.T) {
	for _, tool := range mcpTools {
		n := tool["name"].(string)
		if n == "wait" {
			continue
		}
		if mcpToolCategory[n] == "" {
			t.Fatalf("工具 %s 没有权限类别", n)
		}
	}
}

// TestAIKeyScope canPhone 的范围判断。
func TestAIKeyScope(t *testing.T) {
	all := &aiKey{}
	if !all.canPhone("any", "") {
		t.Fatal("不限范围应能操作任意手机")
	}
	scoped := &aiKey{Phones: []string{"p1", "p2"}}
	if !scoped.canPhone("p1", "") || scoped.canPhone("p9", "") {
		t.Fatal("限定范围只放行列表内的手机")
	}
	byGroup := &aiKey{Groups: []string{"g1"}}
	if !byGroup.canPhone("p9", "g1") || byGroup.canPhone("p9", "g2") || byGroup.canPhone("p9", "") {
		t.Fatal("按分组：分组里的手机放行，别的不放")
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
