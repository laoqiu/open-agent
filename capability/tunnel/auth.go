package tunnel

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/laoqiu/open-agent/security"
)

const authorizationMetadataKey = "authorization"

// TokenAuthenticator validates Bearer tokens from gRPC metadata.
type TokenAuthenticator interface {
	Authenticate(ctx context.Context) (userID string, err error)
}

type jwtAuthenticator struct {
	verifier *security.JWTVerifier
}

func (a jwtAuthenticator) Authenticate(ctx context.Context) (string, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return "", status.Error(codes.Unauthenticated, "missing metadata")
	}
	vals := md.Get(authorizationMetadataKey)
	if len(vals) == 0 {
		return "", status.Error(codes.Unauthenticated, "missing authorization metadata")
	}
	raw := strings.TrimSpace(vals[0])
	const prefix = "Bearer "
	if !strings.HasPrefix(raw, prefix) {
		return "", status.Error(codes.Unauthenticated, "authorization must use Bearer scheme")
	}
	token := strings.TrimSpace(strings.TrimPrefix(raw, prefix))
	if token == "" {
		return "", status.Error(codes.Unauthenticated, "empty bearer token")
	}
	userID, err := a.verifier.VerifyCapabilityToken(token)
	if err != nil {
		return "", status.Errorf(codes.Unauthenticated, "invalid token: %v", err)
	}
	return userID, nil
}

// WithAuth configures JWT verification for ConnectTunnel. When unset, connections
// are rejected — callers must supply a verifier in production.
func WithAuth(verifier *security.JWTVerifier) ServerOption {
	return func(s *TunnelServer) { s.auth = verifier }
}

// authenticateStream resolves the user id bound to a new tunnel connection.
func (s *TunnelServer) authenticateStream(ctx context.Context) (string, error) {
	if s.auth == nil {
		return "", status.Error(codes.Unauthenticated, "tunnel auth not configured")
	}
	userID, err := jwtAuthenticator{verifier: s.auth}.Authenticate(ctx)
	if err != nil {
		return "", err
	}
	if userID == "" {
		return "", status.Error(codes.Unauthenticated, "token missing user id")
	}
	return userID, nil
}

// BearerMetadata returns outgoing gRPC metadata for Authorization: Bearer <token>.
func BearerMetadata(token string) metadata.MD {
	return metadata.Pairs(authorizationMetadataKey, "Bearer "+strings.TrimSpace(token))
}
