package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
	"backend/internal/utils"
)

type stubRawVerifier struct {
	id  *services.VerifiedIdentity
	err error
}

func (s stubRawVerifier) VerifyIDToken(_ context.Context, _ string) (*services.VerifiedIdentity, error) {
	return s.id, s.err
}

type memOnboardingStore struct {
	companies map[string]models.CompanyProfile
	members   map[string]models.CompanyMember
	users     map[string]models.UserProfile
}

func newMemOnboardingStore() *memOnboardingStore {
	return &memOnboardingStore{
		companies: make(map[string]models.CompanyProfile),
		members:   make(map[string]models.CompanyMember),
		users:     make(map[string]models.UserProfile),
	}
}

func (s *memOnboardingStore) SaveCompany(_ context.Context, c models.CompanyProfile) error {
	c.NameLower = strings.ToLower(strings.TrimSpace(c.Name))
	s.companies[c.ID] = c
	return nil
}

func (s *memOnboardingStore) GetCompany(_ context.Context, id string) (*models.CompanyProfile, error) {
	c, ok := s.companies[id]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	return &c, nil
}

func (s *memOnboardingStore) GetCompanyByCodeHash(_ context.Context, codeHash string) (*models.CompanyProfile, error) {
	for _, c := range s.companies {
		if c.ActiveCodeHash == codeHash {
			cp := c
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("company not found")
}

func (s *memOnboardingStore) CompanyNameExists(_ context.Context, name string) (bool, error) {
	target := strings.ToLower(strings.TrimSpace(name))
	for _, c := range s.companies {
		if strings.ToLower(strings.TrimSpace(c.Name)) == target {
			return true, nil
		}
	}
	return false, nil
}

func (s *memOnboardingStore) UpsertMember(_ context.Context, m models.CompanyMember) error {
	m.Email = strings.ToLower(strings.TrimSpace(m.Email))
	s.members[m.CompanyID+"_"+m.FirebaseUID] = m
	return nil
}

func (s *memOnboardingStore) GetMemberByUID(_ context.Context, firebaseUID string) (*models.CompanyMember, error) {
	for _, m := range s.members {
		if m.FirebaseUID == firebaseUID {
			cp := m
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("member not found")
}

func (s *memOnboardingStore) GetMemberByCompanyEmail(_ context.Context, companyID, email string) (*models.CompanyMember, error) {
	target := strings.ToLower(strings.TrimSpace(email))
	for _, m := range s.members {
		if m.CompanyID == companyID && strings.ToLower(strings.TrimSpace(m.Email)) == target {
			cp := m
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("member not found")
}

func (s *memOnboardingStore) SaveUser(_ context.Context, u models.UserProfile) error {
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	u.DisplayNameLower = strings.ToLower(strings.TrimSpace(u.DisplayName))
	s.users[u.UID] = u
	return nil
}

func (s *memOnboardingStore) GetUserByUID(_ context.Context, uid string) (*models.UserProfile, error) {
	u, ok := s.users[uid]
	if !ok {
		return nil, nil
	}
	return &u, nil
}

func (s *memOnboardingStore) UserEmailExists(_ context.Context, email string) (bool, error) {
	target := strings.ToLower(strings.TrimSpace(email))
	for _, u := range s.users {
		if strings.ToLower(strings.TrimSpace(u.Email)) == target {
			return true, nil
		}
	}
	return false, nil
}

func (s *memOnboardingStore) UserDisplayNameExists(_ context.Context, displayName string) (bool, error) {
	target := strings.ToLower(strings.TrimSpace(displayName))
	for _, u := range s.users {
		if strings.ToLower(strings.TrimSpace(u.DisplayName)) == target {
			return true, nil
		}
	}
	return false, nil
}

func TestAuthBootstrapJoinVerifyAndUniqueness(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	adminID := &services.VerifiedIdentity{UID: "uid-admin", Email: "admin@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: adminID}, store, cache, "pepper-secret", 7)

	// Bootstrap company + admin -> users/{uid}.role must be "admin"
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bootstrap", bytes.NewBufferString(`{"company_name":"PT Aruna","full_name":"Admin Aruna"}`))
	req.Header.Set("Authorization", "Bearer valid-token")
	rec := httptest.NewRecorder()
	ctrl.Bootstrap(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("Bootstrap got %d, want 201: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Company     models.CompanyProfile `json:"company"`
			Member      models.CompanyMember  `json:"member"`
			User        models.UserProfile    `json:"user"`
			InitialCode string                `json:"initial_code"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode bootstrap response: %v", err)
	}
	if !utils.IsUUID(resp.Data.Company.ID) {
		t.Fatalf("expected Bootstrap company.id to be a valid UUID, got %q", resp.Data.Company.ID)
	}
	if resp.Data.Member.Role != models.RoleAdmin || resp.Data.Member.Status != models.MemberStatusActive {
		t.Fatalf("expected active admin member, got %+v", resp.Data.Member)
	}
	if store.users["uid-admin"].Role != "admin" {
		t.Fatalf("expected users/uid-admin role='admin', got %q", store.users["uid-admin"].Role)
	}

	// CheckAvailability rejects duplicate company_name, email, and full_name (409)
	for name, body := range map[string]string{
		"duplicate company": `{"company_name":"pt aruna"}`,
		"duplicate email":   `{"email":"ADMIN@aruna.org"}`,
		"duplicate name":    `{"full_name":"admin aruna"}`,
	} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/check-availability", bytes.NewBufferString(body))
		rec = httptest.NewRecorder()
		ctrl.CheckAvailability(rec, req)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s: got %d, want 409", name, rec.Code)
		}
	}

	// VerifyOperator allows valid admin + matching company name + valid code
	opBody := fmt.Sprintf(`{"company_name":"PT Aruna","access_code":%q}`, resp.Data.InitialCode)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/operator/verify", bytes.NewBufferString(opBody))
	req.Header.Set("Authorization", "Bearer admin-token")
	rec = httptest.NewRecorder()
	ctrl.VerifyOperator(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("VerifyOperator valid got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// VerifyOperator rejects wrong company name
	badOpBody := fmt.Sprintf(`{"company_name":"PT Lain","access_code":%q}`, resp.Data.InitialCode)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/operator/verify", bytes.NewBufferString(badOpBody))
	req.Header.Set("Authorization", "Bearer admin-token")
	rec = httptest.NewRecorder()
	ctrl.VerifyOperator(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("VerifyOperator wrong company: got %d, want 403", rec.Code)
	}

	// Join with access_code ONLY (no company_id) -> 202 pending, users/{uid}.role == "user"
	staffCtrl := NewAuthController(stubRawVerifier{id: &services.VerifiedIdentity{UID: "uid-staff", Email: "staff@aruna.org"}}, store, cache, "pepper-secret", 7)
	goodCodeOnly := fmt.Sprintf(`{"access_code":%q,"full_name":"Staf Satu"}`, resp.Data.InitialCode)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/join", bytes.NewBufferString(goodCodeOnly))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.Join(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("code-only join: got %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if store.users["uid-staff"].Role != "user" {
		t.Errorf("expected users/uid-staff role='user', got %q", store.users["uid-staff"].Role)
	}

	// RBAC: regular user MUST be rejected from VerifyOperator (403)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/operator/verify", bytes.NewBufferString(opBody))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.VerifyOperator(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("staff trying VerifyOperator: got %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// Activate staff, then re-join must return 200 and NOT downgrade back to pending
	m := store.members[resp.Data.Company.ID+"_uid-staff"]
	m.Status = models.MemberStatusActive
	store.members[resp.Data.Company.ID+"_uid-staff"] = m

	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/join", bytes.NewBufferString(fmt.Sprintf(`{"access_code":%q}`, resp.Data.InitialCode)))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.Join(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("active member re-login: got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.members[resp.Data.Company.ID+"_uid-staff"].Status != models.MemberStatusActive {
		t.Errorf("active member was downgraded on re-login")
	}

	// Join with wrong code -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/join", bytes.NewBufferString(`{"access_code":"WRONG"}`))
	req.Header.Set("Authorization", "Bearer other-token")
	rec = httptest.NewRecorder()
	staffCtrl.Join(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("wrong code: got %d, want 403", rec.Code)
	}
}

type stubPasswordUpdater struct {
	updatedUID string
	updatedPw  string
	calls      int
}

func (u *stubPasswordUpdater) UpdatePassword(_ context.Context, uid, newPassword string) error {
	u.updatedUID = uid
	u.updatedPw = newPassword
	u.calls++
	return nil
}

func TestForgotPasswordVerifyAndReset(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	adminID := &services.VerifiedIdentity{UID: "uid-admin", Email: "admin@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: adminID}, store, cache, "pepper-secret", 7)
	pwUpdater := &stubPasswordUpdater{}
	auditLog := &stubAuditLogger{}
	ctrl.SetPasswordUpdater(pwUpdater)
	ctrl.SetAuditLogger(auditLog)

	// Bootstrap company + admin
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bootstrap", bytes.NewBufferString(`{"company_name":"PT Aruna","full_name":"Admin Aruna"}`))
	req.Header.Set("Authorization", "Bearer admin-token")
	rec := httptest.NewRecorder()
	ctrl.Bootstrap(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("Bootstrap got %d, want 201", rec.Code)
	}
	var bootResp struct {
		Data struct {
			Company     models.CompanyProfile `json:"company"`
			InitialCode string                `json:"initial_code"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&bootResp); err != nil {
		t.Fatalf("decode bootstrap: %v", err)
	}
	code := bootResp.Data.InitialCode
	companyID := bootResp.Data.Company.ID

	// Seed active staff and revoked staff
	store.members[companyID+"_uid-staff"] = models.CompanyMember{
		CompanyID:   companyID,
		FirebaseUID: "uid-staff",
		UserCode:    "STF-1",
		Email:       "staff@aruna.org",
		Role:        models.RoleStaff,
		Status:      models.MemberStatusActive,
	}
	store.members[companyID+"_uid-revoked"] = models.CompanyMember{
		CompanyID:   companyID,
		FirebaseUID: "uid-revoked",
		UserCode:    "STF-2",
		Email:       "revoked@aruna.org",
		Role:        models.RoleStaff,
		Status:      models.MemberStatusRevoked,
	}

	// Wrong company name -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(fmt.Sprintf(`{"company_name":"PT Salah","access_code":%q}`, code)))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong company name got %d, want 403", rec.Code)
	}

	// Wrong access code -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(`{"company_name":"PT Aruna","access_code":"SALAH-1234"}`))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong code got %d, want 403", rec.Code)
	}

	// Valid verify (case-insensitive company name) -> 200 + reset_token
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(fmt.Sprintf(`{"company_name":"pt aruna","access_code":%q}`, code)))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid verify got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var verifyResp struct {
		Data struct {
			Valid      bool   `json:"valid"`
			ResetToken string `json:"reset_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&verifyResp); err != nil {
		t.Fatalf("decode verify: %v", err)
	}
	if !verifyResp.Data.Valid || verifyResp.Data.ResetToken == "" {
		t.Fatalf("expected valid reset token, got %+v", verifyResp.Data)
	}
	token := verifyResp.Data.ResetToken

	// Tampered token -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":"bad.token","company_name":"PT Aruna","access_code":%q,"email":"staff@aruna.org","new_password":"NewPassword1!"}`, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tampered token got %d, want 403", rec.Code)
	}

	// Weak password -> 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":%q,"company_name":"PT Aruna","access_code":%q,"email":"staff@aruna.org","new_password":"weak"}`, token, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("weak password got %d, want 400", rec.Code)
	}

	// Unknown email -> 404
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":%q,"company_name":"PT Aruna","access_code":%q,"email":"outsider@other.com","new_password":"NewPassword1!"}`, token, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown email got %d, want 404", rec.Code)
	}

	// Revoked member -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":%q,"company_name":"PT Aruna","access_code":%q,"email":"revoked@aruna.org","new_password":"NewPassword1!"}`, token, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("revoked member got %d, want 403", rec.Code)
	}

	// Reset password for staff (Pengguna) -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":%q,"company_name":"PT Aruna","access_code":%q,"email":"STAFF@aruna.org","new_password":"NewPassword1!"}`, token, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff reset got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if pwUpdater.updatedUID != "uid-staff" || pwUpdater.calls != 1 {
		t.Fatalf("unexpected password updater call: %+v", pwUpdater)
	}

	// Reset password for admin (Operator) -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":%q,"company_name":"PT Aruna","access_code":%q,"email":"admin@aruna.org","new_password":"AdminPassword2@"}`, token, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin reset got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if pwUpdater.updatedUID != "uid-admin" || pwUpdater.calls != 2 {
		t.Fatalf("unexpected password updater call for admin: %+v", pwUpdater)
	}

	// Audit logs recorded without leaking plaintext passwords
	if len(auditLog.entries) != 2 {
		t.Fatalf("expected 2 audit entries, got %d", len(auditLog.entries))
	}
	for _, entry := range auditLog.entries {
		if entry.Action != "auth.password_reset" {
			t.Errorf("unexpected audit action: %s", entry.Action)
		}
		metaBytes, _ := json.Marshal(entry.Metadata)
		if strings.Contains(string(metaBytes), "Password") {
			t.Errorf("audit log leaked password metadata: %s", string(metaBytes))
		}
	}

	// Rotating code cycle invalidates old reset_token -> 403
	comp := store.companies[companyID]
	comp.CodeCycleID = "rotated-cycle"
	store.companies[companyID] = comp
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"reset_token":%q,"company_name":"PT Aruna","access_code":%q,"email":"staff@aruna.org","new_password":"AnotherPassword3#"}`, token, code)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("stale cycle token got %d, want 403", rec.Code)
	}
}
