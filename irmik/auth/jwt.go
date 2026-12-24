package auth

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

// Token types carried in the "typ" claim. Access and refresh tokens share one
// signing key, so the claim is what keeps one from being used as the other.
const (
	tokenTypeAccess  = "access"
	tokenTypeRefresh = "refresh"
)

// Claims are standard JWT claims plus user fields.
type Claims struct {
	UserID string   `json:"uid"`
	Email  string   `json:"email,omitempty"`
	Roles  []string `json:"roles,omitempty"`
	// Type is "access". Tokens issued before v0.4.0 have no type and are still
	// accepted as access tokens until they expire.
	Type string `json:"typ,omitempty"`
	jwt.RegisteredClaims
}

// TokenPair is returned by IssueTokenPair and Refresh.
type TokenPair struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type refreshClaims struct {
	Type string `json:"typ"`
	jwt.RegisteredClaims
}

// IssueAccessToken creates a signed JWT access token for user.
func (a *Authenticator) IssueAccessToken(user User) (string, time.Time, error) {
	if a.cfg.JWTSecret == "" {
		return "", time.Time{}, errors.New("auth: JWTSecret is required")
	}
	exp := time.Now().Add(a.cfg.AccessTTL)
	claims := Claims{
		UserID: user.ID,
		Email:  user.Email,
		Roles:  user.Roles,
		Type:   tokenTypeAccess,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   user.ID,
			Issuer:    a.cfg.JWTIssuer,
			ExpiresAt: jwt.NewNumericDate(exp),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ID:        newJTI(),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(a.cfg.JWTSecret))
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, exp, nil
}

// ParseAccessToken validates and parses a JWT access token. Refresh tokens are
// rejected, as are tokens without a user ID or an expiry.
func (a *Authenticator) ParseAccessToken(token string) (*Claims, error) {
	if a.cfg.JWTSecret == "" {
		return nil, errors.New("auth: JWTSecret is required")
	}
	claims := &Claims{}
	if err := a.parse(token, claims); err != nil {
		return nil, ErrInvalidToken
	}
	if claims.Type != "" && claims.Type != tokenTypeAccess {
		return nil, ErrInvalidToken
	}
	if claims.ID == "" || claims.UserID == "" {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

// parse verifies signature, algorithm, issuer and expiry, then fills claims.
func (a *Authenticator) parse(token string, claims jwt.Claims) error {
	parsed, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return []byte(a.cfg.JWTSecret), nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(a.cfg.JWTIssuer),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return err
	}
	if !parsed.Valid {
		return ErrInvalidToken
	}
	return nil
}

// IssueTokenPair creates a short-lived access token and a one-time refresh token.
// The refresh jti is stored in RefreshStore. The default store is process-local
// memory with TTL/GC — not a multi-replica production backend.
func (a *Authenticator) IssueTokenPair(user User) (TokenPair, error) {
	access, exp, err := a.IssueAccessToken(user)
	if err != nil {
		return TokenPair{}, err
	}
	id := newJTI()
	claims := refreshClaims{Type: tokenTypeRefresh, RegisteredClaims: jwt.RegisteredClaims{
		Subject: user.ID, Issuer: a.cfg.JWTIssuer, ID: id,
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(a.cfg.RefreshTTL)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	refresh, err := tok.SignedString([]byte(a.cfg.JWTSecret))
	if err != nil {
		return TokenPair{}, err
	}
	if err := a.store.Put(id, user.ID, time.Now().Add(a.cfg.RefreshTTL)); err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresAt: exp}, nil
}

// Refresh rotates a refresh token. The old token is invalid after one use.
func (a *Authenticator) Refresh(token string, user User) (TokenPair, error) {
	claims, err := a.parseRefresh(token)
	if err != nil {
		return TokenPair{}, ErrInvalidToken
	}
	userID, ok := a.store.Consume(claims.ID)
	if !ok || userID != claims.Subject || user.ID != claims.Subject {
		return TokenPair{}, ErrInvalidToken
	}
	// Stores that scope revocation to earlier tokens have already rejected a
	// revoked token in Consume. For other stores keep the coarse check, which
	// blocks the user until the store's revocation window ends.
	if sr, scoped := a.store.(ScopedRevoker); (!scoped || !sr.ScopedRevocation()) && a.store.Revoked(claims.Subject) {
		return TokenPair{}, ErrInvalidToken
	}
	return a.IssueTokenPair(user)
}

// RevokeUser invalidates the user's outstanding refresh tokens. With a store
// that implements ScopedRevoker (the default one does), tokens from a later
// login keep working.
func (a *Authenticator) RevokeUser(userID string) {
	a.store.RevokeUser(userID)
}

func (a *Authenticator) parseRefresh(token string) (*refreshClaims, error) {
	claims := &refreshClaims{}
	if err := a.parse(token, claims); err != nil {
		return nil, ErrInvalidToken
	}
	if claims.Type != tokenTypeRefresh || claims.ID == "" || claims.Subject == "" {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

// newJTI returns a random token ID with at least 128 bits of entropy.
func newJTI() string { return rand.Text() }

// MiddlewareJWT extracts Bearer tokens, validates them, and injects User into context.
// Requests without a Bearer token pass through anonymously.
func (a *Authenticator) MiddlewareJWT() gin.HandlerFunc {
	return a.jwtMiddleware(false)
}

// RequireJWT requires a valid Bearer JWT (injects User).
func (a *Authenticator) RequireJWT() gin.HandlerFunc {
	return a.jwtMiddleware(true)
}

func (a *Authenticator) jwtMiddleware(required bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			if required {
				unauthorizedJWT(c)
				return
			}
			c.Next()
			return
		}
		claims, err := a.ParseAccessToken(raw)
		if err != nil {
			unauthorizedJWT(c)
			return
		}
		SetUser(c, User{
			ID:    claims.UserID,
			Email: claims.Email,
			Roles: claims.Roles,
		})
		c.Next()
	}
}

func unauthorizedJWT(c *gin.Context) {
	c.Header("WWW-Authenticate", "Bearer")
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
}

// bearerToken returns the credentials of a "Bearer" Authorization header.
func bearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "bearer") {
		return "", false
	}
	return strings.TrimSpace(token), true
}
