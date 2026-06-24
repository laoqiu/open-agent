package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/laoqiu/open-agent/memory"
	"github.com/laoqiu/open-agent/messager"
)

// turnHandler processes one message to completion (SDK.Process).
type turnHandler func(ctx context.Context, msg messager.InMessage) error

// Pool manages one UserActor per user (the single-user-agent model). Inbound
// messages are routed by SenderID to the owning actor, which serializes that
// user's turns on a single goroutine. Different users run concurrently. Idle
// actors are reclaimed on a timer; reclamation is always safe because durable
// state lives in the session and checkpoint stores, not in the actor.
type Pool struct {
	handler   turnHandler
	sessions  messager.SessionStore // shared backend wrapped per-actor by a cache
	memory    memory.LongTermMemory // shared backend wrapped per-actor by a cache (may be nil)
	idleTTL   time.Duration
	queueSize int
	log       *slog.Logger

	mu       sync.Mutex
	actors   map[string]*userActor
	shutdown bool
	stop     chan struct{}
	done     chan struct{}
}

// newPool builds a Pool. sessions/memory are the shared backends each actor
// wraps in its own cache. A positive idleTTL starts a background reaper;
// idleTTL <= 0 disables automatic reclamation (manual reclaimIdle only — used in
// tests).
func newPool(h turnHandler, sessions messager.SessionStore, mem memory.LongTermMemory, idleTTL time.Duration, queueSize int) *Pool {
	if queueSize <= 0 {
		queueSize = 16
	}
	p := &Pool{
		handler:   h,
		sessions:  sessions,
		memory:    mem,
		idleTTL:   idleTTL,
		queueSize: queueSize,
		log:       slog.New(slog.DiscardHandler),
		actors:    make(map[string]*userActor),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	if idleTTL > 0 {
		go p.reaper()
	} else {
		close(p.done)
	}
	return p
}

// Route delivers a message to its user's actor and blocks until the turn
// completes, preserving the synchronous Messager handler contract.
func (p *Pool) Route(ctx context.Context, msg messager.InMessage) error {
	userID := msg.SenderID
	if userID == "" {
		userID = msg.SessionID // fallback identity
	}
	a, err := p.acquire(userID)
	if err != nil {
		return err
	}
	j := job{ctx: ctx, msg: msg, res: make(chan error, 1)}
	a.jobs <- j
	return <-j.res
}

// Submit runs fn on the given user's actor goroutine, serialized with that
// user's turns, and blocks until it completes. It is the entry point for
// server-initiated work (proactive pushes, async callbacks) that must not
// interleave with an in-flight turn. fn receives the actor's cached
// session/memory stores via the context, exactly like a turn.
func (p *Pool) Submit(ctx context.Context, userID string, fn func(ctx context.Context) error) error {
	if userID == "" {
		return fmt.Errorf("agent: Submit requires a userID")
	}
	a, err := p.acquire(userID)
	if err != nil {
		return err
	}
	j := job{ctx: ctx, fn: fn, res: make(chan error, 1)}
	a.jobs <- j
	return <-j.res
}

// acquire looks up (or spawns) the user's actor and reserves it so the reaper
// cannot reclaim it between lookup and enqueue.
func (p *Pool) acquire(userID string) (*userActor, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shutdown {
		return nil, fmt.Errorf("agent: pool is shutting down")
	}
	a, ok := p.actors[userID]
	if !ok || a.isClosed() {
		a = newUserActor(userID, p.handler, p.sessions, p.memory, p.queueSize)
		p.actors[userID] = a
		p.log.Info("actor.spawn", "user", userID, "active", len(p.actors))
	}
	a.reserve()
	return a, nil
}

// ActiveUsers returns the number of live actors (observability / tests).
func (p *Pool) ActiveUsers() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.actors)
}

// Shutdown stops the reaper and closes every actor, draining queued turns.
func (p *Pool) Shutdown() {
	p.mu.Lock()
	if p.shutdown {
		p.mu.Unlock()
		return
	}
	p.shutdown = true
	close(p.stop)
	actors := make([]*userActor, 0, len(p.actors))
	for id, a := range p.actors {
		actors = append(actors, a)
		delete(p.actors, id)
	}
	p.mu.Unlock()

	<-p.done // wait for reaper to exit
	for _, a := range actors {
		a.close()
	}
}

func (p *Pool) reaper() {
	defer close(p.done)
	interval := p.idleTTL / 2
	if interval <= 0 {
		interval = p.idleTTL
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			p.reclaimIdle()
		}
	}
}

// reclaimIdle removes and closes actors that have been idle past idleTTL with no
// in-flight turn.
func (p *Pool) reclaimIdle() {
	now := time.Now()
	var reclaimed []*userActor
	p.mu.Lock()
	for id, a := range p.actors {
		if a.reclaimable(now, p.idleTTL) {
			a.markClosed()
			reclaimed = append(reclaimed, a)
			delete(p.actors, id)
		}
	}
	p.mu.Unlock()
	for _, a := range reclaimed {
		p.log.Info("actor.reclaim", "user", a.userID)
		a.close()
	}
}

// job is one unit of work delivered to an actor. When fn is set it runs instead
// of the turn handler (server-initiated work); otherwise msg is processed.
type job struct {
	ctx context.Context
	msg messager.InMessage
	fn  func(ctx context.Context) error
	res chan error
}

// userActor serializes one user's turns on a single goroutine. It owns
// actor-scoped caches for session and memory (built over the shared backends),
// so repeated turns for the user avoid backend round-trips. The caches live and
// die with the actor.
type userActor struct {
	userID  string
	jobs    chan job // buffered FIFO of this user's pending turns
	handler turnHandler

	sessions messager.SessionStore // per-actor caching wrapper (nil if no backend)
	memory   memory.LongTermMemory // per-actor caching wrapper (nil if no backend)

	mu         sync.Mutex
	inflight   int
	lastActive time.Time
	closed     bool
}

func newUserActor(userID string, h turnHandler, sessions messager.SessionStore, mem memory.LongTermMemory, queueSize int) *userActor {
	a := &userActor{
		userID:     userID,
		jobs:       make(chan job, queueSize),
		handler:    h,
		lastActive: time.Now(),
	}
	if sessions != nil {
		a.sessions = messager.NewCachingSessionStore(sessions)
	}
	if mem != nil {
		a.memory = memory.NewCachingMemory(mem)
	}
	go a.loop()
	return a
}

func (a *userActor) loop() {
	for j := range a.jobs {
		ctx := j.ctx
		if a.sessions != nil {
			ctx = withSessionStore(ctx, a.sessions)
		}
		if a.memory != nil {
			ctx = withMemory(ctx, a.memory)
		}
		var err error
		if j.fn != nil {
			err = j.fn(ctx)
		} else {
			err = a.handler(ctx, j.msg)
		}
		a.mu.Lock()
		a.inflight--
		a.lastActive = time.Now()
		a.mu.Unlock()
		j.res <- err
	}
}

// reserve marks a pending turn so the reaper won't reclaim this actor.
func (a *userActor) reserve() {
	a.mu.Lock()
	a.inflight++
	a.mu.Unlock()
}

func (a *userActor) reclaimable(now time.Time, ttl time.Duration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.closed && a.inflight == 0 && now.Sub(a.lastActive) >= ttl
}

func (a *userActor) markClosed() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
}

func (a *userActor) isClosed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

// close stops the actor's goroutine after draining any queued turns.
func (a *userActor) close() {
	a.markClosed()
	close(a.jobs)
}
