// Package capability defines the Capability abstraction: the single unit the
// platform schedules. A Capability is the V2.0 generalization of a "tool" — it
// declares its parameters, permissions and risk profile, and knows how to
// execute. The Planner selects capabilities by name; the flow engine inserts
// human-interrupt nodes (ask/confirm) around them based on this metadata.
package capability

import "context"

// ParamOption is one choice for a select / multi_select parameter.
type ParamOption struct {
	Label string
	Value string
}

// ParamSpec describes a single capability parameter for slot-filling and for
// the planner/LLM.
type ParamSpec struct {
	Name        string
	Description string
	Type        string // data type: "string" | "number" | "boolean" (MVP subset)
	Required    bool

	// InputType is the form widget used when asking for this slot on a card.
	// Use the messager.Input* values: "" (text), "date", "time", "datetime",
	// "select", "multi_select". Empty defaults to a text input.
	InputType string
	// Options supplies the choices for select / multi_select input types.
	Options []ParamOption
}

// Meta describes a capability to the planner and the permission layer.
type Meta struct {
	Name        string
	Description string // written for the LLM/planner: include when NOT to use it
	Params      []ParamSpec
	RequiredRoles []string // empty means everyone
	// OwnerID scopes a capability to a single user. When non-empty, only that
	// user may discover (Visible) and invoke the capability — used for tunnel-
	// registered private toolkit connections. Empty means global/shared.
	OwnerID string
	// SkipConfirm omits the confirm (HumanInterrupt) gate before execution. By
	// default every capability invocation is confirmed (field echo + 确认/取消);
	// set this for frequent, low-risk operations that should run immediately.
	SkipConfirm bool
}

// RequiredParams returns the names of the required parameters.
func (m Meta) RequiredParams() []string {
	var out []string
	for _, p := range m.Params {
		if p.Required {
			out = append(out, p.Name)
		}
	}
	return out
}

// Param returns the spec for a named parameter.
func (m Meta) Param(name string) (ParamSpec, bool) {
	for _, p := range m.Params {
		if p.Name == name {
			return p, true
		}
	}
	return ParamSpec{}, false
}

// AccessibleBy reports whether userID may discover and invoke this capability.
func (m Meta) AccessibleBy(userID string, roles []string) bool {
	if m.OwnerID != "" && m.OwnerID != userID {
		return false
	}
	return hasRequiredRole(m.RequiredRoles, roles)
}

// Result is the outcome of executing a capability. Data is the human/LLM-facing
// summary fed back into the conversation.
type Result struct {
	Data     string
	IsError  bool
	ErrorMsg string
}

// Capability is implemented by every schedulable unit (embedded, gRPC plugin,
// or remote runtime — only the embedded case exists in the MVP).
type Capability interface {
	Meta() Meta
	Execute(ctx context.Context, params map[string]any) (Result, error)
}
