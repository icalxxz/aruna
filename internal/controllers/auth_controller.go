package controllers

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/services"
	"backend/internal/utils"
)

// RawTokenVerifier verifies a Firebase ID Token without requiring an active membership record.
type RawTokenVerifier interface {
	VerifyIDToken(ctx context.Context, idToken string) (*services.VerifiedIdentity, error)
}

// PasswordUpdater updates a Firebase Auth user's password via Admin SDK.
type PasswordUpdater interface {
	UpdatePassword(ctx context.Context, uid, newPassword string) error
}

// UserLookup resolves a Firebase Auth user by email via Admin SDK.
type UserLookup interface {
	GetUserByEmail(ctx context.Context, email string) (*services.VerifiedIdentity, error)
}

// AuthOnboardingStore abstracts Firestore persistence for bootstrap, verification, and member join flows.
type AuthOnboardingStore interface {
	SaveCompany(ctx context.Context, company models.CompanyProfile) error
	GetCompany(ctx context.Context, companyID string) (*models.CompanyProfile, error)
	GetCompanyByName(ctx context.Context, name string) (*models.CompanyProfile, error)
	GetCompanyByCodeHash(ctx context.Context, codeHash string) (*models.CompanyProfile, error)
	CompanyNameExists(ctx context.Context, name string) (bool, error)
	UpsertMember(ctx context.Context, m models.CompanyMember) error
	GetMemberByUID(ctx context.Context, firebaseUID string) (*models.CompanyMember, error)
	GetMemberByCompanyEmail(ctx context.Context, companyID, email string) (*models.CompanyMember, error)
	SaveUser(ctx context.Context, u models.UserProfile) error
	GetUserByUID(ctx context.Context, uid string) (*models.UserProfile, error)
	GetUserByEmail(ctx context.Context, email string) (*models.UserProfile, error)
	UserEmailExists(ctx context.Context, email string) (bool, error)
	UserDisplayNameExists(ctx context.Context, displayName string) (bool, error)
}

const (
	passwordResetTokenTTL = 10 * time.Minute
	sessionCookieName     = "aruna_session"
	defaultSessionTTL     = 7 * 24 * time.Hour
)

// CompanySyncer mirrors newly bootstrapped companies into PostgreSQL.
type CompanySyncer interface {
	EnsureCompany(ctx context.Context, companyID, name string) error
}

// AuthController handles onboarding, availability check, email OTP authentication, password reset, and member join flows.
type AuthController struct {
	verifier         RawTokenVerifier
	userLookup       UserLookup
	passwordUpdater  PasswordUpdater
	companySyncer    CompanySyncer
	store            AuthOnboardingStore
	otpSvc           *services.OTPService
	resetTokenSvc    *services.PasswordResetTokenService
	cache            *middleware.MemberCache
	auditLog         AuditLogger
	ipRateLimiter    *middleware.OTPRateLimiter
	mailRateLimiter  *middleware.OTPRateLimiter
	dailyMailLimiter *middleware.OTPRateLimiter
	sessionSecret    string
	isProduction     bool
	codePepper       string
	rotationDays     int
}

// SetSessionConfig configures the HMAC-signed HttpOnly session cookie issued after OTP verification.
// In production (HTTPS), the cookie uses SameSite=None; Secure for cross-origin sessions.
// In localhost development, it uses SameSite=Lax without Secure.
func (c *AuthController) SetSessionConfig(secret string, isProduction bool) {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			trimmed = hex.EncodeToString(buf)
		} else {
			trimmed = "aruna-dev-session-secret"
		}
	}
	c.sessionSecret = trimmed
	c.isProduction = isProduction
}

// SetOTPRateLimiters attaches per-IP and per-email rate limiters for OTP request endpoints.
func (c *AuthController) SetOTPRateLimiters(ipLimiter, emailLimiter *middleware.OTPRateLimiter) {
	c.ipRateLimiter = ipLimiter
	c.mailRateLimiter = emailLimiter
}

// SetOTPService attaches the email OTP service used for login and password reset verification.
func (c *AuthController) SetOTPService(svc *services.OTPService) {
	c.otpSvc = svc
}

// SetCompanySyncer attaches an optional PostgreSQL company row syncer called during Bootstrap.
func (c *AuthController) SetCompanySyncer(syncer CompanySyncer) {
	c.companySyncer = syncer
}

// SetPasswordUpdater attaches the Firebase Admin password updater used by forgot-password reset.
func (c *AuthController) SetPasswordUpdater(updater PasswordUpdater) {
	c.passwordUpdater = updater
}

// SetUserLookup attaches the Firebase Admin user-by-email lookup for forgot-password requests.
func (c *AuthController) SetUserLookup(lookup UserLookup) {
	c.userLookup = lookup
}

// SetResetTokenService attaches the short-lived hashed reset_token service for forgot-password confirm.
func (c *AuthController) SetResetTokenService(svc *services.PasswordResetTokenService) {
	c.resetTokenSvc = svc
}

// SetDailyEmailRateLimiter attaches a 24-hour per-email rate limiter for forgot-password OTP requests.
func (c *AuthController) SetDailyEmailRateLimiter(limiter *middleware.OTPRateLimiter) {
	c.dailyMailLimiter = limiter
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *AuthController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

// NewAuthController constructs an AuthController.
func NewAuthController(
	verifier RawTokenVerifier,
	store AuthOnboardingStore,
	cache *middleware.MemberCache,
	codePepper string,
	rotationDays int,
) *AuthController {
	if rotationDays <= 0 {
		rotationDays = 7
	}
	sessionSecret := strings.TrimSpace(codePepper)
	if sessionSecret == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			sessionSecret = hex.EncodeToString(buf)
		} else {
			sessionSecret = "aruna-dev-session-secret"
		}
	}
	return &AuthController{
		verifier:      verifier,
		store:         store,
		cache:         cache,
		sessionSecret: sessionSecret,
		codePepper:    strings.TrimSpace(codePepper),
		rotationDays:  rotationDays,
	}
}

type availabilityRequest struct {
	Email       string `json:"email"`
	CompanyName string `json:"company_name"`
	FullName    string `json:"full_name"`
}

type bootstrapRequest struct {
	CompanyName   string `json:"company_name"`
	AdminUserCode string `json:"admin_user_code"`
	FullName      string `json:"full_name"`
}

type loginOTPRequest struct {
	AccessType string `json:"access_type"` // "operator" | "pengguna"
}

type verifyOTPRequest struct {
	ChallengeID string `json:"challenge_id"`
	OTP         string `json:"otp"`
	AccessType  string `json:"access_type"` // "operator" | "pengguna"
}

type joinRequest struct {
	CompanyID   string `json:"company_id"`
	CompanyName string `json:"company_name"`
	AccessCode  string `json:"access_code"`
	UserCode    string `json:"user_code"`
	FullName    string `json:"full_name"`
}

type forgotPasswordOTPRequest struct {
	Email string `json:"email"`
}

type forgotPasswordResetRequest struct {
	ChallengeID string `json:"challenge_id"`
	Email       string `json:"email"`
	OTP         string `json:"otp"`
	NewPassword string `json:"new_password"`
}

type forgotPasswordVerifyRequest struct {
	Email       string `json:"email"`
	OTP         string `json:"otp"`
	ChallengeID string `json:"challenge_id"`
}

type forgotPasswordConfirmRequest struct {
	Email       string `json:"email"`
	ResetToken  string `json:"reset_token"`
	NewPassword string `json:"new_password"`
}

// CheckAvailability handles POST /api/v1/auth/check-availability.
// Prevents duplicate email, company name, or full name before Firebase account creation.
func (c *AuthController) CheckAvailability(w http.ResponseWriter, r *http.Request) {
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}
	var req availabilityRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	if email := strings.ToLower(strings.TrimSpace(req.Email)); email != "" {
		exists, err := c.store.UserEmailExists(r.Context(), email)
		if err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		if exists {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Email sudah terdaftar dan tidak dapat digunakan lagi."})
			return
		}
	}

	if companyName := strings.TrimSpace(req.CompanyName); companyName != "" {
		exists, err := c.store.CompanyNameExists(r.Context(), companyName)
		if err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		if exists {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Nama perusahaan sudah terdaftar dan tidak dapat digunakan lagi."})
			return
		}
	}

	if fullName := strings.TrimSpace(req.FullName); fullName != "" {
		exists, err := c.store.UserDisplayNameExists(r.Context(), fullName)
		if err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		if exists {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Nama lengkap sudah digunakan dan tidak dapat dipakai lagi."})
			return
		}
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    map[string]bool{"available": true},
	})
}

// Bootstrap handles POST /api/v1/auth/bootstrap.
// Registers a new company, rejects duplicate company_name/email/full_name, writes users/{uid} with role="admin",
// and promotes the caller's Firebase identity to active company admin.
func (c *AuthController) Bootstrap(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}

	var req bootstrapRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	companyName := strings.TrimSpace(req.CompanyName)
	if companyName == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "company_name is required"})
		return
	}
	fullName := strings.TrimSpace(req.FullName)
	normalizedEmail := strings.ToLower(strings.TrimSpace(id.Email))

	if exists, err := c.store.CompanyNameExists(r.Context(), companyName); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	} else if exists {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Nama perusahaan sudah terdaftar dan tidak dapat digunakan lagi."})
		return
	}

	existingUser, err := c.store.GetUserByUID(r.Context(), id.UID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if existingUser == nil {
		if normalizedEmail != "" {
			if exists, err := c.store.UserEmailExists(r.Context(), normalizedEmail); err != nil {
				models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
				return
			} else if exists {
				models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Email sudah terdaftar dan tidak dapat digunakan lagi."})
				return
			}
		}
		if fullName != "" {
			if exists, err := c.store.UserDisplayNameExists(r.Context(), fullName); err != nil {
				models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
				return
			} else if exists {
				models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Nama lengkap sudah digunakan dan tidak dapat dipakai lagi."})
				return
			}
		}
	}

	if fullName == "" && existingUser != nil {
		fullName = existingUser.DisplayName
	}

	companyID, err := utils.NewUUIDv4()
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "failed to generate company id"})
		return
	}

	now := time.Now().UTC()
	company := models.CompanyProfile{
		ID:           companyID,
		Name:         companyName,
		NameLower:    strings.ToLower(companyName),
		CreatedByUID: id.UID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := c.store.SaveCompany(r.Context(), company); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.companySyncer != nil {
		_ = c.companySyncer.EnsureCompany(r.Context(), companyID, companyName)
	}

	userProfile := models.UserProfile{
		UID:              id.UID,
		Email:            normalizedEmail,
		DisplayName:      fullName,
		DisplayNameLower: strings.ToLower(fullName),
		Role:             "admin", // Pasti admin untuk pembuat akun perusahaan
		CompanyID:        companyID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := c.store.SaveUser(r.Context(), userProfile); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	userCode := strings.TrimSpace(req.AdminUserCode)
	if userCode == "" {
		userCode = "ADM-001"
	}
	member := models.CompanyMember{
		CompanyID:        companyID,
		FirebaseUID:      id.UID,
		UserCode:         userCode,
		DisplayName:      fullName,
		Email:            normalizedEmail,
		Role:             models.RoleAdmin,
		Scopes:           []models.Scope{models.ScopeSales, models.ScopeProcurement, models.ScopeTreasury, models.ScopeAssets},
		Status:           models.MemberStatusActive,
		BroadcastOptedIn: true,
		JoinedAt:         &now,
	}
	if err := c.store.UpsertMember(r.Context(), member); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.cache != nil {
		c.cache.Invalidate(id.UID)
	}

	models.WriteJSON(w, http.StatusCreated, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"company": company,
			"member":  member,
			"user":    userProfile,
		},
	})
}

// validateLoginAccess enforces RBAC for operator vs pengguna login before issuing or verifying OTP.
func (c *AuthController) validateLoginAccess(
	ctx context.Context,
	uid string,
	accessType string,
) (*models.UserProfile, *models.CompanyMember, *models.CompanyProfile, int, string) {
	normType := strings.ToLower(strings.TrimSpace(accessType))
	if normType == "" {
		normType = "pengguna"
	}

	userProfile, err := c.store.GetUserByUID(ctx, uid)
	if err != nil {
		return nil, nil, nil, http.StatusInternalServerError, err.Error()
	}

	member, err := c.store.GetMemberByUID(ctx, uid)
	if err != nil || member == nil {
		if normType == "operator" {
			return nil, nil, nil, http.StatusForbidden, "Akses ditolak: akun ini belum terdaftar sebagai Operator perusahaan."
		}
		return nil, nil, nil, http.StatusForbidden, "Akun ini belum terdaftar pada perusahaan mana pun. Silakan daftar terlebih dahulu."
	}

	if normType == "operator" {
		if userProfile != nil && strings.ToLower(strings.TrimSpace(userProfile.Role)) != "admin" {
			return nil, nil, nil, http.StatusForbidden, "Akses ditolak: akun ini terdaftar sebagai user, bukan admin/Operator. Silakan masuk lewat menu Pengguna."
		}
		if member.Role != models.RoleAdmin {
			return nil, nil, nil, http.StatusForbidden, "Akses ditolak: hanya akun dengan role admin yang dapat masuk melalui menu Operator."
		}
		if member.Status != models.MemberStatusActive {
			return nil, nil, nil, http.StatusForbidden, "Akses ditolak: akun Operator belum aktif atau telah dicabut."
		}
	} else {
		if (userProfile != nil && strings.ToLower(strings.TrimSpace(userProfile.Role)) == "admin") || member.Role == models.RoleAdmin {
			return nil, nil, nil, http.StatusForbidden, "Akun ini terdaftar sebagai Operator/Admin. Silakan masuk melalui menu Operator."
		}
		if member.Status == models.MemberStatusRevoked {
			return nil, nil, nil, http.StatusForbidden, "Akses akun Anda telah dicabut oleh Operator/Admin."
		}
	}

	company, _ := c.store.GetCompany(ctx, member.CompanyID)
	return userProfile, member, company, http.StatusOK, ""
}

// RequestLoginOTP handles POST /api/v1/auth/otp/request.
// Validates the caller's Firebase identity + RBAC, generates a 5-digit OTP, and immediately emails it via Resend.
func (c *AuthController) RequestLoginOTP(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.store == nil || c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "OTP authentication service is not configured"})
		return
	}

	var req loginOTPRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	userProfile, member, company, httpStatus, errMsg := c.validateLoginAccess(r.Context(), id.UID, req.AccessType)
	if errMsg != "" {
		models.WriteJSON(w, httpStatus, models.APIResponse{Success: false, Error: errMsg})
		return
	}

	targetEmail := strings.ToLower(strings.TrimSpace(id.Email))
	if targetEmail == "" {
		targetEmail = strings.ToLower(strings.TrimSpace(member.Email))
	}
	if !c.checkOTPRateLimit(w, r, targetEmail) {
		return
	}
	recipientName := member.DisplayName
	if recipientName == "" && userProfile != nil {
		recipientName = userProfile.DisplayName
	}
	companyName := ""
	if company != nil {
		companyName = company.Name
	}

	issued, err := c.otpSvc.IssueOTP(r.Context(), id.UID, targetEmail, recipientName, companyName, models.OTPPurposeLogin)
	if err != nil {
		var cooldownErr *services.OTPCooldownError
		if errors.As(err, &cooldownErr) {
			models.WriteJSON(w, http.StatusTooManyRequests, models.APIResponse{
				Success: false,
				Code:    "OTP_COOLDOWN",
				Error:   cooldownErr.Error(),
				Data: map[string]any{
					"otp_required":        true,
					"challenge_id":        cooldownErr.ChallengeID,
					"email_masked":        cooldownErr.EmailMasked,
					"expires_at":          cooldownErr.ExpiresAt,
					"resend_available_in": cooldownErr.ResendAvailableIn,
				},
			})
			return
		}
		statusCode := http.StatusInternalServerError
		if errors.Is(err, services.ErrOTPEmailSendFailed) {
			statusCode = http.StatusBadGateway
		}
		models.WriteJSON(w, statusCode, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"otp_required":        true,
			"challenge_id":        issued.ChallengeID,
			"email_masked":        issued.EmailMasked,
			"expires_at":          issued.ExpiresAt,
			"ttl_seconds":         issued.TTLSeconds,
			"resend_available_in": issued.ResendAvailableIn,
		},
	})
}

// VerifyLoginOTP handles POST /api/v1/auth/otp/verify.
// Verifies the 5-digit OTP, invalidates it after use, and returns the full session payload.
func (c *AuthController) VerifyLoginOTP(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.store == nil || c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "OTP authentication service is not configured"})
		return
	}

	var req verifyOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	userProfile, member, company, httpStatus, errMsg := c.validateLoginAccess(r.Context(), id.UID, req.AccessType)
	if errMsg != "" {
		models.WriteJSON(w, httpStatus, models.APIResponse{Success: false, Error: errMsg})
		return
	}

	targetEmail := strings.ToLower(strings.TrimSpace(id.Email))
	if targetEmail == "" {
		targetEmail = strings.ToLower(strings.TrimSpace(member.Email))
	}

	if _, err := c.otpSvc.VerifyOTP(r.Context(), req.ChallengeID, id.UID, targetEmail, models.OTPPurposeLogin, req.OTP); err != nil {
		statusCode := http.StatusForbidden
		if errors.Is(err, services.ErrOTPInvalid) {
			statusCode = http.StatusUnauthorized
		} else if errors.Is(err, services.ErrOTPMaxAttempts) {
			statusCode = http.StatusTooManyRequests
		}
		models.WriteJSON(w, statusCode, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  member.CompanyID,
			ActorCode:  member.UserCode,
			Action:     "auth.otp_verified",
			EntityType: "company_member",
			EntityID:   member.FirebaseUID,
			Metadata: map[string]any{
				"email": targetEmail,
				"role":  member.Role,
			},
		})
	}

	normAccessType := strings.ToLower(strings.TrimSpace(req.AccessType))
	if normAccessType == "" {
		if member.Role == models.RoleAdmin {
			normAccessType = "operator"
		} else {
			normAccessType = "pengguna"
		}
	}
	c.setVerifiedSessionCookie(w, models.VerifiedSession{
		FirebaseUID:   id.UID,
		Email:         targetEmail,
		CompanyID:     member.CompanyID,
		AccessType:    normAccessType,
		OTPVerifiedAt: time.Now().UTC(),
		ExpiresAt:     time.Now().UTC().Add(defaultSessionTTL),
	})

	respStatus := http.StatusOK
	if member.Status == models.MemberStatusPending {
		respStatus = http.StatusAccepted
	}
	models.WriteJSON(w, respStatus, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"verified":     true,
			"otp_verified": true,
			"access_type":  normAccessType,
			"company":      company,
			"member":       member,
			"user":         userProfile,
		},
	})
}

// GetOTPStatus handles GET /api/v1/auth/otp/status.
// Read-only endpoint that lets the frontend restore remaining OTP cooldown & active challenge metadata
// after a page refresh WITHOUT triggering a new Resend email.
func (c *AuthController) GetOTPStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "OTP authentication service is not configured"})
		return
	}

	targetEmail := strings.ToLower(strings.TrimSpace(id.Email))
	if c.store != nil {
		if member, err := c.store.GetMemberByUID(r.Context(), id.UID); err == nil && member != nil && targetEmail == "" {
			targetEmail = strings.ToLower(strings.TrimSpace(member.Email))
		}
	}

	status, err := c.otpSvc.GetActiveChallengeStatus(r.Context(), id.UID, targetEmail, models.OTPPurposeLogin)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if status == nil {
		models.WriteJSON(w, http.StatusOK, models.APIResponse{
			Success: true,
			Data: map[string]any{
				"active":       false,
				"email_masked": services.MaskEmail(targetEmail),
			},
		})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"active":              true,
			"challenge_id":        status.ChallengeID,
			"email_masked":        status.EmailMasked,
			"expires_at":          status.ExpiresAt,
			"ttl_seconds":         status.TTLSeconds,
			"resend_available_in": status.ResendAvailableIn,
		},
	})
}

// Logout handles POST /api/v1/auth/logout.
// Clears the HttpOnly OTP-verified session cookie.
func (c *AuthController) Logout(w http.ResponseWriter, r *http.Request) {
	c.clearVerifiedSessionCookie(w)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    map[string]bool{"logged_out": true},
	})
}

// GetMe handles GET /api/v1/auth/me.
// Returns the authenticated user's profile, membership, and company (used by session rehydration & LobbyView).
// Enforces OTP-verified HttpOnly session cookie so refreshing the page can NEVER bypass OTP verification.
func (c *AuthController) GetMe(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}

	sess, err := c.readVerifiedSessionCookie(r)
	if err != nil || sess == nil || sess.FirebaseUID != id.UID {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Code:    "OTP_REQUIRED",
			Error:   "Verifikasi OTP email diperlukan sebelum mengakses sesi.",
			Data: map[string]any{
				"otp_verified": false,
			},
		})
		return
	}

	userProfile, err := c.store.GetUserByUID(r.Context(), id.UID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	member, err := c.store.GetMemberByUID(r.Context(), id.UID)
	if err != nil || member == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Keanggotaan perusahaan tidak ditemukan."})
		return
	}
	company, _ := c.store.GetCompany(r.Context(), member.CompanyID)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"otp_verified": true,
			"access_type":  sess.AccessType,
			"company":      company,
			"member":       member,
			"user":         userProfile,
		},
	})
}

// Join handles POST /api/v1/members/join.
// Allows new users to request joining a company by company_name (or company_id).
// Writes users/{uid} with role="user" for new regular users and never downgrades existing active members.
func (c *AuthController) Join(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}

	var req joinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	companyID := strings.TrimSpace(req.CompanyID)
	companyName := strings.TrimSpace(req.CompanyName)
	accessCode := strings.TrimSpace(req.AccessCode)

	// If this user already has a membership record, preserve it and enforce RBAC without requiring company code.
	if existingMember, mErr := c.store.GetMemberByUID(r.Context(), id.UID); mErr == nil && existingMember != nil {
		if companyID != "" && existingMember.CompanyID != companyID {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
				Success: false,
				Error:   "Akun ini sudah terdaftar pada perusahaan lain.",
			})
			return
		}
		if existingMember.Role == models.RoleAdmin {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
				Success: false,
				Error:   "Akun ini terdaftar sebagai Operator/Admin. Silakan masuk melalui menu Operator.",
			})
			return
		}
		if existingMember.Status == models.MemberStatusRevoked {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
				Success: false,
				Error:   "Akses akun Anda telah dicabut oleh Operator/Admin.",
			})
			return
		}
		httpStatus := http.StatusAccepted
		if existingMember.Status == models.MemberStatusActive {
			httpStatus = http.StatusOK
		}
		models.WriteJSON(w, httpStatus, models.APIResponse{
			Success: true,
			Data:    existingMember,
		})
		return
	}

	var (
		company *models.CompanyProfile
		err     error
	)
	switch {
	case companyID != "":
		company, err = c.store.GetCompany(r.Context(), companyID)
		if err != nil || company == nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Perusahaan tidak ditemukan."})
			return
		}
	case companyName != "":
		company, err = c.store.GetCompanyByName(r.Context(), companyName)
		if err != nil || company == nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Perusahaan dengan nama tersebut tidak ditemukan."})
			return
		}
	case accessCode != "" && c.codePepper != "":
		codeHash := utils.HashCompanyCode(accessCode, c.codePepper)
		company, err = c.store.GetCompanyByCodeHash(r.Context(), codeHash)
		if err != nil || company == nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Perusahaan tidak ditemukan."})
			return
		}
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Nama perusahaan tujuan wajib diisi."})
		return
	}

	normalizedEmail := strings.ToLower(strings.TrimSpace(id.Email))
	fullName := strings.TrimSpace(req.FullName)

	existingUser, err := c.store.GetUserByUID(r.Context(), id.UID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if existingUser != nil && strings.ToLower(strings.TrimSpace(existingUser.Role)) == "admin" {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   "Akun ini memiliki role admin. Silakan masuk melalui menu Operator.",
		})
		return
	}
	if existingUser == nil {
		if normalizedEmail != "" {
			if exists, err := c.store.UserEmailExists(r.Context(), normalizedEmail); err != nil {
				models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
				return
			} else if exists {
				models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Email sudah terdaftar dan tidak dapat digunakan lagi."})
				return
			}
		}
		if fullName != "" {
			if exists, err := c.store.UserDisplayNameExists(r.Context(), fullName); err != nil {
				models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
				return
			} else if exists {
				models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "Nama lengkap sudah digunakan dan tidak dapat dipakai lagi."})
				return
			}
		}
		now := time.Now().UTC()
		if err := c.store.SaveUser(r.Context(), models.UserProfile{
			UID:              id.UID,
			Email:            normalizedEmail,
			DisplayName:      fullName,
			DisplayNameLower: strings.ToLower(fullName),
			Role:             "user", // Pasti user untuk pendaftar akun pengguna
			CompanyID:        company.ID,
			CreatedAt:        now,
			UpdatedAt:        now,
		}); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
	} else if fullName == "" {
		fullName = existingUser.DisplayName
	}

	userCode := strings.TrimSpace(req.UserCode)
	if userCode == "" {
		suffix := id.UID
		if len(suffix) > 6 {
			suffix = suffix[:6]
		}
		userCode = "STF-" + strings.ToUpper(suffix)
	}

	member := models.CompanyMember{
		CompanyID:        company.ID,
		FirebaseUID:      id.UID,
		UserCode:         userCode,
		DisplayName:      fullName,
		Email:            normalizedEmail,
		Role:             models.RoleStaff,
		Scopes:           []models.Scope{},
		Status:           models.MemberStatusPending,
		BroadcastOptedIn: false,
	}
	if err := c.store.UpsertMember(r.Context(), member); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.cache != nil {
		c.cache.Invalidate(id.UID)
	}

	models.WriteJSON(w, http.StatusAccepted, models.APIResponse{
		Success: true,
		Data:    member,
	})
}

// RequestForgotPasswordOTP handles POST /api/v1/auth/forgot-password/otp/request.
// Sends a 5-digit OTP to the registered user's email via Resend without leaking the OTP.
func (c *AuthController) RequestForgotPasswordOTP(w http.ResponseWriter, r *http.Request) {
	if c.store == nil || c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "OTP service is not configured"})
		return
	}

	var req forgotPasswordOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !utils.IsValidEmail(email) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Masukkan alamat email yang valid."})
		return
	}
	if !c.checkOTPRateLimit(w, r, email) {
		return
	}

	userProfile, err := c.store.GetUserByEmail(r.Context(), email)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if userProfile == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Akun dengan email tersebut tidak ditemukan."})
		return
	}

	var companyName string
	if member, mErr := c.store.GetMemberByUID(r.Context(), userProfile.UID); mErr == nil && member != nil {
		if member.Status == models.MemberStatusRevoked {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Akses akun Anda telah dicabut dan tidak dapat memperbarui password."})
			return
		}
		if comp, cErr := c.store.GetCompany(r.Context(), member.CompanyID); cErr == nil && comp != nil {
			companyName = comp.Name
		}
	}

	issued, err := c.otpSvc.IssueOTP(r.Context(), userProfile.UID, userProfile.Email, userProfile.DisplayName, companyName, models.OTPPurposePasswordReset)
	if err != nil {
		var cooldownErr *services.OTPCooldownError
		if errors.As(err, &cooldownErr) {
			models.WriteJSON(w, http.StatusTooManyRequests, models.APIResponse{
				Success: false,
				Code:    "OTP_COOLDOWN",
				Error:   cooldownErr.Error(),
				Data: map[string]any{
					"otp_required":        true,
					"challenge_id":        cooldownErr.ChallengeID,
					"email_masked":        cooldownErr.EmailMasked,
					"expires_at":          cooldownErr.ExpiresAt,
					"resend_available_in": cooldownErr.ResendAvailableIn,
				},
			})
			return
		}
		statusCode := http.StatusInternalServerError
		if errors.Is(err, services.ErrOTPEmailSendFailed) {
			statusCode = http.StatusBadGateway
		}
		models.WriteJSON(w, statusCode, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"otp_required":        true,
			"challenge_id":        issued.ChallengeID,
			"email_masked":        issued.EmailMasked,
			"expires_at":          issued.ExpiresAt,
			"ttl_seconds":         issued.TTLSeconds,
			"resend_available_in": issued.ResendAvailableIn,
		},
	})
}

// ResetPassword handles POST /api/v1/auth/forgot-password/reset.
// Verifies the 5-digit email OTP before updating the user's Firebase password.
func (c *AuthController) ResetPassword(w http.ResponseWriter, r *http.Request) {
	if c.store == nil || c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "OTP service is not configured"})
		return
	}
	if c.passwordUpdater == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "password updater not configured"})
		return
	}

	var req forgotPasswordResetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !utils.IsValidEmail(email) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Masukkan alamat email yang valid."})
		return
	}
	if err := validateNewPassword(req.NewPassword); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	userProfile, err := c.store.GetUserByEmail(r.Context(), email)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if userProfile == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Akun dengan email tersebut tidak ditemukan."})
		return
	}

	member, _ := c.store.GetMemberByUID(r.Context(), userProfile.UID)
	if member != nil && member.Status == models.MemberStatusRevoked {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Akses akun Anda telah dicabut dan tidak dapat memperbarui password."})
		return
	}

	if _, err := c.otpSvc.VerifyOTP(r.Context(), req.ChallengeID, userProfile.UID, userProfile.Email, models.OTPPurposePasswordReset, req.OTP); err != nil {
		statusCode := http.StatusForbidden
		if errors.Is(err, services.ErrOTPInvalid) {
			statusCode = http.StatusUnauthorized
		} else if errors.Is(err, services.ErrOTPMaxAttempts) {
			statusCode = http.StatusTooManyRequests
		}
		models.WriteJSON(w, statusCode, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	if err := c.passwordUpdater.UpdatePassword(r.Context(), userProfile.UID, req.NewPassword); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "Gagal memperbarui password. Silakan coba lagi."})
		return
	}
	if c.cache != nil {
		c.cache.Invalidate(userProfile.UID)
	}
	if c.auditLog != nil && member != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  member.CompanyID,
			ActorCode:  member.UserCode,
			Action:     "auth.password_reset",
			EntityType: "company_member",
			EntityID:   userProfile.UID,
			Metadata: map[string]any{
				"email": userProfile.Email,
				"role":  member.Role,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"email":   userProfile.Email,
			"updated": true,
		},
	})
}

const neutralForgotPasswordMessage = "Jika email terdaftar, kode OTP telah dikirim."

func (c *AuthController) ensureResetTokenService() *services.PasswordResetTokenService {
	if c.resetTokenSvc == nil {
		c.resetTokenSvc = services.NewPasswordResetTokenService(nil, passwordResetTokenTTL)
	}
	return c.resetTokenSvc
}

func (c *AuthController) resolveResetIdentity(ctx context.Context, email string) (uid, displayName, companyName string, revoked bool, err error) {
	normalized := strings.ToLower(strings.TrimSpace(email))

	if c.userLookup != nil {
		fbUser, lookupErr := c.userLookup.GetUserByEmail(ctx, normalized)
		if lookupErr != nil {
			return "", "", "", false, lookupErr
		}
		if fbUser == nil {
			return "", "", "", false, nil
		}
		uid = fbUser.UID
	}

	if c.store != nil {
		var userProfile *models.UserProfile
		if uid != "" {
			userProfile, _ = c.store.GetUserByUID(ctx, uid)
		} else {
			userProfile, err = c.store.GetUserByEmail(ctx, normalized)
			if err != nil {
				return "", "", "", false, err
			}
			if userProfile != nil {
				uid = userProfile.UID
			}
		}
		if userProfile != nil {
			displayName = userProfile.DisplayName
		}
		if uid != "" {
			if member, mErr := c.store.GetMemberByUID(ctx, uid); mErr == nil && member != nil {
				if member.Status == models.MemberStatusRevoked {
					return uid, displayName, "", true, nil
				}
				if displayName == "" {
					displayName = member.DisplayName
				}
				if comp, cErr := c.store.GetCompany(ctx, member.CompanyID); cErr == nil && comp != nil {
					companyName = comp.Name
				}
			}
		}
	}

	return uid, displayName, companyName, false, nil
}

// RequestForgotPassword handles POST /auth/forgot-password/request (and /api/v1/auth/forgot-password/request).
// Always returns a neutral HTTP 200 response to prevent email enumeration while enforcing rate limits & cooldown.
func (c *AuthController) RequestForgotPassword(w http.ResponseWriter, r *http.Request) {
	if c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "Layanan OTP belum dikonfigurasi."})
		return
	}

	var req forgotPasswordOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Format permintaan tidak valid."})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !utils.IsValidEmail(email) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Masukkan alamat email yang valid."})
		return
	}

	if !c.checkOTPRateLimit(w, r, email) {
		return
	}
	if c.dailyMailLimiter != nil {
		if ok, retry := c.dailyMailLimiter.Allow("daily:" + email); !ok {
			models.WriteJSON(w, http.StatusTooManyRequests, models.APIResponse{
				Success: false,
				Code:    "RATE_LIMITED",
				Error:   fmt.Sprintf("Batas harian permintaan reset kata sandi untuk email ini telah tercapai. Coba lagi dalam %d detik.", retry),
				Data:    map[string]any{"retry_after": retry},
			})
			return
		}
	}

	neutralResp := func() {
		models.WriteJSON(w, http.StatusOK, models.APIResponse{
			Success: true,
			Data: map[string]any{
				"message":             neutralForgotPasswordMessage,
				"resend_available_in": 60,
			},
		})
	}

	uid, displayName, companyName, revoked, err := c.resolveResetIdentity(r.Context(), email)
	if err != nil {
		log.Printf("forgot-password request lookup error: %v", err)
		neutralResp()
		return
	}
	if uid == "" || revoked {
		neutralResp()
		return
	}

	if _, err := c.otpSvc.IssueOTP(r.Context(), uid, email, displayName, companyName, models.OTPPurposePasswordReset); err != nil {
		var cooldownErr *services.OTPCooldownError
		if errors.As(err, &cooldownErr) {
			// Do not leak whether the email exists or send a duplicate email during cooldown.
			neutralResp()
			return
		}
		log.Printf("forgot-password request issue otp error for uid=%s: %v", uid, err)
	}

	neutralResp()
}

// VerifyForgotPasswordOTP handles POST /auth/forgot-password/verify (and /api/v1/auth/forgot-password/verify).
// Strictly requires OTP purpose == "password_reset", consumes the OTP (one-time use),
// and returns a short-lived cryptographic reset_token bound to the user's email & UID.
func (c *AuthController) VerifyForgotPasswordOTP(w http.ResponseWriter, r *http.Request) {
	if c.otpSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "Layanan OTP belum dikonfigurasi."})
		return
	}

	var req forgotPasswordVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Format permintaan tidak valid."})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !utils.IsValidEmail(email) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Masukkan alamat email yang valid."})
		return
	}
	cleanOTP := strings.TrimSpace(req.OTP)
	if !services.IsValidNumericOTP5(cleanOTP) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Kode OTP harus terdiri dari 5 digit angka."})
		return
	}

	var (
		challenge *models.OTPChallenge
		err       error
	)
	if strings.TrimSpace(req.ChallengeID) != "" {
		challenge, err = c.otpSvc.VerifyOTP(r.Context(), req.ChallengeID, "", email, models.OTPPurposePasswordReset, cleanOTP)
	} else {
		challenge, err = c.otpSvc.VerifyOTPByEmail(r.Context(), email, models.OTPPurposePasswordReset, cleanOTP)
	}
	if err != nil {
		statusCode := http.StatusForbidden
		if errors.Is(err, services.ErrOTPInvalid) {
			statusCode = http.StatusUnauthorized
		} else if errors.Is(err, services.ErrOTPMaxAttempts) {
			statusCode = http.StatusTooManyRequests
		}
		models.WriteJSON(w, statusCode, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	uid := strings.TrimSpace(challenge.FirebaseUID)
	if uid == "" {
		resolvedUID, _, _, _, lookupErr := c.resolveResetIdentity(r.Context(), email)
		if lookupErr == nil {
			uid = resolvedUID
		}
	}
	if uid == "" {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Akun tidak ditemukan atau tidak lagi aktif."})
		return
	}

	resetToken, expiresAt, err := c.ensureResetTokenService().Issue(r.Context(), uid, email)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "Gagal membuat token reset kata sandi."})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"verified":    true,
			"reset_token": resetToken,
			"expires_at":  expiresAt,
		},
	})
}

// ConfirmForgotPassword handles POST /auth/forgot-password/confirm (and /api/v1/auth/forgot-password/confirm).
// Validates the short-lived reset_token, updates the Firebase password via Admin SDK,
// immediately consumes the token, sets the OTP-verified session cookie so auto-login skips a second OTP,
// and writes a non-sensitive PASSWORD_RESET_COMPLETED audit log.
func (c *AuthController) ConfirmForgotPassword(w http.ResponseWriter, r *http.Request) {
	if c.passwordUpdater == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "Layanan pembaruan kata sandi belum dikonfigurasi."})
		return
	}

	var req forgotPasswordConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Format permintaan tidak valid."})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !utils.IsValidEmail(email) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Masukkan alamat email yang valid."})
		return
	}
	if strings.TrimSpace(req.ResetToken) == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Token reset kata sandi wajib disertakan."})
		return
	}
	if err := validateNewPassword(req.NewPassword); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	tokenSvc := c.ensureResetTokenService()
	rec, err := tokenSvc.Validate(r.Context(), email, req.ResetToken)
	if err != nil {
		statusCode := http.StatusForbidden
		if errors.Is(err, services.ErrResetTokenInvalid) {
			statusCode = http.StatusUnauthorized
		}
		models.WriteJSON(w, statusCode, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	var (
		userProfile *models.UserProfile
		member      *models.CompanyMember
		company     *models.CompanyProfile
	)
	if c.store != nil {
		userProfile, _ = c.store.GetUserByUID(r.Context(), rec.FirebaseUID)
		member, _ = c.store.GetMemberByUID(r.Context(), rec.FirebaseUID)
		if member != nil {
			if member.Status == models.MemberStatusRevoked {
				_ = tokenSvc.Consume(r.Context(), req.ResetToken)
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Akses akun Anda telah dicabut dan tidak dapat memperbarui password."})
				return
			}
			company, _ = c.store.GetCompany(r.Context(), member.CompanyID)
		}
	}

	if err := c.passwordUpdater.UpdatePassword(r.Context(), rec.FirebaseUID, req.NewPassword); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "Gagal memperbarui kata sandi. Silakan coba lagi."})
		return
	}

	// Immediately consume/delete reset_token so it cannot be reused.
	_ = tokenSvc.Consume(r.Context(), req.ResetToken)
	if c.cache != nil {
		c.cache.Invalidate(rec.FirebaseUID)
	}

	now := time.Now().UTC()
	companyID := ""
	actorCode := rec.FirebaseUID
	accessType := "pengguna"
	if member != nil {
		companyID = member.CompanyID
		if member.UserCode != "" {
			actorCode = member.UserCode
		}
		if member.Role == models.RoleAdmin {
			accessType = "operator"
		}
	}

	// Non-sensitive audit log: NEVER record OTP, reset_token, plaintext password, or raw email.
	log.Printf("audit: PASSWORD_RESET_COMPLETED uid=%s email=%s timestamp=%s", rec.FirebaseUID, services.MaskEmail(email), now.Format(time.RFC3339))
	if c.auditLog != nil && companyID != "" {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  companyID,
			ActorCode:  actorCode,
			Action:     "PASSWORD_RESET_COMPLETED",
			EntityType: "company_member",
			EntityID:   rec.FirebaseUID,
			Metadata: map[string]any{
				"email":     email,
				"timestamp": now.Format(time.RFC3339),
			},
		})
	}

	// Issue the HttpOnly OTP-verified session cookie so immediate post-reset auto-login
	// (signInWithEmailAndPassword + /auth/me) does NOT trigger a second login OTP email.
	c.setVerifiedSessionCookie(w, models.VerifiedSession{
		FirebaseUID:   rec.FirebaseUID,
		Email:         email,
		CompanyID:     companyID,
		AccessType:    accessType,
		OTPVerifiedAt: now,
		ExpiresAt:     now.Add(defaultSessionTTL),
	})

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"email":          email,
			"updated":        true,
			"otp_verified":   true,
			"skip_login_otp": true,
			"access_type":    accessType,
			"company":        company,
			"member":         member,
			"user":           userProfile,
		},
	})
}

func validateNewPassword(password string) error {
	if len(password) < 6 {
		return fmt.Errorf("Kata sandi baru minimal 6 karakter.")
	}
	var hasUpper, hasDigit, hasSymbol bool
	for _, ch := range password {
		switch {
		case unicode.IsUpper(ch):
			hasUpper = true
		case unicode.IsDigit(ch):
			hasDigit = true
		case !unicode.IsLetter(ch) && !unicode.IsDigit(ch):
			hasSymbol = true
		}
	}
	if !hasUpper {
		return fmt.Errorf("Kata sandi baru harus memiliki huruf besar.")
	}
	if !hasDigit {
		return fmt.Errorf("Kata sandi baru harus memiliki nomor.")
	}
	if !hasSymbol {
		return fmt.Errorf("Kata sandi baru harus memiliki simbol.")
	}
	return nil
}

func (c *AuthController) authenticateRaw(w http.ResponseWriter, r *http.Request) (*services.VerifiedIdentity, bool) {
	token, code, errMsg, ok := middleware.ExtractBearerToken(r)
	if !ok {
		log.Printf("auth: %s %s rejected status=%d code=%s", r.Method, r.URL.Path, http.StatusUnauthorized, code)
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Code: code, Error: errMsg})
		return nil, false
	}
	if c.verifier == nil {
		log.Printf("auth: %s %s rejected status=%d code=AUTH_NOT_CONFIGURED", r.Method, r.URL.Path, http.StatusServiceUnavailable)
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Code: "AUTH_NOT_CONFIGURED", Error: "auth verifier not configured"})
		return nil, false
	}
	id, err := c.verifier.VerifyIDToken(r.Context(), token)
	if err != nil {
		status, errCode, publicMsg, reason := middleware.ClassifyAuthError(err)
		log.Printf("auth: %s %s rejected status=%d code=%s reason=%s detail=%q", r.Method, r.URL.Path, status, errCode, reason, middleware.SanitizeAuthError(err, token))
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: errCode, Error: publicMsg})
		return nil, false
	}
	return id, true
}

func (c *AuthController) checkOTPRateLimit(w http.ResponseWriter, r *http.Request, email string) bool {
	if c.ipRateLimiter != nil {
		if ip := middleware.ExtractClientIP(r); ip != "" {
			if ok, retry := c.ipRateLimiter.Allow("ip:" + ip); !ok {
				models.WriteJSON(w, http.StatusTooManyRequests, models.APIResponse{
					Success: false,
					Code:    "RATE_LIMITED",
					Error:   fmt.Sprintf("Terlalu banyak permintaan OTP dari jaringan ini. Coba lagi dalam %d detik.", retry),
					Data:    map[string]any{"retry_after": retry},
				})
				return false
			}
		}
	}
	if c.mailRateLimiter != nil && email != "" {
		if ok, retry := c.mailRateLimiter.Allow("email:" + strings.ToLower(strings.TrimSpace(email))); !ok {
			models.WriteJSON(w, http.StatusTooManyRequests, models.APIResponse{
				Success: false,
				Code:    "RATE_LIMITED",
				Error:   fmt.Sprintf("Terlalu banyak permintaan OTP untuk email ini. Coba lagi dalam %d detik.", retry),
				Data:    map[string]any{"retry_after": retry},
			})
			return false
		}
	}
	return true
}

func (c *AuthController) signSessionPayload(sess models.VerifiedSession) (string, error) {
	raw, err := json.Marshal(sess)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(c.sessionSecret))
	mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

func (c *AuthController) verifySessionToken(token string) (*models.VerifiedSession, error) {
	parts := strings.SplitN(strings.TrimSpace(token), ".", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("malformed session token")
	}
	payloadB64, sigB64 := parts[0], parts[1]
	mac := hmac.New(sha256.New, []byte(c.sessionSecret))
	mac.Write([]byte(payloadB64))
	expectedSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil || !hmac.Equal(expectedSig, gotSig) {
		return nil, fmt.Errorf("invalid session signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, fmt.Errorf("invalid session encoding")
	}
	var sess models.VerifiedSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, fmt.Errorf("invalid session payload")
	}
	if sess.FirebaseUID == "" || time.Now().UTC().After(sess.ExpiresAt) {
		return nil, fmt.Errorf("session expired")
	}
	return &sess, nil
}

func (c *AuthController) sessionCookiePolicy() (http.SameSite, bool) {
	if c.isProduction {
		return http.SameSiteNoneMode, true
	}
	return http.SameSiteLaxMode, false
}

func (c *AuthController) setVerifiedSessionCookie(w http.ResponseWriter, sess models.VerifiedSession) {
	token, err := c.signSessionPayload(sess)
	if err != nil {
		return
	}
	sameSite, secure := c.sessionCookiePolicy()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  sess.ExpiresAt,
		MaxAge:   int(defaultSessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
	})
}

func (c *AuthController) clearVerifiedSessionCookie(w http.ResponseWriter) {
	sameSite, secure := c.sessionCookiePolicy()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
	})
}

func (c *AuthController) readVerifiedSessionCookie(r *http.Request) (*models.VerifiedSession, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie == nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, fmt.Errorf("missing session cookie")
	}
	return c.verifySessionToken(cookie.Value)
}
