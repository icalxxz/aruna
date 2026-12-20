package controllers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
	"backend/internal/utils"
)

// RawTokenVerifier verifies a Firebase ID Token without requiring an active membership record.
type RawTokenVerifier interface {
	VerifyIDToken(ctx context.Context, idToken string) (*services.VerifiedIdentity, error)
}

// AuthOnboardingStore abstracts Firestore persistence for bootstrap and member join flows.
type AuthOnboardingStore interface {
	SaveCompany(ctx context.Context, company models.CompanyProfile) error
	GetCompany(ctx context.Context, companyID string) (*models.CompanyProfile, error)
	UpsertMember(ctx context.Context, m models.CompanyMember) error
}

// AuthController handles POST /api/v1/auth/bootstrap and POST /api/v1/members/join.
type AuthController struct {
	verifier     RawTokenVerifier
	store        AuthOnboardingStore
	cache        *middleware.MemberCache
	codePepper   string
	rotationDays int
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

type bootstrapRequest struct {
	CompanyName   string `json:"company_name"`
	AdminUserCode string `json:"admin_user_code"`
}

type joinRequest struct {
	CompanyID  string `json:"company_id"`
	AccessCode string `json:"access_code"`
	UserCode   string `json:"user_code"`
}

// Bootstrap handles POST /api/v1/auth/bootstrap.
// Registers a new company and promotes the caller's Firebase identity to active admin.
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

	companyID, err := randomPrefixedID("comp")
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

	userCode := strings.TrimSpace(req.AdminUserCode)
	if userCode == "" {
		userCode = "ADM-001"
	}
	member := models.CompanyMember{
		CompanyID:        companyID,
		FirebaseUID:      id.UID,
		UserCode:         userCode,
		Email:            id.Email,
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
			"initial_code": initialCode,
		},
	})
}

// Join handles POST /api/v1/members/join.
// Validates the active company access code and creates a pending staff membership.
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
	if companyID == "" || accessCode == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "company_id and access_code are required"})
		return
	}

	company, err := c.store.GetCompany(r.Context(), companyID)
	if err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "company not found"})
		return
	}
	if company.CodeExpiresAt != nil && time.Now().UTC().After(*company.CodeExpiresAt) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "company access code has expired"})
		return
	}
	if !utils.VerifyCompanyCode(accessCode, c.codePepper, company.ActiveCodeHash) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "invalid company access code"})
		return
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
		CompanyID:        companyID,
		FirebaseUID:      id.UID,
		UserCode:         userCode,
		Email:            id.Email,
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

func randomPrefixedID(prefix string) (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(b), nil
}

func randomAccessCode() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ARUNA-" + strings.ToUpper(hex.EncodeToString(b)), nil
}
