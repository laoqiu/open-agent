package memory

import (
	"context"
	"sync"
)

// CachingMemory wraps a LongTermMemory with an in-process cache of each user's
// entries. It is designed to be created per UserActor: since an actor serializes
// one user's turns, the first Search/List for a user loads from the backend once
// and subsequent reads are served from memory. Save/Delete write through and
// invalidate the user's cache. The actor's lifetime bounds the cache, so a
// reclaimed actor drops its cache with it.
type CachingMemory struct {
	under   LongTermMemory
	mu      sync.Mutex
	entries map[string][]MemoryEntry
	loaded  map[string]bool
}

// NewCachingMemory wraps under with a per-user entry cache.
func NewCachingMemory(under LongTermMemory) *CachingMemory {
	return &CachingMemory{
		under:   under,
		entries: make(map[string][]MemoryEntry),
		loaded:  make(map[string]bool),
	}
}

func (c *CachingMemory) load(ctx context.Context, userID string) ([]MemoryEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded[userID] {
		return c.entries[userID], nil
	}
	es, err := c.under.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	c.entries[userID] = es
	c.loaded[userID] = true
	return es, nil
}

func (c *CachingMemory) invalidate(userID string) {
	c.mu.Lock()
	delete(c.entries, userID)
	delete(c.loaded, userID)
	c.mu.Unlock()
}

// Search serves from the cached entry list.
func (c *CachingMemory) Search(ctx context.Context, userID, query string, limit int) ([]MemoryEntry, error) {
	es, err := c.load(ctx, userID)
	if err != nil {
		return nil, err
	}
	return searchEntries(es, query, limit), nil
}

// List returns the cached entries.
func (c *CachingMemory) List(ctx context.Context, userID string) ([]MemoryEntry, error) {
	return c.load(ctx, userID)
}

// Save writes through and invalidates the user's cache.
func (c *CachingMemory) Save(ctx context.Context, userID string, entry MemoryEntry) error {
	if err := c.under.Save(ctx, userID, entry); err != nil {
		return err
	}
	c.invalidate(userID)
	return nil
}

// Delete writes through and invalidates the user's cache.
func (c *CachingMemory) Delete(ctx context.Context, userID, entryID string) error {
	if err := c.under.Delete(ctx, userID, entryID); err != nil {
		return err
	}
	c.invalidate(userID)
	return nil
}
