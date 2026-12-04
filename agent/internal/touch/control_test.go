package touch

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// 关掉会话后再 Move 不能 panic（send on closed channel）。
func TestDragMoveAfterClose(t *testing.T) {
	dc := &DragConn{cmds: make(chan string, 4)}
	dc.Abort()
	dc.Move(1, 2)
	dc.End(3, 4)
	dc.Move(5, 6)
}

// SO_PEERCRED 拿到的是对端（这里就是自己）的 uid。
func TestPeerUID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := net.Dial("unix", path)
		if err == nil {
			defer c.Close()
			_, _ = c.Read(make([]byte, 1))
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || int(uid) != os.Getuid() {
		t.Fatalf("uid=%d err=%v，想要 %d", uid, err, os.Getuid())
	}
}
