package security

import "context"

// PermissionGuard checks whether a user may use a tool or workflow, based on
// required roles. Tools the user lacks permission for are hidden from the LLM
// (filtered in Registry.ToLLMTools); the guard is the defense-in-depth check
// performed again before execution.
type PermissionGuard struct {
	store RoleStore
}

// NewPermissionGuard creates a guard backed by the given role store.
func NewPermissionGuard(store RoleStore) *PermissionGuard {
	return &PermissionGuard{store: store}
}

// UserRoles resolves a user's roles, returning nil on error.
func (g *PermissionGuard) UserRoles(ctx context.Context, userID string) []string {
	if g == nil || g.store == nil {
		return nil
	}
	u, err := g.store.GetUser(ctx, userID)
	if err != nil || u == nil {
		return nil
	}
	return u.Roles
}

// Allow reports whether a holder of `have` roles satisfies `required`. Empty
// `required` means the target is unrestricted.
func (g *PermissionGuard) Allow(required, have []string) bool {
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

// Check resolves the user's roles and reports whether they satisfy `required`.
func (g *PermissionGuard) Check(ctx context.Context, userID string, required []string) bool {
	return g.Allow(required, g.UserRoles(ctx, userID))
}
