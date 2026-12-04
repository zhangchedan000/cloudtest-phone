package phones

import (
	"sync"
	"sync/atomic"
	"testing"
)

// 同时来 50 个「开始恢复」，只能有一个登记成功。
func TestClaimJobOnlyOnce(t *testing.T) {
	var s Service
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.claimJob("p1", DataJob{Kind: "restore", State: "running"}) {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("应只有 1 个登记成功，实际 %d", ok.Load())
	}
	s.dataJobs.put("p1", DataJob{Kind: "restore", State: "done"})
	if !s.claimJob("p1", DataJob{Kind: "backup", State: "running"}) {
		t.Fatal("上一个做完了，应该能再登记")
	}
}
