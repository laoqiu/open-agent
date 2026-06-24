// Package security provides JWT verification, role storage, and the permission
// guard. This is a stub-level implementation: interfaces and a minimal
// in-memory role store, to be hardened later.
package security

import (
	"context"
	"sync"
)

// User holds the identity and roles used for permission checks.
type User struct {
	ID    string
	Roles []string
}

// RoleStore resolves a user's roles. Implementations back onto an enterprise
// directory; the default is in-memory.
type RoleStore interface {
	GetUser(ctx context.Context, userID string) (*User, error)
}

// MemoryRoleStore is an in-memory RoleStore. Users not explicitly configured
// receive DefaultRoles, which keeps local development frictionless.
type MemoryRoleStore struct {
	mu           sync.RWMutex
	users        map[string]*User
	DefaultRoles []string
}

// NewMemoryRoleStore creates an in-memory role store. defaultRoles are granted
// to any user that has not been explicitly registered.
func NewMemoryRoleStore(defaultRoles ...string) *MemoryRoleStore {
	return &MemoryRoleStore{users: make(map[string]*User), DefaultRoles: defaultRoles}
}

// SetUser registers or updates a user's roles.
func (s *MemoryRoleStore) SetUser(userID string, roles ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[userID] = &User{ID: userID, Roles: roles}
}

func (s *MemoryRoleStore) GetUser(ctx context.Context, userID string) (*User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if u, ok := s.users[userID]; ok {
		return u, nil
	}
	return &User{ID: userID, Roles: s.DefaultRoles}, nil
}
