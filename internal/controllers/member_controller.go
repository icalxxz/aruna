package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
)

// MemberStore abstracts Firestore membership persistence for unit testing.
type MemberStore interface {
	UpsertMember(ctx context.Context, m models.CompanyMember) error
	RevokeMember(ctx context.Context, companyID, firebaseUID string) error
	ListMembersByCompany(ctx context.Context, companyID, statusFilter string) ([]models.CompanyMember, error)
	GetMemberByCompanyEmail(ctx context.Context, companyID, email string) (*models.CompanyMember, error)
	UpdateUserRole(ctx context.Context, uid, role string) error
	UpdateUserPhoto(ctx context.Context, uid, photoURL string) error
	UpdateUserDisplayName(ctx context.Context, uid, companyID, displayName string) error
	UserDisplayNameExistsExcludingUID(ctx context.Context, displayName, excludeUID string) (bool, error)
}

// MemberController handles member listing, approval (by UID or email), and revocation endpoints.
type MemberController struct {
	store    MemberStore
	cache    *middleware.MemberCache
	auditLog AuditLogger
}

// NewMemberController constructs a MemberController.
func NewMemberController(store MemberStore, cache *middleware.MemberCache) *MemberController {
	return &MemberController{store: store, cache: cache}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *MemberController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

type approveMemberRequest struct {
	Email            string         `json:"email"`
	UserCode         string         `json:"user_code"`
	Role             models.Role    `json:"role"`
	Scopes           []models.Scope `json:"scopes"`
	BroadcastOptedIn bool           `json:"broadcast_opted_in"`
}

// ListMembers handles GET /api/v1/members?status=pending|active|revoked (admin only).
func (c *MemberController) ListMembers(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "member store not configured"})
		return
	}
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	switch statusFilter {
	case "", string(models.MemberStatusPending), string(models.MemberStatusActive), string(models.MemberStatusRevoked):
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid status filter"})
		return
	}

	members, err := c.store.ListMembersByCompany(r.Context(), ac.CompanyID, statusFilter)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: members})
}

// ApproveMemberByEmail handles POST /api/v1/members/approve-by-email (admin only).
// Resolves the target member using only their email within the admin's company (no Firebase UID required).
func (c *MemberController) ApproveMemberByEmail(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "member store not configured"})
		return
	}

	var req approveMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "email is required"})
		return
	}
	if req.Role != models.RoleAdmin && req.Role != models.RoleSupervisor && req.Role != models.RoleStaff {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid role"})
		return
	}

	existing, err := c.store.GetMemberByCompanyEmail(r.Context(), ac.CompanyID, email)
	if err != nil || existing == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Anggota dengan email tersebut belum ditemukan pada perusahaan ini."})
		return
	}

	userCode := strings.TrimSpace(req.UserCode)
	if userCode == "" {
		userCode = existing.UserCode
	}
	if userCode == "" {
		suffix := existing.FirebaseUID
		if len(suffix) > 6 {
			suffix = suffix[:6]
		}
		userCode = "STF-" + strings.ToUpper(suffix)
	}

	now := time.Now().UTC()
	scopes := req.Scopes
	if scopes == nil {
		scopes = []models.Scope{}
	}
	roleScope := existing.RoleScope
	hasExplicitDelegation := strings.TrimSpace(existing.RoleID) != "" || len(existing.Permissions) > 0
	if req.Role == models.RoleAdmin {
		if roleScope == "" {
			roleScope = models.RoleScopeOwner
		}
	} else if req.Role == models.RoleSupervisor {
		if roleScope == "" || (roleScope == models.RoleScopeViewer && !hasExplicitDelegation) {
			roleScope = models.RoleScopeDivisionAdmin
		}
	} else if req.Role == models.RoleStaff {
		if len(scopes) > 0 && (roleScope == "" || (roleScope == models.RoleScopeViewer && !hasExplicitDelegation)) {
			roleScope = models.RoleScopeMaker
		} else if roleScope == "" {
			roleScope = models.RoleScopeViewer
		}
	}
	member := models.CompanyMember{
		CompanyID:        ac.CompanyID,
		FirebaseUID:      existing.FirebaseUID,
		UserCode:         userCode,
		DisplayName:      existing.DisplayName,
		Email:            email,
		Role:             req.Role,
		Scopes:           scopes,
		Status:           models.MemberStatusActive,
		Group:            existing.Group,
		Division:         existing.Division,
		RoleScope:        roleScope,
		RoleID:           existing.RoleID,
		Permissions:      existing.Permissions,
		MemberVersion:    existing.MemberVersion,
		BroadcastOptedIn: req.BroadcastOptedIn,
		JoinedAt:         &now,
	}

	if err := c.store.UpsertMember(r.Context(), member); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	firestoreRole := "user"
	if req.Role == models.RoleAdmin {
		firestoreRole = "admin"
	}
	_ = c.store.UpdateUserRole(r.Context(), existing.FirebaseUID, firestoreRole)
	if c.cache != nil {
		c.cache.Invalidate(existing.FirebaseUID)
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "member.approve",
			EntityType: "company_member",
			EntityID:   existing.FirebaseUID,
			Metadata: map[string]any{
				"user_code":          member.UserCode,
				"email":              member.Email,
				"role":               member.Role,
				"scopes":             member.Scopes,
				"broadcast_opted_in": member.BroadcastOptedIn,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: member})
}

// RevokeMemberByEmail handles DELETE /api/v1/members/by-email?email=... (admin only).
func (c *MemberController) RevokeMemberByEmail(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "member store not configured"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("email")))
	if email == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "email query parameter is required"})
		return
	}
	existing, err := c.store.GetMemberByCompanyEmail(r.Context(), ac.CompanyID, email)
	if err != nil || existing == nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "Anggota dengan email tersebut tidak ditemukan."})
		return
	}
	if err := c.store.RevokeMember(r.Context(), ac.CompanyID, existing.FirebaseUID); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.cache != nil {
		c.cache.Invalidate(existing.FirebaseUID)
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "member.revoke",
			EntityType: "company_member",
			EntityID:   existing.FirebaseUID,
			Metadata: map[string]any{
				"email":  email,
				"status": models.MemberStatusRevoked,
			},
		})
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]string{
			"firebase_uid": existing.FirebaseUID,
			"email":        email,
			"status":       string(models.MemberStatusRevoked),
		},
	})
}

// ApproveMember handles POST /api/v1/members/{uid}/approve (admin only).
func (c *MemberController) ApproveMember(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "member store not configured"})
		return
	}

	targetUID := strings.TrimSpace(r.PathValue("uid"))
	if targetUID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "uid path parameter is required"})
		return
	}

	var req approveMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	if req.Role != models.RoleAdmin && req.Role != models.RoleSupervisor && req.Role != models.RoleStaff {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid role"})
		return
	}

	now := time.Now().UTC()
	member := models.CompanyMember{
		CompanyID:        ac.CompanyID,
		FirebaseUID:      targetUID,
		UserCode:         strings.TrimSpace(req.UserCode),
		Email:            strings.ToLower(strings.TrimSpace(req.Email)),
		Role:             req.Role,
		Scopes:           req.Scopes,
		Status:           models.MemberStatusActive,
		BroadcastOptedIn: req.BroadcastOptedIn,
		JoinedAt:         &now,
	}

	if err := c.store.UpsertMember(r.Context(), member); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	firestoreRole := "user"
	if req.Role == models.RoleAdmin {
		firestoreRole = "admin"
	}
	_ = c.store.UpdateUserRole(r.Context(), targetUID, firestoreRole)
	if c.cache != nil {
		c.cache.Invalidate(targetUID)
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "member.approve",
			EntityType: "company_member",
			EntityID:   targetUID,
			Metadata: map[string]any{
				"user_code":          member.UserCode,
				"email":              member.Email,
				"role":               member.Role,
				"scopes":             member.Scopes,
				"broadcast_opted_in": member.BroadcastOptedIn,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: member})
}

// RevokeMember handles DELETE /api/v1/members/{uid} (admin only) and immediately invalidates cache.
func (c *MemberController) RevokeMember(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "member store not configured"})
		return
	}

	targetUID := strings.TrimSpace(r.PathValue("uid"))
	if targetUID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "uid path parameter is required"})
		return
	}

	if err := c.store.RevokeMember(r.Context(), ac.CompanyID, targetUID); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.cache != nil {
		c.cache.Invalidate(targetUID)
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "member.revoke",
			EntityType: "company_member",
			EntityID:   targetUID,
			Metadata: map[string]any{
				"status": models.MemberStatusRevoked,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]string{
			"firebase_uid": targetUID,
			"status":       string(models.MemberStatusRevoked),
		},
	})
}

type updateMyProfileRequest struct {
	DisplayName *string `json:"display_name"`
	PhotoURL    *string `json:"photo_url"`
}

// UpdateMyProfile handles PATCH /api/v1/profile for any active authenticated member.
func (c *MemberController) UpdateMyProfile(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "member store not configured"})
		return
	}

	var req updateMyProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	if req.DisplayName == nil && req.PhotoURL == nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "tidak ada data profil yang diubah"})
		return
	}

	respData := map[string]string{
		"uid": ac.FirebaseUID,
	}

	if req.DisplayName != nil {
		cleanName := strings.TrimSpace(*req.DisplayName)
		if len(cleanName) < 2 || len(cleanName) > 120 {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "nama lengkap harus 2 sampai 120 karakter"})
			return
		}
		exists, err := c.store.UserDisplayNameExistsExcludingUID(r.Context(), cleanName, ac.FirebaseUID)
		if err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		if exists {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "nama lengkap sudah digunakan oleh akun lain"})
			return
		}
		if err := c.store.UpdateUserDisplayName(r.Context(), ac.FirebaseUID, ac.CompanyID, cleanName); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		respData["display_name"] = cleanName
	}

	if req.PhotoURL != nil {
		photo := strings.TrimSpace(*req.PhotoURL)
		if len(photo) > 250*1024 {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "ukuran foto profil maksimal 250 KB"})
			return
		}
		if photo != "" &&
			!strings.HasPrefix(photo, "https://") &&
			!strings.HasPrefix(photo, "http://") &&
			!strings.HasPrefix(photo, "data:image/png;base64,") &&
			!strings.HasPrefix(photo, "data:image/jpeg;base64,") &&
			!strings.HasPrefix(photo, "data:image/webp;base64,") {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "format foto profil harus berupa URL http/https atau gambar PNG/JPEG/WebP"})
			return
		}

		if err := c.store.UpdateUserPhoto(r.Context(), ac.FirebaseUID, photo); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		respData["photo_url"] = photo
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    respData,
	})
}
