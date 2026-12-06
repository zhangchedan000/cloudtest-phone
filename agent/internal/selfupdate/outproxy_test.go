package selfupdate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 升级下载先走管家的出门入口（pp-out），入口不通就退回直连（踩坑 #217）。
func TestHTTPGetViaOutProxyThenDirect(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "direct") }))
	defer origin.Close()
	proxied := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied++
		fmt.Fprint(w, "via-proxy") // 普通 HTTP 代理请求：r.URL 是完整地址
	}))
	defer proxy.Close()
	defer func() { OutProxy = "" }()

	OutProxy = proxy.URL
	if b, err := httpGet(context.Background(), origin.URL+"/x"); err != nil || string(b) != "via-proxy" || proxied != 1 {
		t.Fatalf("有入口应先走入口：%q %v proxied=%d", b, err, proxied)
	}
	OutProxy = "http://127.0.0.1:1" // 入口没开
	if b, err := httpGet(context.Background(), origin.URL+"/x"); err != nil || string(b) != "direct" {
		t.Fatalf("入口不通应退回直连：%q %v", b, err)
	}
}
