// Package flow is the unified graph engine. Everything the agent does for one
// turn runs as a runtime-compiled graph (a Spec): the Planner produces a Spec,
// static workflows ARE Specs, and a future UI would emit the same Specs. The
// engine executes a Spec over langgraphgo and pauses at HumanInterrupt nodes
// (ask / confirm), persisting a checkpoint keyed by sessionID so the
// flow resumes exactly where it paused on the user's next message.
package flow

// END is the terminal node marker (mirrors langgraphgo's graph.END value).
const END = "END"

// Interrupt kinds: the ways a flow pauses to wait for a human.
const (
	KindAsk     = "ask"     // reply (free text or card form) to fill missing information
	KindConfirm = "confirm" // confirm | cancel before executing an operation
)

// FieldOption is one choice for a select / multi_select input field.
type FieldOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Field is one labelled key/value rendered on a card (a collected slot, a
// summary line, or a parameter still being requested). Key is the slot's machine
// name, used as the form input name on interactive cards. InputType/Options
// describe the form widget for a requested slot (carried from the capability's
// ParamSpec).
type Field struct {
	Key       string        `json:"key,omitempty"`
	Label     string        `json:"label"`
	Value     string        `json:"value,omitempty"`
	InputType string        `json:"input_type,omitempty"`
	Options   []FieldOption `json:"options,omitempty"`
}

// Interrupt is the single, unified record of "the flow is waiting for a human".
// It is mirrored onto the user-visible session and carried inside the persisted
// checkpoint. Exactly one may be pending per session at a time.
//
// Prompt is the plain-text fallback (history archive, text-only channels). The
// structured fields (Title/Capability/Collected/Missing) let a channel render a
// richer card without re-deriving anything; they are persisted so a re-ask after
// resume renders identically.
type Interrupt struct {
	Kind   string `json:"kind"`   // KindAsk | KindConfirm
	Node   string `json:"node"`   // node id to re-enter on resume
	Prompt string `json:"prompt"` // text shown to the user (fallback)

	Title      string  `json:"title,omitempty"`      // card heading
	Capability string  `json:"capability,omitempty"` // originating capability, if any
	Collected  []Field `json:"collected,omitempty"`  // slots already filled / operation summary
	Missing    []Field `json:"missing,omitempty"`    // fields still requested (ask only)
}

// State is the uniform container threaded through every flow graph. It is JSON
// round-tripped through the checkpoint store, so all persisted fields are
// exported and tagged.
type State struct {
	SessionID string         `json:"session_id"`
	UserID    string         `json:"user_id"`
	Roles     []string       `json:"roles"`
	Slots     map[string]any `json:"slots"`   // parameters collected so far (accumulates across rounds)
	Outputs   map[string]any `json:"outputs"` // capability results
	Messages  []string       `json:"messages"`
	Status    string         `json:"status"` // running | done | error | cancelled | awaiting
	Pending   *Interrupt     `json:"pending,omitempty"`
	Reply     string         `json:"reply"` // final/most-recent text for the user

	// ResumeInput is the user's incoming message on a resume. The engine sets
	// it before re-entering the pending node; that node consumes and clears it.
	// Not persisted (the message is transient input, not flow state).
	ResumeInput string `json:"-"`

	// ResumeSlots carries structured slot values on a resume (e.g. from a card
	// form submission). When present, a collect node fills slots directly and
	// skips LLM extraction. Transient, not persisted.
	ResumeSlots map[string]any `json:"-"`

	// branch is a transient routing flag a confirm node sets for its
	// conditional edge: "yes" -> OnYes, "no" -> OnNo, "" -> pending (END).
	branch string `json:"-"`
}

// slot helpers ---------------------------------------------------------------

func (s *State) ensureSlots() {
	if s.Slots == nil {
		s.Slots = map[string]any{}
	}
}

func (s *State) ensureOutputs() {
	if s.Outputs == nil {
		s.Outputs = map[string]any{}
	}
}

func (s *State) log(msg string) { s.Messages = append(s.Messages, msg) }
