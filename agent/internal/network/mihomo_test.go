package network

import (
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func state() store.State {
	return store.State{
		Proxies: []store.Proxy{
			{ID: "p1", Name: "达拉斯", Protocol: "socks5", Address: `socks5://user:p%22a%3Ass@1.2.3.4:1080`},
			{ID: "p2", Name: "纽约", Protocol: "http", Address: "5.6.7.8:3128"},
			{ID: "p3", Name: "订阅", Protocol: "subscription", Address: "https://sub.example.com/clash"},
		},
		Phones: []store.Phone{
			{ID: "a", IP: "10.88.0.10", ProxyID: "p1"},
			{ID: "b", IP: "10.88.0.11", ProxyID: "p2"},
			{ID: "c", IP: "10.88.0.12", ProxyID: "p3"},
			{ID: "d", IP: "10.88.0.13", ProxyID: ""},
			{ID: "e", IP: "10.88.0.14", ProxyID: "gone"},
			{ID: "f", IP: "10.88.0.15", ProxyID: DirectDevProxyID},
		},
	}
}

func TestEachPhoneGoesThroughItsOwnProxy(t *testing.T) {
	res := Build(state(), Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053", Subnet: "10.88.0.0/16"})
	y := res.YAML
	for _, want := range []string{
		"SRC-IP-CIDR,10.88.0.10/32,px-p1", "SRC-IP-CIDR,10.88.0.11/32,px-p2", "MATCH,REJECT",
		`"password":"p\"a:ss"`, `"type":"socks5"`, `"type":"http"`, `"server":"5.6.7.8"`, `"port":1080`,
	} {
		if !strings.Contains(y, want) {
			t.Fatalf("配置里缺 %q：\n%s", want, y)
		}
	}
	if strings.HasSuffix(strings.TrimSpace(y), "DIRECT") || strings.Contains(y, "10.88.0.15/32,DIRECT") {
		t.Fatal("正式机器不允许直连")
	}
	for id, reason := range map[string]string{"c": "导入订阅", "d": "没有分配代理", "e": "删除", "f": ""} {
		got, blocked := res.Blocked[id]
		if reason == "" {
			continue
		}
		if !blocked || !strings.Contains(got, reason) {
			t.Fatalf("设备 %s 应被拦截（%s），得到 %q", id, reason, got)
		}
	}
	if strings.Contains(y, "10.88.0.12") || strings.Contains(y, "10.88.0.13") {
		t.Fatal("没出口的设备不应有放行规则（落到 MATCH,REJECT）")
	}
}

func TestDevHostAllowsDirect(t *testing.T) {
	res := Build(state(), Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053", DevHost: true})
	if !strings.Contains(res.YAML, "SRC-IP-CIDR,10.88.0.15/32,DIRECT") {
		t.Fatal("开发机的直连设备应放行")
	}
}

func TestNoProxiesStillValid(t *testing.T) {
	res := Build(store.State{}, Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053"})
	if !strings.Contains(res.YAML, "proxies:\n  []") || !strings.Contains(res.YAML, "MATCH,REJECT") {
		t.Fatalf("空配置不对：\n%s", res.YAML)
	}
}

func TestRedirModeUsesRedirPort(t *testing.T) {
	// 默认 TPROXY
	if res := Build(store.State{}, Options{TProxyPort: 7893}); !strings.Contains(res.YAML, "tproxy-port: 7893") || strings.Contains(res.YAML, "redir-port") {
		t.Fatalf("默认应是 tproxy-port：\n%s", res.YAML)
	}
	// Redir 模式用 redir-port（板子 vendor 内核 tproxy 不行时，踩坑 #101）
	res := Build(store.State{}, Options{TProxyPort: 7893, Redir: true})
	if !strings.Contains(res.YAML, "redir-port: 7893") || strings.Contains(res.YAML, "tproxy-port") {
		t.Fatalf("Redir 模式应是 redir-port、不含 tproxy-port：\n%s", res.YAML)
	}
}

// 节点服务器域名用宿主机系统 DNS 解析（和宿主机本身连节点的效果一致，踩坑 #123）。
func TestProxyServerNameserver(t *testing.T) {
	y := Build(state(), Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053"}).YAML
	if !strings.Contains(y, `proxy-server-nameserver: [system]`) {
		t.Fatalf("缺 proxy-server-nameserver：\n%s", y)
	}
}

// 手机 DNS（DoH）走手机在用的节点，最后才直连：板子出口在国内时 1.1.1.1 直连不通（踩坑 #217）。
func TestDNSGoesThroughProxies(t *testing.T) {
	y := Build(state(), Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053"}).YAML
	for _, want := range []string{
		`nameserver: ["https://1.1.1.1/dns-query#pp-dns", "https://8.8.8.8/dns-query#pp-dns"]`,
		`"name":"pp-dns"`, `"proxies":["px-p1","px-p2","DIRECT"]`, `"type":"fallback"`,
	} {
		if !strings.Contains(y, want) {
			t.Fatalf("配置里缺 %q：\n%s", want, y)
		}
	}
	// 没有手机在用代理：没有分组可引用，DoH 直接查
	e := Build(store.State{}, Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053"}).YAML
	if !strings.Contains(e, `nameserver: ["https://1.1.1.1/dns-query"]`) || strings.Contains(e, "pp-dns") {
		t.Fatalf("没代理时不该引用 pp-dns：\n%s", e)
	}
}

// 管家自己上网的入口：pp-out 先手机在用的节点、再补代理库的（不含订阅那条），最后直连，只监听本机（踩坑 #217）。
func TestOutGroup(t *testing.T) {
	y := Build(state(), Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053", CheckPort: 7899, OutPort: 7897}).YAML
	for _, want := range []string{
		`"name":"pp-out"`, `"proxies":["px-p1","px-p2","DIRECT"]`,
		`{name: pp-out-in, type: mixed, listen: 127.0.0.1, port: 7897, proxy: pp-out}`,
		`{name: pp-check-in, type: mixed, listen: 127.0.0.1, port: 7899, proxy: pp-check}`,
	} {
		if !strings.Contains(y, want) {
			t.Fatalf("配置里缺 %q：\n%s", want, y)
		}
	}
	if strings.Count(y, "listeners:") != 1 {
		t.Fatalf("listeners 只能有一段：\n%s", y)
	}
	// 没有任何代理也能生成（只有直连）
	e := Build(store.State{}, Options{TProxyPort: 7893, OutPort: 7897}).YAML
	if !strings.Contains(e, `"proxies":["DIRECT"]`) || !strings.Contains(e, "pp-out-in") {
		t.Fatalf("没代理时 pp-out 只放直连：\n%s", e)
	}
}

// 开了检测入口（整个代理库都进配置）时，DNS 分组还是只用手机在用的节点。
func TestDNSGroupOnlyPhoneProxies(t *testing.T) {
	st := state()
	st.Proxies = append(st.Proxies, store.Proxy{ID: "p9", Name: "没人用", Protocol: "socks5", Address: "socks5://9.9.9.9:1080"})
	y := Build(st, Options{TProxyPort: 7893, DNSListen: "10.88.0.1:1053", CheckPort: 7899}).YAML
	if !strings.Contains(y, `"name":"pp-dns","proxies":["px-p1","px-p2","DIRECT"]`) {
		t.Fatalf("pp-dns 只该有手机在用的节点：\n%s", y)
	}
}
