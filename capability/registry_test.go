package capability_test

import (
	"context"
	"testing"

	"github.com/laoqiu/open-agent/capability"
)

type stubCap struct{ meta capability.Meta }

func (s stubCap) Meta() capability.Meta { return s.meta }
func (s stubCap) Execute(ctx context.Context, _ map[string]any) (capability.Result, error) {
	return capability.Result{}, nil
}

func TestRegistryOwnerIsolation(t *testing.T) {
	reg := capability.NewRegistry()
	if err := reg.Register(stubCap{meta: capability.Meta{Name: "global.tool"}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(stubCap{meta: capability.Meta{Name: "alice.pc", OwnerID: "alice"}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(stubCap{meta: capability.Meta{Name: "bob.pc", OwnerID: "bob"}}); err != nil {
		t.Fatal(err)
	}

	alice := reg.Visible("alice", nil)
	if len(alice) != 2 {
		t.Fatalf("alice visible=%d, want 2", len(alice))
	}

	bob := reg.Visible("bob", nil)
	if len(bob) != 2 {
		t.Fatalf("bob visible=%d, want 2", len(bob))
	}

	if len(reg.Visible("carol", nil)) != 1 {
		t.Fatal("carol should only see global capability")
	}
}

func TestRegistrySameNameDifferentOwners(t *testing.T) {
	reg := capability.NewRegistry()
	name := "pc.file.read"
	if err := reg.Register(stubCap{meta: capability.Meta{Name: name, OwnerID: "alice"}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(stubCap{meta: capability.Meta{Name: name, OwnerID: "bob"}}); err != nil {
		t.Fatal(err)
	}

	aliceCap, ok := reg.GetForUser(name, "alice")
	if !ok || aliceCap.Meta().OwnerID != "alice" {
		t.Fatal("alice should resolve her private capability")
	}
	bobCap, ok := reg.GetForUser(name, "bob")
	if !ok || bobCap.Meta().OwnerID != "bob" {
		t.Fatal("bob should resolve his private capability")
	}
	if aliceCap.Meta().OwnerID != "alice" {
		t.Fatal("alice should resolve her private capability")
	}
	if bobCap.Meta().OwnerID != "bob" {
		t.Fatal("bob should resolve his private capability")
	}
}

func TestRegistryPrivateShadowsGlobal(t *testing.T) {
	reg := capability.NewRegistry()
	name := "pc.file.read"
	if err := reg.Register(stubCap{meta: capability.Meta{Name: name}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(stubCap{meta: capability.Meta{Name: name, OwnerID: "alice"}}); err != nil {
		t.Fatal(err)
	}

	cap, ok := reg.GetForUser(name, "alice")
	if !ok || cap.Meta().OwnerID != "alice" {
		t.Fatal("alice should prefer her private registration")
	}
	cap, ok = reg.GetForUser(name, "bob")
	if !ok || cap.Meta().OwnerID != "" {
		t.Fatal("bob should fall back to global capability")
	}
}
