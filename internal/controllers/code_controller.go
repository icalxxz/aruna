package controllers

import (
	"encoding/json"
	"net/http"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/services"
)

// CodeController handles company code rotation endpoints.
type CodeController struct {
	rotationSvc *services.CodeRotationService
	auditLog    AuditLogger
}

// NewCodeController constructs a CodeController.
func NewCodeController(rotationSvc *services.CodeRotationService) *CodeController {
	return &CodeController{rotationSvc: rotationSvc}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *CodeController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

type rotateManualRequest struct {
	CompanyName string   `json:"company_name"`
	Recipients  []string `json:"recipients"`
}

// RotateManual handles POST /api/v1/codes/rotate-manual (admin only).
func (c *CodeController) RotateManual(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.rotationSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "code rotation service not configured"})
		return
	}

	var req rotateManualRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	if len(req.Recipients) == 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "recipients cannot be empty"})
		return
	}

	result, err := c.rotationSvc.RotateManual(r.Context(), ac.CompanyID, req.CompanyName, ac.UserCode, req.Recipients)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "code.rotate_manual",
			EntityType: "code_rotation",
			EntityID:   result.CycleID,
			Metadata: map[string]any{
				"rotation_type":   result.RotationType,
				"recipient_count": result.RecipientCount,
				"sent_count":      result.SentCount,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: result})
}
