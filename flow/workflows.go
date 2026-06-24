package flow

import (
	"fmt"
	"sort"
	"sync"
)

// WorkflowMeta describes a named, pre-authored workflow (a static Spec). In the
// MVP these are registered in code; the same Spec format is what a future visual
// workflow designer would emit, so no engine change is needed to support UI
// authoring later.
type WorkflowMeta struct {
	Name          string
	Description   string
	RequiredRoles []string
}

// Workflows is a registry of named workflow Specs. The Planner can select a
// workflow by name just as it selects a capability; the engine runs both
// through the identical Spec pipeline.
type Workflows struct {
	mu    sync.RWMutex
	specs map[string]Spec
	metas map[string]WorkflowMeta
}

// NewWorkflows creates an empty workflow registry.
func NewWorkflows() *Workflows {
	return &Workflows{specs: make(map[string]Spec), metas: make(map[string]WorkflowMeta)}
}

// Register adds a workflow Spec with its metadata.
func (w *Workflows) Register(meta WorkflowMeta, spec Spec) error {
	if meta.Name == "" {
		return fmt.Errorf("flow: workflow name must not be empty")
	}
	if spec.Entry == "" {
		return fmt.Errorf("flow: workflow %q spec has no entry", meta.Name)
	}
	w.mu.Lock()
	w.specs[meta.Name] = spec
	w.metas[meta.Name] = meta
	w.mu.Unlock()
	return nil
}

// Get returns the Spec for a workflow name.
func (w *Workflows) Get(name string) (Spec, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	s, ok := w.specs[name]
	return s, ok
}

// Visible returns the metadata of workflows the given roles may trigger, sorted
// by name.
func (w *Workflows) Visible(roles []string) []WorkflowMeta {
	w.mu.RLock()
	defer w.mu.RUnlock()
	var out []WorkflowMeta
	for _, m := range w.metas {
		if !rolesAllow(m.RequiredRoles, roles) {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
