package controllers

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

// ModeApprovalController exposes operating mode approval workflow endpoints.
type ModeApprovalController struct {
	svc *services.ModeApprovalService
}

// NewModeApprovalController constructs a ModeApprovalController.
func NewModeApprovalController(svc *services.ModeApprovalService) *ModeApprovalController {
	return &ModeApprovalController{svc: svc}
}

func extractRequestMeta(r *http.Request) services.RequestMeta {
	ip := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if ip != "" {
		if idx := strings.IndexByte(ip, ','); idx >= 0 {
			ip = strings.TrimSpace(ip[:idx])
		}
	} else if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil {
		ip = host
	} else {
		ip = strings.TrimSpace(r.RemoteAddr)
	}
	return services.RequestMeta{
		IPAddress: ip,
		UserAgent: strings.TrimSpace(r.UserAgent()),
	}
}

func mapModeApprovalError(err error) (int, string) {
	switch {
	case errors.Is(err, services.ErrNotFound):
		return http.StatusNotFound, "NOT_FOUND"
	case errors.Is(err, services.ErrModeAdminOnly),
		errors.Is(err, services.ErrModeSoDForbidden),
		errors.Is(err, services.ErrModeOnlyRequester):
		return http.StatusForbidden, "FORBIDDEN"
	case errors.Is(err, services.ErrRequestExpired),
		errors.Is(err, services.ErrModeRequestNotPending),
		errors.Is(err, services.ErrModeWrongApprovalFlow):
		return http.StatusConflict, "CONFLICT"
	case errors.Is(err, services.ErrModeOTPResendCooldown),
		errors.Is(err, services.ErrModeOTPMaxResends),
		errors.Is(err, services.ErrModeOTPMaxAttempts):
		return http.StatusTooManyRequests, "RATE_LIMITED"
	case errors.Is(err, services.ErrModeOTPEmailSendFailed):
		return http.StatusBadGateway, "EMAIL_DELIVERY_FAILED"
	default:
		return http.StatusBadRequest, "BAD_REQUEST"
	}
}

// CreateRequest handles POST /api/v1/companies/{id}/mode/requests.
func (c *ModeApprovalController) CreateRequest(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		ToMode        string `json:"to_mode"`
		OperatingMode string `json:"operating_mode"`
		TermsVersion  string `json:"terms_version"`
		TermsAccepted bool   `json:"terms_accepted"`
		Note          string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	targetMode := strings.ToLower(strings.TrimSpace(body.ToMode))
	if targetMode == "" {
		targetMode = strings.ToLower(strings.TrimSpace(body.OperatingMode))
	}
	req, adminCount, err := c.svc.CreateRequest(
		r.Context(),
		*ac,
		companyID,
		models.OperatingMode(targetMode),
		body.TermsVersion,
		body.TermsAccepted,
		body.Note,
		extractRequestMeta(r),
	)
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: code, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"request":            req,
			"active_admin_count": adminCount,
		},
	})
}

// ListRequests handles GET /api/v1/companies/{id}/mode/requests.
func (c *ModeApprovalController) ListRequests(w http.ResponseWriter, r *http.Request) {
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
	result, err := c.svc.ListRequests(r.Context(), *ac, companyID)
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: code, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: result})
}

// VerifyOTP handles POST /api/v1/companies/{id}/mode/requests/{reqId}/verify-otp.
func (c *ModeApprovalController) VerifyOTP(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		OTP string `json:"otp"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid request body"})
		return
	}
	updated, err := c.svc.VerifyOTP(r.Context(), *ac, companyID, r.PathValue("reqId"), body.OTP, extractRequestMeta(r))
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: code, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"request":        updated,
			"operating_mode": updated.ToMode,
		},
	})
}

// ResendOTP handles POST /api/v1/companies/{id}/mode/requests/{reqId}/resend-otp.
func (c *ModeApprovalController) ResendOTP(w http.ResponseWriter, r *http.Request) {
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
	updated, cooldownSec, err := c.svc.ResendOTP(r.Context(), *ac, companyID, r.PathValue("reqId"))
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{
			Success: false,
			Code:    code,
			Error:   err.Error(),
			Data:    map[string]any{"resend_available_in": cooldownSec},
		})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"request":             updated,
			"resend_available_in": cooldownSec,
		},
	})
}

// Approve handles POST /api/v1/companies/{id}/mode/requests/{reqId}/approve.
func (c *ModeApprovalController) Approve(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	updated, err := c.svc.Approve(r.Context(), *ac, companyID, r.PathValue("reqId"), body.Note, extractRequestMeta(r))
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: code, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"request":        updated,
			"operating_mode": updated.ToMode,
		},
	})
}

// Reject handles POST /api/v1/companies/{id}/mode/requests/{reqId}/reject.
func (c *ModeApprovalController) Reject(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	updated, err := c.svc.Reject(r.Context(), *ac, companyID, r.PathValue("reqId"), body.Note, extractRequestMeta(r))
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: code, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: map[string]any{"request": updated}})
}

// Cancel handles POST /api/v1/companies/{id}/mode/requests/{reqId}/cancel.
func (c *ModeApprovalController) Cancel(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	updated, err := c.svc.Cancel(r.Context(), *ac, companyID, r.PathValue("reqId"), body.Note, extractRequestMeta(r))
	if err != nil {
		status, code := mapModeApprovalError(err)
		models.WriteJSON(w, status, models.APIResponse{Success: false, Code: code, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: map[string]any{"request": updated}})
}
