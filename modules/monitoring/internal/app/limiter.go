package app

import (
	"sync"
	"time"
)

// limiter is a fixed-window counter. The app is single-instance, so in-memory
// state is enough; a multi-instance deployment would need a shared store.
type limiter struct {
	mu     sync.Mutex
	hits   map[string]limiterEntry
	window time.Duration
	max    int
}

type limiterEntry struct {
	count int
	reset time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{
		hits:   make(map[string]limiterEntry),
		window: window,
		max:    max,
	}
}

func (l *limiter) allow(key string) bool {
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	entry, found := l.hits[key]
	if !found || !now.Before(entry.reset) {
		if len(l.hits) > 5000 {
			for storedKey, stored := range l.hits {
				if !now.Before(stored.reset) {
					delete(l.hits, storedKey)
				}
			}
		}
		l.hits[key] = limiterEntry{count: 1, reset: now.Add(l.window)}
		return true
	}

	if entry.count >= l.max {
		return false
	}
	entry.count++
	l.hits[key] = entry
	return true
}
