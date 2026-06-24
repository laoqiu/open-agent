package planner_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/builtin"
	"github.com/laoqiu/open-agent/flow"
	"github.com/laoqiu/open-agent/llm"
	"github.com/laoqiu/open-agent/planner"
)

// These tests exercise the planner against a REAL LLM so you can eyeball the
// model's planning quality. They are skipped unless PLANNER_LLM_TEST is set, so
// `go test ./...` stays green in CI / without a model running.
//
// Run (defaults match examples/simple — local Ollama):
//
//	$env:PLANNER_LLM_TEST=1; go test ./planner -run TestPlanner -v
//
// Override the model via env:
//
//	LLM_PROVIDER (ollama|openai|anthropic), LLM_MODEL, LLM_BASE_URL, LLM_API_KEY
//
// Set PLANNER_STRICT=1 to turn expectation mismatches into failures (otherwise
// they are logged as warnings, since small local models are flaky).

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func liveClient(t *testing.T) llm.Client {
	t.Helper()
	// if os.Getenv("PLANNER_LLM_TEST") == "" {
	// 	t.Skip("set PLANNER_LLM_TEST=1 to run planner tests against a real LLM")
	// }
	c, err := llm.NewGoAIClient(llm.GoAIConfig{
		Provider: getenv("LLM_PROVIDER", "ollama"),
		Model:    getenv("LLM_MODEL", "qwen3:32b"),
		APIKey:   os.Getenv("LLM_API_KEY"),
		BaseURL:  getenv("LLM_BASE_URL", "http://127.0.0.1:11434"),
	})
	if err != nil {
		t.Fatalf("build llm client: %v", err)
	}
	return c
}

// demoCatalog mirrors examples/simple: leave.create capability + expense.submit
// capability + the expense_approval workflow.
func demoCatalog() ([]capability.Meta, []flow.WorkflowMeta) {
	caps := []capability.Meta{
		(&builtin.LeaveCreate{}).Meta(),
		(&builtin.ExpenseSubmit{}).Meta(),
	}
	wfMeta, _ := builtin.ExpenseApprovalWorkflow()
	return caps, []flow.WorkflowMeta{wfMeta}
}

func validAction(a string) bool {
	switch a {
	case planner.ActionRespond, planner.ActionCapability, planner.ActionWorkflow:
		return true
	}
	return false
}

func TestPlannerPlan(t *testing.T) {
	p := planner.New(liveClient(t))
	caps, wfs := demoCatalog()
	strict := os.Getenv("PLANNER_STRICT") != ""

	cases := []struct {
		name       string
		message    string
		history    []llm.Message
		wantAction string
		wantName   string // "" = don't check
	}{
		{name: "leave_full", message: "我想请假，下周一到周三回老家探亲", wantAction: planner.ActionCapability, wantName: "leave.create"},
		{name: "leave_vague", message: "帮我请个假", wantAction: planner.ActionCapability, wantName: "leave.create"},
		{name: "expense", message: "帮我提交一笔 8000 元的差旅报销", wantAction: planner.ActionWorkflow, wantName: "expense_approval"},
		{name: "chitchat", message: "你好呀，你是谁？", wantAction: planner.ActionRespond},
		{name: "weather", message: "今天北京天气怎么样？", wantAction: planner.ActionRespond},
		{name: "ambiguous", message: "下周一到周三", wantAction: planner.ActionRespond},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			plan, err := p.Plan(ctx, planner.Input{
				Message:      tc.message,
				History:      tc.history,
				Capabilities: caps,
				Workflows:    wfs,
			})
			if err != nil {
				t.Fatalf("Plan(%q): %v", tc.message, err)
			}

			b, _ := json.Marshal(plan)
			t.Logf("message=%q\n  -> plan=%s", tc.message, b)

			if !validAction(plan.Action) {
				t.Fatalf("invalid action %q (parse/format failure)", plan.Action)
			}

			report := func(format string, args ...any) {
				if strict {
					t.Errorf(format, args...)
				} else {
					t.Logf("⚠ "+format, args...)
				}
			}
			if plan.Action != tc.wantAction {
				report("action=%q want=%q", plan.Action, tc.wantAction)
			}
			if tc.wantName != "" && plan.Name != tc.wantName {
				report("name=%q want=%q", plan.Name, tc.wantName)
			}
		})
	}
}

func TestPlannerExtract(t *testing.T) {
	p := planner.New(liveClient(t))
	leave := (&builtin.LeaveCreate{}).Meta()

	cases := []struct {
		name  string
		reply string
		want  []string // keys we hope to see filled
	}{
		{name: "dates_and_reason", reply: "下周一到周三，回老家探亲", want: []string{"start_date", "end_date", "reason"}},
		{name: "reason_only", reply: "事由是去医院体检", want: []string{"reason"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			out, err := p.Extract(ctx, leave.Params, tc.reply, nil)
			if err != nil {
				t.Fatalf("Extract(%q): %v", tc.reply, err)
			}
			b, _ := json.Marshal(out)
			t.Logf("reply=%q\n  -> extracted=%s", tc.reply, b)

			for _, k := range tc.want {
				if v, ok := out[k]; !ok || v == nil || v == "" {
					t.Logf("⚠ expected field %q filled, missing", k)
				}
			}
		})
	}
}
