package network

import (
	"strings"
	"testing"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func TestParseSubDNS(t *testing.T) {
	body := `proxies: []
dns:
  enable: true
  proxy-server-nameserver-policy:
    a.example.com: ['https://ns.example.org/q', 'tls://9.9.9.9']
    b.example.com: https://ns.example.org/q
hosts:
  x.example.net: a.example.com
  'bad key': 1.2.3.4
`
	d := ParseSubDNS(body, nil)
	if d == nil || len(d.ServerPolicy) != 2 || d.ServerPolicy["a.example.com"][1] != "tls://9.9.9.9" || d.ServerPolicy["b.example.com"][0] != "https://ns.example.org/q" {
		t.Fatalf("policy: %+v", d)
	}
	if len(d.Hosts) != 1 || d.Hosts["x.example.net"][0] != "a.example.com" {
		t.Fatalf("hosts: %+v", d.Hosts)
	}
	if ParseSubDNS("proxies: []\n", nil) != nil {
		t.Fatal("没有 DNS 设置应返回 nil")
	}
}

// EMSL 原始订阅的写法：节点是假域名，hosts 把它指到专属域名，proxy-server-nameserver 指向自己的 DNS。
func TestParseSubDNSOwnResolver(t *testing.T) {
	body := `dns:
  nameserver: ['https://ns.example.org/q', 'udp://127.0.0.1:53']
  proxy-server-nameserver: ['udp://127.0.0.1:7874']
  nameserver-policy: {+.ts.net: 100.100.100.100, other.example.com: 1.1.1.1}
hosts:
  fake.example.com: real.example.net
`
	nodes := []Node{
		{Protocol: "clash", Address: `{"name":"a","server":"fake.example.com","port":443}`},
		{Protocol: "clash", Address: `{"name":"b","server":"1.2.3.4","port":443}`},
		{Protocol: "vless", Address: "vless://u@other.example.com:443"},
	}
	d := ParseSubDNS(body, nodes)
	if d == nil {
		t.Fatal("nil")
	}
	want := map[string]string{"fake.example.com": "https://ns.example.org/q", "real.example.net": "https://ns.example.org/q", "other.example.com": "1.1.1.1"}
	for k, v := range want {
		if got := d.ServerPolicy[k]; len(got) != 1 || got[0] != v {
			t.Fatalf("%s: %v（全部 %v）", k, got, d.ServerPolicy)
		}
	}
	if _, ok := d.ServerPolicy["1.2.3.4"]; ok {
		t.Fatal("IP 不该进规则")
	}
	// 指向普通公共 DNS 的 proxy-server-nameserver 不管
	if ParseSubDNS("dns:\n  nameserver: [8.8.8.8]\n  proxy-server-nameserver: [223.5.5.5]\n", nodes) != nil {
		t.Fatal("普通公共 DNS 不该生成规则")
	}
}

func TestBuildMergesSubDNS(t *testing.T) {
	st := store.State{Proxies: []store.Proxy{
		{ID: "sub-b", Protocol: "subscription", SubDNS: &store.SubDNS{ServerPolicy: map[string][]string{"a.example.com": {"https://b/q"}}}},
		{ID: "sub-a", Protocol: "subscription", SubDNS: &store.SubDNS{
			ServerPolicy: map[string][]string{"a.example.com": {"https://a/q"}},
			Hosts:        map[string][]string{"x.example.net": {"a.example.com"}}}},
	}}
	y := Build(st, Options{DNSListen: "127.0.0.1:1053"}).YAML
	if !strings.Contains(y, `proxy-server-nameserver-policy: {"a.example.com":["https://a/q"]}`) {
		t.Fatalf("policy 没合进去或顺序不对：\n%s", y)
	}
	if !strings.Contains(y, `hosts: {"x.example.net":["a.example.com"]}`) {
		t.Fatalf("hosts 没合进去：\n%s", y)
	}
	if strings.Contains(Build(store.State{}, Options{DNSListen: "127.0.0.1:1053"}).YAML, "proxy-server-nameserver-policy") {
		t.Fatal("没订阅 DNS 时不该写")
	}
}
