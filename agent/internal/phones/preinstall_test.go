package phones

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// markerRunner 假装手机：pm install 成功，记录文件存在内存里（echo >> 追加，cat 读出）。
type markerRunner struct {
	fakeRunner
	marker    string
	installs  int
	relayouts int
	fail      bool
}

func (r *markerRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	_, _ = r.fakeRunner.Run(ctx, name, args...)
	if len(args) >= 4 && args[2] == "cat" && args[3] == preinstallMarker {
		if r.marker == "" { // 和真机一样：文件不存在时报错，输出里是报错文字
			return "cat: " + preinstallMarker + ": No such file or directory", errors.New("exit status 1")
		}
		return r.marker, nil
	}
	if len(args) >= 5 && args[2] == "cmd" && args[3] == "package" {
		switch args[4] {
		case "install-create":
			return "Success: created install session [77]", nil
		case "install-write":
			return "Success: streamed bytes", nil
		case "install-commit":
			r.installs++
			if r.fail {
				return "Failure [INSTALL_FAILED_INVALID_APK]", nil
			}
			return "Success", nil
		}
		return "priority=0 preferredOrder=0\ncom.android.launcher3/.uioverrides.QuickstepLauncher", nil
	}
	if len(args) >= 4 && args[2] == "pm" && args[3] == "clear" {
		r.relayouts++
		return "Success", nil
	}
	if len(args) >= 3 && args[2] == "pm" {
		r.installs++
		if r.fail {
			return "Failure [INSTALL_FAILED_INVALID_APK]", nil
		}
		return "Success", nil
	}
	if len(args) >= 5 && args[2] == "sh" && strings.HasPrefix(args[4], "echo ") {
		line := strings.TrimSuffix(strings.TrimPrefix(args[4], "echo "), " >> "+preinstallMarker)
		r.marker += strings.Trim(line, "'") + "\n"
	}
	return "", nil
}

func TestPreinstall(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	ctx := context.Background()
	r := &markerRunner{}
	svc.run = r

	// 没有预装目录：什么都不做
	if inst, probs := svc.preinstall(ctx, "a"); len(inst) != 0 || len(probs) != 0 {
		t.Fatalf("没有目录应该什么都不做：%v %v", inst, probs)
	}
	dir := svc.preinstallDir()
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "chrome.apk"), []byte("chrome"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b app.APK"), []byte("bb"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "说明.txt"), []byte("不是 apk"), 0o644)

	inst, probs := svc.preinstall(ctx, "a")
	if len(inst) != 2 || inst[0] != "b app.APK" || inst[1] != "chrome.apk" || len(probs) != 0 {
		t.Fatalf("第一次开机应装两个：%v %v", inst, probs)
	}
	if r.relayouts != 1 {
		t.Fatalf("全新手机装完应让桌面重新布局一次（%d）", r.relayouts)
	}
	// 第二次开机：都装过了
	if inst, _ := svc.preinstall(ctx, "a"); len(inst) != 0 || r.installs != 2 {
		t.Fatalf("装过的不应再装：%v（pm 调用 %d 次）", inst, r.installs)
	}
	// 换了新版本（大小变了）：装新版本
	_ = os.WriteFile(filepath.Join(dir, "chrome.apk"), []byte("chrome-v2"), 0o644)
	if inst, _ := svc.preinstall(ctx, "a"); len(inst) != 1 || inst[0] != "chrome.apk" {
		t.Fatalf("新版本应该装：%v", inst)
	}
	if r.relayouts != 1 {
		t.Fatal("只是升级版本，不该动用户的桌面")
	}
	// 重置后（记录没了）：全部重装，桌面重新布局
	r.marker = ""
	if inst, _ := svc.preinstall(ctx, "a"); len(inst) != 2 || r.relayouts != 2 {
		t.Fatalf("重置后应全部重装并重新布局：%v（布局 %d 次）", inst, r.relayouts)
	}
	// 安装失败：报问题，不记录（下次开机再试）
	r.marker, r.fail = "", true
	inst, probs = svc.preinstall(ctx, "a")
	if len(inst) != 0 || len(probs) != 2 || r.marker != "" {
		t.Fatalf("失败应报问题且不记录：%v %v %q", inst, probs, r.marker)
	}
}

// TestPreinstallSplit 分包应用（子目录放 base.apk + split_*）走安装会话装成一个应用。
func TestPreinstallSplit(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	ctx := context.Background()
	r := &markerRunner{}
	svc.run = r

	dir := filepath.Join(svc.preinstallDir(), "chrome")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "base.apk"), []byte("base"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "split_config.en.apk"), []byte("en"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "split_chrome.apk"), []byte("chrome-feature"), 0o644)

	inst, probs := svc.preinstall(ctx, "a")
	if len(inst) != 1 || inst[0] != "chrome" || len(probs) != 0 {
		t.Fatalf("分包应作为一个「chrome」装上：%v %v", inst, probs)
	}
	if r.installs != 1 {
		t.Fatalf("分包一次提交算一次安装（install-commit %d 次）", r.installs)
	}
	// 第二次开机：装过了，不再装
	if inst, _ := svc.preinstall(ctx, "a"); len(inst) != 0 {
		t.Fatalf("装过的分包不应再装：%v", inst)
	}
	// 换新版本（加个文件、总大小变了）：覆盖升级
	_ = os.WriteFile(filepath.Join(dir, "split_config.xxhdpi.apk"), []byte("dpi"), 0o644)
	if inst, _ := svc.preinstall(ctx, "a"); len(inst) != 1 || inst[0] != "chrome" {
		t.Fatalf("分包换版本应覆盖升级：%v", inst)
	}
	// 提交失败：报问题，不记录（下次开机再试）
	r.marker, r.fail = "", true
	inst, probs = svc.preinstall(ctx, "a")
	if len(inst) != 0 || len(probs) != 1 || r.marker != "" {
		t.Fatalf("分包提交失败应报问题且不记录：%v %v %q", inst, probs, r.marker)
	}
}

// 谷歌版 Play 保护会把预装的 OAID 组件拦下弹窗、pm install 卡死（踩坑 #212）：装之前关掉 ADB 安装验证、装完改回原样。
func TestPreinstallTurnsOffADBVerifier(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	ctx := context.Background()
	r := &markerRunner{}
	svc.run = r
	dir := svc.preinstallDir()
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "a.apk"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.apk"), []byte("b"), 0o644)
	svc.preinstall(ctx, "a")
	off, del, firstPM, lastPM := -1, -1, -1, -1
	for i, c := range r.calls {
		switch {
		case strings.HasSuffix(c, "settings put global verifier_verify_adb_installs 0"):
			off = i
		case strings.HasSuffix(c, "settings delete global verifier_verify_adb_installs"):
			del = i
		case strings.Contains(c, " pm install "):
			if firstPM < 0 {
				firstPM = i
			}
			lastPM = i
		}
	}
	if off < 0 || del < 0 || firstPM < 0 || off > firstPM || del < lastPM {
		t.Fatalf("要先关验证再装、装完改回（原来没设过就删掉）：off=%d del=%d pm=%d..%d\n%s", off, del, firstPM, lastPM, strings.Join(r.calls, "\n"))
	}
	// 都装过了：不碰这个设置
	n := len(r.calls)
	svc.preinstall(ctx, "a")
	for _, c := range r.calls[n:] {
		if strings.Contains(c, "verifier_verify_adb_installs") {
			t.Fatalf("没东西要装时不该改设置：%s", c)
		}
	}
}

// hangRunner pm install 一直不返回（像被弹窗卡住），直到超时。
type hangRunner struct{ markerRunner }

func (r *hangRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	if len(args) >= 4 && args[2] == "pm" && args[3] == "install" {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return r.markerRunner.Run(ctx, name, args...)
}

func TestPreinstallTimeoutDoesNotBlock(t *testing.T) {
	old := preinstallTimeout
	preinstallTimeout = 200 * time.Millisecond
	defer func() { preinstallTimeout = old }()
	svc, _, _ := newTestService(t, true, "software")
	svc.run = &hangRunner{}
	dir := svc.preinstallDir()
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "a.apk"), []byte("a"), 0o644)
	start := time.Now()
	_, probs := svc.preinstall(context.Background(), "a")
	if len(probs) != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("卡住的安装应超时算失败、不拖住开机：%v（%s）", probs, time.Since(start))
	}
}
