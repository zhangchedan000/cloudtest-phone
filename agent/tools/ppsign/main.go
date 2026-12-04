// ppsign 管家升级包签名工具（ed25519）。
//
//	go run ./tools/ppsign keygen <私钥文件>   生成一对钥匙：私钥写进文件（权限 600，只放你自己电脑上，别提交、别发给别人），
//	                                          公钥打印出来 → 写进 agent/internal/selfupdate/update-signing.pub 提交
//	go run ./tools/ppsign sign <私钥文件> <文件>   对文件签名，签名（base64）打印到标准输出
//	go run ./tools/ppsign verify <公钥文件> <文件> <签名文件>
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

func die(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "ppsign："+f+"\n", a...)
	os.Exit(1)
}

func readB64(path string, size int) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		die("%v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(raw) != size {
		die("%s 格式不对", path)
	}
	return raw
}

func main() {
	if len(os.Args) < 3 {
		die("用法：keygen <私钥文件> | sign <私钥文件> <文件> | verify <公钥文件> <文件> <签名文件>")
	}
	switch os.Args[1] {
	case "keygen":
		if _, err := os.Stat(os.Args[2]); err == nil {
			die("%s 已经存在，不覆盖（覆盖了以前装的管家就都认不出新包了）", os.Args[2])
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			die("%v", err)
		}
		if err := os.WriteFile(os.Args[2], []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
			die("%v", err)
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
	case "sign":
		if len(os.Args) < 4 {
			die("用法：sign <私钥文件> <文件>")
		}
		priv := ed25519.NewKeyFromSeed(readB64(os.Args[2], ed25519.SeedSize))
		data, err := os.ReadFile(os.Args[3])
		if err != nil {
			die("%v", err)
		}
		fmt.Println(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)))
	case "verify":
		if len(os.Args) < 5 {
			die("用法：verify <公钥文件> <文件> <签名文件>")
		}
		pub := readB64(os.Args[2], ed25519.PublicKeySize)
		data, err := os.ReadFile(os.Args[3])
		if err != nil {
			die("%v", err)
		}
		if !ed25519.Verify(pub, data, readB64(os.Args[4], ed25519.SignatureSize)) {
			die("签名不对")
		}
		fmt.Println("签名正确")
	default:
		die("不认识的命令 %s", os.Args[1])
	}
}
