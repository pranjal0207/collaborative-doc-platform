package handler

import (
	"sync"
	"time"
)

// throttle slows password guessing: at most limit wrong passwords a minute for one key.
// shortcut: counted in each gateway's memory and per account, so it does not slow one guess each
// across many accounts; use a shared store and an overall cap when that matters.
type throttle struct {
	limit  int
	mu     sync.Mutex
	window time.Time
	failed map[string]int
}

// take counts an attempt before it is checked, so that parallel guesses cannot slip past.
func (t *throttle) take(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if time.Since(t.window) >= time.Minute {
		t.window, t.failed = time.Now(), map[string]int{}
	}
	if t.failed[key] >= t.limit {
		return false
	}
	t.failed[key]++
	return true
}

// refund gives back an attempt that turned out not to be a wrong password.
func (t *throttle) refund(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failed[key] > 0 {
		t.failed[key]--
	}
}
