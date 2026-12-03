package phones

import "testing"

func TestEmmcFakeCID(t *testing.T) {
	board := "513501534247365058ae000021194c00" // 板子真 CID
	c1, s1 := emmcFakeCID(board, "phoneA")
	c1b, s1b := emmcFakeCID(board, "phoneA")
	c2, s2 := emmcFakeCID(board, "phoneB")
	// 确定性
	if c1 != c1b || s1 != s1b {
		t.Fatalf("同 id 两次不一致：%s/%s vs %s/%s", c1, s1, c1b, s1b)
	}
	// 每台不同
	if c1 == c2 || s1 == s2 {
		t.Fatalf("两台 CID/serial 相同（没解关联）：%s / %s", c1, c2)
	}
	// 和板子不同（盖住了）
	if c1 == board {
		t.Fatalf("没盖住板子真 CID")
	}
	// 结构：32 位十六进制、保留板子前 18 位（厂商/产品）+ 末 2 位（CRC）
	if len(c1) != 32 || !isHexStr(c1) {
		t.Fatalf("CID 不是 32 位十六进制：%q", c1)
	}
	if c1[:18] != board[:18] || c1[30:] != board[30:] {
		t.Fatalf("没保留板子厂商前缀/CRC：%s", c1)
	}
	// serial 格式
	if len(s1) != 10 || s1[:2] != "0x" {
		t.Fatalf("serial 格式不对：%q", s1)
	}
	// 非法板子值 → 空（开发机没这文件）
	if c, s := emmcFakeCID("", "x"); c != "" || s != "" {
		t.Fatalf("空板子应返回空")
	}
	if c, _ := emmcFakeCID("nothex!!", "x"); c != "" {
		t.Fatalf("非十六进制应返回空")
	}
}
