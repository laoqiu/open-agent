package security

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// DefaultCapabilityTokenTTL is the default lifetime for tunnel capability tokens.
const DefaultCapabilityTokenTTL = 30 * 24 * time.Hour

// capabilityTokenAudience scopes JWTs to the reverse-RPC tunnel.
const capabilityTokenAudience = "capability-tunnel"

// CapabilityTokenIssuer signs HS256 JWTs that identify a user to the tunnel server.
type CapabilityTokenIssuer struct {
	secret []byte
	ttl    time.Duration
}

// NewCapabilityTokenIssuer creates an issuer with the given HMAC secret and TTL.
// When ttl is zero, DefaultCapabilityTokenTTL is used.
func NewCapabilityTokenIssuer(secret string, ttl time.Duration) *CapabilityTokenIssuer {
	if ttl == 0 {
		ttl = DefaultCapabilityTokenTTL
	}
	return &CapabilityTokenIssuer{secret: []byte(secret), ttl: ttl}
}

// Issue signs a capability tunnel token for userID (stored in the sub claim).
func (i *CapabilityTokenIssuer) Issue(userID string) (string, error) {
	if userID == "" {
		return "", fmt.Errorf("security: user id required")
	}
	if len(i.secret) == 0 {
		return "", fmt.Errorf("security: jwt secret not configured")
	}
	now := time.Now()
	claims := jwt.MapClaims{
		"sub": userID,
		"aud": capabilityTokenAudience,
		"iat": now.Unix(),
		"exp": now.Add(i.ttl).Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(i.secret)
}

// VerifyCapabilityToken parses and validates a tunnel token, returning userID.
func (v *JWTVerifier) VerifyCapabilityToken(tokenStr string) (string, error) {
	token, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return v.secret, nil
	}, jwt.WithAudience(capabilityTokenAudience))
	if err != nil {
		return "", err
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return "", fmt.Errorf("invalid token")
	}
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return "", fmt.Errorf("token missing sub claim")
	}
	return sub, nil
}
