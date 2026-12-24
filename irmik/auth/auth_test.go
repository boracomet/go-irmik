package auth_test

import (
	"errors"
	"testing"
	"time"

	"github.com/boracomet/go-irmik/irmik/auth"
)

func TestPasswordArgon2AndBcrypt(t *testing.T) {
	hash, err := auth.HashPassword("s3cret!!", auth.PasswordOptions{Algo: auth.AlgoArgon2id})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.CheckPassword(hash, "s3cret!!"); err != nil {
		t.Fatal(err)
	}
	if err := auth.CheckPassword(hash, "wrong"); err == nil {
		t.Fatal("expected failure")
	}

	bhash, err := auth.HashPassword("s3cret!!", auth.PasswordOptions{Algo: auth.AlgoBcrypt})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.CheckPassword(bhash, "s3cret!!"); err != nil {
		t.Fatal(err)
	}
}

func TestJWTIssueParse(t *testing.T) {
	a := auth.New(auth.Config{
		JWTSecret: "test-secret-at-least-32-chars-long!!",
		JWTIssuer: "irmik-test",
		AccessTTL: time.Minute,
	})
	tok, exp, err := a.IssueAccessToken(auth.User{
		ID:    "u1",
		Email: "u@example.com",
		Roles: []string{"admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tok == "" || exp.Before(time.Now()) {
		t.Fatalf("bad token/exp")
	}
	claims, err := a.ParseAccessToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	if claims.UserID != "u1" || claims.Email != "u@example.com" {
		t.Fatalf("%+v", claims)
	}
	if claims.ID == "" {
		t.Fatal("access token is missing jti")
	}
	if _, err := a.ParseAccessToken(tok + "x"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("want ErrInvalidToken, got %v", err)
	}
}

func TestRefreshTokenRotates(t *testing.T) {
	a := auth.New(auth.Config{JWTSecret: "test-secret-at-least-32-chars-long!!", JWTIssuer: "irmik-test"})
	u := auth.User{ID: "u1", Email: "u@example.com"}
	pair, err := a.IssueTokenPair(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Refresh(pair.RefreshToken, u); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := a.Refresh(pair.RefreshToken, u); err == nil {
		t.Fatal("old refresh token was accepted")
	}
	a.RevokeUser(u.ID)
	if _, err := a.Refresh(pair.RefreshToken, u); err == nil {
		t.Fatal("revoked user refresh token was accepted")
	}
}

func TestRevokeUserAllowsLaterLogin(t *testing.T) {
	a := auth.New(auth.Config{JWTSecret: "test-secret-at-least-32-chars-long!!", JWTIssuer: "irmik-test"})
	u := auth.User{ID: "u1"}
	old, err := a.IssueTokenPair(u)
	if err != nil {
		t.Fatal(err)
	}
	a.RevokeUser(u.ID)
	if _, err := a.Refresh(old.RefreshToken, u); err == nil {
		t.Fatal("token issued before RevokeUser was accepted")
	}
	// The user signs in again right after being revoked: the new token must work,
	// and so must the one it rotates into.
	fresh, err := a.IssueTokenPair(u)
	if err != nil {
		t.Fatal(err)
	}
	next, err := a.Refresh(fresh.RefreshToken, u)
	if err != nil {
		t.Fatalf("token issued after RevokeUser was rejected: %v", err)
	}
	if _, err := a.Refresh(next.RefreshToken, u); err != nil {
		t.Fatalf("rotated token after RevokeUser was rejected: %v", err)
	}
}

// coarseStore has no ScopedRevoker: Refresh must keep the old blanket check.
type coarseStore struct{ *auth.MemoryRefreshStore }

func (coarseStore) ScopedRevocation() bool { return false }

func TestRevokeUserCoarseStoreStillBlocks(t *testing.T) {
	store := coarseStore{auth.NewMemoryRefreshStore(time.Hour)}
	a := auth.New(auth.Config{JWTSecret: "test-secret-at-least-32-chars-long!!", JWTIssuer: "irmik-test", RefreshStore: store})
	u := auth.User{ID: "u1"}
	a.RevokeUser(u.ID)
	fresh, err := a.IssueTokenPair(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Refresh(fresh.RefreshToken, u); err == nil {
		t.Fatal("store without scoped revocation should keep blocking during the window")
	}
}

func TestStubOAuth(t *testing.T) {
	p := &auth.StubProvider{ProviderName: "github-stub"}
	url := p.AuthCodeURL("xyz")
	if url == "" {
		t.Fatal("empty url")
	}
	u, err := p.Exchange(t.Context(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if u.Email == "" || u.Provider != "github-stub" {
		t.Fatalf("%+v", u)
	}
}
