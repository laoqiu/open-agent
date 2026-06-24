package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laoqiu/open-agent/messager"
)

func poolMsg(user, content string) messager.InMessage {
	return messager.InMessage{
		SessionID: "sess-" + user, SenderID: user, ReceiverID: "sess-" + user,
		ReceiverType: messager.ReceiverTypeUser, Content: content, Channel: "mock",
	}
}

// TestPoolSerializesPerUser: a single user's turns never overlap.
func TestPoolSerializesPerUser(t *testing.T) {
	var concurrent, violations, total int32
	handler := func(ctx context.Context, msg messager.InMessage) error {
		if atomic.AddInt32(&concurrent, 1) > 1 {
			atomic.AddInt32(&violations, 1)
		}
		time.Sleep(2 * time.Millisecond)
		atomic.AddInt32(&total, 1)
		atomic.AddInt32(&concurrent, -1)
		return nil
	}
	p := newPool(handler, nil, nil, 0, 64)
	defer p.Shutdown()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = p.Route(context.Background(), poolMsg("u1", "hi"))
		}()
	}
	wg.Wait()

	if violations != 0 {
		t.Fatalf("same-user turns overlapped %d times", violations)
	}
	if total != 20 {
		t.Fatalf("expected 20 processed turns, got %d", total)
	}
	if p.ActiveUsers() != 1 {
		t.Fatalf("expected 1 actor, got %d", p.ActiveUsers())
	}
}

// TestPoolParallelAcrossUsers: different users run concurrently. The handler
// blocks until all users are simultaneously in-flight; if the pool serialized
// across users this would time out.
func TestPoolParallelAcrossUsers(t *testing.T) {
	const users = 5
	var wg sync.WaitGroup
	wg.Add(users)
	release := make(chan struct{})
	handler := func(ctx context.Context, msg messager.InMessage) error {
		wg.Done()
		<-release
		return nil
	}
	p := newPool(handler, nil, nil, 0, 8)
	defer p.Shutdown()

	for i := 0; i < users; i++ {
		go func(n int) {
			_ = p.Route(context.Background(), poolMsg(string(rune('a'+n)), "hi"))
		}(i)
	}

	allInFlight := make(chan struct{})
	go func() { wg.Wait(); close(allInFlight) }()
	select {
	case <-allInFlight:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("users did not run in parallel (pool serialized across users)")
	}
	close(release)
}

// TestPoolPropagatesError: Route returns the handler's error.
func TestPoolPropagatesError(t *testing.T) {
	sentinel := errors.New("boom")
	p := newPool(func(ctx context.Context, msg messager.InMessage) error { return sentinel }, nil, nil, 0, 8)
	defer p.Shutdown()
	if err := p.Route(context.Background(), poolMsg("u1", "hi")); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
}

// TestPoolReclaimsIdle: an idle actor is reclaimed.
func TestPoolReclaimsIdle(t *testing.T) {
	p := newPool(func(ctx context.Context, msg messager.InMessage) error { return nil }, nil, nil, 0, 8)
	defer p.Shutdown()
	_ = p.Route(context.Background(), poolMsg("u1", "hi"))
	if p.ActiveUsers() != 1 {
		t.Fatalf("expected 1 active actor, got %d", p.ActiveUsers())
	}
	p.reclaimIdle() // idleTTL == 0 -> reclaim now that no turn is in flight
	if p.ActiveUsers() != 0 {
		t.Fatalf("expected actor reclaimed, got %d active", p.ActiveUsers())
	}
}

// countingStore counts backend reads/writes to verify the per-actor cache.
type countingStore struct {
	under       messager.SessionStore
	gets, saves int32
}

func (c *countingStore) Get(ctx context.Context, id string) (*messager.Session, error) {
	atomic.AddInt32(&c.gets, 1)
	return c.under.Get(ctx, id)
}
func (c *countingStore) Save(ctx context.Context, s *messager.Session) error {
	atomic.AddInt32(&c.saves, 1)
	return c.under.Save(ctx, s)
}
func (c *countingStore) Delete(ctx context.Context, id string) error { return c.under.Delete(ctx, id) }

// TestPoolCachesSession: repeated turns for one user read the backend only once
// (the per-actor cache serves subsequent reads); writes still go through.
func TestPoolCachesSession(t *testing.T) {
	cs := &countingStore{under: messager.NewMemorySessionStore()}
	handler := func(ctx context.Context, msg messager.InMessage) error {
		st := sessionStoreFromContext(ctx)
		s, _ := st.Get(ctx, msg.SessionID)
		if s == nil {
			s = messager.NewSession(msg.SessionID, msg.SenderID)
		}
		s.MessageCount++
		return st.Save(ctx, s)
	}
	p := newPool(handler, cs, nil, 0, 8)
	defer p.Shutdown()

	for i := 0; i < 3; i++ {
		if err := p.Route(context.Background(), poolMsg("u1", "hi")); err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(&cs.gets); got != 1 {
		t.Fatalf("expected 1 backend read (cached thereafter), got %d", got)
	}
	if got := atomic.LoadInt32(&cs.saves); got != 3 {
		t.Fatalf("expected 3 write-through saves, got %d", got)
	}
}

// TestPoolReclaimSafeMidHITL: reclaiming an actor while a flow is paused loses
// nothing — the next message respawns the actor and resumes from the checkpoint
// store. This is the key single-user-lifecycle guarantee.
func TestPoolReclaimSafeMidHITL(t *testing.T) {
	sdk, m := newTestAgent(t)
	p := newPool(sdk.Process, sdk.sessions, sdk.memory, 0, 8)
	defer p.Shutdown()

	ctx := context.Background()
	if err := p.Route(ctx, poolMsg("u1", "帮我请个假")); err != nil {
		t.Fatal(err)
	}
	if !sdk.engine.HasPending(ctx, "sess-u1") {
		t.Fatal("expected a paused flow after first turn")
	}

	// Reclaim the actor mid-HITL.
	p.reclaimIdle()
	if p.ActiveUsers() != 0 {
		t.Fatalf("actor not reclaimed, %d active", p.ActiveUsers())
	}

	// Next message respawns the actor and resumes the paused flow.
	if err := p.Route(ctx, poolMsg("u1", "下周一到周三")); err != nil {
		t.Fatal(err)
	}
	sent := m.Sent()
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "请提供") {
		t.Fatalf("expected flow to resume after reclaim, got %v", sent)
	}
}
