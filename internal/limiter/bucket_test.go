package limiter

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTwoLimitsAndRefund(t *testing.T) {
	g, local := New(40960), New(10240)
	// Start with full buckets so the cap and the refund can be checked without sleeps.
	g.last = time.Now().Add(-time.Second)
	local.last = g.last
	p := Pair{Global: g, Task: local}
	n, err := p.Take(context.Background(), 65536)
	if err != nil || n != 1024 {
		t.Fatal(n, err)
	}
	p.Refund(n)
	if n, err = p.Take(context.Background(), 65536); err != nil || n != 1024 {
		t.Fatal(n, err)
	}
	g.Set(0)
	local.Set(0)
	if n, err = p.Take(context.Background(), 65536); n != 65536 || err != nil {
		t.Fatal(n, err)
	}
}

func TestSharedBudgetAcrossConcurrentReaders(t *testing.T) {
	global := New(256 << 10)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var total atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for range 4 {
		p := Pair{Global: global, Task: New(192 << 10)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for remaining := 16 << 10; remaining > 0; {
				n, err := p.Take(ctx, remaining)
				if err != nil {
					t.Error(err)
					return
				}
				remaining -= n
				total.Add(int64(n))
			}
		}()
	}
	wg.Wait()
	if total.Load() != 64<<10 || time.Since(start) < 200*time.Millisecond {
		t.Fatalf("global allowance multiplied by worker count: %d in %v", total.Load(), time.Since(start))
	}
}

func TestWaitInterruptedBySetAndCancel(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		p := Pair{Global: New(1), Task: New(0)}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { _, err := p.Take(ctx, 4096); done <- err }()
		select {
		case <-done:
			t.Fatal("did not wait for credit")
		case <-time.After(20 * time.Millisecond):
		}
		if cancelled {
			cancel()
		} else {
			p.Global.Set(0)
		}
		select {
		case err := <-done:
			if cancelled != errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Error("wait did not wake")
		}
		cancel()
	}
}
