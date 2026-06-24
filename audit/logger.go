// Package audit records every tool call, workflow trigger, permission decision
// and HIL resume for traceability. This is a stub-level implementation: the
// interface plus a JSON Lines file logger.
package audit

import (
	"context"
	"time"
)

// Event types.
const (
	TypeToolCall         = "tool_call"
	TypeWorkflowTrigger  = "workflow_trigger"
	TypePermissionDenied = "permission_denied"
	TypeHILResume        = "hil_resume"
)

// AuditEvent is a single audit record.
type AuditEvent struct {
	LogID         string         `json:"log_id"`
	SessionID     string         `json:"session_id"`
	UserID        string         `json:"user_id"`
	Type          string         `json:"type"`
	TargetName    string         `json:"target_name"`
	InputParams   map[string]any `json:"input_params,omitempty"`
	ResultStatus  string         `json:"result_status"` // "success" | "failed" | "pending" | "denied"
	ResultSummary string         `json:"result_summary,omitempty"`
	LLMReasoning  string         `json:"llm_reasoning,omitempty"`
	DurationMs    int64          `json:"duration_ms"`
	Timestamp     time.Time      `json:"timestamp"`
}

// AuditFilter narrows an audit query.
type AuditFilter struct {
	UserID string
	Type   string
	Limit  int
}

// AuditLogger records and queries audit events.
type AuditLogger interface {
	Log(ctx context.Context, event AuditEvent) error
	Query(ctx context.Context, filter AuditFilter) ([]AuditEvent, error)
}

// NopLogger discards all events. Useful when auditing is disabled.
type NopLogger struct{}

func (NopLogger) Log(ctx context.Context, event AuditEvent) error { return nil }
func (NopLogger) Query(ctx context.Context, filter AuditFilter) ([]AuditEvent, error) {
	return nil, nil
}
