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

// AISettingsStore abstracts Firestore persistence for company_ai_settings/{company_id}.
type AISettingsStore interface {
	GetCompanyAISettings(ctx context.Context, companyID string) (*models.CompanyAISettings, error)
	SaveCompanyAISettings(ctx context.Context, s models.CompanyAISettings) error
}

// AISettingsController exposes GET/PUT /api/v1/ai/settings and DELETE /api/v1/ai/settings/rules.
type AISettingsController struct {
	store               AISettingsStore
	serverDefaultAPIKey bool
	serverProvider      string
	serverModel         string
	auditLog            AuditLogger
}

// NewAISettingsController constructs an AISettingsController.
func NewAISettingsController(store AISettingsStore, serverDefaultAPIKey bool) *AISettingsController {
	return &AISettingsController{
		store:               store,
		serverDefaultAPIKey: serverDefaultAPIKey,
	}
}

func (c *AISettingsController) SetProvider(provider, model string) {
	c.serverProvider = provider
	c.serverModel = model
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *AISettingsController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

// GetSettings handles GET /api/v1/ai/settings (admin, supervisor).
func (c *AISettingsController) GetSettings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "ai settings store not configured"})
		return
	}

	settings, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	view := c.toView(ac.CompanyID, settings)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: view})
}

type updateAISettingsRequest struct {
	GeminiAPIKey      *string        `json:"gemini_api_key"`
	UseCustomRules    *bool          `json:"use_custom_rules"`
	Questionnaire     map[string]int `json:"questionnaire"`
	CustomDescription *string        `json:"custom_description"`
}

// UpdateSettings handles PUT /api/v1/ai/settings (admin only).
func (c *AISettingsController) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "ai settings store not configured"})
		return
	}

	var req updateAISettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	existing, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	next := models.CompanyAISettings{
		CompanyID:    ac.CompanyID,
		UpdatedByUID: ac.FirebaseUID,
		UpdatedAt:    time.Now().UTC(),
	}
	if existing != nil {
		next.GeminiAPIKey = existing.GeminiAPIKey
		next.UseCustomRules = existing.UseCustomRules
		next.Questionnaire = existing.Questionnaire
		next.CustomDescription = existing.CustomDescription
	}

	if req.GeminiAPIKey != nil {
		trimmedKey := strings.TrimSpace(*req.GeminiAPIKey)
		if trimmedKey != "" && len(trimmedKey) < 16 {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "API Key Gemini tidak valid"})
			return
		}
		next.GeminiAPIKey = trimmedKey
	}

	if req.UseCustomRules != nil {
		if *req.UseCustomRules {
			if len(req.Questionnaire) < len(models.AIQuestionnaireSpecs) {
				models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{
					Success: false,
					Error:   "Seluruh 10 pertanyaan kuisioner wajib diisi dengan skala 1 sampai 5.",
				})
				return
			}
			cleanQ := make(map[string]int, len(models.AIQuestionnaireSpecs))
			for _, spec := range models.AIQuestionnaireSpecs {
				score, exists := req.Questionnaire[spec.Key]
				if !exists || score < 1 || score > 5 {
					models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{
						Success: false,
						Error:   "Seluruh 10 pertanyaan kuisioner wajib diisi dengan skala 1 sampai 5.",
					})
					return
				}
				cleanQ[spec.Key] = score
			}
			desc := ""
			if req.CustomDescription != nil {
				desc = strings.TrimSpace(*req.CustomDescription)
			}
			if len(desc) < 20 {
				models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{
					Success: false,
					Error:   "Deskripsi rinci aturan AI wajib diisi minimal 20 karakter setelah mengisi kuisioner.",
				})
				return
			}
			next.UseCustomRules = true
			next.Questionnaire = cleanQ
			next.CustomDescription = desc
		} else {
			next.UseCustomRules = false
			next.Questionnaire = nil
			next.CustomDescription = ""
		}
	}

	if err := c.store.SaveCompanyAISettings(r.Context(), next); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "ai.settings_update",
			EntityType: "company_ai_settings",
			EntityID:   ac.CompanyID,
			Metadata: map[string]any{
				"has_custom_api_key": next.GeminiAPIKey != "",
				"use_custom_rules":   next.UseCustomRules,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    c.toView(ac.CompanyID, &next),
	})
}

// ResetCustomRules handles DELETE /api/v1/ai/settings/rules (admin only).
func (c *AISettingsController) ResetCustomRules(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "ai settings store not configured"})
		return
	}

	existing, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	next := models.CompanyAISettings{
		CompanyID:      ac.CompanyID,
		UseCustomRules: false,
		UpdatedByUID:   ac.FirebaseUID,
		UpdatedAt:      time.Now().UTC(),
	}
	if existing != nil {
		next.GeminiAPIKey = existing.GeminiAPIKey
	}

	if err := c.store.SaveCompanyAISettings(r.Context(), next); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    c.toView(ac.CompanyID, &next),
	})
}

func (c *AISettingsController) toView(companyID string, s *models.CompanyAISettings) models.CompanyAISettingsView {
	view := models.CompanyAISettingsView{
		CompanyID:             companyID,
		ServerProvider:        c.serverProvider,
		ServerModel:           c.serverModel,
		ServerDefaultKeyReady: c.serverDefaultAPIKey,
	}
	if s == nil {
		return view
	}
	view.HasCustomAPIKey = s.GeminiAPIKey != ""
	view.MaskedAPIKey = models.MaskAPIKey(s.GeminiAPIKey)
	view.UseCustomRules = s.UseCustomRules
	view.Questionnaire = s.Questionnaire
	view.CustomDescription = s.CustomDescription
	if !s.UpdatedAt.IsZero() {
		t := s.UpdatedAt
		view.UpdatedAt = &t
	}
	return view
}
