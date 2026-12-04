package selfupdate

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestVerify(t *testing.T) {
	old := pubKeyText
	defer func() { pubKeyText = old }()

	pubKeyText = ""
	if err := Verify([]byte("x"), nil); err != nil {
		t.Fatalf("没启用签名应直接通过：%v", err)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	pubKeyText = base64.StdEncoding.EncodeToString(pub) + "\n"
	data := []byte("升级包内容")
	sig := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)) + "\n")
	if err := Verify(data, sig); err != nil {
		t.Fatalf("正确签名应通过：%v", err)
	}
	if err := Verify([]byte("被换掉的包"), sig); err == nil {
		t.Fatal("内容被换了应不通过")
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if err := Verify(data, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(other, data)))); err == nil {
		t.Fatal("别的私钥签的应不通过")
	}
	if err := Verify(data, []byte("乱码")); err == nil {
		t.Fatal("签名格式不对应不通过")
	}
}
