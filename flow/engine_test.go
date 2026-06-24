package flow

import (
	"context"
	"strings"
	"testing"

	memstore "github.com/smallnest/langgraphgo/store/memory"

	"github.com/laoqiu/open-agent/capability"
)

// fakeLeave is a capability with three required params that runs through the
// default confirm gate.
type fakeLeave struct{ executed bool }

func (c *fakeLeave) Meta() capability.Meta {
	return capability.Meta{
		Name:        "leave.create",
		Description: "submit leave",
		Params: []capability.ParamSpec{
			{Name: "start_date", Description: "开始日期", Type: "string", Required: true},
			{Name: "end_date", Description: "结束日期", Type: "string", Required: true},
			{Name: "reason", Description: "事由", Type: "string", Required: true},
		},
	}
}

func (c *fakeLeave) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	c.executed = true
	return capability.Result{Data: "请假单已创建"}, nil
}

// scriptExtractor fills missing slots from a deterministic script keyed by the
// reply text, simulating the LLM extractor.
type scriptExtractor struct{}

func (scriptExtractor) Extract(ctx context.Context, params []capability.ParamSpec, reply string, known map[string]any) (map[string]any, error) {
	out := map[string]any{}
	switch {
	case strings.Contains(reply, "下周一到周三"):
		out["start_date"] = "2026-06-22"
		out["end_date"] = "2026-06-24"
	case strings.Contains(reply, "回老家"):
		out["reason"] = "回老家"
	}
	return out, nil
}

// leaveSpec mirrors what the planner/BuildSpec produces for leave.create.
func leaveSpec() Spec {
	return Spec{
		Name:  "leave.create",
		Entry: "collect",
		Nodes: []NodeSpec{
			{ID: "collect", Kind: KindNodeCollect, Capability: "leave.create", Slots: []string{"start_date", "end_date", "reason"}, Next: "confirm"},
			{ID: "confirm", Kind: KindNodeConfirm, Capability: "leave.create", OnYes: "exec", OnNo: END},
			{ID: "exec", Kind: KindNodeCapability, Capability: "leave.create", Next: END},
		},
	}
}

func newTestEngine(t *testing.T) (*Engine, *fakeLeave) {
	t.Helper()
	reg := capability.NewRegistry()
	leave := &fakeLeave{}
	if err := reg.Register(leave); err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(NewCompiler(reg, scriptExtractor{}), memstore.NewMemoryCheckpointStore())
	return eng, leave
}

// TestScenarioA validates multi-turn slot filling + destructive confirm closing
// the loop, all via checkpoint pause/resume.
func TestScenarioA(t *testing.T) {
	eng, leave := newTestEngine(t)
	ctx := context.Background()
	sid := "s1"

	// Turn 1: "帮我请个假" -> no slots -> ask.
	out, err := eng.Start(ctx, leaveSpec(), sid, "u1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Pending == nil || out.Pending.Kind != KindAsk {
		t.Fatalf("turn1 expected ask interrupt, got %+v", out)
	}
	t.Log("Reply turn 1: ", out.Reply)

	// Turn 2: dates -> still missing reason -> ask again.
	out, found, err := eng.Resume(ctx, sid, "下周一到周三")
	if err != nil || !found {
		t.Fatalf("turn2 resume err=%v found=%v", err, found)
	}
	if out.Pending == nil || out.Pending.Kind != KindAsk {
		t.Fatalf("turn2 expected ask interrupt, got %+v", out)
	}
	t.Log("Reply turn 2", out.Reply)

	// Turn 3: reason -> slots complete -> confirm interrupt.
	out, found, err = eng.Resume(ctx, sid, "回老家")
	if err != nil || !found {
		t.Fatalf("turn3 resume err=%v found=%v", err, found)
	}
	if out.Pending == nil || out.Pending.Kind != KindConfirm {
		t.Fatalf("turn3 expected confirm interrupt, got %+v", out)
	}
	if leave.executed {
		t.Fatal("capability executed before confirmation")
	}
	t.Log("Reply turn 3", out.Reply)

	// Turn 4: /confirm -> execute -> done.
	out, found, err = eng.Resume(ctx, sid, "/confirm")
	if err != nil || !found {
		t.Fatalf("turn4 resume err=%v found=%v", err, found)
	}
	if !out.Done() {
		t.Fatalf("turn4 expected done, got pending %+v", out.Pending)
	}
	if !leave.executed {
		t.Fatal("capability not executed after confirmation")
	}
	if eng.HasPending(ctx, sid) {
		t.Fatal("checkpoint not cleared after completion")
	}
	t.Log("Reply turn 4", out.Reply)
}

// TestScenarioACancel validates /cancel aborts without executing.
func TestScenarioACancel(t *testing.T) {
	eng, leave := newTestEngine(t)
	ctx := context.Background()
	sid := "s2"

	_, err := eng.Start(ctx, leaveSpec(), sid, "u1", nil, map[string]any{
		"start_date": "2026-06-22", "end_date": "2026-06-24", "reason": "回老家",
	})
	if err != nil {
		t.Fatal(err)
	}
	// With all slots seeded, the first turn should reach the confirm interrupt.
	if !eng.HasPending(ctx, sid) {
		t.Fatal("expected confirm pending after seeded start")
	}
	out, found, err := eng.Resume(ctx, sid, "/cancel")
	if err != nil || !found {
		t.Fatalf("resume err=%v found=%v", err, found)
	}
	if !out.Done() || out.Status != "cancelled" {
		t.Fatalf("expected cancelled done, got %+v", out)
	}
	if leave.executed {
		t.Fatal("capability executed despite cancel")
	}
}
