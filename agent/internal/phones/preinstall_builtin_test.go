package phones

import "testing"

// 内置预装 APK 都得真嵌进去了（//go:embed 没内容会是空切片，装上去是坏包）。
func TestBuiltinPreinstalls(t *testing.T) {
	m := builtinPreinstalls()
	// pp-ime.apk 不再预装（用户 2026-12-12：打字用系统自带输入法），这里只查还在预装的
	if _, ok := m["pp-ime.apk"]; ok {
		t.Fatal("pp-ime.apk 不该再预装")
	}
	if len(ppImeAPK) < 1000 {
		t.Fatal("pp-ime.apk 没嵌进去（留着备用）")
	}
	for _, name := range []string{"pp-msa.apk"} {
		data, ok := m[name]
		if !ok {
			t.Fatalf("缺内置预装 %s", name)
		}
		if len(data) < 1000 {
			t.Fatalf("内置预装 %s 太小（%d 字节），八成没嵌进去", name, len(data))
		}
	}
}
