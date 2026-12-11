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

// firstKey 从 GET /api/ai 的返回里取第一把钥匙。
func firstKey(m map[string]any) map[string]any {
	ks, _ := m["keys"].([]any)
	if len(ks) == 0 {
		return nil
	}
	k, _ := ks[0].(map[string]any)
	return k
}

func TestAIKeysCRUDAndSwitch(t *testing.T) {
	dir := t.TempDir()
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = dir
	ts := httptestServer(t, s)

	// 新建一把钥匙（备注名 + 权限 + 30 天有效期）
	code, m := aiReq(t, http.MethodPost, ts+"/api/ai/keys", `{"name":"秘钥1","actions":["view","control"],"days":30}`)
	id, _ := m["id"].(string)
	secret, _ := m["secret"].(string)
	if code != http.StatusCreated || id == "" || len(secret) < 16 {
		t.Fatalf("新建钥匙：%d %v", code, m)
	}
	if m["expiresAt"] == "" || m["expiresAt"] == nil {
		t.Fatalf("应有到期时间：%v", m["expiresAt"])
	}
	if c, _ := mcpPost(t, ts+"/mcp", secret, initBody); c != 200 {
		t.Fatalf("新钥匙应能用：%d", c)
	}

	// 改名改成空 → 拒绝（新建不给名字会按序号自动起名，见 TestAINextKey）
	if c, _ := aiReq(t, http.MethodPut, ts+"/api/ai/keys/"+id, `{"name":"  "}`); c != http.StatusBadRequest {
		t.Fatalf("改成空名应拒绝：%d", c)
	}
	// 没选权限 → 拒绝
	if c, _ := aiReq(t, http.MethodPost, ts+"/api/ai/keys", `{"name":"x","actions":[]}`); c != http.StatusBadRequest {
		t.Fatalf("没权限应拒绝：%d", c)
	}

	// 换新口令：旧的失效、新的能用
	_, m = aiReq(t, http.MethodPost, ts+"/api/ai/keys/"+id+"/rotate", "")
	newSec, _ := m["secret"].(string)
	if newSec == "" || newSec == secret {
		t.Fatalf("换新口令应变：%v", m)
	}
	if c, _ := mcpPost(t, ts+"/mcp", secret, initBody); c != http.StatusUnauthorized {
		t.Fatalf("旧口令应失效：%d", c)
	}
	if c, _ := mcpPost(t, ts+"/mcp", newSec, initBody); c != 200 {
		t.Fatalf("新口令应能用：%d", c)
	}

	// 改成停用 → 403（口令本身对）
	if c, _ := aiReq(t, http.MethodPut, ts+"/api/ai/keys/"+id, `{"disabled":true}`); c != 200 {
		t.Fatalf("停用：%d", c)
	}
	if c, _ := mcpPost(t, ts+"/mcp", newSec, initBody); c != http.StatusForbidden {
		t.Fatalf("停用后应 403：%d", c)
	}
	// 改回启用 + 改成永久
	if c, _ := aiReq(t, http.MethodPut, ts+"/api/ai/keys/"+id, `{"disabled":false,"days":0}`); c != 200 {
		t.Fatalf("启用：%d", c)
	}
	_, m = aiReq(t, http.MethodGet, ts+"/api/ai", "")
	if k := firstKey(m); k == nil || k["expiresAt"] != nil && k["expiresAt"] != "" {
		t.Fatalf("应改成永久（无到期）：%v", m["keys"])
	}

	// 关掉 AI 控制：管理口令也进不了 /mcp
	if c, _ := aiReq(t, http.MethodPut, ts+"/api/ai", `{"enabled":false}`); c != 200 {
		t.Fatalf("关 AI：%d", c)
	}
	for _, tok := range []string{newSec, "admin-token-0123456789"} {
		if c, _ := mcpPost(t, ts+"/mcp", tok, initBody); c != http.StatusForbidden {
			t.Fatalf("关了之后应拒绝：%d", c)
		}
	}

	// 删钥匙
	if c, _ := aiReq(t, http.MethodDelete, ts+"/api/ai/keys/"+id, ""); c != 200 {
		t.Fatalf("删钥匙：%d", c)
	}
	if c, _ := aiReq(t, http.MethodDelete, ts+"/api/ai/keys/"+id, ""); c != http.StatusNotFound {
		t.Fatalf("删不存在的应 404：%d", c)
	}

	// 重启后读回（开关状态持久；钥匙已删）
	s2 := New(nil, nil, nil, "admin-token-0123456789", nil)
	s2.aiDirOverride = dir
	s2.LoadAISettings()
	if !s2.aiOffNow() {
		t.Fatal("重启后应仍是关闭状态")
	}
	if len(s2.keysCopy()) != 0 {
		t.Fatalf("钥匙应已删：%v", s2.keysCopy())
	}
	if fi, err := os.Stat(filepath.Join(dir, "ai-settings.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("设置文件权限应 600：%v %v", fi, err)
	}
}

// TestAILegacyTokenMigration 旧版单钥匙（文件里的 token / 环境变量 PP_AI_TOKEN）启动时迁移成一把全权钥匙「默认钥匙」。
func TestAILegacyTokenMigration(t *testing.T) {
	// a) 文件里残留旧 token
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "ai-settings.json"), []byte(`{"token":"legacy-token-1234567890","off":false}`), 0o600)
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = dir
	s.LoadAISettings()
	keys := s.keysCopy()
	if len(keys) != 1 || keys[0].Secret != "legacy-token-1234567890" || keys[0].Name != "默认钥匙" || len(keys[0].Actions) != len(allActionList()) {
		t.Fatalf("文件旧 token 应迁移成全权默认钥匙：%v", keys)
	}
	ts := httptestServer(t, s)
	if c, _ := mcpPost(t, ts+"/mcp", "legacy-token-1234567890", initBody); c != 200 {
		t.Fatalf("迁移后旧 token 应能用：%d", c)
	}

	// b) 环境变量 PP_AI_TOKEN（main 先 SetAIToken 再 LoadAISettings）
	dir2 := t.TempDir()
	s2 := New(nil, nil, nil, "admin-token-0123456789", nil)
	s2.aiDirOverride = dir2
	s2.SetAIToken("env-ai-token-abcdefgh")
	s2.LoadAISettings()
	keys2 := s2.keysCopy()
	if len(keys2) != 1 || keys2[0].Secret != "env-ai-token-abcdefgh" {
		t.Fatalf("环境变量 token 应迁移：%v", keys2)
	}
	// 落盘后再读一次：不重复迁移
	s3 := New(nil, nil, nil, "admin-token-0123456789", nil)
	s3.aiDirOverride = dir2
	s3.LoadAISettings()
	if len(s3.keysCopy()) != 1 {
		t.Fatalf("不应重复迁移：%v", s3.keysCopy())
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
	s.mcpAudit("1.2.3.4", aiKey{ID: "k-a", Name: "秘钥1"}, "tap", map[string]any{"x": 1}, nil, 0)
	s.mcpAudit("1.2.3.4", aiKey{ID: "k-b", Name: "秘钥2"}, "launch_app", map[string]any{"app": "微信"}, nil, 0)

	getLog := func(q string) []map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts+"/api/ai/log"+q, nil)
		req.Header.Set("Authorization", "Bearer admin-token-0123456789")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var list []map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&list)
		resp.Body.Close()
		return list
	}
	list := getLog("")
	if len(list) != 2 || list[0]["tool"] != "launch_app" {
		t.Fatalf("应新的在前：%v", list)
	}
	if list[0]["key"] != "秘钥2" || list[0]["keyId"] != "k-b" {
		t.Fatalf("日志应带钥匙备注名和 ID：%v", list[0])
	}
	// 按钥匙过滤：只看秘钥1
	if f := getLog("?key=k-a"); len(f) != 1 || f[0]["tool"] != "tap" {
		t.Fatalf("按钥匙过滤：%v", f)
	}
	// 日志滚动过（旧的在 .1）：两份都要读到，旧的排在后面
	_ = os.WriteFile(filepath.Join(dir, "ai-actions.log.1"), []byte(`{"time":"2026-01-01T00:00:00Z","tool":"swipe","key":"秘钥1","keyId":"k-a","ok":true}`+"\n"), 0o600)
	if f := getLog("?key=k-a"); len(f) != 2 || f[0]["tool"] != "tap" || f[1]["tool"] != "swipe" {
		t.Fatalf("应连 .1 一起读、新的在前：%v", f)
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

// 「接入说明」的钥匙：没用过就一直给同一把；被 AI 用过一次就换新的（序号名、抄上一把的范围和权限），旧的留着能用。
func TestAINextKey(t *testing.T) {
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = t.TempDir()
	ts := httptestServer(t, s)
	code, a := aiReq(t, http.MethodPost, ts+"/api/ai/keys/next", ``)
	if code != http.StatusCreated || a["name"] != "钥匙 1" {
		t.Fatalf("第一把：%d %v", code, a)
	}
	id1, _ := a["id"].(string)
	// 改成只给分组 g1 + 能编辑
	aiReq(t, http.MethodPut, ts+"/api/ai/keys/"+id1, `{"groups":["g1"],"actions":["view","control","delete"]}`)
	if code, b := aiReq(t, http.MethodPost, ts+"/api/ai/keys/next", ``); code != 200 || b["id"] != id1 {
		t.Fatalf("没用过应还是同一把：%d %v", code, b)
	}
	s.touchKey(id1) // AI 用了一次
	code, c := aiReq(t, http.MethodPost, ts+"/api/ai/keys/next", ``)
	if code != http.StatusCreated || c["id"] == id1 || c["name"] != "钥匙 2" {
		t.Fatalf("用过应换新：%d %v", code, c)
	}
	if g, _ := c["groups"].([]any); len(g) != 1 || g[0] != "g1" {
		t.Fatalf("应抄上一把的分组：%v", c["groups"])
	}
	if acts, _ := c["actions"].([]any); len(acts) != 3 {
		t.Fatalf("应抄上一把的权限：%v", c["actions"])
	}
	// 新建不给名字也按序号
	if code, d := aiReq(t, http.MethodPost, ts+"/api/ai/keys", `{"actions":["view"]}`); code != http.StatusCreated || d["name"] != "钥匙 3" {
		t.Fatalf("没名字按序号：%d %v", code, d)
	}
}
