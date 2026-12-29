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

type stubOTPEmailSender struct {
	sent []services.OTPEmailRequest
	err  error
}

func (s *stubOTPEmailSender) SendOTPEmail(_ context.Context, req services.OTPEmailRequest) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	s.sent = append(s.sent, req)
	return "email_" + req.ChallengeID, nil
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

func (s *memOnboardingStore) GetCompanyByName(_ context.Context, name string) (*models.CompanyProfile, error) {
	target := strings.ToLower(strings.TrimSpace(name))
	for _, c := range s.companies {
		if strings.ToLower(strings.TrimSpace(c.Name)) == target {
			cp := c
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("company not found")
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

func (s *memOnboardingStore) GetUserByEmail(_ context.Context, email string) (*models.UserProfile, error) {
	target := strings.ToLower(strings.TrimSpace(email))
	for _, u := range s.users {
		if strings.ToLower(strings.TrimSpace(u.Email)) == target {
			cp := u
			return &cp, nil
		}
	}
	return nil, nil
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

func TestAuthBootstrapJoinAndOTPLoginFlow(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	otpStore := services.NewMemoryOTPStore()
	emailSender := &stubOTPEmailSender{}
	otpSvc := services.NewOTPService(otpStore, emailSender, "otp-secret", 5*time.Minute, 0)

	adminID := &services.VerifiedIdentity{UID: "uid-admin", Email: "admin@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: adminID}, store, cache, "", 7)
	ctrl.SetOTPService(otpSvc)

	// Bootstrap company + admin -> users/{uid}.role must be "admin", no initial_code returned
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bootstrap", bytes.NewBufferString(`{"company_name":"PT Aruna","full_name":"Admin Aruna"}`))
	req.Header.Set("Authorization", "Bearer valid-token")
	rec := httptest.NewRecorder()
	ctrl.Bootstrap(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("Bootstrap got %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "initial_code") {
		t.Fatalf("Bootstrap response should not contain legacy initial_code: %s", rec.Body.String())
	}

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Company models.CompanyProfile `json:"company"`
			Member  models.CompanyMember  `json:"member"`
			User    models.UserProfile    `json:"user"`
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

	// Operator Login -> RequestLoginOTP sends 5-digit OTP via Resend without leaking OTP in response
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"operator"}`))
	req.Header.Set("Authorization", "Bearer admin-token")
	rec = httptest.NewRecorder()
	ctrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RequestLoginOTP operator got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(emailSender.sent) != 1 {
		t.Fatalf("expected 1 OTP email sent, got %d", len(emailSender.sent))
	}
	issuedOTP := emailSender.sent[0].OTPCode
	if !services.IsValidNumericOTP5(issuedOTP) {
		t.Fatalf("expected 5-digit numeric OTP, got %q", issuedOTP)
	}
	if strings.Contains(rec.Body.String(), issuedOTP) {
		t.Fatalf("API response leaked plaintext OTP!")
	}

	var otpReqResp struct {
		Data struct {
			OTPRequired bool   `json:"otp_required"`
			ChallengeID string `json:"challenge_id"`
			EmailMasked string `json:"email_masked"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&otpReqResp); err != nil {
		t.Fatalf("decode otp request response: %v", err)
	}
	if !otpReqResp.Data.OTPRequired || otpReqResp.Data.ChallengeID == "" {
		t.Fatalf("expected otp_required=true and challenge_id, got %+v", otpReqResp.Data)
	}

	// Wrong OTP -> 401
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/verify", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"otp":"00000","access_type":"operator"}`, otpReqResp.Data.ChallengeID)))
	if issuedOTP == "00000" {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/verify", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"otp":"11111","access_type":"operator"}`, otpReqResp.Data.ChallengeID)))
	}
	req.Header.Set("Authorization", "Bearer admin-token")
	rec = httptest.NewRecorder()
	ctrl.VerifyLoginOTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong OTP got %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// Valid OTP -> 200 and grants full session
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/verify", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"otp":%q,"access_type":"operator"}`, otpReqResp.Data.ChallengeID, issuedOTP)))
	req.Header.Set("Authorization", "Bearer admin-token")
	rec = httptest.NewRecorder()
	ctrl.VerifyLoginOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid OTP got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Reusing same OTP -> 403 (single-use invalidation)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/verify", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"otp":%q,"access_type":"operator"}`, otpReqResp.Data.ChallengeID, issuedOTP)))
	req.Header.Set("Authorization", "Bearer admin-token")
	rec = httptest.NewRecorder()
	ctrl.VerifyLoginOTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("replayed OTP got %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// Join with company_name (no company code needed) -> 202 pending, users/{uid}.role == "user"
	staffCtrl := NewAuthController(stubRawVerifier{id: &services.VerifiedIdentity{UID: "uid-staff", Email: "staff@aruna.org"}}, store, cache, "", 7)
	staffCtrl.SetOTPService(otpSvc)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/join", bytes.NewBufferString(`{"company_name":"pt aruna","full_name":"Staf Satu"}`))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.Join(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("company_name join: got %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if store.users["uid-staff"].Role != "user" {
		t.Errorf("expected users/uid-staff role='user', got %q", store.users["uid-staff"].Role)
	}

	// RBAC: regular user MUST be rejected from RequestLoginOTP with access_type=operator (403)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"operator"}`))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("staff trying operator OTP: got %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// Regular user login OTP request succeeds (access_type=pengguna)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"pengguna"}`))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff RequestLoginOTP got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Activate staff, then verify GetMe WITHOUT OTP cookie returns 403 OTP_REQUIRED (anti-bypass)
	m := store.members[resp.Data.Company.ID+"_uid-staff"]
	m.Status = models.MemberStatusActive
	store.members[resp.Data.Company.ID+"_uid-staff"] = m

	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.GetMe(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GetMe without OTP cookie got %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// Complete OTP for staff -> must set HttpOnly session cookie (SameSite=Lax in dev)
	staffOTP := emailSender.sent[len(emailSender.sent)-1].OTPCode
	var staffOtpReq struct {
		ChallengeID string
	}
	// Query active challenge read-only via GetOTPStatus
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/otp/status", nil)
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.GetOTPStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GetOTPStatus got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var statusResp struct {
		Data struct {
			Active      bool   `json:"active"`
			ChallengeID string `json:"challenge_id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&statusResp); err != nil {
		t.Fatalf("decode otp status: %v", err)
	}
	if !statusResp.Data.Active || statusResp.Data.ChallengeID == "" {
		t.Fatalf("expected active OTP challenge, got %+v", statusResp.Data)
	}
	staffOtpReq.ChallengeID = statusResp.Data.ChallengeID

	staffCtrl.SetSessionConfig("test-session-secret", false)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/verify", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"otp":%q,"access_type":"pengguna"}`, staffOtpReq.ChallengeID, staffOTP)))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.VerifyLoginOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff VerifyLoginOTP got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName {
		t.Fatalf("expected %s cookie to be set, got %+v", sessionCookieName, cookies)
	}
	devCookie := cookies[0]
	if !devCookie.HttpOnly || devCookie.SameSite != http.SameSiteLaxMode || devCookie.Secure {
		t.Fatalf("unexpected dev cookie flags: HttpOnly=%v SameSite=%v Secure=%v", devCookie.HttpOnly, devCookie.SameSite, devCookie.Secure)
	}

	// GetMe WITH valid OTP-verified cookie -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer staff-token")
	req.AddCookie(devCookie)
	rec = httptest.NewRecorder()
	staffCtrl.GetMe(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GetMe with cookie got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Logout clears cookie
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	rec = httptest.NewRecorder()
	staffCtrl.Logout(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Logout got %d, want 200", rec.Code)
	}
	logoutCookies := rec.Result().Cookies()
	if len(logoutCookies) == 0 || logoutCookies[0].MaxAge != -1 {
		t.Fatalf("expected cleared cookie with MaxAge=-1, got %+v", logoutCookies)
	}
}

func TestSessionCookieProductionPolicyAndRateLimit(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	otpStore := services.NewMemoryOTPStore()
	emailSender := &stubOTPEmailSender{}
	otpSvc := services.NewOTPService(otpStore, emailSender, "otp-secret", 5*time.Minute, 60*time.Second)

	adminID := &services.VerifiedIdentity{UID: "uid-prod", Email: "prod@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: adminID}, store, cache, "pepper", 7)
	ctrl.SetOTPService(otpSvc)
	ctrl.SetSessionConfig("prod-secret", true)
	ctrl.SetOTPRateLimiters(
		middleware.NewOTPRateLimiter(2, 15*time.Minute),
		middleware.NewOTPRateLimiter(2, 15*time.Minute),
	)

	// Production cookie policy must be SameSite=None; Secure; HttpOnly
	sameSite, secure := ctrl.sessionCookiePolicy()
	if sameSite != http.SameSiteNoneMode || !secure {
		t.Fatalf("expected production cookie SameSite=None; Secure, got SameSite=%v Secure=%v", sameSite, secure)
	}

	// Seed admin user & member
	_ = store.SaveUser(context.Background(), models.UserProfile{UID: "uid-prod", Email: "prod@aruna.org", Role: "admin"})
	_ = store.UpsertMember(context.Background(), models.CompanyMember{
		CompanyID:   "co-1",
		FirebaseUID: "uid-prod",
		Email:       "prod@aruna.org",
		Role:        models.RoleAdmin,
		Status:      models.MemberStatusActive,
	})

	// 1st OTP request -> 200
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"operator"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.RemoteAddr = "203.0.113.10:1234"
	rec := httptest.NewRecorder()
	ctrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("1st request got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// 2nd request within cooldown -> 429 OTP_COOLDOWN with resend_available_in
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"operator"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.RemoteAddr = "203.0.113.10:1234"
	rec = httptest.NewRecorder()
	ctrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "OTP_COOLDOWN") {
		t.Fatalf("2nd request got %d %s, want 429 OTP_COOLDOWN", rec.Code, rec.Body.String())
	}

	// 3rd request hits rate limiter -> 429 RATE_LIMITED
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"operator"}`))
	req.Header.Set("Authorization", "Bearer tok")
	req.RemoteAddr = "203.0.113.10:1234"
	rec = httptest.NewRecorder()
	ctrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "RATE_LIMITED") {
		t.Fatalf("3rd request got %d %s, want 429 RATE_LIMITED", rec.Code, rec.Body.String())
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

func TestForgotPasswordWithEmailOTP(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	otpStore := services.NewMemoryOTPStore()
	emailSender := &stubOTPEmailSender{}
	otpSvc := services.NewOTPService(otpStore, emailSender, "otp-secret", 5*time.Minute, 0)

	adminID := &services.VerifiedIdentity{UID: "uid-admin", Email: "admin@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: adminID}, store, cache, "", 7)
	ctrl.SetOTPService(otpSvc)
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
			Company models.CompanyProfile `json:"company"`
		} `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&bootResp)
	companyID := bootResp.Data.Company.ID

	// Seed active staff and revoked staff
	_ = store.SaveUser(context.Background(), models.UserProfile{
		UID:         "uid-staff",
		Email:       "staff@aruna.org",
		DisplayName: "Staff Aruna",
		Role:        "user",
		CompanyID:   companyID,
	})
	_ = store.UpsertMember(context.Background(), models.CompanyMember{
		CompanyID:   companyID,
		FirebaseUID: "uid-staff",
		UserCode:    "STF-1",
		Email:       "staff@aruna.org",
		Role:        models.RoleStaff,
		Status:      models.MemberStatusActive,
	})
	_ = store.SaveUser(context.Background(), models.UserProfile{
		UID:         "uid-revoked",
		Email:       "revoked@aruna.org",
		DisplayName: "Revoked Aruna",
		Role:        "user",
		CompanyID:   companyID,
	})
	_ = store.UpsertMember(context.Background(), models.CompanyMember{
		CompanyID:   companyID,
		FirebaseUID: "uid-revoked",
		UserCode:    "STF-2",
		Email:       "revoked@aruna.org",
		Role:        models.RoleStaff,
		Status:      models.MemberStatusRevoked,
	})

	// Unknown email -> 404
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/otp/request", bytes.NewBufferString(`{"email":"unknown@aruna.org"}`))
	rec = httptest.NewRecorder()
	ctrl.RequestForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown email got %d, want 404", rec.Code)
	}

	// Revoked user -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/otp/request", bytes.NewBufferString(`{"email":"revoked@aruna.org"}`))
	rec = httptest.NewRecorder()
	ctrl.RequestForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("revoked user got %d, want 403", rec.Code)
	}

	// Valid email -> 200 + sends OTP via Resend without leaking OTP
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/otp/request", bytes.NewBufferString(`{"email":"STAFF@aruna.org"}`))
	rec = httptest.NewRecorder()
	ctrl.RequestForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid forgot-password otp request got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(emailSender.sent) != 1 {
		t.Fatalf("expected 1 OTP email, got %d", len(emailSender.sent))
	}
	otp := emailSender.sent[0].OTPCode
	if strings.Contains(rec.Body.String(), otp) {
		t.Fatalf("forgot password response leaked OTP!")
	}
	var otpResp struct {
		Data struct {
			ChallengeID string `json:"challenge_id"`
		} `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&otpResp)

	// Weak password -> 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"email":"staff@aruna.org","otp":%q,"new_password":"weak"}`, otpResp.Data.ChallengeID, otp)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("weak password got %d, want 400", rec.Code)
	}

	// Valid reset -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"email":"staff@aruna.org","otp":%q,"new_password":"NewPassword1!"}`, otpResp.Data.ChallengeID, otp)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid reset got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if pwUpdater.updatedUID != "uid-staff" || pwUpdater.calls != 1 {
		t.Fatalf("unexpected password updater call: %+v", pwUpdater)
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "auth.password_reset" {
		t.Fatalf("expected auth.password_reset audit log, got %+v", auditLog.entries)
	}

	// Reusing OTP -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/reset", bytes.NewBufferString(fmt.Sprintf(`{"challenge_id":%q,"email":"staff@aruna.org","otp":%q,"new_password":"AnotherPassword2!"}`, otpResp.Data.ChallengeID, otp)))
	rec = httptest.NewRecorder()
	ctrl.ResetPassword(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("replayed OTP reset got %d, want 403", rec.Code)
	}
}

func TestForgotPasswordThreeStepFlowAndPurposeIsolation(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	otpStore := services.NewMemoryOTPStore()
	emailSender := &stubOTPEmailSender{}
	otpSvc := services.NewOTPService(otpStore, emailSender, "otp-secret", 5*time.Minute, 0)
	resetTokenStore := services.NewMemoryPasswordResetTokenStore()
	resetTokenSvc := services.NewPasswordResetTokenService(resetTokenStore, 10*time.Minute)

	staffID := &services.VerifiedIdentity{UID: "uid-fp-staff", Email: "user@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: staffID}, store, cache, "", 7)
	ctrl.SetOTPService(otpSvc)
	ctrl.SetResetTokenService(resetTokenSvc)
	ctrl.SetSessionConfig("test-session-secret", false)
	pwUpdater := &stubPasswordUpdater{}
	auditLog := &stubAuditLogger{}
	ctrl.SetPasswordUpdater(pwUpdater)
	ctrl.SetAuditLogger(auditLog)

	_ = store.SaveCompany(context.Background(), models.CompanyProfile{ID: "co-fp", Name: "PT Aruna FP"})
	_ = store.SaveUser(context.Background(), models.UserProfile{
		UID:         "uid-fp-staff",
		Email:       "user@aruna.org",
		DisplayName: "User FP",
		Role:        "user",
		CompanyID:   "co-fp",
	})
	_ = store.UpsertMember(context.Background(), models.CompanyMember{
		CompanyID:   "co-fp",
		FirebaseUID: "uid-fp-staff",
		UserCode:    "STF-FP",
		Email:       "user@aruna.org",
		Role:        models.RoleStaff,
		Status:      models.MemberStatusActive,
	})

	// 1. Unknown email MUST return neutral HTTP 200 (anti-enumeration) and send 0 emails
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/request", bytes.NewBufferString(`{"email":"ghost@aruna.org"}`))
	rec := httptest.NewRecorder()
	ctrl.RequestForgotPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown email got %d, want neutral 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), neutralForgotPasswordMessage) {
		t.Fatalf("expected neutral message, got %s", rec.Body.String())
	}
	if len(emailSender.sent) != 0 {
		t.Fatalf("expected 0 emails for unknown address, got %d", len(emailSender.sent))
	}

	// 2. Issue a LOGIN OTP first and verify it CANNOT be used at /forgot-password/verify
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/otp/request", bytes.NewBufferString(`{"access_type":"pengguna"}`))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	ctrl.RequestLoginOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RequestLoginOTP got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	loginOTP := emailSender.sent[len(emailSender.sent)-1].OTPCode

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","otp":%q}`, loginOTP)))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("login OTP used in forgot-password verify got %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 3. Step 1: Request forgot-password OTP for registered email -> neutral 200 + sends 1 email with purpose=password_reset
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/request", bytes.NewBufferString(`{"email":"USER@aruna.org"}`))
	rec = httptest.NewRecorder()
	ctrl.RequestForgotPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("registered email request got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(emailSender.sent) != 2 {
		t.Fatalf("expected 2 total emails (1 login + 1 reset), got %d", len(emailSender.sent))
	}
	resetEmail := emailSender.sent[1]
	if resetEmail.Purpose != models.OTPPurposePasswordReset {
		t.Fatalf("expected purpose=password_reset, got %q", resetEmail.Purpose)
	}
	resetOTP := resetEmail.OTPCode
	if strings.Contains(rec.Body.String(), resetOTP) {
		t.Fatalf("response leaked plaintext OTP")
	}

	// 4. Wrong OTP -> 401
	wrongOTP := "00000"
	if resetOTP == wrongOTP {
		wrongOTP = "11111"
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","otp":%q}`, wrongOTP)))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong OTP got %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// 5. Step 2: Valid OTP -> 200 + returns short-lived reset_token
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","otp":%q}`, resetOTP)))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid OTP verify got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var verifyResp struct {
		Data struct {
			Verified   bool   `json:"verified"`
			ResetToken string `json:"reset_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&verifyResp); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if !verifyResp.Data.Verified || verifyResp.Data.ResetToken == "" {
		t.Fatalf("expected verified=true and reset_token, got %+v", verifyResp.Data)
	}

	// Reusing OTP -> 403 (one-time use)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/verify", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","otp":%q}`, resetOTP)))
	rec = httptest.NewRecorder()
	ctrl.VerifyForgotPasswordOTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reused OTP got %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 6. Step 3: Weak password -> 400 (token NOT consumed yet)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/confirm", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","reset_token":%q,"new_password":"weak"}`, verifyResp.Data.ResetToken)))
	rec = httptest.NewRecorder()
	ctrl.ConfirmForgotPassword(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("weak password got %d, want 400", rec.Code)
	}

	// Invalid reset_token -> 401
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/confirm", bytes.NewBufferString(`{"email":"user@aruna.org","reset_token":"bogus-token","new_password":"StrongPassword1!"}`))
	rec = httptest.NewRecorder()
	ctrl.ConfirmForgotPassword(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid token got %d, want 401", rec.Code)
	}

	// Valid confirm -> 200, updates password, consumes token, sets session cookie, logs PASSWORD_RESET_COMPLETED
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/confirm", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","reset_token":%q,"new_password":"StrongPassword1!"}`, verifyResp.Data.ResetToken)))
	rec = httptest.NewRecorder()
	ctrl.ConfirmForgotPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid confirm got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if pwUpdater.updatedUID != "uid-fp-staff" || pwUpdater.calls != 1 {
		t.Fatalf("unexpected password updater call: %+v", pwUpdater)
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "PASSWORD_RESET_COMPLETED" {
		t.Fatalf("expected PASSWORD_RESET_COMPLETED audit log, got %+v", auditLog.entries)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName {
		t.Fatalf("expected %s cookie after confirm, got %+v", sessionCookieName, cookies)
	}
	sessionCookie := cookies[0]

	// Token replay -> 401 (immediately consumed)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/forgot-password/confirm", bytes.NewBufferString(fmt.Sprintf(`{"email":"user@aruna.org","reset_token":%q,"new_password":"AnotherStrong2!"}`, verifyResp.Data.ResetToken)))
	rec = httptest.NewRecorder()
	ctrl.ConfirmForgotPassword(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed reset_token got %d, want 401", rec.Code)
	}

	// 7. Auto-login GetMe WITH the session cookie set by /confirm -> 200 (no second login OTP!)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer fresh-token-after-reset")
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	ctrl.GetMe(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("post-reset GetMe with cookie got %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
