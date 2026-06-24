// Package planner turns a user message into a concrete plan: respond directly,
// invoke a capability, or trigger a workflow. The plan is the input to the flow
// engine, which compiles it into a runtime graph. The planner is a single,
// independent LLM call (per the V2.0 "Capability Planner" direction) and also
// implements flow.Extractor for slot-filling on resume.
package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/flow"
	"github.com/laoqiu/open-agent/llm"
)

// Action kinds a plan may take.
const (
	ActionRespond    = "respond"
	ActionCapability = "capability"
	ActionWorkflow   = "workflow"
)

// Plan is the planner's structured decision for one user turn.
type Plan struct {
	Action string         `json:"action"`
	Reply  string         `json:"reply,omitempty"` // for ActionRespond
	Name   string         `json:"name,omitempty"`  // capability/workflow name
	Args   map[string]any `json:"args,omitempty"`  // extracted arguments
}

// Input carries everything the planner needs to decide. History and the current
// Message are kept separate (and Memory facts go into the system prompt) so the
// model is not handed one undifferentiated blob.
type Input struct {
	Message      string        // current user message
	History      []llm.Message // prior conversation turns, chronological (may be empty)
	Memory       []string      // long-term facts about the user (may be empty)
	Capabilities []capability.Meta
	Workflows    []flow.WorkflowMeta
}

// Planner is an LLM-backed planner / slot extractor.
type Planner struct {
	llm llm.Client
}

// New creates a Planner over an LLM client.
func New(c llm.Client) *Planner { return &Planner{llm: c} }

// Plan asks the LLM to choose an action for the user's message. The role, tool
// catalog and output contract go in the system prompt; prior turns are passed as
// real conversation messages; the current message is the user prompt.
func (p *Planner) Plan(ctx context.Context, in Input) (Plan, error) {
	raw, err := p.llm.Generate(ctx, llm.GenerateRequest{
		System:  buildPlanSystem(in),
		History: in.History,
		Prompt:  in.Message,
	})
	if err != nil {
		return Plan{}, err
	}
	var plan Plan
	if err := json.Unmarshal([]byte(extractJSON(raw)), &plan); err != nil {
		// Fallback: treat an unparseable answer as a direct reply.
		return Plan{Action: ActionRespond, Reply: strings.TrimSpace(raw)}, nil
	}
	if plan.Action == "" {
		plan.Action = ActionRespond
	}
	return plan, nil
}

// Extract implements flow.Extractor: it maps a free-text reply to values for the
// requested parameters, returning only those it can confidently fill.
func (p *Planner) Extract(ctx context.Context, params []capability.ParamSpec, reply string, known map[string]any) (map[string]any, error) {
	raw, err := p.llm.Generate(ctx, llm.GenerateRequest{
		System: buildExtractSystem(params, known),
		Prompt: reply,
	})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(extractJSON(raw)), &out); err != nil {
		return map[string]any{}, nil
	}
	return out, nil
}

// buildPlanSystem renders the planner's system prompt: role, the available tool
// catalog, any known facts about the user, and the output contract. The recent
// conversation and the current user message are NOT inlined here — they are sent
// as real conversation turns / the user prompt.
func buildPlanSystem(in Input) string {
	var sb strings.Builder
	sb.WriteString("你是企业智能助手的规划器。根据用户消息（结合最近对话上下文），从下列能力/工作流中选择最合适的一个来满足需求；")
	sb.WriteString("如果不需要调用任何能力（例如闲聊、询问、信息不足以判断意图），则直接回复。\n\n")

	if len(in.Capabilities) > 0 {
		sb.WriteString("## 可用能力（capability）\n")
		for _, c := range in.Capabilities {
			fmt.Fprintf(&sb, "- %s：%s\n", c.Name, c.Description)
			for _, prm := range c.Params {
				req := ""
				if prm.Required {
					req = "（必填）"
				}
				fmt.Fprintf(&sb, "    - %s%s：%s\n", prm.Name, req, prm.Description)
			}
		}
		sb.WriteString("\n")
	}
	if len(in.Workflows) > 0 {
		sb.WriteString("## 可用工作流（workflow）\n")
		for _, w := range in.Workflows {
			fmt.Fprintf(&sb, "- %s：%s\n", w.Name, w.Description)
		}
		sb.WriteString("\n")
	}
	if len(in.Memory) > 0 {
		sb.WriteString("## 关于该用户的已知信息\n")
		for _, m := range in.Memory {
			fmt.Fprintf(&sb, "- %s\n", m)
		}
		sb.WriteString("\n")
	}

	sb.WriteString("## 输出要求\n")
	sb.WriteString("只输出一个 JSON 对象，不要任何解释或代码块标记。字段：\n")
	sb.WriteString(`- action: "capability" | "workflow" | "respond"` + "\n")
	sb.WriteString(`- name: 当 action 为 capability/workflow 时，对应的名称` + "\n")
	sb.WriteString(`- args: 从用户消息中能提取到的参数键值对（提取不到就省略，不要编造）` + "\n")
	sb.WriteString(`- reply: 当 action 为 respond 时，直接回复用户的话` + "\n")
	sb.WriteString("\n示例：{\"action\":\"capability\",\"name\":\"leave.create\",\"args\":{\"reason\":\"回老家\"}}\n")
	return sb.String()
}

// buildExtractSystem renders the slot-extractor's system prompt: the fields to
// extract and any already-known values. The user's reply is sent as the user
// prompt, not inlined here.
func buildExtractSystem(params []capability.ParamSpec, known map[string]any) string {
	var sb strings.Builder
	sb.WriteString("从用户的回复中提取下列字段的值。只提取明确出现的内容，不要编造；提取不到的字段直接省略。\n\n")
	sb.WriteString("## 需要提取的字段\n")
	for _, p := range params {
		fmt.Fprintf(&sb, "- %s：%s\n", p.Name, p.Description)
	}
	if len(known) > 0 {
		b, _ := json.Marshal(known)
		fmt.Fprintf(&sb, "\n## 已知信息（供参考，无需重复提取）\n%s\n", string(b))
	}
	sb.WriteString("\n只输出一个 JSON 对象（字段名为上述键），不要任何解释或代码块标记。\n")
	return sb.String()
}

// extractJSON pulls the first {...} object out of an LLM answer, tolerating code
// fences or surrounding prose.
func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}
