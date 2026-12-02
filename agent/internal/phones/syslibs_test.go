package phones

import (
	"strings"
	"testing"
)

func TestPlanSysLibs(t *testing.T) {
	baseline := map[string]bool{"vendor.only.in.image": true}
	real := []string{
		"android.test.base",     // 标准兜底 → 排除
		"org.apache.http.legacy", // 标准兜底 → 排除
		"vendor.only.in.image",  // 镜像基线已有 → 排除
		"libOpenCL.so",          // 新 → 加
		"com.xiaomi.org.conscrypt", // 新 → 加
		"libOpenCL.so",          // 重复 → 只一条
		"bad name with space",   // 非法 → 排除
		"",                      // 空 → 排除
		"vendor.qti.ims-V1.0-java", // 新 → 加
	}
	add := planSysLibs(real, baseline)
	want := map[string]bool{"libOpenCL.so": true, "com.xiaomi.org.conscrypt": true, "vendor.qti.ims-V1.0-java": true}
	if len(add) != len(want) {
		t.Fatalf("加的条数不对：%v", add)
	}
	for _, n := range add {
		if !want[n] {
			t.Fatalf("不该加：%s", n)
		}
	}
}

func TestSysLibsXML(t *testing.T) {
	xml := string(sysLibsXML([]string{"libOpenCL.so", "com.a&b"}))
	if !strings.Contains(xml, `<library name="libOpenCL.so" file="/system/framework/framework.jar" />`) {
		t.Fatalf("缺 .so 库行：\n%s", xml)
	}
	if !strings.Contains(xml, "com.a&amp;b") {
		t.Fatalf("& 没转义：\n%s", xml)
	}
	if !strings.HasPrefix(xml, "<?xml") || !strings.Contains(xml, "<permissions>") || !strings.Contains(xml, "</permissions>") {
		t.Fatalf("XML 结构不对：\n%s", xml)
	}
}

func TestParseLibraryNames(t *testing.T) {
	x := []byte(`<?xml version="1.0"?><permissions>
	<library name="org.apache.http.legacy" file="/system/framework/org.apache.http.legacy.jar" />
	<feature name="android.hardware.wifi" />
	<library name="com.example.lib" file="/x.jar" />
	</permissions>`)
	got := map[string]bool{}
	parseLibraryNames(x, got)
	if !got["org.apache.http.legacy"] || !got["com.example.lib"] {
		t.Fatalf("库名没解析全：%v", got)
	}
	if got["android.hardware.wifi"] {
		t.Fatalf("不该把 feature 当库名")
	}
}

func TestValidSysLibName(t *testing.T) {
	ok := []string{"libOpenCL.so", "com.xiaomi.org.conscrypt", "vendor.qti.ims-V1.0-java", "services.core", "camerax-vendor-extensions.jar"}
	bad := []string{"", "has space", "a\"b", "a<b", "a&b", strings.Repeat("x", 201)}
	for _, n := range ok {
		if !validSysLibName(n) {
			t.Fatalf("该合法：%s", n)
		}
	}
	for _, n := range bad {
		if validSysLibName(n) {
			t.Fatalf("该非法：%q", n)
		}
	}
}
