package phones

import (
	"context"
	"testing"
	"time"
)

// 这台正在开机（锁被占着）时删除要等它做完，不能同时进行。
func TestDeleteWaitsForPhoneLock(t *testing.T) {
	svc, _, _ := newTestService(t, true, "software")
	p, err := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err != nil {
		t.Fatal(err)
	}
	unlock := svc.plocks.lock(p.ID) // 假装正在开机
	done := make(chan error, 1)
	go func() { done <- svc.Delete(context.Background(), p.ID) }()
	select {
	case <-done:
		t.Fatal("开机没做完，删除不应该先执行")
	case <-time.After(100 * time.Millisecond):
	}
	if _, ok := svc.plocks.tryLock(p.ID); ok {
		t.Fatal("锁被占着时 tryLock 应失败")
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("开机做完后删除应继续")
	}
}
