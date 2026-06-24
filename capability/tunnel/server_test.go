package tunnel_test

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/tunnel"
	"github.com/laoqiu/open-agent/security"
)

const testJWTSecret = "tunnel-test-secret"

type fileReadCap struct {
	meta capability.Meta
	fn   func(ctx context.Context, params map[string]any) (capability.Result, error)
}

func (c fileReadCap) Meta() capability.Meta { return c.meta }
func (c fileReadCap) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	if c.fn != nil {
		return c.fn(ctx, params)
	}
	path, _ := params["path"].(string)
	return capability.Result{Data: fmt.Sprintf("contents of %s", path)}, nil
}

func testToken(t *testing.T, userID string) string {
	t.Helper()
	issuer := security.NewCapabilityTokenIssuer(testJWTSecret, time.Hour)
	token, err := issuer.Issue(userID)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func startTestServer(t *testing.T, reg *capability.Registry) (addr string, cancel context.CancelFunc) {
	t.Helper()
	verifier := security.NewJWTVerifier(testJWTSecret)
	ts := tunnel.NewServer(reg,
		tunnel.WithAuth(verifier),
		tunnel.WithCallTimeout(2*time.Second),
		tunnel.WithLogger(slog.Default()),
	)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = ts.ServeOnListener(ctx, ln) }()
	return ln.Addr().String(), cancel
}

func TestTunnelReverseRPC(t *testing.T) {
	reg := capability.NewRegistry()
	addr, cancel := startTestServer(t, reg)
	defer cancel()

	client := tunnel.NewClient(addr, tunnel.WithToken(testToken(t, "alice")))
	if err := client.RegisterCapability(fileReadCap{
		meta: capability.Meta{
			Name:        "pc.file.read",
			Description: "Read a file from the local PC.",
			Params: []capability.ParamSpec{
				{Name: "path", Description: "file path", Type: "string", Required: true},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	clientDone := make(chan error, 1)
	go func() { clientDone <- client.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := reg.GetForUser("pc.file.read", "alice"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for tunnel registration")
		}
		time.Sleep(20 * time.Millisecond)
	}

	visible := reg.Visible("alice", nil)
	if len(visible) != 1 || visible[0].Name != "pc.file.read" {
		t.Fatalf("alice should see private cap, got %+v", visible)
	}
	if len(reg.Visible("bob", nil)) != 0 {
		t.Fatal("bob should not see alice's private capability")
	}

	cap, ok := reg.GetForUser("pc.file.read", "alice")
	if !ok {
		t.Fatal("capability not registered")
	}
	if cap.Meta().OwnerID != "alice" {
		t.Fatalf("owner=%q, want alice", cap.Meta().OwnerID)
	}
	result, err := cap.Execute(context.Background(), map[string]any{"path": "/tmp/demo.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %s", result.ErrorMsg)
	}
	if result.Data != "contents of /tmp/demo.txt" {
		t.Fatalf("got %q, want contents message", result.Data)
	}

	stop()
	select {
	case <-clientDone:
	case <-time.After(2 * time.Second):
		t.Fatal("client did not exit")
	}
}

func TestTunnelProxyTimeout(t *testing.T) {
	reg := capability.NewRegistry()
	addr, cancel := startTestServer(t, reg)
	defer cancel()

	client := tunnel.NewClient(addr, tunnel.WithToken(testToken(t, "alice")))
	if err := client.RegisterCapability(fileReadCap{
		meta: capability.Meta{Name: "slow.echo", Description: "slow"},
		fn: func(ctx context.Context, params map[string]any) (capability.Result, error) {
			<-ctx.Done()
			return capability.Result{}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = client.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := reg.GetForUser("slow.echo", "alice"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("registration timeout")
		}
		time.Sleep(20 * time.Millisecond)
	}

	cap, _ := reg.GetForUser("slow.echo", "alice")
	result, err := cap.Execute(context.Background(), map[string]any{"x": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || result.ErrorMsg != "tunnel call timed out" {
		t.Fatalf("got %+v, want timeout error", result)
	}
	stop()
}

func TestTunnelAuthRejected(t *testing.T) {
	reg := capability.NewRegistry()
	addr, cancel := startTestServer(t, reg)
	defer cancel()

	client := tunnel.NewClient(addr) // no token
	_ = client.RegisterCapability(fileReadCap{
		meta: capability.Meta{Name: "pc.file.read", Description: "x"},
	})

	err := client.Run(context.Background())
	if err == nil {
		t.Fatal("expected auth error")
	}
}

func TestTunnelInvalidToken(t *testing.T) {
	reg := capability.NewRegistry()
	addr, cancel := startTestServer(t, reg)
	defer cancel()

	client := tunnel.NewClient(addr, tunnel.WithToken("not-a-valid-jwt"))
	_ = client.RegisterCapability(fileReadCap{
		meta: capability.Meta{Name: "pc.file.read", Description: "x"},
	})

	err := client.Run(context.Background())
	if err == nil {
		t.Fatal("expected invalid token error")
	}
}

func TestTunnelSameNameDifferentUsers(t *testing.T) {
	reg := capability.NewRegistry()
	addr, cancel := startTestServer(t, reg)
	defer cancel()

	meta := capability.Meta{
		Name:        "pc.file.read",
		Description: "Read a file from the local PC.",
	}

	aliceClient := tunnel.NewClient(addr, tunnel.WithToken(testToken(t, "alice")))
	_ = aliceClient.RegisterCapability(fileReadCap{
		meta: meta,
		fn: func(ctx context.Context, params map[string]any) (capability.Result, error) {
			return capability.Result{Data: "alice-file"}, nil
		},
	})
	bobClient := tunnel.NewClient(addr, tunnel.WithToken(testToken(t, "bob")))
	_ = bobClient.RegisterCapability(fileReadCap{
		meta: meta,
		fn: func(ctx context.Context, params map[string]any) (capability.Result, error) {
			return capability.Result{Data: "bob-file"}, nil
		},
	})

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = aliceClient.Run(ctx) }()
	go func() { _ = bobClient.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := reg.GetForUser("pc.file.read", "alice"); ok {
			if _, ok := reg.GetForUser("pc.file.read", "bob"); ok {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for registrations")
		}
		time.Sleep(20 * time.Millisecond)
	}

	aliceCap, _ := reg.GetForUser("pc.file.read", "alice")
	bobCap, _ := reg.GetForUser("pc.file.read", "bob")
	ar, _ := aliceCap.Execute(context.Background(), nil)
	br, _ := bobCap.Execute(context.Background(), nil)
	if ar.Data != "alice-file" || br.Data != "bob-file" {
		t.Fatalf("got alice=%q bob=%q", ar.Data, br.Data)
	}
	stop()
}
