package events

import (
	"testing"
)

func TestAddQueryPersist(t *testing.T) {
	dir := t.TempDir()
	l := &Log{}
	l.Add(Event{Cat: CatSystem, Msg: "启动早期"})
	if err := l.Open(dir); err != nil {
		t.Fatal(err)
	}
	l.Add(Event{Cat: CatNet, Level: LevelError, Msg: "代理不通"})
	l.Add(Event{Cat: CatOp, Msg: "开机 手机-1"})
	if got := l.Query(10, "", ""); len(got) != 3 || got[0].Msg != "开机 手机-1" {
		t.Fatalf("query all: %+v", got)
	}
	if got := l.Query(10, CatNet, ""); len(got) != 1 {
		t.Fatalf("query net: %+v", got)
	}
	if c := l.Counts()[CatNet]; c != [2]int{1, 1} {
		t.Fatalf("counts: %v", c)
	}
	// 重新打开能读回（启动早期那条没写文件，读回 2 条）
	l2 := &Log{}
	if err := l2.Open(dir); err != nil {
		t.Fatal(err)
	}
	if got := l2.Query(10, "", ""); len(got) != 2 {
		t.Fatalf("reopen: %+v", got)
	}
	l2.Clear()
	if got := l2.Query(10, "", ""); len(got) != 0 {
		t.Fatalf("clear: %+v", got)
	}
}

func TestStdWriter(t *testing.T) {
	old := Default
	Default = &Log{}
	defer func() { Default = old }()
	_, _ = stdWriter{}.Write([]byte("2026/12/11 12:00:00 netfreeze.go:88: 手机 abc 代理不通，自动待机\n"))
	got := Default.Query(1, "", "")
	if len(got) != 1 || got[0].Cat != CatNet || got[0].Level != LevelWarn || got[0].Src != "netfreeze.go" || got[0].Msg != "手机 abc 代理不通，自动待机" {
		t.Fatalf("%+v", got)
	}
	if CatOf("backup.go") != CatPhone || CatOf("hostguard.go") != CatSystem || LevelOf("开机失败") != LevelError {
		t.Fatal("classify")
	}
}
