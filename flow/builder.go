package flow

import "github.com/laoqiu/open-agent/capability"

// RespondSpec builds a one-node spec that just replies with text (used when the
// planner decides no capability is needed).
func RespondSpec(text string) Spec {
	return Spec{
		Name:  "respond",
		Entry: "say",
		Nodes: []NodeSpec{{ID: "say", Kind: KindNodeRespond, Text: text}},
	}
}

// BuildCapabilitySpec compiles a capability invocation into a runtime graph:
//
//	collect(required slots) -> [confirm] -> execute -> END
//
// The collect node is omitted when the capability has no required params. A
// confirm gate (field echo + 确认/取消) runs before execution by default; it is
// omitted only when the capability sets SkipConfirm. This is the dynamic-graph
// step the Planner emits for a single capability.
func BuildCapabilitySpec(meta capability.Meta) Spec {
	const execID = "exec"
	var nodes []NodeSpec

	confirm := !meta.SkipConfirm

	// Determine the linear order of node ids.
	var order []string
	required := meta.RequiredParams()
	if len(required) > 0 {
		order = append(order, "collect")
	}
	if confirm {
		order = append(order, "confirm")
	}
	order = append(order, execID)

	nextOf := func(i int) string {
		if i+1 < len(order) {
			return order[i+1]
		}
		return END
	}

	idx := 0
	if len(required) > 0 {
		nodes = append(nodes, NodeSpec{ID: "collect", Kind: KindNodeCollect, Capability: meta.Name, Slots: required, Next: nextOf(idx)})
		idx++
	}
	if confirm {
		nodes = append(nodes, NodeSpec{
			ID: "confirm", Kind: KindNodeConfirm, Capability: meta.Name,
			OnYes: nextOf(idx), // proceed to execute
			OnNo:  END,         // cancel aborts the flow
		})
		idx++
	}
	nodes = append(nodes, NodeSpec{ID: execID, Kind: KindNodeCapability, Capability: meta.Name, Next: END})

	return Spec{Name: meta.Name, Entry: order[0], Nodes: nodes}
}
