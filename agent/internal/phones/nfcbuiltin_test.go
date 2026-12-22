package phones

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nfcImageRunner 假镜像：带（或不带）NFC 驱动标签，取特性文件时给一份最小的。
type nfcImageRunner struct {
	fakeRunner
	label string
}

func (r *nfcImageRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.Join(args, " ")
	switch {
	case strings.Contains(line, "prism.nfc"):
		return r.label, nil
	case strings.HasPrefix(line, "image inspect"):
		return "sha256:0123456789abcdef0123456789abcdef", nil
	case args[0] == "create":
		return "cid", nil
	case args[0] == "cp" && strings.Contains(line, "/vendor/etc/permissions"):
		dst := args[len(args)-1]
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return "", err
		}
		return "", os.WriteFile(filepath.Join(dst, "handheld_core_hardware.xml"), []byte("<permissions>\n    <feature name=\"android.hardware.camera\" />\n</permissions>\n"), 0o644)
	}
	return r.fakeRunner.Run(ctx, name, args...)
}

// 内置机型没录真机特性，资料标了 nfc：带不带商店都要声明 NFC；没标的机型、没 NFC 驱动的镜像、安卓 14 不声明（踩坑 #282）。
func TestBuiltinModelNFC(t *testing.T) {
	for _, tt := range []struct {
		model, label string
		version      int
		want, hce    bool
	}{
		{"nothing-phone-2a", "1", 15, true, false},
		{"nothing-phone-2a", "1", 16, true, true},
		{"xiaomi-13t", "1", 15, true, false},
		{"xiaomi-13t", "1", 16, true, true},
		{"xiaomi-12t", "1", 16, true, true},
		{"poco-x4-gt", "1", 15, true, false},
		{"realme-gt-neo-3", "1", 16, true, true},
		{"redmi-note-13-pro-plus", "1", 15, true, false},
		{"", "1", 16, false, false}, // 没标记的机型
		{"xiaomi-13t", "", 16, false, false},
		{"xiaomi-13t", "1", 14, false, false},
	} {
		for _, gms := range []bool{true, false} {
			svc, _, _ := newTestService(t, true, "software")
			svc.run = &nfcImageRunner{label: tt.label}
			got := ""
			m := svc.model(tt.model)
			if tt.model == "" {
				m = &Model{ID: "plain"}
			}
			for _, b := range svc.featureBinds(context.Background(), "a", "img", m, tt.version, gms, false) {
				raw, _ := os.ReadFile(strings.SplitN(b, ":", 2)[0])
				got += string(raw)
			}
			has := func(f string) bool { return strings.Contains(got, `<feature name="`+f+`"`) }
			if has(q1NFC) != tt.want || has(q1AnyNFC) != tt.want || has(q1HCE) != tt.hce {
				t.Errorf("%s 安卓%d 商店=%v 标签=%q：nfc=%v any=%v hce=%v\n%s", tt.model, tt.version, gms, tt.label, has(q1NFC), has(q1AnyNFC), has(q1HCE), got)
			}
		}
	}
}

// 开机自检：标了 NFC 的内置机型，服务查得到就不报问题，查不到才报。
func TestBuiltinModelNFCAudit(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	issue := func(m *Model, feats, nfc string) bool {
		return strings.Contains(strings.Join(assessDevice(m, feats, "", "", "", nfc).Issues, " "), "NFC 服务未确认")
	}
	const f = "feature:android.hardware.nfc\n"
	m := svc.model("xiaomi-13t")
	if issue(m, f, "mState=on") || !issue(m, f, "") || !issue(m, "", "mState=on") || issue(&Model{ID: "plain"}, "", "") {
		t.Fatal("NFC 自检判断不对")
	}
	if wantsNFC(nil) || !wantsNFC(&Model{Features: []string{q1NFC}}) || wantsNFC(&Model{NFC: true, Features: []string{"android.hardware.wifi"}}) {
		t.Fatal("wantsNFC 判断不对")
	}
}
