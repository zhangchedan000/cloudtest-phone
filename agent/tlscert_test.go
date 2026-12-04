package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"
)

// 板子证书是带约束的 CA：自己的 IP 能验过；拿它的私钥给别的网站签的证书验不过。
func TestSelfSignedCertIsNameConstrained(t *testing.T) {
	dir := t.TempDir()
	c, err := selfSignedCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if !constrained(ca) {
		t.Fatal("证书应带名称约束")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := ca.Verify(x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.1"}); err != nil {
		t.Fatalf("本机地址应能验过：%v", err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "evil"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"www.example.com"}, IPAddresses: []net.IP{net.IPv4(8, 8, 8, 8)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, c.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	evil, _ := x509.ParseCertificate(der)
	if _, err := evil.Verify(x509.VerifyOptions{Roots: roots, DNSName: "www.example.com"}); err == nil {
		t.Fatal("用板子私钥给别的网站签的证书不应验过")
	}
	// 缓存的证书带约束：再加载不重生成
	c2, err := selfSignedCert(dir)
	if err != nil || string(c2.Certificate[0]) != string(c.Certificate[0]) {
		t.Fatalf("应复用缓存证书：%v", err)
	}
}
