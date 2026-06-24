package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	memstore "github.com/smallnest/langgraphgo/store/memory"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/builtin"
	"github.com/laoqiu/open-agent/flow"
	"github.com/laoqiu/open-agent/llm"
	"github.com/laoqiu/open-agent/messager"
	"github.com/laoqiu/open-agent/messager/mock"
	"github.com/laoqiu/open-agent/planner"
	"github.com/laoqiu/open-agent/security"
)

// fakeLLM stands in for the real model: it parses the planner / extractor
// prompts and returns deterministic JSON so the full Core pipeline can be tested
// without network access.
type fakeLLM struct{}

func (fakeLLM) ChatWithTools(ctx context.Context, system string, msgs []llm.Message, tools []llm.Tool) (llm.ChatResult, error) {
	return llm.ChatResult{StopReason: llm.StopEndTurn}, nil
}

func (fakeLLM) Generate(ctx context.Context, req llm.GenerateRequest) (string, error) {
	switch {
	case strings.Contains(req.System, "规划器"):
		user := req.Prompt
		switch {
		case strings.Contains(user, "请假") || strings.Contains(user, "请个假"):
			return `{"action":"capability","name":"leave.create","args":{}}`, nil
		case strings.Contains(user, "报销"):
			return `{"action":"workflow","name":"expense_approval","args":{"amount":8000}}`, nil
		default:
			return `{"action":"respond","reply":"你好"}`, nil
		}
	case strings.Contains(req.System, "提取"):
		reply := req.Prompt
		out := map[string]any{}
		if strings.Contains(reply, "下周一到周三") {
			out["start_date"] = "2026-06-22"
			out["end_date"] = "2026-06-24"
		}
		if strings.Contains(reply, "回老家") {
			out["reason"] = "回老家"
		}
		b, _ := json.Marshal(out)
		return string(b), nil
	}
	return "{}", nil
}

func newTestAgent(t *testing.T) (*SDK, *mock.Messager) {
	t.Helper()
	caps := capability.NewRegistry()
	if err := caps.Register(&builtin.LeaveCreate{}); err != nil {
		t.Fatal(err)
	}
	if err := caps.Register(&builtin.ExpenseSubmit{}); err != nil {
		t.Fatal(err)
	}
	wfs := flow.NewWorkflows()
	if err := wfs.Register(builtin.ExpenseApprovalWorkflow()); err != nil {
		t.Fatal(err)
	}
	plan := planner.New(fakeLLM{})
	engine := flow.NewEngine(flow.NewCompiler(caps, plan), memstore.NewMemoryCheckpointStore())
	m := mock.New()
	m.Print = false
	sdk := &SDK{
		planner:   plan,
		engine:    engine,
		caps:      caps,
		workflows: wfs,
		sessions:  messager.NewMemorySessionStore(),
		messager:  m,
		guard:     security.NewPermissionGuard(security.NewMemoryRoleStore()),
		log:       slog.New(slog.DiscardHandler),
	}
	sdk.pool = newPool(sdk.Process, sdk.sessions, nil, 0, 0)
	m.OnMessage(sdk.Process)
	return sdk, m
}

func send(t *testing.T, m *mock.Messager, content string) string {
	t.Helper()
	err := m.Inject(context.Background(), messager.InMessage{
		SessionID: "s1", SenderID: "u1", ReceiverID: "s1",
		ReceiverType: messager.ReceiverTypeUser, Content: content, Channel: "mock",
	})
	if err != nil {
		t.Fatalf("inject %q: %v", content, err)
	}
	sent := m.Sent()
	if len(sent) == 0 {
		t.Fatalf("no reply for %q", content)
	}
	return sent[len(sent)-1]
}

// sendAction injects a structured card form submission and returns the last reply.
func sendAction(t *testing.T, m *mock.Messager, formValue map[string]any) string {
	t.Helper()
	err := m.Inject(context.Background(), messager.InMessage{
		SessionID: "s1", SenderID: "u1", ReceiverID: "s1",
		ReceiverType: messager.ReceiverTypeUser, Channel: "mock",
		Action: &messager.InboundAction{Type: "form_submit", Name: "form_collect", FormValue: formValue},
	})
	if err != nil {
		t.Fatalf("inject action: %v", err)
	}
	sent := m.Sent()
	if len(sent) == 0 {
		t.Fatal("no reply for action")
	}
	return sent[len(sent)-1]
}

// TestProcessFormResume: an ask is answered in one shot via a card form
// submission (structured slots), which fills all slots and advances to the
// destructive confirm gate.
func TestProcessFormResume(t *testing.T) {
	_, m := newTestAgent(t)
	if r := send(t, m, "帮我请个假"); !strings.Contains(r, "请提供") {
		t.Fatalf("turn1 expected slot-filling ask, got %q", r)
	}
	r := sendAction(t, m, map[string]any{
		"start_date": "2026-06-22",
		"end_date":   "2026-06-24",
		"reason":     "回老家",
	})
	if !strings.Contains(r, "/confirm") {
		t.Fatalf("expected confirm prompt after form submit, got %q", r)
	}
	if r := send(t, m, "/confirm"); !strings.Contains(r, "请假单已创建") {
		t.Fatalf("expected execution result, got %q", r)
	}
}

// sendDecision injects a confirm/cancel button click and returns the last reply.
func sendDecision(t *testing.T, m *mock.Messager, action string) string {
	t.Helper()
	err := m.Inject(context.Background(), messager.InMessage{
		SessionID: "s1", SenderID: "u1", ReceiverID: "s1",
		ReceiverType: messager.ReceiverTypeUser, Channel: "mock",
		Action: &messager.InboundAction{Type: action, Value: map[string]any{"action": action}},
	})
	if err != nil {
		t.Fatalf("inject decision: %v", err)
	}
	sent := m.Sent()
	if len(sent) == 0 {
		t.Fatal("no reply for decision")
	}
	return sent[len(sent)-1]
}

// TestProcessConfirmButton: the confirm gate is resolved by a card button click
// (structured action) rather than typing /confirm.
func TestProcessConfirmButton(t *testing.T) {
	_, m := newTestAgent(t)
	send(t, m, "帮我请个假")
	r := sendAction(t, m, map[string]any{
		"start_date": "2026-06-22", "end_date": "2026-06-24", "reason": "回老家",
	})
	if !strings.Contains(r, "确认") {
		t.Fatalf("expected confirm card, got %q", r)
	}
	if r := sendDecision(t, m, "confirm"); !strings.Contains(r, "请假单已创建") {
		t.Fatalf("expected execution after confirm button, got %q", r)
	}
}

// TestProcessScenarioA: multi-turn slot filling then destructive confirm.
func TestProcessScenarioA(t *testing.T) {
	_, m := newTestAgent(t)

	if r := send(t, m, "帮我请个假"); !strings.Contains(r, "请提供") {
		t.Fatalf("turn1 expected slot-filling ask, got %q", r)
	}
	if r := send(t, m, "下周一到周三"); !strings.Contains(r, "请提供") {
		t.Fatalf("turn2 expected another ask (reason), got %q", r)
	}
	if r := send(t, m, "回老家"); !strings.Contains(r, "/confirm") {
		t.Fatalf("turn3 expected confirm prompt, got %q", r)
	}
	if r := send(t, m, "/confirm"); !strings.Contains(r, "请假单已创建") {
		t.Fatalf("turn4 expected execution result, got %q", r)
	}
}

// TestProcessScenarioACancel: /cancel aborts the destructive op.
func TestProcessScenarioACancel(t *testing.T) {
	_, m := newTestAgent(t)
	send(t, m, "帮我请个假")
	send(t, m, "下周一到周三")
	send(t, m, "回老家")
	if r := send(t, m, "/cancel"); !strings.Contains(r, "已取消") {
		t.Fatalf("expected cancellation, got %q", r)
	}
}

// TestProcessScenarioB: workflow confirm gate closes the loop.
func TestProcessScenarioB(t *testing.T) {
	_, m := newTestAgent(t)
	if r := send(t, m, "提交一笔 8000 元的差旅报销"); !strings.Contains(r, "确认") {
		t.Fatalf("expected confirm prompt, got %q", r)
	}
	if r := send(t, m, "/confirm"); !strings.Contains(r, "报销已通过") {
		t.Fatalf("expected execution after confirm, got %q", r)
	}
}

// TestProcessScenarioBCancel: /cancel stops the workflow.
func TestProcessScenarioBCancel(t *testing.T) {
	_, m := newTestAgent(t)
	send(t, m, "提交一笔 8000 元的差旅报销")
	if r := send(t, m, "/cancel"); !strings.Contains(r, "已取消") {
		t.Fatalf("expected cancellation, got %q", r)
	}
}

// TestNotifyProactive: a server-initiated push reaches the session's recorded
// delivery target and is recorded in history.
func TestNotifyProactive(t *testing.T) {
	sdk, m := newTestAgent(t)
	send(t, m, "你好") // establishes the session + target snapshot
	if err := sdk.Notify(context.Background(), "s1", "你的报销已到账"); err != nil {
		t.Fatalf("notify: %v", err)
	}
	last := m.Sent()[len(m.Sent())-1]
	if !strings.Contains(last, "你的报销已到账") || !strings.Contains(last, "-> s1") {
		t.Fatalf("expected proactive push to s1, got %q", last)
	}
}

// TestNotifyUnknownSession: pushing to a session that was never messaged fails.
func TestNotifyUnknownSession(t *testing.T) {
	sdk, _ := newTestAgent(t)
	if err := sdk.Notify(context.Background(), "ghost", "hi"); err == nil {
		t.Fatal("expected error for unknown session")
	}
}

// TestCallbackResumesLikeReply: a system callback advances a paused flow exactly
// like a user form submission, and delivers the result proactively.
func TestCallbackResumesLikeReply(t *testing.T) {
	sdk, m := newTestAgent(t)
	send(t, m, "帮我请个假") // leaves an ask pending + target snapshot
	err := sdk.Callback(context.Background(), "s1", map[string]any{
		"start_date": "2026-06-22", "end_date": "2026-06-24", "reason": "回老家",
	})
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	last := m.Sent()[len(m.Sent())-1]
	if !strings.Contains(last, "确认") {
		t.Fatalf("expected confirm card from callback resume, got %q", last)
	}
}

// TestNewSessionClears resets a pending flow.
func TestNewSessionClears(t *testing.T) {
	sdk, m := newTestAgent(t)
	send(t, m, "帮我请个假") // leaves an ask pending
	if !sdk.engine.HasPending(context.Background(), "s1") {
		t.Fatal("expected pending flow")
	}
	send(t, m, "/new")
	if sdk.engine.HasPending(context.Background(), "s1") {
		t.Fatal("/new should clear the pending flow")
	}
}
