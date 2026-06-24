package builtin

import (
	"context"
	"fmt"
	"log"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/flow"
)

// ExpenseSubmit records a reimbursement. The confirm gate is expressed in the
// expense_approval workflow Spec (an explicit confirm node), not on the
// capability itself — demonstrating that a "workflow" is just a declarative Spec
// running on the same engine.
type ExpenseSubmit struct {
	SubmitFunc func(ctx context.Context, userID string, amount float64, reason string) error
}

func (c *ExpenseSubmit) Meta() capability.Meta {
	return capability.Meta{
		Name:        "expense.submit",
		Description: "提交一笔报销。需要报销金额，可选填申请人和事由。",
		Params: []capability.ParamSpec{
			{Name: "amount", Description: "报销金额（数字）", Type: "number", Required: true},
			{Name: "applicant", Description: "申请人", Type: "string"},
			{Name: "reason", Description: "报销事由", Type: "string"},
		},
	}
}

func (c *ExpenseSubmit) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	amount := toFloat(params["amount"])
	reason, _ := params["reason"].(string)
	userID, _ := params["__user_id"].(string)
	if amount <= 0 {
		return capability.Result{IsError: true, ErrorMsg: "报销金额无效"}, nil
	}
	if c.SubmitFunc != nil {
		if err := c.SubmitFunc(ctx, userID, amount, reason); err != nil {
			return capability.Result{IsError: true, ErrorMsg: err.Error()}, nil
		}
	} else {
		log.Printf("[expense.submit] (demo) user=%s amount=%.2f reason=%s", userID, amount, reason)
	}
	return capability.Result{Data: fmt.Sprintf("报销已通过并提交：金额 %.2f 元。", amount)}, nil
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json_Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}

// json_Number aliases json.Number without importing it at call sites.
type json_Number interface{ Float64() (float64, error) }

// ExpenseApprovalWorkflow returns the declarative Spec (and metadata) for the
// expense approval workflow:
//
//	collect(amount) -> confirm -> expense.submit -> END
//
// This is the static-workflow-as-Spec demonstration: same engine, same
// interrupt machinery as dynamic capability plans, and the Spec is fully
// serializable for a future UI workflow designer.
func ExpenseApprovalWorkflow() (flow.WorkflowMeta, flow.Spec) {
	meta := flow.WorkflowMeta{
		Name:        "expense_approval",
		Description: "发起一笔需要确认的报销流程。当用户要求提交/发起报销时使用，需要报销金额。",
	}
	spec := flow.Spec{
		Name:  "expense_approval",
		Entry: "collect",
		Nodes: []flow.NodeSpec{
			{ID: "collect", Kind: flow.KindNodeCollect, Capability: "expense.submit", Slots: []string{"amount"}, Next: "confirm"},
			{ID: "confirm", Kind: flow.KindNodeConfirm, Capability: "expense.submit", Prompt: "请确认提交该报销", OnYes: "exec", OnNo: flow.END},
			{ID: "exec", Kind: flow.KindNodeCapability, Capability: "expense.submit", Next: flow.END},
		},
	}
	return meta, spec
}
