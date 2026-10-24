package ai

import (
	"context"
	"runtime"
	"sync/atomic"
)

// Every search holds a ~6 MB Searcher and a core, so all searches in the
// process (AI moves and analysis requests) share one slot per CPU.
var (
	slots  = make(chan struct{}, runtime.GOMAXPROCS(0))
	active atomic.Int32
	peak   atomic.Int32
)

// WithSlot waits for a free slot (or ctx to end), then runs fn with a pooled
// Searcher. It reports whether fn ran.
func WithSlot(ctx context.Context, fn func(*Searcher)) bool {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-slots }()
	n := active.Add(1)
	defer active.Add(-1)
	for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
	}
	s := Get()
	defer Put(s)
	fn(s)
	return true
}

// SlotCap is how many searches may run at once.
func SlotCap() int { return cap(slots) }

// PeakSlots is the most searches seen running at once (for tests and metrics).
func PeakSlots() int { return int(peak.Load()) }
