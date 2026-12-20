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
	first, _ := g.acquire(ctx)
	second, _ := g.acquire(ctx)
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
