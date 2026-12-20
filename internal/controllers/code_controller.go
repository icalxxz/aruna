package controllers

import (
	"encoding/json"
	"net/http"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

// CodeController handles company code rotation endpoints.
type CodeController struct {
	rotationSvc *services.CodeRotationService
}

// NewCodeController constructs a CodeController.
func NewCodeController(rotationSvc *services.CodeRotationService) *CodeController {
	return &CodeController{rotationSvc: rotationSvc}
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

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: result})
}
