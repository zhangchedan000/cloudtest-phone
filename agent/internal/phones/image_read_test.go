package phones

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
)

type readerProbe struct {
	mu              sync.Mutex
	created, closed int
	broken          bool
}

func (p *readerProbe) Run(ctx context.Context, name string, args ...string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch args[0] {
	case "image":
		return "sha256:" + strings.Repeat("a", 64), nil
	case "create":
		p.created++
		return strings.Repeat("b", 64), nil
	case "rm":
		if args[1] != "-v" || args[2] != strings.Repeat("b", 64) {
			panic("unowned cleanup")
		}
		p.closed++
	case "cp":
		if p.broken {
			return "", errors.New("timeout")
		}
		return "", os.WriteFile(args[2], []byte("test file"), 0600)
	}
	return "", nil
}
func TestV2ConcurrentImageRead(t *testing.T) {
	s, _, _ := newTestService(t, true, "software")
	r := &readerProbe{broken: true}
	s.run = r
	if _, _, err := s.imageRilPlan(context.Background(), "test"); err == nil {
		t.Fatal("timeout cached")
	}
	r.broken = false
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, e := s.imageRilPlan(context.Background(), "test"); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if r.created != 2 || r.closed != 2 {
		t.Fatal(r.created, r.closed)
	}
}
