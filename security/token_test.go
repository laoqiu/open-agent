package security_test

import (
	"testing"
	"time"

	"github.com/laoqiu/open-agent/security"
)

func TestCapabilityTokenRoundTrip(t *testing.T) {
	secret := "round-trip-secret"
	issuer := security.NewCapabilityTokenIssuer(secret, time.Hour)
	verifier := security.NewJWTVerifier(secret)

	token, err := issuer.Issue("user-42")
	if err != nil {
		t.Fatal(err)
	}
	userID, err := verifier.VerifyCapabilityToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if userID != "user-42" {
		t.Fatalf("got %q, want user-42", userID)
	}
}

func TestCapabilityTokenWrongSecret(t *testing.T) {
	issuer := security.NewCapabilityTokenIssuer("secret-a", time.Hour)
	verifier := security.NewJWTVerifier("secret-b")
	token, _ := issuer.Issue("user-1")
	if _, err := verifier.VerifyCapabilityToken(token); err == nil {
		t.Fatal("expected verification failure")
	}
}
