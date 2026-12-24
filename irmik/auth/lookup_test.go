package auth_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/auth"
	"github.com/boracomet/go-irmik/irmik/session"
)

// A deleted or blocked user keeps a valid session cookie. RequireAuthSession
// used to let that session through although the lookup had refused the user.
func TestRequireAuthSessionRespectsLookup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mgr, err := session.NewManager(session.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	a := auth.New(auth.Config{})
	var user *auth.User
	var lookupErr error

	r := gin.New()
	r.Use(mgr.Middleware())
	r.GET("/login", func(c *gin.Context) {
		if err := a.LoginSession(c, auth.User{ID: "u1"}); err != nil {
			t.Error(err)
		}
	})
	r.GET("/me", a.InjectSessionUser(func(string) (*auth.User, error) { return user, lookupErr }),
		a.RequireAuthSession(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/plain", a.RequireAuthSession(), func(c *gin.Context) { c.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/login", nil))
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("no session cookie")
	}
	status := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	user = &auth.User{ID: "u1"}
	if got := status("/me"); got != http.StatusOK {
		t.Errorf("active user = %d", got)
	}
	user = nil
	if got := status("/me"); got != http.StatusUnauthorized {
		t.Errorf("deleted user = %d, want 401", got)
	}
	lookupErr = errors.New("db down")
	if got := status("/me"); got != http.StatusUnauthorized {
		t.Errorf("failed lookup = %d, want 401", got)
	}
	if got := status("/plain"); got != http.StatusOK {
		t.Errorf("without a lookup = %d", got)
	}
}
