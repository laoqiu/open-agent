// Package builtin holds example embedded capabilities.
package builtin

import (
	"context"
	"fmt"
	"log"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/messager"
)

// LeaveCreate creates a leave request. It requires three parameters and runs
// through the default confirm gate before execution, so it exercises both
// multi-turn slot filling and the confirm HumanInterrupt. SubmitFunc abstracts
// the backend; when nil it logs (demo mode).
type LeaveCreate struct {
	SubmitFunc func(ctx context.Context, userID, start, end, reason string) error
}

func (c *LeaveCreate) Meta() capability.Meta {
	return capability.Meta{
		Name:        "leave.create",
		Description: "提交一张请假单。当用户想要请假/休假时使用。需要开始日期、结束日期和请假事由。",
		Params: []capability.ParamSpec{
			{Name: "start_date", Description: "请假开始日期", Type: "string", Required: true, InputType: messager.InputDate},
			{Name: "end_date", Description: "请假结束日期", Type: "string", Required: true, InputType: messager.InputDate},
			{Name: "reason", Description: "请假事由", Type: "string", Required: true},
		},
	}
}

func (c *LeaveCreate) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	start, _ := params["start_date"].(string)
	end, _ := params["end_date"].(string)
	reason, _ := params["reason"].(string)
	if start == "" || end == "" || reason == "" {
		return capability.Result{IsError: true, ErrorMsg: "缺少必要参数：start_date / end_date / reason"}, nil
	}
	userID, _ := params["__user_id"].(string)
	if c.SubmitFunc != nil {
		if err := c.SubmitFunc(ctx, userID, start, end, reason); err != nil {
			return capability.Result{IsError: true, ErrorMsg: err.Error()}, nil
		}
	} else {
		log.Printf("[leave.create] (demo) user=%s %s~%s reason=%s", userID, start, end, reason)
	}
	return capability.Result{Data: fmt.Sprintf("请假单已创建：%s 至 %s，事由「%s」。", start, end, reason)}, nil
}
