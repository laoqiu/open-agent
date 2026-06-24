package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/smallnest/langgraphgo/graph"
	"github.com/smallnest/langgraphgo/store"
)

// Outcome is the result of running or resuming a flow for one user turn.
type Outcome struct {
	Reply   string     // text to send back to the user
	Pending *Interrupt // non-nil when the flow paused awaiting human input
	Status  string     // running | done | error | cancelled | awaiting
}

// Done reports whether the flow finished (nothing pending).
func (o Outcome) Done() bool { return o.Pending == nil }

// Engine executes Specs and persists interrupts as checkpoints keyed by
// sessionID. There is no TTL: a paused flow stays resumable until it completes
// or the session is reset (/new -> Engine.Clear).
type Engine struct {
	compiler *Compiler
	store    store.CheckpointStore
	log      *slog.Logger
}

// NewEngine builds an Engine. A nil store disables persistence (flows that
// interrupt cannot then be resumed — useful only for fully synchronous specs).
func NewEngine(compiler *Compiler, cpStore store.CheckpointStore) *Engine {
	return &Engine{compiler: compiler, store: cpStore, log: slog.New(slog.DiscardHandler)}
}

// SetLogger installs a structured logger and propagates it to the compiler so
// node-level traces share the same destination. A nil logger is ignored.
func (e *Engine) SetLogger(l *slog.Logger) {
	if l == nil {
		return
	}
	e.log = l
	e.compiler.SetLogger(l)
}

// HasPending reports whether the session has a paused flow awaiting input.
func (e *Engine) HasPending(ctx context.Context, sessionID string) bool {
	if e.store == nil {
		return false
	}
	cp, err := e.store.GetLatestByThread(ctx, sessionID)
	return err == nil && cp != nil
}

// Start compiles and runs a fresh Spec to completion or to its first interrupt.
// initialSlots seeds the collected parameters (e.g. planner-extracted args).
func (e *Engine) Start(ctx context.Context, spec Spec, sessionID, userID string, roles []string, initialSlots map[string]any) (Outcome, error) {
	runnable, err := e.compiler.Compile(spec)
	if err != nil {
		return Outcome{}, err
	}
	st := State{
		SessionID: sessionID,
		UserID:    userID,
		Roles:     roles,
		Slots:     cloneMap(initialSlots),
		Outputs:   map[string]any{},
		Status:    "running",
	}
	cfg := &graph.Config{Configurable: map[string]any{"thread_id": sessionID}}
	e.log.Info("flow.start", "session", sessionID, "spec", spec.Name, "entry", spec.Entry, "slots", len(initialSlots))
	final, err := runnable.InvokeWithConfig(ctx, st, cfg)
	return e.finish(ctx, spec, sessionID, final, err)
}

// Resume re-enters the paused flow for sessionID, feeding the user's free-text
// reply to the pending node. found is false when nothing was pending.
func (e *Engine) Resume(ctx context.Context, sessionID, input string) (out Outcome, found bool, err error) {
	return e.resume(ctx, sessionID, input, nil)
}

// ResumeForm re-enters the paused flow with structured slot values (e.g. from a
// card form submission). A collect node fills these slots directly, skipping LLM
// extraction. found is false when nothing was pending.
func (e *Engine) ResumeForm(ctx context.Context, sessionID string, slots map[string]any) (out Outcome, found bool, err error) {
	return e.resume(ctx, sessionID, "", slots)
}

func (e *Engine) resume(ctx context.Context, sessionID, input string, slots map[string]any) (out Outcome, found bool, err error) {
	if e.store == nil {
		return Outcome{}, false, nil
	}
	cp, err := e.store.GetLatestByThread(ctx, sessionID)
	if err != nil || cp == nil {
		return Outcome{}, false, nil
	}
	spec, err := specFromCheckpoint(cp)
	if err != nil {
		return Outcome{}, false, err
	}
	runnable, err := e.compiler.Compile(spec)
	if err != nil {
		return Outcome{}, false, err
	}

	st := stateFromCheckpoint(cp)
	st.ResumeInput = input
	st.ResumeSlots = slots
	st.Pending = nil

	cfg := &graph.Config{
		Configurable: map[string]any{"thread_id": sessionID},
		ResumeFrom:   []string{cp.NodeName},
	}
	e.log.Info("flow.resume", "session", sessionID, "spec", spec.Name, "node", cp.NodeName, "form", len(slots) > 0)
	final, err := runnable.InvokeWithConfig(ctx, st, cfg)
	out, err = e.finish(ctx, spec, sessionID, final, err)
	return out, true, err
}

// Clear discards any paused flow for the session (used by /new).
func (e *Engine) Clear(ctx context.Context, sessionID string) {
	if e.store == nil {
		return
	}
	if cps, err := e.store.ListByThread(ctx, sessionID); err == nil {
		for _, cp := range cps {
			_ = e.store.Delete(ctx, cp.ID)
		}
	}
}

// finish interprets the result of an Invoke: a Pending interrupt (set by a node
// or surfaced as a GraphInterrupt) is persisted as a checkpoint; a clean finish
// clears the checkpoint.
func (e *Engine) finish(ctx context.Context, spec Spec, sessionID string, st State, err error) (Outcome, error) {
	var gi *graph.GraphInterrupt
	if errors.As(err, &gi) {
		st = coerceState(gi.State)
		if st.Pending == nil {
			st.Pending = &Interrupt{Kind: KindAsk, Node: gi.Node, Prompt: st.Reply}
		}
	} else if err != nil {
		e.log.Error("flow.error", "session", sessionID, "spec", spec.Name, "err", err)
		return Outcome{}, err
	}

	if st.Pending != nil {
		e.saveInterrupt(ctx, spec, sessionID, st.Pending.Node, st)
		e.log.Info("flow.interrupt", "session", sessionID, "spec", spec.Name, "kind", st.Pending.Kind, "node", st.Pending.Node)
		return Outcome{Reply: st.Reply, Pending: st.Pending, Status: "awaiting"}, nil
	}
	e.Clear(ctx, sessionID)
	e.log.Info("flow.done", "session", sessionID, "spec", spec.Name, "status", st.Status)
	return Outcome{Reply: st.Reply, Status: st.Status}, nil
}

// saveInterrupt persists the paused state and its originating spec under the
// session's thread id.
func (e *Engine) saveInterrupt(ctx context.Context, spec Spec, sessionID, node string, st State) {
	if e.store == nil {
		return
	}
	version := 1
	if existing, err := e.store.ListByThread(ctx, sessionID); err == nil && len(existing) > 0 {
		version = existing[len(existing)-1].Version + 1
	}
	specJSON, _ := json.Marshal(spec)
	_ = e.store.Save(ctx, &store.Checkpoint{
		ID:        "flow_" + uuid.NewString(),
		NodeName:  node,
		State:     st,
		Timestamp: time.Now(),
		Version:   version,
		Metadata: map[string]any{
			"thread_id": sessionID,
			"spec":      string(specJSON),
		},
	})
}

// --- checkpoint (de)serialization helpers -----------------------------------

func specFromCheckpoint(cp *store.Checkpoint) (Spec, error) {
	raw, _ := cp.Metadata["spec"].(string)
	if raw == "" {
		return Spec{}, fmt.Errorf("flow: checkpoint missing spec metadata")
	}
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return Spec{}, err
	}
	return spec, nil
}

func stateFromCheckpoint(cp *store.Checkpoint) State { return coerceState(cp.State) }

// coerceState normalizes the langgraph state (which is `any`, and becomes a
// map[string]any after a JSON round-trip through the store) into a typed State.
func coerceState(v any) State {
	switch s := v.(type) {
	case State:
		return s
	case *State:
		return *s
	default:
		var st State
		raw, err := json.Marshal(v)
		if err == nil {
			_ = json.Unmarshal(raw, &st)
		}
		return st
	}
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
