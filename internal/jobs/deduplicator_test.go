package jobs

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestNewDeduplicatorDefaults(t *testing.T) {
	d := NewDeduplicator(0, nil)
	if d.ttl != 3*time.Second {
		t.Fatalf("expected default ttl 3s, got %v", d.ttl)
	}
	if d.clock == nil {
		t.Fatal("expected non-nil default clock")
	}
}

func TestAcquireDuplicateWithinTTL(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	d := NewDeduplicator(3*time.Second, clk.Now)

	if dup := d.Acquire("job-1"); dup {
		t.Fatal("expected first Acquire to return duplicate=false")
	}

	d.Complete("job-1")
	clk.Advance(2900 * time.Millisecond)

	if dup := d.Acquire("job-1"); !dup {
		t.Fatal("expected Acquire at +2.9s after Complete to return duplicate=true")
	}
}

func TestAcquireAllowedAtAndAfterTTL(t *testing.T) {
	cases := []struct {
		name    string
		advance time.Duration
	}{
		{name: "exactly 3.0s", advance: 3 * time.Second},
		{name: "after 3.1s", advance: 3100 * time.Millisecond},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
			d := NewDeduplicator(0, clk.Now)

			if dup := d.Acquire("job-1"); dup {
				t.Fatal("expected first Acquire to return duplicate=false")
			}

			d.Complete("job-1")
			clk.Advance(tc.advance)

			if dup := d.Acquire("job-1"); dup {
				t.Fatalf("expected Acquire at +%v to return duplicate=false", tc.advance)
			}
		})
	}
}

func TestAcquireConcurrentInFlight(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	d := NewDeduplicator(3*time.Second, clk.Now)

	const workers = 50
	var acquired atomic.Int64
	var duplicates atomic.Int64

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()
			<-start
			if d.Acquire("job-concurrent") {
				duplicates.Add(1)
			} else {
				acquired.Add(1)
			}
		}()
	}

	close(start)
	wg.Wait()

	if got := acquired.Load(); got != 1 {
		t.Fatalf("expected exactly 1 goroutine to acquire, got %d", got)
	}
	if got := duplicates.Load(); got != workers-1 {
		t.Fatalf("expected %d duplicates, got %d", workers-1, got)
	}
}

func TestReleaseAllowsImmediateReacquire(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	d := NewDeduplicator(3*time.Second, clk.Now)

	if dup := d.Acquire("job-fail"); dup {
		t.Fatal("expected first Acquire to return duplicate=false")
	}
	if dup := d.Acquire("job-fail"); !dup {
		t.Fatal("expected Acquire while in-flight to return duplicate=true")
	}

	d.Release("job-fail")

	if dup := d.Acquire("job-fail"); dup {
		t.Fatal("expected Acquire immediately after Release to return duplicate=false")
	}
}

func TestDistinctJobIDsAndLazyPruning(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	d := NewDeduplicator(3*time.Second, clk.Now)

	for _, id := range []string{"job-a", "job-b", "job-c"} {
		if dup := d.Acquire(id); dup {
			t.Fatalf("expected distinct job %q Acquire to return duplicate=false", id)
		}
	}

	d.Complete("job-a")
	d.Complete("job-b")

	clk.Advance(3 * time.Second)

	if dup := d.Acquire("job-d"); dup {
		t.Fatal("expected distinct job-d Acquire to return duplicate=false")
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.entries["job-a"]; ok {
		t.Fatal("expected expired job-a to be lazily pruned")
	}
	if _, ok := d.entries["job-b"]; ok {
		t.Fatal("expected expired job-b to be lazily pruned")
	}
	if e, ok := d.entries["job-c"]; !ok || !e.inFlight {
		t.Fatal("expected in-flight job-c to remain in entries")
	}
	if e, ok := d.entries["job-d"]; !ok || !e.inFlight {
		t.Fatal("expected in-flight job-d to remain in entries")
	}
}
