package phones

import (
	"context"
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// probeRunner 假装手机里的 nc：online=true 返回 204，否则超时。
type probeRunner struct {
	fakeRunner
	online bool
}

func (r *probeRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	base, err := r.fakeRunner.Run(ctx, name, args...)
	if len(args) >= 5 && args[2] == "sh" && args[4] == netProbe {
		if r.online {
			return "HTTP/1.1 204 No Content\r\n", nil
		}
		return "nc: Timeout\n", nil
	}
	return base, err
}

func TestInternetCheck(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	ctx := context.Background()
	p, _ := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	r := &probeRunner{online: true}
	svc.run = r
	if svc.CheckInternet(ctx, p.ID) != nil {
		t.Fatal("没开机不该检查")
	}
	if err := svc.Start(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	svc.SampleInternet(ctx)
	view := func() *NetStatus {
		for _, v := range svc.List(ctx) {
			if v.ID == p.ID {
				return v.Net
			}
		}
		return nil
	}
	if n := view(); n == nil || !n.OK {
		t.Fatalf("能上网应显示 OK：%+v", n)
	}
	r.online = false
	svc.SampleInternet(ctx)
	if n := view(); n == nil || n.OK || !strings.Contains(n.Error, "超时") {
		t.Fatalf("上不了网应报错：%+v", n)
	}
	_ = svc.Stop(ctx, p.ID)
	svc.SampleInternet(ctx)
	if n := view(); n != nil {
		t.Fatalf("关机后不该再显示：%+v", n)
	}
}

// dnsRunner 在 probeRunner 基础上假装手机里查域名：dnsOK=false 时 ping 报 unknown host。
type dnsRunner struct {
	probeRunner
	dnsOK bool
}

func (r *dnsRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	if len(args) >= 5 && args[2] == "sh" && args[4] == netDNSProbe {
		if r.dnsOK {
			return "PING connectivitycheck.gstatic.com (142.250.1.1) 56(84) bytes of data.\n", nil
		}
		return "ping: unknown host connectivitycheck.gstatic.com\n", nil
	}
	return r.probeRunner.Run(ctx, name, args...)
}

// 上不了网时说清是哪一段坏了：这台的代理不通 / 手机查不到域名（踩坑 #217）。
func TestInternetCheckSaysWhy(t *testing.T) {
	svc, _, st := newTestService(t, true, "software")
	ctx := context.Background()
	p, _ := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err := svc.Start(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	proxyOK := false
	checks := 0
	_ = st.Update(func(s *store.State) error {
		s.Proxies = append(s.Proxies, store.Proxy{ID: "px", Name: "美国1", Protocol: "socks5", Address: "socks5://x"})
		for i := range s.Phones {
			if s.Phones[i].ID == p.ID {
				s.Phones[i].ProxyID = "px"
			}
		}
		return nil
	})
	svc.proxyChecker = func(_ context.Context, id string) error {
		checks++
		return st.Update(func(s *store.State) error {
			for i := range s.Proxies {
				if s.Proxies[i].ID == id {
					s.Proxies[i].Check = &store.ProxyCheck{OK: proxyOK, Error: map[bool]string{false: "连接被断开"}[proxyOK]}
				}
			}
			return nil
		})
	}
	r := &dnsRunner{dnsOK: true}
	svc.run = r

	n := svc.CheckInternet(ctx, p.ID)
	if n == nil || n.OK || !strings.Contains(n.Error, "美国1") || !strings.Contains(n.Error, "连接被断开") || checks != 1 {
		t.Fatalf("代理不通应点名这台的代理并重测一次：%+v checks=%d", n, checks)
	}
	// 10 分钟内不重复重测
	svc.CheckInternet(ctx, p.ID)
	if checks != 1 {
		t.Fatalf("重测要限频：checks=%d", checks)
	}

	// 代理是好的、手机查不到域名 → 报 DNS
	proxyOK = true
	_ = svc.proxyChecker(ctx, "px")
	r.dnsOK = false
	if n := svc.CheckInternet(ctx, p.ID); n == nil || n.OK || !strings.Contains(n.Error, "DNS") {
		t.Fatalf("应报 DNS 问题：%+v", n)
	}
	// 代理好、DNS 好，还是不通 → 原来的通用提示
	r.dnsOK = true
	if n := svc.CheckInternet(ctx, p.ID); n == nil || n.OK || !strings.Contains(n.Error, "超时") {
		t.Fatalf("找不出原因时用通用提示：%+v", n)
	}
	r.online = true
	if n := svc.CheckInternet(ctx, p.ID); n == nil || !n.OK {
		t.Fatalf("能上网应 OK：%+v", n)
	}
}
