package llm

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/ollama"
	"github.com/zendev-sh/goai/provider/openai"
)

// GoAIConfig configures the goai-backed client.
type GoAIConfig struct {
	Provider string // currently only "anthropic"
	Model    string
	APIKey   string
	BaseURL  string
}

// goaiClient implements Client on top of github.com/zendev-sh/goai.
type goaiClient struct {
	model provider.LanguageModel
}

// NewGoAIClient builds a Client backed by goai. Only the Anthropic provider is
// wired up for now.
func NewGoAIClient(cfg GoAIConfig) (Client, error) {
	var (
		model provider.LanguageModel
	)
	switch cfg.Provider {
	case "anthropic":
		opts := []anthropic.Option{}
		if cfg.APIKey != "" {
			opts = append(opts, anthropic.WithAPIKey(cfg.APIKey))
		}
		if cfg.BaseURL != "" {
			opts = append(opts, anthropic.WithBaseURL(cfg.BaseURL))
		}
		model = anthropic.Chat(cfg.Model, opts...)
	case "openai":
		opts := []openai.Option{}
		if cfg.APIKey != "" {
			opts = append(opts, openai.WithAPIKey(cfg.APIKey))
		}
		if cfg.BaseURL != "" {
			opts = append(opts, openai.WithBaseURL(cfg.BaseURL))
		}
		model = openai.Chat(cfg.Model, opts...)
	case "ollama":
		opts := []ollama.Option{}
		if cfg.BaseURL != "" {
			opts = append(opts, ollama.WithBaseURL(cfg.BaseURL))
		}
		model = ollama.Chat(cfg.Model, opts...)
	}
	return &goaiClient{model}, nil
}

// ChatWithTools performs a single model turn. It runs over goai's streaming
// pipeline (which surfaces tool calls just like the non-streaming path) and
// drains the text stream before returning the accumulated result. WithMaxSteps(1)
// keeps goai from executing the tools, leaving the Agent Core in control of the
// ReAct loop. Use ChatStream when you want the text deltas in real time.
func (c *goaiClient) ChatWithTools(ctx context.Context, system string, msgs []Message, tools []Tool) (ChatResult, error) {
	deltas, result, err := c.ChatStream(ctx, system, msgs, tools)
	if err != nil {
		return ChatResult{}, err
	}
	for range deltas { // drain text deltas; we only need the final result here
	}
	return result()
}

// ChatStream performs a single streaming model turn that may request tools. Text
// deltas arrive on the returned channel as they are generated; once the channel
// closes, call result() to obtain the final ChatResult (text + tool calls + stop
// reason). The tools are surfaced but NOT executed (WithMaxSteps(1)).
//
// The caller MUST either drain the returned channel or cancel ctx; discarding it
// without consuming leaks a goroutine.
func (c *goaiClient) ChatStream(ctx context.Context, system string, msgs []Message, tools []Tool) (<-chan string, func() (ChatResult, error), error) {
	opts := []goai.Option{
		goai.WithMessages(toProviderMessages(msgs)...),
		goai.WithMaxSteps(1),
	}
	if system != "" {
		opts = append(opts, goai.WithSystem(system))
	}
	if len(tools) > 0 {
		opts = append(opts, goai.WithTools(toGoAITools(tools)...))
	}

	stream, err := goai.StreamText(ctx, c.model, opts...)
	if err != nil {
		return nil, nil, err
	}

	result := func() (ChatResult, error) {
		res := stream.Result() // blocks until the stream is fully consumed
		if serr := stream.Err(); serr != nil {
			return ChatResult{}, serr
		}
		return buildChatResult(res), nil
	}
	return stream.TextStream(), result, nil
}

// buildChatResult maps a goai TextResult into the SDK's ChatResult.
func buildChatResult(res *goai.TextResult) ChatResult {
	out := ChatResult{Text: res.Text}
	for _, tc := range res.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Name, Input: tc.Input})
	}
	if len(out.ToolCalls) > 0 || res.FinishReason == provider.FinishToolCalls {
		out.StopReason = StopToolUse
	} else {
		out.StopReason = StopEndTurn
	}
	return out
}

// Generate is a single-shot completion with no tools over a structured prompt.
// The system instruction, prior turns and current message are passed as distinct
// parameters. The current message is appended AFTER the history (goai.WithPrompt
// would prepend it, breaking chronological order), so the model sees: system,
// then history, then the new user message.
func (c *goaiClient) Generate(ctx context.Context, req GenerateRequest) (string, error) {
	msgs := toProviderMessages(req.History)
	if req.Prompt != "" {
		msgs = append(msgs, goai.UserMessage(req.Prompt))
	}
	opts := []goai.Option{goai.WithMessages(msgs...)}
	if req.System != "" {
		opts = append(opts, goai.WithSystem(req.System))
	}
	res, err := goai.GenerateText(ctx, c.model, opts...)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// noopExecute is attached to tool definitions handed to goai. With
// WithMaxSteps(1) it is never invoked, but goai.Tool requires a non-nil Execute.
func noopExecute(ctx context.Context, input json.RawMessage) (string, error) {
	return "", fmt.Errorf("tool execution is driven by the agent core, not goai")
}

func toGoAITools(tools []Tool) []goai.Tool {
	out := make([]goai.Tool, 0, len(tools))
	for _, t := range tools {
		out = append(out, goai.Tool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
			Execute:     noopExecute,
		})
	}
	return out
}

func toProviderMessages(msgs []Message) []provider.Message {
	out := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case RoleUser:
			out = append(out, goai.UserMessage(m.Content))
		case RoleTool:
			out = append(out, goai.ToolMessage(m.ToolCallID, m.ToolName, m.Content))
		case RoleAssistant:
			if len(m.ToolCalls) == 0 {
				out = append(out, goai.AssistantMessage(m.Content))
				continue
			}
			parts := make([]provider.Part, 0, len(m.ToolCalls)+1)
			if m.Content != "" {
				parts = append(parts, provider.Part{Type: provider.PartText, Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				parts = append(parts, provider.Part{
					Type:       provider.PartToolCall,
					ToolCallID: tc.ID,
					ToolName:   tc.Name,
					ToolInput:  tc.Input,
				})
			}
			out = append(out, provider.Message{Role: provider.RoleAssistant, Content: parts})
		}
	}
	return out
}
