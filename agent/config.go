// Package agent is the SDK entry point. It wires together the LLM client, tool
// and workflow registries, session store, memory, security and audit, and
// exposes NewSDK / RegisterTool / RegisterWorkflow / AttachMessager / Run.
package agent

import (
	"log/slog"
	"time"
)

// Config is the top-level SDK configuration passed to NewSDK.
type Config struct {
	LLM     LLMConfig
	Redis   RedisConfig
	Auth    AuthConfig
	Memory  MemoryConfig
	Session SessionConfig
	Pool    PoolConfig

	// Logger is the structured logger used for debug tracing across the agent
	// turn, planner, flow engine, and actor pool. When nil, slog.Default() is
	// used. Set its handler level to Debug to see node-level traces.
	Logger *slog.Logger
}

// PoolConfig tunes the per-user actor pool. Each user gets one actor that
// serializes their messages; idle actors are reclaimed automatically. Because
// all durable state (session, flow checkpoints) lives in shared stores,
// reclaiming an idle actor — even mid-HITL — is always safe: the next message
// respawns it and resumes from the store.
type PoolConfig struct {
	IdleTTL   time.Duration // reclaim an actor after this much inactivity (default 30m)
	QueueSize int           // per-actor buffered turn-queue depth (default 16)
}

// LLMConfig configures the language model provider.
type LLMConfig struct {
	Provider string // "anthropic"
	Model    string // e.g. "claude-sonnet-4-6"
	APIKey   string
	BaseURL  string // optional; overrides the provider default
}

// RedisConfig configures the Redis backend for sessions and queues. When Addr
// is empty the SDK falls back to an in-memory session store (useful for local
// development and examples).
type RedisConfig struct {
	Addr     string
	Password string
	DB       int
}

// AuthConfig configures JWT verification.
type AuthConfig struct {
	JWTSecret string
}

// MemoryConfig configures the long-term memory backend.
type MemoryConfig struct {
	Provider string // "markdown"
	DataDir  string // e.g. "./data/memory"
}

// SessionConfig configures session retention.
type SessionConfig struct {
	RetentionDays int // session cleanup retention, default 7
}

// withDefaults returns a copy of cfg with zero-valued fields filled in.
func (c Config) withDefaults() Config {
	if c.LLM.Model == "" {
		c.LLM.Model = "claude-sonnet-4-6"
	}
	if c.LLM.Provider == "" {
		c.LLM.Provider = "anthropic"
	}
	if c.Memory.Provider == "" {
		c.Memory.Provider = "markdown"
	}
	if c.Memory.DataDir == "" {
		c.Memory.DataDir = "./data/memory"
	}
	if c.Session.RetentionDays == 0 {
		c.Session.RetentionDays = 7
	}
	if c.Pool.IdleTTL == 0 {
		c.Pool.IdleTTL = 30 * time.Minute
	}
	if c.Pool.QueueSize == 0 {
		c.Pool.QueueSize = 16
	}
	return c
}
