package phones

import "testing"

// 内置预装 APK 都得真嵌进去了（//go:embed 没内容会是空切片，装上去是坏包）。
func TestBuiltinPreinstalls(t *testing.T) {
	m := builtinPreinstalls()
	for _, name := range []string{"pp-msa.apk", "pp-ime.apk"} {
		data, ok := m[name]
		if !ok {
			t.Fatalf("缺内置预装 %s", name)
		}
		if len(data) < 1000 {
			t.Fatalf("内置预装 %s 太小（%d 字节），八成没嵌进去", name, len(data))
		}
	}
}
