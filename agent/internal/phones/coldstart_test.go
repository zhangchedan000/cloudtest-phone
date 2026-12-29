package phones

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestColdStartAdmission(t *testing.T) {
	var g coldStartGate
	ctx := context.Background()
	first, _ := g.acquireSpaced(ctx, 0)
	second, _ := g.acquireSpaced(ctx, 0)
	wait, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := g.acquireSpaced(wait, coldStartGap); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("third cold boot entered")
	}
	holdColdStart(wait, first, time.Hour)
	first()
	next, err := g.acquireSpaced(ctx, coldStartGap)
	if err != nil || len(g.slots) != 2 {
		t.Fatal(err)
	}
	holdColdStart(ctx, second, time.Millisecond)
	next()
	if len(g.slots) != 0 {
		t.Fatal("leaked slot")
	}
}

func TestColdStartSpacingAndCancellation(t *testing.T) {
	var g coldStartGate
	const gap = 50 * time.Millisecond
	start := time.Now()
	first, err := g.acquireSpaced(context.Background(), gap)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	wait, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if _, err := g.acquireSpaced(wait, gap); !errors.Is(err, context.DeadlineExceeded) || len(g.slots) != 1 {
		t.Fatal("waiting boot leaked a slot", err)
	}
	second, err := g.acquireSpaced(context.Background(), gap)
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	if time.Since(start) < gap {
		t.Fatal("simultaneous cold starts")
	}
}

func (g *coldStartGate) acquireSpaced(ctx context.Context, gap time.Duration) (func(), error) {
	commit, release, err := g.reserve(ctx, gap)
	if err == nil {
		commit()
	}
	return release, err
}

func TestColdStartAbortedBeforeDisk(t *testing.T) {
	var g coldStartGate
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, release, err := g.reserve(ctx, coldStartGap)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	commit, next, err := g.reserve(ctx, coldStartGap)
	if err != nil {
		t.Fatal("aborted preflight charged a gap", err)
	}
	commit()
	next()
	if len(g.slots) != 0 || len(g.turn) != 0 || time.Until(g.next) <= 0 {
		t.Fatal("incorrect commit/release")
	}
}
