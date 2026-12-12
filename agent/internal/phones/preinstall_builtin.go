package phones

import (
	_ "embed"
	"os"
	"path/filepath"
)

// 内置预装应用：随管家一起发的 APK，开机自动装进每台手机（和用户放进 preinstall 目录的一个待遇，
// 走同一套 preinstall 流程：docker cp → restorecon → pm install -r，marker 防重复、换版本自动升级）。
//
// 目前就一个：com.mdid.msa —— 移动安全联盟统一 OAID 服务（踩坑 #191）。国内 App 的 OAID SDK 找不到
// 厂商专属接口时兜底连它，读到我们给的 OAID（空 OAID 本身是「刚造出来的虚拟机」破绽）。源码见 tools/ppmsa/。
// 为什么走预装（pm install）而不是塞系统镜像：docker COPY 进 /system 的 APK 没 SELinux 标签、App 读不了
// （Failed to open APK: I/O error）；预装流程装前 restorecon 成 shell_data_file，安装器就能读（踩坑 #183）。

//go:embed pp-msa.apk
var ppMsaAPK []byte

// pp-ime.apk —— 极简输入法（com.android.inputmethod.service/.PpIme，源码 host/ime/）。
// 开机预装进每台手机后，由 applySettings → ensureDefaultIME 设成默认输入法；之后电脑键盘打的字
// 由管家发广播给它，它用输入法框架的 commitText 提交，和真人按软键盘走同一条路，比 adb input text
// 注入更真实（control.go 的 Input 文字优先走这条）。不塞系统镜像、走预装的原因同 pp-msa（踩坑 #183）。
//
//go:embed pp-ime.apk
var ppImeAPK []byte

var _ = ppImeAPK // 暂不预装（见 builtinPreinstalls），留着以后要用

// builtinPreinstalls 内置 APK 的文件名 → 内容。写进 preinstall 目录，让 preinstall() 统一处理。
func builtinPreinstalls() map[string][]byte {
	return map[string][]byte{
		"pp-msa.apk": ppMsaAPK,
		// pp-ime.apk（自己的输入法）不再预装：用户 2026-12-12 定打字用系统自带输入法。ppImeAPK 留着备用。
	}
}

// WriteBuiltinPreinstalls 把内置 APK 写进 preinstall 目录（内容变了才覆盖，省得每次启动都动盘、也不乱改用户放的东西）。
// 管家启动时（main）调一次；不放 NewService 里，免得单测构造 Service 时也写（污染 preinstall 测试）。
// 失败不致命（最多这台没装上 OAID 服务，不影响开机）。
func (s *Service) WriteBuiltinPreinstalls() {
	dir := s.preinstallDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	for name, data := range builtinPreinstalls() {
		if len(data) == 0 {
			continue
		}
		dst := filepath.Join(dir, name)
		if old, err := os.ReadFile(dst); err == nil && len(old) == len(data) {
			continue // 大小一样认为没变（preinstall 的 key 也是按大小，升级看大小）
		}
		tmp := dst + ".tmp"
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, dst)
		}
	}
}
