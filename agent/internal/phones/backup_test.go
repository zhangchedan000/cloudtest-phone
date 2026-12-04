package phones

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

func TestBackupRestoreFlow(t *testing.T) {
	svc, _, st := newTestService(t, true, "software")
	ctx := context.Background()
	a, err := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateBackup(ctx, a.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("没开过机（没数据）不该能备份：%v", err)
	}
	// 老式目录数据
	_ = os.MkdirAll(svc.dataDir(a.ID), 0o755)
	_ = os.WriteFile(filepath.Join(svc.dataDir(a.ID), "x"), []byte("1"), 0o644)
	b, err := svc.CreateBackup(ctx, a.ID, "登录好的")
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != "dir" || b.Note != "登录好的" || b.AndroidVersion != 14 {
		t.Fatalf("%+v", b)
	}
	calls := strings.Join(svc.run.(*fakeRunner).calls, "\n")
	if !strings.Contains(calls, "tar --numeric-owner --xattrs --sparse -cpf") {
		t.Fatalf("目录数据要用 tar 备份：\n%s", calls)
	}
	list, _ := svc.ListBackups()
	if len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("%+v", list)
	}
	// 恢复到另一台同版本手机：原数据进回收站
	c, _ := svc.Create(CreateRequest{Name: "C", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	_ = os.MkdirAll(svc.dataDir(c.ID), 0o755)
	_ = os.WriteFile(filepath.Join(svc.dataDir(c.ID), "old"), []byte("1"), 0o644)
	if err := svc.RestoreBackup(ctx, c.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(svc.dataDir(c.ID), "old")); err == nil {
		t.Fatal("原来的数据应挪进回收站")
	}
	trash, _ := svc.ListTrash()
	if len(trash) == 0 {
		t.Fatal("回收站里应该有原来的数据")
	}
	// 谷歌服务设置不同不能恢复
	g, _ := svc.Create(CreateRequest{Name: "G", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	_ = st.Update(func(s *store.State) error { ph, _ := s.Phone(g.ID); ph.Gapps = true; return nil })
	if err := svc.RestoreBackup(ctx, g.ID, b.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("谷歌服务设置不同应拒绝：%v", err)
	}
	if err := svc.RestoreBackup(ctx, c.ID, "../x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("备份编号带路径应拒绝：%v", err)
	}
	// 正在恢复这份备份时不许删
	svc.dataJobs.put(g.ID, DataJob{Kind: "restore", State: "running", BackupID: b.ID})
	if err := svc.DeleteBackup(b.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("正在恢复的备份不该能删：%v", err)
	}
	svc.dataJobs.put(g.ID, DataJob{Kind: "restore", State: "done", BackupID: b.ID})
	if err := svc.DeleteBackup(b.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.ListBackups(); len(list) != 0 {
		t.Fatal("删了还在")
	}
}

// 崩溃留下的半截备份（没有 meta.json）：超过 1 小时、没有备份在跑时，列表时清掉；新的不动。
func TestListBackupsCleansPartial(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	old := filepath.Join(svc.backupsDir(), "old-partial")
	fresh := filepath.Join(svc.backupsDir(), "fresh-partial")
	_ = os.MkdirAll(old, 0o700)
	_ = os.MkdirAll(fresh, 0o700)
	past := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(old, past, past)
	svc.dataJobs.put("x", DataJob{Kind: "backup", State: "running"})
	_, _ = svc.ListBackups()
	if _, err := os.Stat(old); err != nil {
		t.Fatal("有备份在跑时不该清")
	}
	svc.dataJobs.put("x", DataJob{Kind: "backup", State: "done"})
	_, _ = svc.ListBackups()
	if _, err := os.Stat(old); err == nil {
		t.Fatal("老的半截备份应清掉")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("新的半截备份（可能正在写）不该清")
	}
}
