package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/events"
)

// 改动类请求记成「操作记录」；失败的带上原因；不在表里的（打字等）不记；GET 不记。
func TestOpsLogged(t *testing.T) {
	old := events.Default
	events.Default = &events.Log{}
	defer func() { events.Default = old }()
	s := New(nil, nil, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = t.TempDir()
	ts := httptestServer(t, s)

	if code, _ := aiReq(t, http.MethodPost, ts+"/api/ai/keys", `{"name":"秘钥1","actions":["view"]}`); code != http.StatusCreated {
		t.Fatalf("新建钥匙 %d", code)
	}
	aiReq(t, http.MethodPost, ts+"/api/ai/keys", `{"name":"","actions":[]}`) // 没名字 → 失败
	aiReq(t, http.MethodGet, ts+"/api/ai", ``)

	got := events.Default.Query(10, events.CatOp, "")
	if len(got) != 2 {
		t.Fatalf("应记 2 条操作：%+v", got)
	}
	if got[1].Msg != "新建 AI 钥匙" || got[1].Level != events.LevelInfo {
		t.Fatalf("成功那条：%+v", got[1])
	}
	if got[0].Level != events.LevelError || !strings.Contains(got[0].Msg, "失败") {
		t.Fatalf("失败那条：%+v", got[0])
	}
	code, m := aiReq(t, http.MethodGet, ts+"/api/events?cat=op", ``)
	if code != 200 || m["events"] == nil || m["counts"] == nil {
		t.Fatalf("GET /api/events：%d %v", code, m)
	}
}
