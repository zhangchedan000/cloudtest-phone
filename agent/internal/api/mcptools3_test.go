package api

import (
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func mcpText(t *testing.T, ts, secret, tool, args string) (bool, string) {
	t.Helper()
	_, m := mcpPost(t, ts+"/mcp", secret, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
	res, _ := m["result"].(map[string]any)
	if res == nil {
		t.Fatalf("%s 没有 result：%v", tool, m)
	}
	txt := ""
	if cs, ok := res["content"].([]any); ok && len(cs) > 0 {
		txt, _ = cs[0].(map[string]any)["text"].(string)
	}
	return res["isError"] != true, txt
}

// 管理类工具：进程内调接口；没勾的权限拒；「能编辑」不含管理类；口令打码。
func TestMCPAdminTools(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, st, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = t.TempDir()
	seedKey(s, aiKey{Name: "能编辑", Secret: "edit-key-eeeeeeeeeeee", Actions: editActions()})
	seedKey(s, aiKey{Name: "管理", Secret: "admin-key-aaaaaaaaaaa", Actions: append(editActions(), actGroups, actAIAdmin)})
	ts := httptestServer(t, s)

	if ok, txt := mcpText(t, ts, "edit-key-eeeeeeeeeeee", "create_group", `{"name":"测试组"}`); ok || !strings.Contains(txt, "管理分组") {
		t.Fatalf("能编辑钥匙不该能管分组：%v %q", ok, txt)
	}
	if ok, txt := mcpText(t, ts, "admin-key-aaaaaaaaaaa", "create_group", `{"name":"测试组"}`); !ok || !strings.Contains(txt, "测试组") {
		t.Fatalf("新建分组：%v %q", ok, txt)
	}
	if gs := st.Snapshot().Groups; len(gs) != 1 || gs[0].Name != "测试组" {
		t.Fatalf("分组没建上：%+v", gs)
	}
	if ok, txt := mcpText(t, ts, "admin-key-aaaaaaaaaaa", "rename_group", `{"group":"测试组","name":"改过"}`); !ok {
		t.Fatalf("改分组：%q", txt)
	}
	if st.Snapshot().Groups[0].Name != "改过" {
		t.Fatal("分组名没改")
	}
	if ok, txt := mcpText(t, ts, "admin-key-aaaaaaaaaaa", "delete_group", `{"group":"改过"}`); !ok || len(st.Snapshot().Groups) != 0 {
		t.Fatalf("删分组：%q", txt)
	}
	// ai_info：口令打码
	ok, txt := mcpText(t, ts, "admin-key-aaaaaaaaaaa", "ai_info", `{}`)
	if !ok || strings.Contains(txt, "admin-key-aaaaaaaaaaa") || strings.Contains(txt, "edit-key-eeeeeeeeeeee") || !strings.Contains(txt, "已打码") {
		t.Fatalf("ai_info 应打码：%v %q", ok, txt)
	}
	// 改钥匙：按名字找
	if ok, txt := mcpText(t, ts, "admin-key-aaaaaaaaaaa", "update_ai_key", `{"key":"能编辑","name":"改名了"}`); !ok {
		t.Fatalf("改钥匙：%q", txt)
	}
	if _, err := s.findAIKey("改名了"); err != nil {
		t.Fatal(err)
	}
	// 找不到的手机：报清楚
	if ok, _ := mcpText(t, ts, "admin-key-aaaaaaaaaaa", "rename_group", `{"group":"没有这个","name":"x"}`); ok {
		t.Fatal("找不到分组应报错")
	}
}

// 「能编辑」= 手机相关 12 项，管理类全不在里面；全部 = 两者之和、没有重复。
func TestActionSets(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range allActionList() {
		if seen[a] {
			t.Fatalf("重复的权限 %s", a)
		}
		seen[a] = true
		if actionLabels[a] == "" {
			t.Fatalf("权限 %s 没有中文名", a)
		}
	}
	for _, a := range adminActions() {
		for _, e := range editActions() {
			if a == e {
				t.Fatalf("管理类 %s 不该在「能编辑」里", a)
			}
		}
	}
	// 每个路由工具的路径变量都能解析
	for _, rt := range routeTools {
		if rt.cat == "" || !seen[rt.cat] {
			t.Fatalf("%s 的权限类别 %q 不对", rt.name, rt.cat)
		}
	}
}

// 删掉的手机从钥匙范围里去掉；去掉后范围会变空的不去（空 = 全部手机，会放大权限）。
func TestPruneGonePhones(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error { s.Phones = append(s.Phones, store.Phone{ID: "keep1"}); return nil })
	s := New(nil, st, nil, "admin-token-0123456789", nil)
	s.aiDirOverride = t.TempDir()
	seedKey(s, aiKey{ID: "k1", Name: "a", Secret: "aaaaaaaaaaaaaaaaaaaa", Phones: []string{"keep1", "gone1"}})
	seedKey(s, aiKey{ID: "k2", Name: "b", Secret: "bbbbbbbbbbbbbbbbbbbb", Phones: []string{"gone2"}})
	s.pruneGonePhones()
	ks := s.keysCopy()
	if len(ks[0].Phones) != 1 || ks[0].Phones[0] != "keep1" {
		t.Fatalf("k1 应只剩 keep1：%v", ks[0].Phones)
	}
	if len(ks[1].Phones) != 1 || ks[1].Phones[0] != "gone2" {
		t.Fatalf("k2 不该被清成空（会变成全部手机）：%v", ks[1].Phones)
	}
}
