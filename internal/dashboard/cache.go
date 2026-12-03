package dashboard

import (
	"sync"
	"time"
)

type cacheEntry struct {
	value      any
	updatedAt  time.Time
	refreshing bool
	waitCh     chan struct{}
	lastErr    error
}

// stateCache provides thread-safe, singleflight, stale-while-revalidate caching
// for expensive dashboard scans (bloat, orphans, git repos, spotlight, drives)
// so tab switches return in <1ms without re-spawning CLI/system scans.
type stateCache struct {
	mu      sync.Mutex
	entries map[string]*cacheEntry
}

func newStateCache() *stateCache {
	return &stateCache{
		entries: make(map[string]*cacheEntry),
	}
}

// GetOrCompute returns a cached value immediately if present.
//   - Fresh hit (age <= ttl && !force): returns cached value immediately.
//   - Stale hit (age > ttl && !force): returns cached value immediately AND
//     triggers a singleflight background refresh so callers never block.
//   - Cold miss or force==true: coalesces concurrent callers via singleflight,
//     computes synchronously, caches, and returns the fresh value.
func (c *stateCache) GetOrCompute(key string, ttl time.Duration, force bool, compute func() (any, error)) (any, time.Time, bool, error) {
	c.mu.Lock()
	ent, exists := c.entries[key]

	if exists && ent.value != nil && !force {
		age := time.Since(ent.updatedAt)
		if age <= ttl {
			val, ts, ref := ent.value, ent.updatedAt, ent.refreshing
			c.mu.Unlock()
			return val, ts, ref, nil
		}
		// Stale-while-revalidate: serve stale immediately, refresh in background if not already running.
		if !ent.refreshing {
			ent.refreshing = true
			ent.waitCh = make(chan struct{})
			go c.runRefresh(key, ent, compute)
		}
		val, ts := ent.value, ent.updatedAt
		c.mu.Unlock()
		return val, ts, true, nil
	}

	// Cold miss or forced synchronous refresh: join in-flight computation if one is already running.
	if exists && ent.refreshing && ent.waitCh != nil {
		waitCh := ent.waitCh
		c.mu.Unlock()
		<-waitCh
		c.mu.Lock()
		defer c.mu.Unlock()
		if cur, ok := c.entries[key]; ok {
			return cur.value, cur.updatedAt, cur.refreshing, cur.lastErr
		}
		return nil, time.Time{}, false, nil
	}

	if !exists {
		ent = &cacheEntry{}
		c.entries[key] = ent
	}
	ent.refreshing = true
	ent.waitCh = make(chan struct{})
	waitCh := ent.waitCh
	go c.runRefresh(key, ent, compute)
	c.mu.Unlock()

	<-waitCh

	c.mu.Lock()
	defer c.mu.Unlock()
	return ent.value, ent.updatedAt, ent.refreshing, ent.lastErr
}

// WarmAsync triggers a non-blocking background refresh for key (force recompute).
func (c *stateCache) WarmAsync(key string, compute func() (any, error)) {
	c.mu.Lock()
	ent, exists := c.entries[key]
	if exists && ent.refreshing {
		c.mu.Unlock()
		return
	}
	if !exists {
		ent = &cacheEntry{}
		c.entries[key] = ent
	}
	ent.refreshing = true
	ent.waitCh = make(chan struct{})
	go c.runRefresh(key, ent, compute)
	c.mu.Unlock()
}

func (c *stateCache) runRefresh(key string, ent *cacheEntry, compute func() (any, error)) {
	val, err := compute()

	c.mu.Lock()
	if err == nil && val != nil {
		ent.value = val
		ent.updatedAt = time.Now()
	}
	ent.lastErr = err
	ent.refreshing = false
	ch := ent.waitCh
	ent.waitCh = nil
	c.mu.Unlock()

	if ch != nil {
		close(ch)
	}
}

// Invalidate drops cached entries for the specified keys (or prefixes ending with "*").
func (c *stateCache) Invalidate(keys ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if len(k) > 0 && k[len(k)-1] == '*' {
			prefix := k[:len(k)-1]
			for existing := range c.entries {
				if len(existing) >= len(prefix) && existing[:len(prefix)] == prefix {
					delete(c.entries, existing)
				}
			}
			continue
		}
		delete(c.entries, k)
	}
}
