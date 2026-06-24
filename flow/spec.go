package flow

// NodeKind enumerates the declarative node types a Spec may contain. The set is
// deliberately small and serializable so that a Planner — or a future visual
// workflow designer — can emit Specs as plain data.
type NodeKind string

const (
	// KindNodeRespond emits a fixed text reply and ends the flow.
	KindNodeRespond NodeKind = "respond"
	// KindNodeCollect ensures the listed slots are present, asking the user
	// (ask interrupt) for any that are missing.
	KindNodeCollect NodeKind = "collect"
	// KindNodeConfirm pauses for a confirm | cancel decision before executing.
	KindNodeConfirm NodeKind = "confirm"
	// KindNodeCapability executes a capability using the collected slots.
	KindNodeCapability NodeKind = "capability"
)

// NodeSpec is one declarative node in a Spec.
type NodeSpec struct {
	ID   string   `json:"id"`
	Kind NodeKind `json:"kind"`

	// Capability is the capability name for collect/confirm/capability nodes
	// (collect/confirm use it to look up parameter descriptions and risk).
	Capability string `json:"capability,omitempty"`

	// Slots are the slot names a collect node must ensure are present.
	Slots []string `json:"slots,omitempty"`

	// Text is the reply for a respond node.
	Text string `json:"text,omitempty"`

	// Prompt overrides the auto-generated prompt for collect/confirm.
	Prompt string `json:"prompt,omitempty"`

	// Next is the default successor node id (or flow.END).
	Next string `json:"next,omitempty"`

	// OnYes / OnNo are the branch targets for a confirm node:
	// OnYes when the user confirms, OnNo when they cancel.
	OnYes string `json:"on_yes,omitempty"`
	OnNo  string `json:"on_no,omitempty"`
}

// Spec is a runtime-compiled graph definition. It is the single representation
// shared by the Planner (dynamic graphs) and static workflows, and is fully
// serializable for persistence / UI authoring.
type Spec struct {
	Name  string     `json:"name"`
	Entry string     `json:"entry"`
	Nodes []NodeSpec `json:"nodes"`
}

// node returns the node with the given id.
func (s Spec) node(id string) (NodeSpec, bool) {
	for _, n := range s.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return NodeSpec{}, false
}
