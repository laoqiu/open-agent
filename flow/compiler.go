package flow

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/smallnest/langgraphgo/graph"

	"github.com/laoqiu/open-agent/capability"
)

// Compiler turns a declarative Spec into a runnable langgraphgo state graph.
// The same Compiler serves Planner-produced Specs and static workflow Specs.
type Compiler struct {
	d deps
}

// NewCompiler builds a Compiler over a capability registry and a slot extractor.
func NewCompiler(caps *capability.Registry, extractor Extractor) *Compiler {
	return &Compiler{d: deps{caps: caps, extractor: extractor, log: slog.New(slog.DiscardHandler)}}
}

// SetLogger installs a structured logger used by node functions for debug
// tracing. A nil logger is ignored (the discard logger remains).
func (c *Compiler) SetLogger(l *slog.Logger) {
	if l != nil {
		c.d.log = l
	}
}

// Compile validates and compiles a Spec into a runnable graph.
func (c *Compiler) Compile(spec Spec) (*graph.StateRunnable[State], error) {
	if spec.Entry == "" {
		return nil, fmt.Errorf("flow: spec %q has no entry node", spec.Name)
	}
	g := graph.NewStateGraph[State]()

	for _, n := range spec.Nodes {
		fn, err := c.nodeFunc(n)
		if err != nil {
			return nil, err
		}
		g.AddNode(n.ID, string(n.Kind), fn)
		c.addRouting(g, n)
	}

	g.SetEntryPoint(spec.Entry)
	return g.Compile()
}

// nodeFunc maps a NodeSpec to its executable function.
func (c *Compiler) nodeFunc(n NodeSpec) (func(context.Context, State) (State, error), error) {
	switch n.Kind {
	case KindNodeRespond:
		return c.d.respondNode(n), nil
	case KindNodeCollect:
		return c.d.collectNode(n), nil
	case KindNodeConfirm:
		return c.d.confirmNode(n), nil
	case KindNodeCapability:
		return c.d.capabilityNode(n), nil
	default:
		return nil, fmt.Errorf("flow: unknown node kind %q (node %q)", n.Kind, n.ID)
	}
}

// addRouting installs the conditional edge for a node. Routing is derived from
// the declarative NodeSpec so the graph stays data-defined:
//   - any node that left a Pending interrupt routes to END (the engine persists
//     a checkpoint and surfaces the prompt);
//   - confirm branches on the decision (OnYes / OnNo);
//   - everything else falls through to Next.
func (c *Compiler) addRouting(g *graph.StateGraph[State], n NodeSpec) {
	next := n.Next
	if next == "" {
		next = END
	}
	switch n.Kind {
	case KindNodeConfirm:
		onYes := orEnd(n.OnYes)
		onNo := orEnd(n.OnNo)
		g.AddConditionalEdge(n.ID, func(ctx context.Context, s State) string {
			if s.Pending != nil {
				return END
			}
			if s.branch == "yes" {
				return onYes
			}
			return onNo
		})
	case KindNodeCollect:
		g.AddConditionalEdge(n.ID, func(ctx context.Context, s State) string {
			if s.Pending != nil {
				return END
			}
			return next
		})
	case KindNodeCapability:
		g.AddConditionalEdge(n.ID, func(ctx context.Context, s State) string {
			if s.Status == "error" {
				return END
			}
			return next
		})
	default: // respond and any terminal node
		g.AddConditionalEdge(n.ID, func(ctx context.Context, s State) string {
			return next
		})
	}
}

func orEnd(id string) string {
	if id == "" {
		return END
	}
	return id
}
