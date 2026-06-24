package messager

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Message is one persisted turn in a session's short-term memory. Only user and
// final-assistant turns are stored here; intermediate tool calls live in the
// ephemeral working transcript inside a single Process call.
type Message struct {
	Role      string    `json:"role"` // "user" | "assistant"
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
}

// Session is the short-term memory for one conversation. It has no TTL and is
// reset by the /new command. Human-in-the-loop pause state (ask / confirm /
// approve) is NOT kept here — it lives in the flow engine's checkpoint store,
// keyed by session ID.
type Session struct {
	ID                string    `json:"id"` // conversation ID
	UserID            string    `json:"user_id"`
	Summary           string    `json:"summary"` // compressed early-conversation summary
	SummaryAt         time.Time `json:"summary_at"`
	Messages          []Message `json:"messages"` // recent window (kept after compression)
	MemoryExtractedAt time.Time `json:"memory_extracted_at"`
	MessageCount      int       `json:"message_count"` // cumulative, including compressed
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`

	// Delivery target snapshot, refreshed on every inbound message. It lets the
	// agent push server-initiated messages (async workflow results, callbacks)
	// to this conversation later, when there is no inbound message to reply to.
	Channel      string       `json:"channel,omitempty"`
	ReceiverID   string       `json:"receiver_id,omitempty"`
	ReceiverType ReceiverType `json:"receiver_type,omitempty"`
}

// NewSession constructs a fresh session.
func NewSession(id, userID string) *Session {
	now := time.Now()
	return &Session{ID: id, UserID: userID, CreatedAt: now, UpdatedAt: now}
}

// SessionStore persists sessions. Get returns (nil, nil) when not found.
type SessionStore interface {
	Get(ctx context.Context, id string) (*Session, error)
	Save(ctx context.Context, s *Session) error
	Delete(ctx context.Context, id string) error
}

// MemorySessionStore is an in-process SessionStore for local development and
// examples (no Redis required).
type MemorySessionStore struct {
	mu       sync.RWMutex
	sessions map[string]*Session
}

// NewMemorySessionStore creates an empty in-memory session store.
func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{sessions: make(map[string]*Session)}
}

func (m *MemorySessionStore) Get(ctx context.Context, id string) (*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, nil
	}
	return cloneSession(s), nil
}

func (m *MemorySessionStore) Save(ctx context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.ID] = cloneSession(s)
	return nil
}

func (m *MemorySessionStore) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

func cloneSession(s *Session) *Session {
	cp := *s
	cp.Messages = append([]Message(nil), s.Messages...)
	return &cp
}

// RedisSessionStore persists sessions as JSON under "session:{id}" with no TTL.
type RedisSessionStore struct {
	rdb *redis.Client
}

// NewRedisSessionStore creates a Redis-backed session store.
func NewRedisSessionStore(rdb *redis.Client) *RedisSessionStore {
	return &RedisSessionStore{rdb: rdb}
}

func sessionKey(id string) string { return "session:" + id }

func (r *RedisSessionStore) Get(ctx context.Context, id string) (*Session, error) {
	raw, err := r.rdb.Get(ctx, sessionKey(id)).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *RedisSessionStore) Save(ctx context.Context, s *Session) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return r.rdb.Set(ctx, sessionKey(s.ID), raw, 0).Err()
}

func (r *RedisSessionStore) Delete(ctx context.Context, id string) error {
	return r.rdb.Del(ctx, sessionKey(id)).Err()
}
