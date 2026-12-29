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
	if _, err := g.acquire(wait); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("third cold boot entered")
	}
	holdColdStart(wait, first, time.Hour)
	first()
	next, err := g.acquire(ctx)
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
