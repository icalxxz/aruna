package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

func decodeAPIResp(t *testing.T, rec *httptest.ResponseRecorder) models.APIResponse {
	t.Helper()
	var resp models.APIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode JSON response %q: %v", rec.Body.String(), err)
	}
	return resp
}

func TestFirebaseAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ac, ok := GetAuthContext(r.Context())
		if !ok || ac.UserCode == "" {
			t.Error("expected AuthContext in request context")
		}
		w.WriteHeader(http.StatusOK)
	})

	// Missing Bearer header -> 401 MISSING_TOKEN
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	FirebaseAuth(stubVerifier{})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("missing header: got %d, want 401", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "MISSING_TOKEN" {
		t.Errorf("missing header code: got %q, want MISSING_TOKEN", resp.Code)
	}

	// Malformed header -> 401 MALFORMED_AUTH_HEADER
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Basic abc123")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("malformed header: got %d, want 401", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "MALFORMED_AUTH_HEADER" {
		t.Errorf("malformed header code: got %q, want MALFORMED_AUTH_HEADER", resp.Code)
	}

	// Expired token -> 401 TOKEN_EXPIRED
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer bad-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{err: ErrTokenExpired})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expired token: got %d, want 401", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "TOKEN_EXPIRED" {
		t.Errorf("expired token code: got %q, want TOKEN_EXPIRED", resp.Code)
	}

	// Revoked token -> 401 TOKEN_REVOKED
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer revoked-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{err: ErrTokenRevoked})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked token: got %d, want 401", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "TOKEN_REVOKED" {
		t.Errorf("revoked token code: got %q, want TOKEN_REVOKED", resp.Code)
	}

	// Generic invalid token -> 401 UNAUTHORIZED
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{err: errors.New("signature verification failed")})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("invalid token: got %d, want 401", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "UNAUTHORIZED" {
		t.Errorf("invalid token code: got %q, want UNAUTHORIZED", resp.Code)
	}

	// Member lookup failure -> 503 AUTH_BACKEND_ERROR (not disguised as 401 token error)
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer good-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{err: ErrMemberLookup})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("member lookup error: got %d, want 503", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "AUTH_BACKEND_ERROR" {
		t.Errorf("member lookup code: got %q, want AUTH_BACKEND_ERROR", resp.Code)
	}

	// Member not found -> 403 MEMBER_NOT_FOUND
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer good-token")
	rec = httptest.NewRecorder()
	FirebaseAuth(stubVerifier{err: ErrMemberNotFound})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("member not found: got %d, want 403", rec.Code)
	}
	if resp := decodeAPIResp(t, rec); resp.Code != "MEMBER_NOT_FOUND" {
		t.Errorf("member not found code: got %q, want MEMBER_NOT_FOUND", resp.Code)
	}

	// Revoked member -> 403 MEMBER_INACTIVE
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
	if resp := decodeAPIResp(t, rec); resp.Code != "MEMBER_INACTIVE" {
		t.Errorf("revoked user code: got %q, want MEMBER_INACTIVE", resp.Code)
	}

	// Active member with lowercase bearer scheme -> 200
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "bearer good-token")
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

func TestSanitizeAuthError(t *testing.T) {
	raw := "secret.jwt.token"
	err := errors.New("failed to parse " + raw)
	got := SanitizeAuthError(err, raw)
	if strings.Contains(got, raw) {
		t.Fatalf("expected token to be redacted, got %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder, got %q", got)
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
