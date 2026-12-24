package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/boracomet/go-irmik/irmik/auth"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func jwtRouter(a *auth.Authenticator) http.Handler {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/me", a.RequireJWT(), func(c *gin.Context) {
		u, _ := auth.UserFrom(c)
		c.String(http.StatusOK, u.ID)
	})
	return r
}

func getMe(h http.Handler, authz string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// A refresh token is signed with the same key and issuer as an access token.
// Before v0.4.0 it passed RequireJWT as a user with an empty ID, even after
// RevokeUser, for the whole refresh lifetime.
func TestRefreshTokenIsNotAnAccessToken(t *testing.T) {
	a := auth.New(auth.Config{JWTSecret: testSecret})
	pair, err := a.IssueTokenPair(auth.User{ID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	h := jwtRouter(a)
	if w := getMe(h, "Bearer "+pair.AccessToken); w.Code != http.StatusOK || w.Body.String() != "u1" {
		t.Fatalf("access token: %d %q", w.Code, w.Body.String())
	}
	if w := getMe(h, "Bearer "+pair.RefreshToken); w.Code != http.StatusUnauthorized {
		t.Fatalf("refresh token accepted as access token: %d %q", w.Code, w.Body.String())
	}
	if _, err := a.Refresh(pair.AccessToken, auth.User{ID: "u1"}); err == nil {
		t.Fatal("access token accepted as refresh token")
	}
}

func TestParseAccessTokenRejects(t *testing.T) {
	a := auth.New(auth.Config{JWTSecret: testSecret})
	in := func(d time.Duration) *jwt.NumericDate { return jwt.NewNumericDate(time.Now().Add(d)) }
	valid := func() jwt.MapClaims {
		return jwt.MapClaims{"uid": "u1", "iss": "irmik", "jti": "x", "exp": in(time.Hour)}
	}
	with := func(k string, v any) jwt.MapClaims { m := valid(); m[k] = v; return m }
	without := func(k string) jwt.MapClaims { m := valid(); delete(m, k); return m }

	tests := []struct {
		name   string
		method jwt.SigningMethod
		claims jwt.MapClaims
		ok     bool
	}{
		{"token issued before v0.4.0 has no typ", jwt.SigningMethodHS256, valid(), true},
		{"unknown type", jwt.SigningMethodHS256, with("typ", "magic-link"), false},
		{"no user", jwt.SigningMethodHS256, without("uid"), false},
		{"no expiry", jwt.SigningMethodHS256, without("exp"), false},
		{"expired", jwt.SigningMethodHS256, with("exp", in(-time.Hour)), false},
		{"wrong issuer", jwt.SigningMethodHS256, with("iss", "other"), false},
		{"wrong algorithm", jwt.SigningMethodHS512, valid(), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tok, err := jwt.NewWithClaims(tt.method, tt.claims).SignedString([]byte(testSecret))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.ParseAccessToken(tok); (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok = %v", err, tt.ok)
			}
		})
	}
}

func TestRequireJWTHeader(t *testing.T) {
	a := auth.New(auth.Config{JWTSecret: testSecret})
	tok, _, err := a.IssueAccessToken(auth.User{ID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	h := jwtRouter(a)
	for header, want := range map[string]int{
		"":              401,
		"Bearer":        401,
		"Bearer ":       401,
		"Basic " + tok:  401,
		"bearer " + tok: 200,
	} {
		w := getMe(h, header)
		if w.Code != want {
			t.Errorf("%.12q: got %d, want %d", header, w.Code, want)
		}
		if want == 401 && w.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%.12q: 401 without WWW-Authenticate", header)
		}
	}
}

// Malformed argon2 parameters used to panic, and an empty stored hash matched
// every password.
func TestCheckPasswordMalformedHash(t *testing.T) {
	for _, h := range []string{
		"argon2id$v=19$m=65536,t=0,p=4$c2FsdHNhbHQ$aGFzaGhhc2g",
		"argon2id$v=19$m=65536,t=1,p=0$c2FsdHNhbHQ$aGFzaGhhc2g",
		"argon2id$v=19$m=64,t=1,p=1$c2FsdHNhbHQ$",
		"argon2id$v=16$m=64,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2g",
		"argon2id$",
		"",
	} {
		if err := auth.CheckPassword(h, "anything"); !auth.IsInvalidCredentials(err) {
			t.Errorf("CheckPassword(%q) = %v, want invalid credentials", h, err)
		}
	}
}
