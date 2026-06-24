package builtin_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/laoqiu/open-agent/capability/builtin"
	"github.com/laoqiu/open-agent/security"
)

func TestTunnelTokenCreate(t *testing.T) {
	issuer := security.NewCapabilityTokenIssuer("test-secret", time.Hour)
	cap := &builtin.TunnelTokenCreate{Issuer: issuer}

	result, err := cap.Execute(context.Background(), map[string]any{"__user_id": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.ErrorMsg)
	}
	if !strings.Contains(result.Data, "隧道鉴权 Token 已生成") {
		t.Fatalf("unexpected data: %s", result.Data)
	}

	verifier := security.NewJWTVerifier("test-secret")
	// Extract token from the formatted message (last block before usage hint).
	parts := strings.Split(result.Data, "\n\n")
	if len(parts) < 2 {
		t.Fatal("expected token in response")
	}
	token := parts[1]
	userID, err := verifier.VerifyCapabilityToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if userID != "alice" {
		t.Fatalf("token sub=%q, want alice", userID)
	}
}

func TestTunnelTokenCreateNoUser(t *testing.T) {
	cap := &builtin.TunnelTokenCreate{Issuer: security.NewCapabilityTokenIssuer("s", time.Hour)}
	result, err := cap.Execute(context.Background(), map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("expected error for missing user")
	}
}

func TestTunnelTokenCreateNoIssuer(t *testing.T) {
	cap := &builtin.TunnelTokenCreate{}
	result, err := cap.Execute(context.Background(), map[string]any{"__user_id": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(result.ErrorMsg, "JWTSecret") {
		t.Fatalf("got %+v", result)
	}
}
