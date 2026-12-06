package phones

import (
	"log"
	"os"
	"path/filepath"
)

// 安卓 14（及更老）的 NFC 栈（NfcNci.apk + libnfc-nci）在没有真 NFC 硬件时，开机 NfcService 会调
// enableInternal → 原生层 JNI FatalError → SIGABRT → 进程崩了又被拉起、再崩，死循环（一台实测开机 100+ 次
// 崩溃，踩坑 #202）。安卓 15/16 的新 NFC 栈在 APEX 里，不崩，但机型声明了 NFC 特性时会一直等硬件、
// 每 15 秒卡死一次（#219），所以 15/16 也要把特性标成没有（见 nfcDisabledVersion）。魔云腾 dobox 镜像干脆整个不含 NFC
// （Q16 镜像里 NfcNci / HAL / 特性一个都没有）。我们照做：A14 开机前用空目录盖掉 /system/app/NfcNci，
// PackageManager 扫不到 apk → com.android.nfc 根本不起 → 不崩；features.go 同步把 nfc 特性标成 unavailable，
// hasSystemFeature(NFC)=false，和「没有 NFC 的真机」一致（NfcAdapter 也拿不到，不矛盾）。
const nfcAppPath = "/system/app/NfcNci"

// nfcDisableBinds 安卓 ≤14：返回盖掉 NFC App 目录的空目录 bind；高版本（不崩）返回空、不动。
func (s *Service) nfcDisableBinds(id string, androidVersion int) []string {
	if androidVersion <= 0 || androidVersion > 14 {
		return nil
	}
	dir := filepath.Join(s.phoneDir(id), "nfc-empty")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("手机 %s：建 NFC 空目录失败，NFC 照镜像（A14 可能崩溃循环）：%v", id, err)
		return nil
	}
	// 空目录盖在 NfcNci 上：PM 扫到空目录、没有 apk → 不装 NFC App。源目录没内容，SELinux 标签由
	// writeBindPaths 走小助手补（即使没补上、App 读不了空目录也只是「没 NFC App」，正是我们要的）。
	return []string{dir + ":" + nfcAppPath + ":ro"}
}

// nfcDisabledVersion 这个安卓版本要不要把 NFC 特性标成「没有」（features.go 用）。
// 板子上没有 NFC 硬件 / HAL，所以所有版本都标：
//   - A14：老栈没硬件直接崩溃死循环（踩坑 #202），还要配合上面盖掉 NfcNci App；
//   - A15/A16：NFC 在 APEX（com.android.nfcservices）里、盖不掉，但它开机先看特性——
//     机型录了 android.hardware.nfc（真机有 NFC）时，它就一直等不存在的 NFC HAL，每 15 秒卡死（ANR）一次、
//     被系统拉起再卡，一台机器开机 2.5 小时卡死 342 次（踩坑 #219）；特性标成没有，它看到就不启动，和没 NFC 的真机一样。
func nfcDisabledVersion(androidVersion int) bool {
	return androidVersion > 0
}

// nfcFeatures NFC 一家子特性（标 unavailable 时全标上，App 查任何一个都是 false）。
var nfcFeatures = []string{
	"android.hardware.nfc", "android.hardware.nfc.hce", "android.hardware.nfc.hcef",
	"android.hardware.nfc.uicc", "android.hardware.nfc.ese", "android.hardware.nfc.any",
}
