package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
)

// MemberStore abstracts Firestore membership persistence for unit testing.
type MemberStore interface {
	UpsertMember(ctx context.Context, m models.CompanyMember) error
	RevokeMember(ctx context.Context, companyID, firebaseUID string) error
}

// MemberController handles member approval and revocation endpoints.
type MemberController struct {
	store MemberStore
	cache *middleware.MemberCache
}

// NewMemberController constructs a MemberController.
func NewMemberController(store MemberStore, cache *middleware.MemberCache) *MemberController {
	return &MemberController{store: store, cache: cache}
}

type approveMemberRequest struct {
	Email            string         `json:"email"`
	UserCode         string         `json:"user_code"`
	Role             models.Role    `json:"role"`
	Scopes           []models.Scope `json:"scopes"`
	BroadcastOptedIn bool           `json:"broadcast_opted_in"`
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
		Email:            strings.TrimSpace(req.Email),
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
	if c.cache != nil {
		c.cache.Invalidate(targetUID)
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

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]string{
			"firebase_uid": targetUID,
			"status":       string(models.MemberStatusRevoked),
		},
	})
}
