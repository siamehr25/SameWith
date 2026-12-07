package main

import (
	"context"
	"time"
)

type debounceTimer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(time.Duration) bool
}

type realDebounceTimer struct {
	timer *time.Timer
}

func (t *realDebounceTimer) C() <-chan time.Time { return t.timer.C }
func (t *realDebounceTimer) Stop() bool          { return t.timer.Stop() }
func (t *realDebounceTimer) Reset(d time.Duration) bool {
	if !t.timer.Stop() {
		select {
		case <-t.timer.C:
		default:
		}
	}
	return t.timer.Reset(d)
}

// debouncer coalesces a burst of events. It fires after a quiet period, but
// never waits longer than maxWait after the first event in the burst. The
// max-wait cap prevents a continuous stream of events from starving cycles.
type debouncer struct {
	quiet    time.Duration
	maxWait  time.Duration
	now      func() time.Time
	newTimer func(time.Duration) debounceTimer
}

func newDebouncer(quiet, maxWait time.Duration) *debouncer {
	return &debouncer{
		quiet:   quiet,
		maxWait: maxWait,
		now:     time.Now,
		newTimer: func(d time.Duration) debounceTimer {
			return &realDebounceTimer{timer: time.NewTimer(d)}
		},
	}
}

func (d *debouncer) run(ctx context.Context, events <-chan struct{}, fire func()) {
	var timer debounceTimer
	var timerC <-chan time.Time
	var firstEvent time.Time
	pending := false

	stopTimer := func() {
		if timer != nil {
			timer.Stop()
		}
		timerC = nil
	}
	defer stopTimer()

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-events:
			if !ok {
				return
			}
			now := d.now()
			if !pending {
				pending = true
				firstEvent = now
				timer = d.newTimer(d.quiet)
				timerC = timer.C()
				continue
			}

			delay := d.quiet
			remaining := d.maxWait - now.Sub(firstEvent)
			if remaining < delay {
				delay = remaining
			}
			if delay < 0 {
				delay = 0
			}
			timer.Reset(delay)
			timerC = timer.C()
		case <-timerC:
			pending = false
			timerC = nil
			fire()
		}
	}
}
