package selfupdate

import (
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// 升级包签名（ed25519）：私钥只在打包的人电脑上（build-dist.sh 用它签），公钥编进管家程序。
// 只核 SHA256 防不了「GitHub 上的文件被人换了」——程序和校验值是从同一个地方下的，一起换掉就核得过；
// 有了签名，没有私钥的人做不出能装上的升级包。
//
// update-signing.pub 为空 = 还没启用签名（照旧只核 SHA256）。启用方法见 agent/tools/ppsign。

//go:embed update-signing.pub
var pubKeyText string

const sigPath = "tools/dist/prism-phone-agent-arm64.gz.sig"

// SigningEnabled 这个程序里有没有编进公钥（有就必须验签名）。
func SigningEnabled() bool { return strings.TrimSpace(pubKeyText) != "" }

func pubKey() (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyText))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("编进程序的升级公钥格式不对")
	}
	return ed25519.PublicKey(raw), nil
}

// Verify 用编进程序的公钥验升级包签名（sig 是 base64 文本）。没启用签名时直接通过。
func Verify(data, sig []byte) error {
	if !SigningEnabled() {
		return nil
	}
	pk, err := pubKey()
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return fmt.Errorf("升级包签名格式不对（%s）", sigPath)
	}
	if !ed25519.Verify(pk, data, raw) {
		return errors.New("升级包签名不对（不是持有私钥的人打的包），没升级")
	}
	return nil
}
