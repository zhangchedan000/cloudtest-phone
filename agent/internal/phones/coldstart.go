package phones

import (
	"context"
	"sync"
	"time"
)

// Space actual first writes. Preflight failures return the turn immediately.
const coldStartGap = 40 * time.Second

type coldStartGate struct {
	once  sync.Once
	slots chan struct{}
	turn  chan struct{}
	next  time.Time // protected by turn
}

// reserve takes a slot and the next write turn. The caller either commits
// immediately before preparing the data disk or releases without charging a gap.
func (g *coldStartGate) reserve(ctx context.Context, gap time.Duration) (commit, release func(), err error) {
	g.once.Do(func() {
		g.slots = make(chan struct{}, 2)
		g.turn = make(chan struct{}, 1)
	})
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	select {
	case g.turn <- struct{}{}:
	case <-ctx.Done():
		<-g.slots
		return nil, nil, ctx.Err()
	}
	var once sync.Once
	commit = func() {
		once.Do(func() {
			g.next = time.Now().Add(gap)
			<-g.turn
		})
	}
	release = sync.OnceFunc(func() {
		once.Do(func() { <-g.turn })
		<-g.slots
	})
	if wait := time.Until(g.next); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, err
	}
	return commit, release, nil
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
