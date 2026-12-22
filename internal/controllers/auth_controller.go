package controllers

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// AuthOnboardingStore abstracts Firestore persistence for bootstrap, verification, and member join flows.
type AuthOnboardingStore interface {
	SaveCompany(ctx context.Context, company models.CompanyProfile) error
	GetCompany(ctx context.Context, companyID string) (*models.CompanyProfile, error)
	GetCompanyByCodeHash(ctx context.Context, codeHash string) (*models.CompanyProfile, error)
	CompanyNameExists(ctx context.Context, name string) (bool, error)
	UpsertMember(ctx context.Context, m models.CompanyMember) error
	GetMemberByUID(ctx context.Context, firebaseUID string) (*models.CompanyMember, error)
	GetMemberByCompanyEmail(ctx context.Context, companyID, email string) (*models.CompanyMember, error)
	SaveUser(ctx context.Context, u models.UserProfile) error
	GetUserByUID(ctx context.Context, uid string) (*models.UserProfile, error)
	UserEmailExists(ctx context.Context, email string) (bool, error)
	UserDisplayNameExists(ctx context.Context, displayName string) (bool, error)
}

const passwordResetTokenTTL = 10 * time.Minute

// CompanySyncer mirrors newly bootstrapped companies into PostgreSQL.
type CompanySyncer interface {
	EnsureCompany(ctx context.Context, companyID, name string) error
}

// AuthController handles onboarding, availability check, operator verification, password reset, and member join flows.
type AuthController struct {
	verifier        RawTokenVerifier
	passwordUpdater PasswordUpdater
	companySyncer   CompanySyncer
	store           AuthOnboardingStore
	cache           *middleware.MemberCache
	auditLog        AuditLogger
	codePepper      string
	rotationDays    int
}

// SetCompanySyncer attaches an optional PostgreSQL company row syncer called during Bootstrap.
func (c *AuthController) SetCompanySyncer(syncer CompanySyncer) {
	c.companySyncer = syncer
}

// SetPasswordUpdater attaches the Firebase Admin password updater used by forgot-password reset.
func (c *AuthController) SetPasswordUpdater(updater PasswordUpdater) {
	c.passwordUpdater = updater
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
	return &AuthController{
		verifier:     verifier,
		store:        store,
		cache:        cache,
		codePepper:   strings.TrimSpace(codePepper),
		rotationDays: rotationDays,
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

type operatorVerifyRequest struct {
	CompanyName string `json:"company_name"`
	AccessCode  string `json:"access_code"`
}

type joinRequest struct {
	CompanyID  string `json:"company_id"`
	AccessCode string `json:"access_code"`
	UserCode   string `json:"user_code"`
	FullName   string `json:"full_name"`
}

type forgotPasswordVerifyRequest struct {
	CompanyName string `json:"company_name"`
	AccessCode  string `json:"access_code"`
}

type forgotPasswordResetRequest struct {
	ResetToken  string `json:"reset_token"`
	CompanyName string `json:"company_name"`
	AccessCode  string `json:"access_code"`
	Email       string `json:"email"`
	NewPassword string `json:"new_password"`
}

type passwordResetClaims struct {
	CompanyID string `json:"cid"`
	CycleID   string `json:"cyc"`
	ExpiresAt int64  `json:"exp"`
	Nonce     string `json:"n"`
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
	if c.codePepper == "" {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "CODE_PEPPER is not configured"})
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
	initialCode, err := randomAccessCode()
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "failed to generate initial access code"})
		return
	}

	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(c.rotationDays) * 24 * time.Hour)
	cycleID := fmt.Sprintf("init-%s", now.Format("20060102"))

	company := models.CompanyProfile{
		ID:             companyID,
		Name:           companyName,
		NameLower:      strings.ToLower(companyName),
		ActiveCodeHash: utils.HashCompanyCode(initialCode, c.codePepper),
		CodeCycleID:    cycleID,
		CodeExpiresAt:  &expiresAt,
		CreatedByUID:   id.UID,
		CreatedAt:      now,
		UpdatedAt:      now,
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
			"company":      company,
			"member":       member,
			"user":         userProfile,
			"initial_code": initialCode,
		},
	})
}

// VerifyOperator handles POST /api/v1/auth/operator/verify.
// Strictly checks Firestore role ("admin") and active company membership before granting Operator access.
func (c *AuthController) VerifyOperator(w http.ResponseWriter, r *http.Request) {
	id, ok := c.authenticateRaw(w, r)
	if !ok {
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}
	if c.codePepper == "" {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "CODE_PEPPER is not configured"})
		return
	}

	var req operatorVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	companyName := strings.TrimSpace(req.CompanyName)
	accessCode := strings.TrimSpace(req.AccessCode)
	if companyName == "" || accessCode == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Nama perusahaan dan kode perusahaan wajib diisi."})
		return
	}

	userProfile, err := c.store.GetUserByUID(r.Context(), id.UID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if userProfile != nil && strings.ToLower(strings.TrimSpace(userProfile.Role)) != "admin" {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   "Akses ditolak: akun ini terdaftar sebagai user, bukan admin/Operator. Silakan masuk lewat menu Pengguna.",
		})
		return
	}

	member, err := c.store.GetMemberByUID(r.Context(), id.UID)
	if err != nil || member == nil {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   "Akses ditolak: akun ini belum terdaftar sebagai Operator perusahaan.",
		})
		return
	}
	if member.Role != models.RoleAdmin {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   "Akses ditolak: hanya akun dengan role admin yang dapat masuk melalui menu Operator.",
		})
		return
	}
	if member.Status != models.MemberStatusActive {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   "Akses ditolak: akun Operator belum aktif atau telah dicabut.",
		})
		return
	}

	company, err := c.store.GetCompany(r.Context(), member.CompanyID)
	if err != nil || company == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Perusahaan tidak ditemukan."})
		return
	}
	if !strings.EqualFold(strings.TrimSpace(company.Name), companyName) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Nama perusahaan tidak sesuai dengan akun Operator ini."})
		return
	}
	if company.CodeExpiresAt != nil && time.Now().UTC().After(*company.CodeExpiresAt) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Kode perusahaan sudah kedaluwarsa."})
		return
	}
	if !utils.VerifyCompanyCode(accessCode, c.codePepper, company.ActiveCodeHash) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Kode perusahaan tidak valid."})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"company": company,
			"member":  member,
			"user":    userProfile,
		},
	})
}

// Join handles POST /api/v1/members/join.
// Supports joining with access_code alone (lookup by HMAC hash) or with company_id + access_code.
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
	if c.codePepper == "" {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "CODE_PEPPER is not configured"})
		return
	}

	var req joinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	companyID := strings.TrimSpace(req.CompanyID)
	accessCode := strings.TrimSpace(req.AccessCode)
	if accessCode == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "access_code is required"})
		return
	}

	var (
		company *models.CompanyProfile
		err     error
	)
	if companyID != "" {
		company, err = c.store.GetCompany(r.Context(), companyID)
		if err != nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "company not found"})
			return
		}
	} else {
		codeHash := utils.HashCompanyCode(accessCode, c.codePepper)
		company, err = c.store.GetCompanyByCodeHash(r.Context(), codeHash)
		if err != nil || company == nil {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Kode perusahaan tidak valid atau tidak ditemukan."})
			return
		}
	}

	if company.CodeExpiresAt != nil && time.Now().UTC().After(*company.CodeExpiresAt) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Kode perusahaan sudah kedaluwarsa."})
		return
	}
	if !utils.VerifyCompanyCode(accessCode, c.codePepper, company.ActiveCodeHash) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Kode perusahaan tidak valid."})
		return
	}

	// If this user already has a membership record, preserve it and enforce RBAC.
	if existingMember, mErr := c.store.GetMemberByUID(r.Context(), id.UID); mErr == nil && existingMember != nil {
		if existingMember.CompanyID != company.ID {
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
		userProfile, _ := c.store.GetUserByUID(r.Context(), id.UID)
		httpStatus := http.StatusAccepted
		if existingMember.Status == models.MemberStatusActive {
			httpStatus = http.StatusOK
		}
		models.WriteJSON(w, httpStatus, models.APIResponse{
			Success: true,
			Data:    existingMember,
		})
		_ = userProfile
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

// VerifyForgotPassword handles POST /api/v1/auth/forgot-password/verify.
// Confirms that the provided company_name and active access_code match before allowing password update.
func (c *AuthController) VerifyForgotPassword(w http.ResponseWriter, r *http.Request) {
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}
	if c.codePepper == "" {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "CODE_PEPPER is not configured"})
		return
	}

	var req forgotPasswordVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	company, httpStatus, errMsg := c.validateCompanyForReset(r.Context(), req.CompanyName, req.AccessCode)
	if company == nil {
		models.WriteJSON(w, httpStatus, models.APIResponse{Success: false, Error: errMsg})
		return
	}

	expiresAt := time.Now().UTC().Add(passwordResetTokenTTL)
	resetToken, err := signPasswordResetToken(company.ID, company.CodeCycleID, c.codePepper, expiresAt)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal membuat token verifikasi reset password"})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"valid":        true,
			"company_id":   company.ID,
			"company_name": company.Name,
			"reset_token":  resetToken,
			"expires_at":   expiresAt,
		},
	})
}

// ResetPassword handles POST /api/v1/auth/forgot-password/reset.
// Re-verifies the company name, active code, and signed reset token before updating the member's Firebase password.
func (c *AuthController) ResetPassword(w http.ResponseWriter, r *http.Request) {
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "onboarding store not configured"})
		return
	}
	if c.codePepper == "" {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "CODE_PEPPER is not configured"})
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

	resetToken := strings.TrimSpace(req.ResetToken)
	if resetToken == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Token verifikasi perusahaan wajib diisi."})
		return
	}

	company, httpStatus, errMsg := c.validateCompanyForReset(r.Context(), req.CompanyName, req.AccessCode)
	if company == nil {
		models.WriteJSON(w, httpStatus, models.APIResponse{Success: false, Error: errMsg})
		return
	}

	claims, err := verifyPasswordResetToken(resetToken, c.codePepper)
	if err != nil {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Token verifikasi tidak valid atau sudah kedaluwarsa. Silakan verifikasi ulang perusahaan."})
		return
	}
	if claims.CompanyID != company.ID || claims.CycleID != company.CodeCycleID {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Token verifikasi tidak sesuai dengan kode perusahaan aktif saat ini."})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") || !strings.Contains(email, ".") {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Masukkan alamat email yang valid."})
		return
	}
	if err := validateNewPassword(req.NewPassword); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	member, err := c.store.GetMemberByCompanyEmail(r.Context(), company.ID, email)
	if err != nil || member == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Akun dengan email tersebut tidak terdaftar di perusahaan ini."})
		return
	}
	if member.Status == models.MemberStatusRevoked {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "Akses akun Anda telah dicabut dan tidak dapat memperbarui password."})
		return
	}

	if err := c.passwordUpdater.UpdatePassword(r.Context(), member.FirebaseUID, req.NewPassword); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "Gagal memperbarui password. Silakan coba lagi."})
		return
	}
	if c.cache != nil {
		c.cache.Invalidate(member.FirebaseUID)
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  company.ID,
			ActorCode:  member.UserCode,
			Action:     "auth.password_reset",
			EntityType: "company_member",
			EntityID:   member.FirebaseUID,
			Metadata: map[string]any{
				"email": member.Email,
				"role":  member.Role,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"email":        member.Email,
			"company_name": company.Name,
			"updated":      true,
		},
	})
}

func (c *AuthController) validateCompanyForReset(ctx context.Context, rawName, rawCode string) (*models.CompanyProfile, int, string) {
	companyName := strings.TrimSpace(rawName)
	accessCode := strings.TrimSpace(rawCode)
	if companyName == "" || accessCode == "" {
		return nil, http.StatusBadRequest, "Nama perusahaan dan kode perusahaan wajib diisi."
	}

	codeHash := utils.HashCompanyCode(accessCode, c.codePepper)
	company, err := c.store.GetCompanyByCodeHash(ctx, codeHash)
	if err != nil || company == nil {
		return nil, http.StatusForbidden, "Nama perusahaan atau kode perusahaan tidak valid."
	}
	if company.CodeExpiresAt != nil && time.Now().UTC().After(*company.CodeExpiresAt) {
		return nil, http.StatusForbidden, "Kode perusahaan sudah kedaluwarsa."
	}
	if !utils.VerifyCompanyCode(accessCode, c.codePepper, company.ActiveCodeHash) {
		return nil, http.StatusForbidden, "Nama perusahaan atau kode perusahaan tidak valid."
	}
	if !strings.EqualFold(strings.TrimSpace(company.Name), companyName) {
		return nil, http.StatusForbidden, "Nama perusahaan atau kode perusahaan tidak valid."
	}
	return company, http.StatusOK, ""
}

func signPasswordResetToken(companyID, cycleID, pepper string, expiresAt time.Time) (string, error) {
	nonceBytes := make([]byte, 8)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", err
	}
	claims := passwordResetClaims{
		CompanyID: companyID,
		CycleID:   cycleID,
		ExpiresAt: expiresAt.Unix(),
		Nonce:     hex.EncodeToString(nonceBytes),
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, []byte(pepper+":password-reset"))
	mac.Write([]byte(encodedPayload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return encodedPayload + "." + sig, nil
}

func verifyPasswordResetToken(token, pepper string) (*passwordResetClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("malformed token")
	}
	mac := hmac.New(sha256.New, []byte(pepper+":password-reset"))
	mac.Write([]byte(parts[0]))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(parts[1])), []byte(expectedSig)) {
		return nil, fmt.Errorf("invalid signature")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid payload encoding")
	}
	var claims passwordResetClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("invalid payload json")
	}
	if time.Now().UTC().Unix() > claims.ExpiresAt {
		return nil, fmt.Errorf("token expired")
	}
	return &claims, nil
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
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(header, "Bearer ") {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "missing or invalid Authorization Bearer header"})
		return nil, false
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "empty Firebase ID token"})
		return nil, false
	}
	if c.verifier == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "auth verifier not configured"})
		return nil, false
	}
	id, err := c.verifier.VerifyIDToken(r.Context(), token)
	if err != nil {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "invalid or expired token"})
		return nil, false
	}
	return id, true
}

func randomAccessCode() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ARUNA-" + strings.ToUpper(hex.EncodeToString(b)), nil
}
