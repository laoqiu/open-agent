// Package memory implements long-term memory, indexed by userID and persisted
// across sessions. This is a stub-level implementation: the interface plus a
// Markdown file backend with keyword search.
package memory

import (
	"context"
	"time"
)

// MemoryEntry is one piece of extracted long-term memory.
type MemoryEntry struct {
	ID              string    `json:"id"`
	UserID          string    `json:"user_id"`
	Content         string    `json:"content"`
	Tags            []string  `json:"tags"`
	CreatedAt       time.Time `json:"created_at"`
	SourceSessionID string    `json:"source_session_id"`
}

// LongTermMemory persists per-user memory across sessions.
type LongTermMemory interface {
	Save(ctx context.Context, userID string, entry MemoryEntry) error
	Search(ctx context.Context, userID, query string, limit int) ([]MemoryEntry, error)
	List(ctx context.Context, userID string) ([]MemoryEntry, error)
	Delete(ctx context.Context, userID, entryID string) error
}
