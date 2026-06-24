package messager

import (
	"context"
	"sync"
)

// CachingSessionStore wraps a SessionStore with an in-process cache. It is
// designed to be created per UserActor: because an actor serializes one user's
// turns, a session is read from the backend at most once per actor lifetime and
// thereafter served from memory. Writes are write-through (so durability and
// HITL reclaim-safety are preserved), and the cached object is kept in sync. The
// actor's lifetime bounds the cache; a reclaimed actor drops it.
type CachingSessionStore struct {
	under SessionStore
	mu    sync.Mutex
	cache map[string]*Session
}

// NewCachingSessionStore wraps under with a session cache.
func NewCachingSessionStore(under SessionStore) *CachingSessionStore {
	return &CachingSessionStore{under: under, cache: make(map[string]*Session)}
}

// Get returns the cached session, loading it from the backend on a miss. A nil
// session (not found) is also cached to avoid repeated backend lookups.
func (c *CachingSessionStore) Get(ctx context.Context, id string) (*Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.cache[id]; ok {
		return s, nil
	}
	s, err := c.under.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	c.cache[id] = s
	return s, nil
}

// Save writes through to the backend and refreshes the cache.
func (c *CachingSessionStore) Save(ctx context.Context, s *Session) error {
	if err := c.under.Save(ctx, s); err != nil {
		return err
	}
	c.mu.Lock()
	c.cache[s.ID] = s
	c.mu.Unlock()
	return nil
}

// Delete removes the session from the backend and the cache.
func (c *CachingSessionStore) Delete(ctx context.Context, id string) error {
	if err := c.under.Delete(ctx, id); err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.cache, id)
	c.mu.Unlock()
	return nil
}
