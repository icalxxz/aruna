package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"backend/internal/models"
)

type stubVerifier struct {
	ac  *models.AuthContext
	err error
}

func (s stubVerifier) VerifyAndResolve(_ context.Context, _ string) (*models.AuthContext, error) {
	return s.ac, s.err
}

func TestFirebaseAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ac, ok := GetAuthContext(r.Context())
		if !ok || ac.UserCode == "" {
			t.Error("expected AuthContext in request context")
		}
		w.WriteHeader(http.StatusOK)
	})

	// Missing Bearer header -> 401
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	FirebaseAuth(stubVerifier{})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("missing header: got %d, want 401", rec.Code)
	}

	// Invalid token -> 401
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer bad-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{err: errors.New("expired")})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("bad token: got %d, want 401", rec.Code)
	}

	// Revoked member -> 403
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer good-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{ac: &models.AuthContext{
		FirebaseUID: "u1",
		UserCode:    "USR-1",
		Status:      models.MemberStatusRevoked,
	}})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("revoked user: got %d, want 403", rec.Code)
	}

	// Active member -> 200
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer good-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{ac: &models.AuthContext{
		FirebaseUID: "u1",
		UserCode:    "USR-1",
		Role:        models.RoleSupervisor,
		Status:      models.MemberStatusActive,
	}})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("active user: got %d, want 200", rec.Code)
	}
}

func TestRBACAndScope(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	staff := &models.AuthContext{
		Role:   models.RoleStaff,
		Scopes: []models.Scope{models.ScopeSales},
		Status: models.MemberStatusActive,
	}

	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req = req.WithContext(WithAuthContext(req.Context(), staff))
	rec := httptest.NewRecorder()
	RequireRoles(models.RoleAdmin)(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("staff on admin route: got %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	RequireScope(models.ScopeSales)(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("staff with sales scope: got %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	RequireScope(models.ScopeProcurement)(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("staff missing procurement scope: got %d, want 403", rec.Code)
	}
}

func TestMemberCacheTTLAndInvalidate(t *testing.T) {
	cache := NewMemberCache(50 * time.Millisecond)
	ac := &models.AuthContext{FirebaseUID: "uid-1", Status: models.MemberStatusActive, Role: models.RoleStaff}
	cache.Set("uid-1", ac)

	if got, ok := cache.Get("uid-1"); !ok || got.FirebaseUID != "uid-1" {
		t.Fatal("expected cache hit")
	}

	cache.Invalidate("uid-1")
	if _, ok := cache.Get("uid-1"); ok {
		t.Fatal("expected cache miss after invalidation")
	}

	cache.Set("uid-2", ac)
	time.Sleep(70 * time.Millisecond)
	if _, ok := cache.Get("uid-2"); ok {
		t.Fatal("expected cache entry to expire after TTL")
	}
}
