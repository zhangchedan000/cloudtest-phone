package phones

import (
	"context"
	"errors"
	"io/fs"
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

// 装的时候临时关 ADB 安装验证（踩坑 #212），只关一次，装完改回原样（原来没设过就删掉）。
func TestPreinstallRestoresADBVerifier(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	ctx := context.Background()
	r := &markerRunner{}
	svc.run = r
	dir := svc.preinstallDir()
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "a.apk"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "b.apk"), []byte("b"), 0o644)
	svc.preinstall(ctx, "a")
	if r.installs != 2 {
		t.Fatal("应尝试安装两个应用")
	}
	var seq []string
	for _, c := range r.calls {
		if strings.Contains(c, "verifier_verify_adb_installs") {
			f := strings.Fields(c)
			seq = append(seq, strings.Join(f[4:], " "))
		}
	}
	want := []string{"get global verifier_verify_adb_installs", "put global verifier_verify_adb_installs 0", "delete global verifier_verify_adb_installs"}
	if strings.Join(seq, ";") != strings.Join(want, ";") {
		t.Fatalf("验证开关应关一次、装完删回原样：%q", seq)
	}
}
func TestPreinstallLegacySameSize(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	r := &markerRunner{marker: "a.apk 3\n"}
	svc.run = r
	if err := os.MkdirAll(svc.preinstallDir(), 0755); err != nil {
		t.Fatal(err)
	}
	for i, data := range []string{"aaa", "bbb", "bbb", "aaa"} {
		if err := os.WriteFile(filepath.Join(svc.preinstallDir(), "a.apk"), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		got, errs := svc.preinstall(context.Background(), "a")
		if len(errs) > 0 || len(got) != i%2 {
			t.Fatal(i, got, errs)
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

func TestExplicitLegacyInstall(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	r := &markerRunner{}
	svc.run = r
	svc.WriteBuiltinPreinstalls()
	var notes []string
	installed, fail := svc.installDefaults(context.Background(), "a", true, &notes)
	if len(installed) != 0 || len(fail) != 0 || len(notes) != 1 || r.installs != 0 {
		t.Fatal(installed, fail, notes)
	}
	custom := filepath.Join(svc.preinstallDir(), "pp-msa.apk")
	if e := os.WriteFile(custom, make([]byte, len(ppMsaAPK)), 0644); e != nil {
		t.Fatal(e)
	}
	svc.WriteBuiltinPreinstalls()
	installed, fail = svc.installDefaults(context.Background(), "a", true, &notes)
	if len(installed) != 1 || len(fail) != 0 {
		t.Fatal("custom", installed, fail)
	}
}

type auroraMarkerRunner struct {
	markerRunner
	current string
	readErr bool
}

func (r *auroraMarkerRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	if r.readErr && len(args) >= 4 && args[2] == "cat" && args[3] == preinstallMarker {
		return "permission denied", errors.New("read failed")
	}
	if len(args) == 5 && args[4] == auroraInstalledSHA {
		return r.current, nil
	}
	return r.markerRunner.Run(ctx, name, args...)
}

func TestAuroraPlayOverlay(t *testing.T) {
	data := os.Getenv("Q1_AURORA_FIXTURES")
	if data == "" {
		t.Skip("requires signed F-Droid APK fixtures")
	}
	s, _, _ := newTestService(t, true, "software")
	for _, dir := range []string{"preinstall", "preinstall-store"} {
		path := filepath.Join(dir, "AuroraStore.apk")
		b, err := os.ReadFile(filepath.Join(data, path))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(s.cfg.DataDir, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	legacy, err := s.preinstallItems()
	if err != nil || len(legacy) != 1 || legacy[0].singleSHA != aurora484 {
		t.Fatal(err, legacy)
	}
	store, err := s.preinstallItemsFor(true)
	if err != nil || len(store) != 1 || store[0].singleSHA != aurora486 || !store[0].auroraUpdate || store[0].key == legacy[0].key {
		t.Fatal(err, store)
	}
	for _, tc := range []struct {
		previous, installed string
		want                int
	}{
		{store[0].key, "absent", 0}, {store[0].key, aurora486, 0},
		{"", "absent", 1}, {"", aurora486, 0}, {"", "another-build", 0},
		{legacy[0].key, aurora484, 1}, {legacy[0].legacy, aurora484, 1},
		{legacy[0].key, "absent", 0}, {legacy[0].key, "another-build", 0}, {legacy[0].key, aurora486, 0},
	} {
		r := &auroraMarkerRunner{current: tc.installed}
		if tc.previous != "" {
			r.marker = tc.previous + "\n"
		}
		s.run = r
		for i := 0; i < 2; i++ {
			_, probs := s.installDefaults(context.Background(), "a", true, nil)
			if len(probs) > 0 || r.installs != tc.want {
				t.Fatal(tc, probs, r.installs)
			}
		}
		// Exercise the v2 shared package reader that the old agent uses.
		if !strings.HasSuffix(r.marker, legacy[0].key+"\nplay:"+store[0].key+"\n") {
			t.Fatal("missing rollback baseline", tc, r.marker)
		}
		before := r.marker
		for _, play := range []bool{false, true} {
			_, probs := s.installDefaults(context.Background(), "a", play, nil)
			if len(probs) != 0 || r.installs != tc.want || r.marker != before {
				t.Fatal("rollback/re-entry", tc, probs, r.installs)
			}
		}
	}
	r := &auroraMarkerRunner{current: "absent", readErr: true}
	r.marker = legacy[0].key + "\n"
	s.run = r
	before := r.marker
	if _, probs := s.installDefaults(context.Background(), "a", true, nil); len(probs) == 0 || r.installs != 0 || r.marker != before {
		t.Fatal("read error must not reinstall or mark", probs, r.installs)
	}
	r.readErr = false
	if _, probs := s.installDefaults(context.Background(), "a", true, nil); len(probs) != 0 || r.installs != 0 {
		t.Fatal("lost opt-out on retry", probs, r.installs)
	}
	s.cfg.GappsImages = map[int]string{15: "a", 16: "b"}
	overlay := store[0].files[0]
	s.cfg.Tools = os.DirFS(t.TempDir())
	if err := os.Remove(overlay); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PreparePlayAurora(); err == nil {
		t.Fatal("missing agent resource")
	}
	checkSkip := func() {
		r := &auroraMarkerRunner{current: aurora486}
		r.marker = store[0].key + "\n"
		s.run = r
		var notes []string
		_, fail := s.installDefaults(context.Background(), "a", true, &notes)
		if len(fail) != 0 || len(notes) != 1 || r.installs != 0 || r.marker != store[0].key+"\n"+legacy[0].key+"\nplay:"+store[0].key+"\n" {
			t.Fatal(fail, notes, r.installs)
		}
	}
	checkSkip()
	tools := t.TempDir()
	s.cfg.Tools = os.DirFS(tools)
	apk, err := fs.ReadFile(os.DirFS(data), "preinstall-store/AuroraStore.apk")
	if err != nil || os.WriteFile(filepath.Join(tools, "aurora-play-78.apk"), apk, 0600) != nil {
		t.Fatal("fixture unavailable", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.PreparePlayAurora(); err != nil {
			t.Fatal(err)
		}
	}
	if sum, err := payloadHash(overlay); err != nil || sum != aurora486 {
		t.Fatal("automatic staging failed")
	}
	for _, path := range []string{overlay, legacy[0].files[0]} {
		if err := os.WriteFile(path, []byte("custom"), 0644); err != nil {
			t.Fatal(err)
		}
		items, err := s.preinstallItemsFor(true)
		if path == overlay {
			if _, err := s.PreparePlayAurora(); err == nil {
				t.Fatal("custom overlay overwritten")
			}
			checkSkip()
		}
		if err != nil || len(items) != 1 || items[0].auroraUpdate || items[0].files[0] != legacy[0].files[0] {
			t.Fatal(items, err)
		}
	}
}
