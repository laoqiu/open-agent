// Package llm defines a provider-neutral LLM client interface used by the Agent
// Core. The concrete implementation (goai.go) wraps github.com/zendev-sh/goai,
// but the rest of the SDK depends only on the types declared here.
package llm

import (
	"context"
	"encoding/json"
)

// Role identifies the sender of a message in the working transcript.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Stop reasons returned by ChatWithTools.
const (
	StopEndTurn = "end_turn" // model produced a final answer
	StopToolUse = "tool_use" // model requested one or more tool calls
)

// Tool is the LLM-facing description of a callable tool: name + description +
// JSON Schema. This is what Claude's tool_use API consumes.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// ToolCall is a single tool invocation requested by the model.
type ToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// Message is one entry in the working transcript handed to the model. An
// assistant message may carry ToolCalls; a tool message carries ToolCallID,
// ToolName and the result text in Content.
type Message struct {
	Role       Role
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
	ToolName   string
}

// ChatResult is the outcome of a single model turn.
type ChatResult struct {
	Text       string
	ToolCalls  []ToolCall
	StopReason string // StopEndTurn | StopToolUse
}

// GenerateRequest is a structured single-shot completion. Keeping the system
// instruction, prior conversation turns, and the current user message as
// separate fields (instead of one concatenated blob) lets the model attend to
// each role precisely: the System carries the task/role and static context, the
// History carries chronological prior turns, and the Prompt is the current user
// message.
type GenerateRequest struct {
	System  string    // role + task instructions + static context (catalogs, facts)
	History []Message // prior conversation turns, chronological (may be empty)
	Prompt  string    // the current user message / reply
}

// Client is the provider-neutral interface the Agent Core depends on.
//
// ChatWithTools performs a SINGLE model turn: it returns the model's text and
// any requested tool calls WITHOUT executing them. The Agent Core drives the
// ReAct loop itself so it can route to tools vs workflows, enforce permissions,
// audit, and compress results between turns.
type Client interface {
	ChatWithTools(ctx context.Context, system string, msgs []Message, tools []Tool) (ChatResult, error)
	// Generate is a single-shot completion (no tools) over a structured prompt,
	// used by the planner / slot extractor and for summarization.
	Generate(ctx context.Context, req GenerateRequest) (string, error)
}

// StreamingClient is an optional capability: clients that support streaming
// implement it. Callers type-assert a Client to StreamingClient to opt in (e.g.
// to drive Messager.SendStreamMessage). It is intentionally kept out of the core
// Client interface so non-streaming implementations need not provide it.
type StreamingClient interface {
	// ChatStream performs a single streaming turn that may request tools: text
	// deltas arrive on the returned channel, and once it closes, result()
	// returns the final ChatResult (text + tool calls + stop reason). Tools are
	// surfaced but NOT executed, so the Agent Core stays in control of the ReAct
	// loop. The caller must drain the channel or cancel the context.
	ChatStream(ctx context.Context, system string, msgs []Message, tools []Tool) (deltas <-chan string, result func() (ChatResult, error), err error)
}
