package lifecycle

import (
	"sync"
	"time"
)

// StallAfter is how long a consumer or the rebuild runner may go without a tick before the worker's liveness fails
// (LLD §8.1 item 1).
const StallAfter = 90 * time.Second

// Heartbeats records the last tick of each background component of a worker.
type Heartbeats struct {
	now func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// NewHeartbeats reads time from now, which tests inject.
func NewHeartbeats(now func() time.Time) *Heartbeats {
	return &Heartbeats{now: now, last: map[string]time.Time{}}
}

// Beat records that the named component is alive now. The first beat registers the component.
func (h *Heartbeats) Beat(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last[name] = h.now()
}

// Alive holds while every registered component ticked within StallAfter.
func (h *Heartbeats) Alive() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for _, at := range h.last {
		if now.Sub(at) > StallAfter {
			return false
		}
	}
	return true
}
