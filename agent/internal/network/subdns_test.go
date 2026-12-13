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
	d := ParseSubDNS(body)
	if d == nil || len(d.ServerPolicy) != 2 || d.ServerPolicy["a.example.com"][1] != "tls://9.9.9.9" || d.ServerPolicy["b.example.com"][0] != "https://ns.example.org/q" {
		t.Fatalf("policy: %+v", d)
	}
	if len(d.Hosts) != 1 || d.Hosts["x.example.net"][0] != "a.example.com" {
		t.Fatalf("hosts: %+v", d.Hosts)
	}
	if ParseSubDNS("proxies: []\n") != nil {
		t.Fatal("没有 DNS 设置应返回 nil")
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
