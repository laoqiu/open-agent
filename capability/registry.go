package capability

import (
	"fmt"
	"sort"
	"sync"
)

// Registry holds the capabilities available to the agent. Global capabilities
// (OwnerID == "") are keyed by name; per-user private capabilities are keyed by
// ownerID/name so multiple users may register the same logical name.
type Registry struct {
	mu   sync.RWMutex
	caps map[string]Capability
}

// NewRegistry creates an empty capability registry.
func NewRegistry() *Registry {
	return &Registry{caps: make(map[string]Capability)}
}

// registryKey is the internal map key for a capability entry.
func registryKey(meta Meta) string {
	if meta.OwnerID != "" {
		return meta.OwnerID + "/" + meta.Name
	}
	return meta.Name
}

// Register adds a capability. Private capabilities for different owners may
// share the same Meta.Name; reconnecting the same owner replaces in place.
func (r *Registry) Register(c Capability) error {
	meta := c.Meta()
	if meta.Name == "" {
		return fmt.Errorf("capability: name must not be empty")
	}
	r.mu.Lock()
	r.caps[registryKey(meta)] = c
	r.mu.Unlock()
	return nil
}

// Get returns a global (unscoped) capability by name.
func (r *Registry) Get(name string) (Capability, bool) {
	return r.GetForUser(name, "")
}

// GetForUser resolves a capability by logical name for a specific user. A user's
// private registration takes precedence over a global capability with the same name.
func (r *Registry) GetForUser(name, userID string) (Capability, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if userID != "" {
		if c, ok := r.caps[registryKey(Meta{Name: name, OwnerID: userID})]; ok {
			return c, true
		}
	}
	if c, ok := r.caps[name]; ok && c.Meta().OwnerID == "" {
		return c, true
	}
	return nil, false
}

// Visible returns the metadata of every capability userID may use (owner scope
// plus role filter), sorted by name for deterministic planner prompts.
func (r *Registry) Visible(userID string, roles []string) []Meta {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Meta
	for _, c := range r.caps {
		meta := c.Meta()
		if !meta.AccessibleBy(userID, roles) {
			continue
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// hasRequiredRole reports whether the user holds at least one required role, or
// the capability is unrestricted.
func hasRequiredRole(required, have []string) bool {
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
