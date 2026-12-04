package phones

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSafeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"视频 01.mp4":         "视频 01.mp4",
		"../../etc/passwd":  "passwd",
		`C:\x\a;rm -rf.jpg`: "a_rm -rf.jpg",
		".hidden":           "hidden",
	} {
		got, err := safeFileName(in)
		if err != nil || got != want {
			t.Fatalf("%q → %q %v，想要 %q", in, got, err, want)
		}
	}
	if _, err := safeFileName("///"); !errors.Is(err, ErrInvalid) {
		t.Fatal("空文件名应拒绝")
	}
}

// 长文件名：扩展名特别长不能 panic，截断不能切断中文字。
func TestSafeFileNameLong(t *testing.T) {
	for _, in := range []string{
		"a." + strings.Repeat("b", 200),
		strings.Repeat("中", 100) + ".mp4",
		strings.Repeat("中", 100) + "." + strings.Repeat("文", 30),
		strings.Repeat("x", 119) + "中文.jpg",
	} {
		got, err := safeFileName(in)
		if err != nil || len(got) > 120 || !utf8.ValidString(got) {
			t.Fatalf("%q → %q（%d 字节）%v", in, got, len(got), err)
		}
	}
	if got, _ := safeFileName(strings.Repeat("中", 100) + ".mp4"); !strings.HasSuffix(got, ".mp4") {
		t.Fatalf("短扩展名应保留：%q", got)
	}
}

// pmRunner 让 pm install 返回 Success。
type pmRunner struct{ fakeRunner }

func (r *pmRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := r.fakeRunner.Run(ctx, name, args...)
	if len(args) >= 3 && args[2] == "pm" {
		return "Success", nil
	}
	return out, err
}

func TestInstallAndUpload(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	p, _ := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	ctx := context.Background()
	if _, err := svc.InstallAPK(ctx, p.ID, "a.apk", strings.NewReader("x")); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("关机时应拒绝：%v", err)
	}
	if err := svc.Start(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	r := &pmRunner{}
	svc.run = r
	if _, err := svc.InstallAPK(ctx, p.ID, "demo.APK", strings.NewReader("apk-bytes")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InstallAPK(ctx, p.ID, "a.zip", strings.NewReader("x")); !errors.Is(err, ErrInvalid) {
		t.Fatal("不是 apk 应拒绝")
	}
	remote, err := svc.UploadFile(ctx, p.ID, "DCIM", "../视频.mp4", strings.NewReader("video"))
	if err != nil || remote != "/sdcard/DCIM/Camera/视频.mp4" {
		t.Fatalf("上传路径不对：%q %v", remote, err)
	}
	if _, err := svc.UploadFile(ctx, p.ID, "/system", "a", strings.NewReader("x")); !errors.Is(err, ErrInvalid) {
		t.Fatal("不允许的目录应拒绝")
	}
	if _, err := svc.UploadFile(ctx, p.ID, "Download", "empty.txt", strings.NewReader("")); !errors.Is(err, ErrInvalid) {
		t.Fatal("空文件应拒绝")
	}
	calls := strings.Join(r.calls, "\n")
	for _, want := range []string{"pm install -r /data/local/tmp/pp-install-", ":/data/media/0/DCIM/Camera/视频.mp4", "chown media_rw:media_rw /data/media/0/DCIM/Camera/视频.mp4", "MEDIA_SCANNER_SCAN_FILE"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("缺少命令 %q：\n%s", want, calls)
		}
	}
}
