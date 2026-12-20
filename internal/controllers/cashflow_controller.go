package controllers

import (
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

// CashflowController exposes deterministic quarterly cashflow endpoints.
type CashflowController struct {
	svc *services.CashflowService
}

// NewCashflowController constructs a CashflowController.
func NewCashflowController(svc *services.CashflowService) *CashflowController {
	return &CashflowController{svc: svc}
}

// GetQuarterly handles GET /api/v1/cashflow/quarterly?period_id=... (admin, supervisor).
func (c *CashflowController) GetQuarterly(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.svc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "cashflow service not configured"})
		return
	}
	periodID := strings.TrimSpace(r.URL.Query().Get("period_id"))
	if periodID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_id query parameter is required"})
		return
	}

	snap, err := c.svc.GetQuarterly(r.Context(), ac.CompanyID, periodID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: snap})
}
