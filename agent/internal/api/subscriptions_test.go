package api

import (
	"context"
	"errors"
	"testing"

	netcfg "github.com/zhangchedan000/prism-phone/agent/internal/network"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func node(name, server string) netcfg.Node {
	return netcfg.Node{Name: name, Protocol: "clash", Address: `{"name":"` + name + `","server":"` + server + `","type":"anytls"}`}
}

// 订阅自动更新（踩坑 #215）：用订阅地址导入会记住订阅；机场换 IP 后更新按名字原地改地址，手机绑定不变；
// 订阅里没了的：没人用就删，有人用先留着；拉订阅失败不动节点。
func TestSubscriptionAutoUpdate(t *testing.T) {
	srv, st := newTestServer(t, "")
	feed := []netcfg.Node{node("HK 01", "1.1.1.1"), node("HK 02", "1.1.1.1"), node("US 01", "2.2.2.2")}
	var ferr error
	old := fetchSubNodes
	fetchSubNodes = func(context.Context, string) ([]netcfg.Node, []string, *store.SubDNS, error) {
		return feed, nil, nil, ferr
	}
	defer func() { fetchSubNodes = old }()

	// 老版本一次性导入过的同名节点（没记订阅）+ 一台手机在用它
	_ = st.Update(func(s *store.State) error {
		s.Proxies = append(s.Proxies, store.Proxy{ID: "old-hk1", Name: "HK 01", Protocol: "clash", Address: `{"server":"9.9.9.9"}`, Check: &store.ProxyCheck{Error: "超时"}})
		s.Phones = append(s.Phones, store.Phone{ID: "ph1", ProxyID: "old-hk1"})
		return nil
	})
	var imp map[string]any
	if code := do(t, srv, "POST", "/proxies/import", `{"url":"https://sub.example.com/x?token=1","note":"机场"}`, &imp); code != 200 {
		t.Fatalf("导入：%d %v", code, imp)
	}
	if imp["added"].(float64) != 2 || imp["updated"].(float64) != 1 {
		t.Fatalf("老节点应被认领并改地址、另两个新加：%v", imp)
	}
	sid := imp["subscription"].(string)
	snap := st.Snapshot()
	hk1 := snap.Proxy("old-hk1")
	if hk1 == nil || hk1.Sub != sid || hk1.Check != nil || hk1.Address != feed[0].Address {
		t.Fatalf("认领的老节点：%+v", hk1)
	}
	sub := snap.Proxy(sid)
	if sub == nil || sub.Protocol != "subscription" || sub.Name != "机场" || sub.SubStatus == nil || !sub.SubStatus.OK || sub.SubStatus.Nodes != 3 {
		t.Fatalf("订阅记录：%+v", sub)
	}
	// 同一个地址再导入：不重复建订阅
	do(t, srv, "POST", "/proxies/import", `{"url":"https://sub.example.com/x?token=1"}`, &imp)
	if imp["subscription"].(string) != sid {
		t.Fatal("同一订阅地址不该建第二条")
	}

	// 机场换 IP：HK 01、HK 02 换服务器，US 01 下线，加了 JP 01
	feed = []netcfg.Node{node("HK 01", "3.3.3.3"), node("HK 02", "3.3.3.3"), node("JP 01", "4.4.4.4")}
	var r struct{ Status store.SubStatus }
	if code := do(t, srv, "POST", "/proxies/"+sid+"/refresh", "", &r); code != 200 {
		t.Fatalf("立即更新：%d", code)
	}
	if s := r.Status; s.Updated != 2 || s.Added != 1 || s.Removed != 1 || s.Kept != 0 {
		t.Fatalf("更新结果：%+v", s)
	}
	snap = st.Snapshot()
	if p := snap.Proxy("old-hk1"); p == nil || p.Address != feed[0].Address {
		t.Fatalf("手机在用的节点应原地改地址、ID 不变：%+v", p)
	}
	n := 0
	for _, p := range snap.Proxies {
		if p.Sub == sid {
			n++
			if p.Name == "US 01" {
				t.Fatal("下线且没人用的节点应删掉")
			}
		}
	}
	if n != 3 {
		t.Fatalf("订阅下应有 3 个节点：%d", n)
	}
	// 手机在用的节点从订阅里没了：先留着
	feed = []netcfg.Node{node("HK 02", "3.3.3.3"), node("JP 01", "4.4.4.4")}
	do(t, srv, "POST", "/proxies/"+sid+"/refresh", "", &r)
	snap = st.Snapshot()
	if r.Status.Kept != 1 || snap.Proxy("old-hk1") == nil {
		t.Fatalf("有手机在用的不能删：%+v", r.Status)
	}
	// 拉订阅失败：报错、记在订阅上，节点不动
	ferr = errors.New("下载失败")
	if code := do(t, srv, "POST", "/proxies/"+sid+"/refresh", "", nil); code != 400 {
		t.Fatalf("拉失败应报错：%d", code)
	}
	snap = st.Snapshot()
	if s := snap.Proxy(sid).SubStatus; s.OK || s.Error == "" {
		t.Fatalf("失败应记在订阅上：%+v", s)
	}
	if snap.Proxy("old-hk1") == nil {
		t.Fatal("拉失败不该动节点")
	}
	// 删订阅：节点留着，只是不再跟着更新
	if code := do(t, srv, "DELETE", "/proxies/"+sid, "", nil); code != 200 {
		t.Fatalf("删订阅：%d", code)
	}
	snap = st.Snapshot()
	if p := snap.Proxy("old-hk1"); p == nil || p.Sub != "" {
		t.Fatalf("删订阅后节点应留着并解除关联：%+v", p)
	}
}
