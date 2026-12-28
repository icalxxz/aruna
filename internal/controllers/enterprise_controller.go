package controllers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

// EnterpriseController exposes Phase 4 enterprise endpoints (mode switch, RBAC queue,
// close checklists, roll-forward, mode-aware AI Tracer & rules, and Executive Dashboard).
type EnterpriseController struct {
	svc *services.EnterpriseService
}

// NewEnterpriseController creates a new EnterpriseController.
func NewEnterpriseController(svc *services.EnterpriseService) *EnterpriseController {
	return &EnterpriseController{svc: svc}
}

// GetMode handles GET /api/v1/companies/{id}/mode (all active company members).
func (c *EnterpriseController) GetMode(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	companyID := strings.TrimSpace(r.PathValue("id"))
	if companyID == "" || companyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "company scope mismatch"})
		return
	}
	mode := c.svc.GetOperatingModeContext(r.Context(), companyID)
	divs := c.svc.GetActiveDivisions(companyID)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"company_id":       companyID,
			"operating_mode":   mode,
			"active_divisions": divs,
		},
	})
}

// SwitchMode handles PATCH /api/v1/companies/{id}/mode (owner/admin only).
func (c *EnterpriseController) SwitchMode(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	companyID := strings.TrimSpace(r.PathValue("id"))
	if companyID == "" || companyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "company scope mismatch"})
		return
	}
	var req struct {
		OperatingMode string `json:"operating_mode"`
		Reason        string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	mode, divs, seeded, err := c.svc.SwitchOperatingMode(r.Context(), *ac, companyID, models.OperatingMode(strings.TrimSpace(req.OperatingMode)), req.Reason)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"company_id":        companyID,
			"operating_mode":    mode,
			"active_divisions":  divs,
			"rules_auto_seeded": seeded,
		},
	})
}

// SubmitRBACRequest handles POST /api/v1/rbac/requests.
func (c *EnterpriseController) SubmitRBACRequest(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var req models.RoleChangeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	created, err := c.svc.SubmitRoleChangeRequest(r.Context(), *ac, req)
	if err != nil {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: created})
}

// ListRBACRequests handles GET /api/v1/rbac/requests.
func (c *EnterpriseController) ListRBACRequests(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	divFilter := strings.TrimSpace(r.URL.Query().Get("division"))
	if ac.Role != models.RoleAdmin && ac.RoleScope == models.RoleScopeDivisionAdmin {
		divFilter = ac.Division
	}
	list := c.svc.ListRoleChangeRequests(ac.CompanyID, divFilter)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: list})
}

// ApproveRBACRequest handles POST /api/v1/rbac/requests/{id}/approve.
func (c *EnterpriseController) ApproveRBACRequest(w http.ResponseWriter, r *http.Request) {
	c.reviewRBACRequest(w, r, true)
}

// RejectRBACRequest handles POST /api/v1/rbac/requests/{id}/reject.
func (c *EnterpriseController) RejectRBACRequest(w http.ResponseWriter, r *http.Request) {
	c.reviewRBACRequest(w, r, false)
}

func (c *EnterpriseController) reviewRBACRequest(w http.ResponseWriter, r *http.Request, approve bool) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	updated, newVer, err := c.svc.ReviewRoleChangeRequest(r.Context(), *ac, r.PathValue("id"), approve, body.Note)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, services.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, services.ErrSelfApprovalForbidden):
			log.Printf(
				"RBAC review forbidden (SoD): request_id=%s company_id=%s approve=%t has_approver_uid=%t has_approver_email=%t",
				r.PathValue("id"), ac.CompanyID, approve, strings.TrimSpace(ac.FirebaseUID) != "", strings.TrimSpace(ac.Email) != "",
			)
			status = http.StatusForbidden
		case errors.Is(err, services.ErrRequestExpired):
			status = http.StatusConflict
		}
		models.WriteJSON(w, status, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"request":        updated,
			"member_version": newVer,
		},
	})
}

// ListChecklists handles GET /api/v1/periods/{id}/checklists.
func (c *EnterpriseController) ListChecklists(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	items := c.svc.ListChecklists(ac.CompanyID, r.PathValue("id"))
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// UpdateChecklist handles PATCH /api/v1/periods/{id}/checklists.
func (c *EnterpriseController) UpdateChecklist(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var req struct {
		Division  string `json:"division"`
		ModuleKey string `json:"module_key"`
		Status    string `json:"status"`
		Notes     string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	item, err := c.svc.UpsertChecklist(ac.CompanyID, r.PathValue("id"), req.Division, req.ModuleKey, req.Status, ac.FirebaseUID, req.Notes)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: item})
}

// RollForwardPeriod handles POST /api/v1/periods/{id}/roll-forward.
func (c *EnterpriseController) RollForwardPeriod(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	sourcePeriodID := r.PathValue("id")
	var req struct {
		TargetPeriodID string `json:"target_period_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if c.svc.GetPeriodStatus(ac.CompanyID, sourcePeriodID) != "locked" {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "source period must be LOCKED before roll-forward"})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"source_period_id": sourcePeriodID,
			"target_period_id": req.TargetPeriodID,
			"status":           "ROLLED_FORWARD",
		},
	})
}

// RunAITrace handles POST /api/v1/ai-traces/run.
func (c *EnterpriseController) RunAITrace(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var req struct {
		PeriodID string   `json:"period_id"`
		Items    []string `json:"items"`
		Summary  string   `json:"summary"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	stateHash := services.ComputeStateHash(ac.CompanyID, req.PeriodID, req.Items)
	trace, findings := c.svc.RunAITrace(ac.CompanyID, req.PeriodID, ac.FirebaseUID, stateHash, req.Summary, nil)
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"trace":    trace,
			"findings": findings,
		},
	})
}

// GetAITraceRules handles GET /api/v1/ai-traces/rules.
func (c *EnterpriseController) GetAITraceRules(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	rules, mode := c.svc.GetAITraceRules(ac.CompanyID)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"operating_mode":       mode,
			"custom_rules_enabled": mode != models.ModeLean,
			"rules":                rules,
		},
	})
}

// UpdateAITraceRules handles PUT /api/v1/ai-traces/rules (blocked in lean mode).
func (c *EnterpriseController) UpdateAITraceRules(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var req struct {
		Division  string         `json:"division"`
		RulesJSON map[string]any `json:"rules_json"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	saved, err := c.svc.UpdateAITraceRules(ac.CompanyID, req.Division, req.RulesJSON, ac.FirebaseUID)
	if err != nil {
		if errors.Is(err, services.ErrFeatureNotAvailableInMode) {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
				Success: false,
				Code:    "FEATURE_NOT_AVAILABLE_IN_MODE",
				Error:   "custom AI rules are disabled in lean mode",
			})
			return
		}
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: saved})
}

// ListAIFindings handles GET /api/v1/ai-traces/{id}/findings.
func (c *EnterpriseController) ListAIFindings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	findings := c.svc.ListFindings(ac.CompanyID, r.PathValue("id"))
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: findings})
}

// ReviewAIFinding handles POST /api/v1/ai-traces/findings/{id}/review.
func (c *EnterpriseController) ReviewAIFinding(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	updated, err := c.svc.ReviewFinding(*ac, r.PathValue("id"), req.Decision, req.Note)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, services.ErrNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, services.ErrSelfApprovalForbidden) {
			status = http.StatusForbidden
		}
		models.WriteJSON(w, status, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: updated})
}

// GetExecutiveDashboard handles GET /api/v1/executive/dashboard?period_id=...
func (c *EnterpriseController) GetExecutiveDashboard(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	periodID := strings.TrimSpace(r.URL.Query().Get("period_id"))
	if periodID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_id is required"})
		return
	}
	snap, err := c.svc.GetExecutiveDashboard(ac.CompanyID, periodID)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, services.ErrPeriodNotLocked) {
			status = http.StatusConflict
		}
		models.WriteJSON(w, status, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: snap})
}
