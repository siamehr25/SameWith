package main

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeDebounceTimer struct {
	ch      chan time.Time
	mu      sync.Mutex
	resets  []time.Duration
	resetCh chan time.Duration
}

func (t *fakeDebounceTimer) C() <-chan time.Time { return t.ch }
func (t *fakeDebounceTimer) Stop() bool          { return true }
func (t *fakeDebounceTimer) Reset(d time.Duration) bool {
	t.mu.Lock()
	t.resets = append(t.resets, d)
	t.mu.Unlock()
	t.resetCh <- d
	return true
}
func (t *fakeDebounceTimer) fire() {
	t.ch <- time.Now()
}

func TestDebouncerQuietPeriodAndMaxWait(t *testing.T) {
	start := time.Unix(1700000000, 0)
	var clockMu sync.Mutex
	now := start
	setNow := func(value time.Time) {
		clockMu.Lock()
		now = value
		clockMu.Unlock()
	}

	timer := &fakeDebounceTimer{
		ch:      make(chan time.Time, 1),
		resetCh: make(chan time.Duration, 10),
	}
	created := make(chan time.Duration, 1)
	debounce := &debouncer{
		quiet:   100 * time.Millisecond,
		maxWait: 250 * time.Millisecond,
		now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
		newTimer: func(d time.Duration) debounceTimer {
			created <- d
			return timer
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan struct{}, 10)
	fired := make(chan struct{}, 10)
	go debounce.run(ctx, events, func() { fired <- struct{}{} })

	events <- struct{}{}
	if got := <-created; got != 100*time.Millisecond {
		t.Fatalf("initial debounce delay = %s, want 100ms", got)
	}

	setNow(start.Add(200 * time.Millisecond))
	events <- struct{}{}
	if got := <-timer.resetCh; got != 50*time.Millisecond {
		t.Fatalf("max-wait capped delay = %s, want 50ms", got)
	}

	setNow(start.Add(240 * time.Millisecond))
	events <- struct{}{}
	if got := <-timer.resetCh; got != 10*time.Millisecond {
		t.Fatalf("second capped delay = %s, want 10ms", got)
	}

	select {
	case <-fired:
		t.Fatal("debouncer fired before timer elapsed")
	default:
	}

	timer.fire()
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("debouncer did not fire")
	}
}
