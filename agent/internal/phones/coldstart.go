package phones

import (
	"context"
	"sync"
	"time"
)

// Two concurrent first boots per board. Warm starts have existing data and
// never enter this gate. Neither slots nor timers survive a service restart.
type coldStartGate struct {
	once  sync.Once
	slots chan struct{}
}

func (g *coldStartGate) acquire(ctx context.Context) (func(), error) {
	g.once.Do(func() { g.slots = make(chan struct{}, 2) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g.slots <- struct{}{}:
		return sync.OnceFunc(func() { <-g.slots }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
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
