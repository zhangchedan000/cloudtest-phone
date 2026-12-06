package phones

import "testing"

// 踩坑 #219：A15/A16 机型录了 NFC 特性时，NFC 服务会一直等不存在的硬件、每 15 秒卡死一次，所以所有版本都要标 NFC 没有。
func TestNFCFeaturesOffOnAllVersions(t *testing.T) {
	for _, v := range []int{14, 15, 16} {
		if !nfcDisabledVersion(v) {
			t.Fatalf("安卓 %d 应该把 NFC 特性标成没有", v)
		}
	}
	if nfcDisabledVersion(0) {
		t.Fatal("版本未知时不该动")
	}
}
