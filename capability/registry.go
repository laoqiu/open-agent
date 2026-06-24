package capability

import (
	"fmt"
	"sort"
	"sync"
)

// Registry holds the capabilities available to the agent. In the MVP it is a
// flat global registry; per-user/private capabilities (toolkit connections) are
// a later addition.
type Registry struct {
	mu   sync.RWMutex
	caps map[string]Capability
}

// NewRegistry creates an empty capability registry.
func NewRegistry() *Registry {
	return &Registry{caps: make(map[string]Capability)}
}

// Register adds a capability.
func (r *Registry) Register(c Capability) error {
	meta := c.Meta()
	if meta.Name == "" {
		return fmt.Errorf("capability: name must not be empty")
	}
	r.mu.Lock()
	r.caps[meta.Name] = c
	r.mu.Unlock()
	return nil
}

// Get returns a capability by name.
func (r *Registry) Get(name string) (Capability, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.caps[name]
	return c, ok
}

// Visible returns the metadata of every capability the given roles may use,
// sorted by name for deterministic planner prompts.
func (r *Registry) Visible(roles []string) []Meta {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Meta
	for _, c := range r.caps {
		meta := c.Meta()
		if !hasRole(meta.RequiredRoles, roles) {
			continue
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// hasRole reports whether the user holds at least one required role, or the
// capability is unrestricted.
func hasRole(required, have []string) bool {
	if len(required) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(have))
	for _, r := range have {
		set[r] = struct{}{}
	}
	for _, r := range required {
		if _, ok := set[r]; ok {
			return true
		}
	}
	return false
}
