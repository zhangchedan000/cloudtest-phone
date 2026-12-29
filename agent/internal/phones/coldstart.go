package phones

import (
	"context"
	"sync"
	"time"
)

// Leave the board's two-slot limit intact, but separate first-boot writes
// (package extraction, dexopt and initial preferences). A six-phone burst
// can still enter in under the 240s start deadline. Warm starts bypass this.
const coldStartGap = 40 * time.Second

type coldStartGate struct {
	once  sync.Once
	slots chan struct{}
	mu    sync.Mutex
	next  time.Time
}

func (g *coldStartGate) acquire(ctx context.Context) (func(), error) {
	return g.acquireSpaced(ctx, coldStartGap)
}

func (g *coldStartGate) acquireSpaced(ctx context.Context, gap time.Duration) (func(), error) {
	g.once.Do(func() { g.slots = make(chan struct{}, 2) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := sync.OnceFunc(func() { <-g.slots })
	for {
		g.mu.Lock()
		if err := ctx.Err(); err != nil {
			g.mu.Unlock()
			release()
			return nil, err
		}
		now := time.Now()
		wait := g.next.Sub(now)
		if wait <= 0 {
			g.next = now.Add(gap)
			g.mu.Unlock()
			return release, nil
		}
		g.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			release()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func holdColdStart(ctx context.Context, release func(), duration time.Duration) {
	defer release()
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
