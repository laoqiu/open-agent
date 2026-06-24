package agent

import (
	"context"

	"github.com/laoqiu/open-agent/memory"
	"github.com/laoqiu/open-agent/messager"
)

// Per-turn dependency injection: the UserActor places its actor-scoped caching
// session store and memory into the context, so SDK.Process transparently reads
// through the cache. When Process is called without a pool (e.g. tests), the
// context carries nothing and the SDK falls back to its shared backends.

type ctxSessionStoreKey struct{}
type ctxMemoryKey struct{}

func withSessionStore(ctx context.Context, st messager.SessionStore) context.Context {
	return context.WithValue(ctx, ctxSessionStoreKey{}, st)
}

func sessionStoreFromContext(ctx context.Context) messager.SessionStore {
	st, _ := ctx.Value(ctxSessionStoreKey{}).(messager.SessionStore)
	return st
}

func withMemory(ctx context.Context, m memory.LongTermMemory) context.Context {
	return context.WithValue(ctx, ctxMemoryKey{}, m)
}

func memoryFromContext(ctx context.Context) memory.LongTermMemory {
	m, _ := ctx.Value(ctxMemoryKey{}).(memory.LongTermMemory)
	return m
}

// sessionStore resolves the session store for this turn: the actor-scoped cache
// if present, otherwise the SDK's shared store.
func (s *SDK) sessionStore(ctx context.Context) messager.SessionStore {
	if st := sessionStoreFromContext(ctx); st != nil {
		return st
	}
	return s.sessions
}

// mem resolves the long-term memory for this turn: the actor-scoped cache if
// present, otherwise the SDK's shared memory (which may be nil).
func (s *SDK) mem(ctx context.Context) memory.LongTermMemory {
	if m := memoryFromContext(ctx); m != nil {
		return m
	}
	return s.memory
}
