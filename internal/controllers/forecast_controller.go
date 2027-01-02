package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"backend/internal/ai"
	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/services"
	"backend/internal/utils"
)

// ForecastStore abstracts persistence of 1Q forecast runs.
type ForecastStore interface {
	SaveForecastRun(ctx context.Context, run *models.ForecastRun) error
	GetForecastRunByID(ctx context.Context, companyID, forecastID string) (*models.ForecastRun, error)
}

// NarrativeGenerator abstracts Gemini narrative generation for 1Q forecasts.
type NarrativeGenerator interface {
	GenerateChat(ctx context.Context, systemRules, prompt string) (string, error)
}

// ForecastController exposes POST /api/v1/forecasts/1q and GET /api/v1/forecasts/{id}.
type ForecastController struct {
	rules      *ai.RuleBundle
	modelName  string
	generator  NarrativeGenerator
	store      ForecastStore
	aiSettings AISettingsStore
	aiResolver CompanyAIResolver
	auditLog   AuditLogger
}

// NewForecastController constructs a ForecastController.
func NewForecastController(rules *ai.RuleBundle, modelName string, generator NarrativeGenerator, store ForecastStore) *ForecastController {
	return &ForecastController{
		rules:     rules,
		modelName: modelName,
		generator: generator,
		store:     store,
	}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *ForecastController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

// SetAISettingsStore attaches an optional per-company AI settings store.
func (c *ForecastController) SetAISettingsStore(store AISettingsStore) {
	c.aiSettings = store
}

// SetAIResolver attaches the unified BYOK multi-provider + custom rules resolver.
func (c *ForecastController) SetAIResolver(resolver CompanyAIResolver) {
	c.aiResolver = resolver
}

type createForecastRequest struct {
	PeriodID    string `json:"period_id"`
	HorizonDays int    `json:"horizon_days"`
	OpeningCash string `json:"opening_cash"`
	ScheduledAR string `json:"scheduled_ar"`
	ScheduledAP string `json:"scheduled_ap"`
	FixedOpex   string `json:"fixed_opex"`
}

// Create1Q handles POST /api/v1/forecasts/1q (admin, supervisor).
// Computes deterministic scenarios using integer basis points, optionally attaches Gemini narrative
// labeled as an estimate, and persists the run.
func (c *ForecastController) Create1Q(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.rules == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "AI forecast rules not loaded"})
		return
	}

	var req createForecastRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.PeriodID) == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_id is required"})
		return
	}

	opening, err := utils.ParseMoney(req.OpeningCash)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid opening_cash: " + err.Error()})
		return
	}
	ar, err := utils.ParseMoney(req.ScheduledAR)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid scheduled_ar: " + err.Error()})
		return
	}
	ap, err := utils.ParseMoney(req.ScheduledAP)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid scheduled_ap: " + err.Error()})
		return
	}
	opex, err := utils.ParseMoney(req.FixedOpex)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid fixed_opex: " + err.Error()})
		return
	}

	var policy services.ForecastPolicy
	if err := json.Unmarshal(c.rules.ForecastPolicy, &policy); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "invalid forecast_policy.json"})
		return
	}

	result, err := services.ComputeDeterministic1Q(services.ForecastBaseline{
		CompanyID:   ac.CompanyID,
		PeriodID:    strings.TrimSpace(req.PeriodID),
		HorizonDays: req.HorizonDays,
		OpeningCash: opening,
		ScheduledAR: ar,
		ScheduledAP: ap,
		FixedOpex:   opex,
	}, policy)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	baselineJSON, _ := json.Marshal(result.Baseline)
	scenariosJSON, _ := json.Marshal(result.Scenarios)

	narrativeText := "Narasi AI tidak tersedia; gunakan angka simulasi deterministik di atas sebagai estimasi."
	effectiveGenerator := c.generator
	effectiveSystemRules := c.rules.SystemRules
	if c.aiResolver != nil {
		baseClient, _ := c.generator.(*ai.GeminiClient)
		resolvedClient, resolvedRules := c.aiResolver(r.Context(), ac.CompanyID, baseClient, c.rules)
		if resolvedClient != nil {
			effectiveGenerator = resolvedClient
		}
		if resolvedRules != nil {
			effectiveSystemRules = resolvedRules.SystemRules
		}
	} else if c.aiSettings != nil {
		if settings, sErr := c.aiSettings.GetCompanyAISettings(r.Context(), ac.CompanyID); sErr == nil && settings != nil {
			if active, ok := c.generator.(*ai.GeminiClient); (!ok || !active.External()) && strings.TrimSpace(settings.GeminiAPIKey) != "" {
				effectiveGenerator = ai.NewGeminiClient(settings.GeminiAPIKey, c.modelName, 45*time.Second, 1)
			}
			if settings.UseCustomRules {
				effectiveSystemRules = models.BuildCustomSystemRules(c.rules.SystemRules, settings)
			}
		}
	}
	if effectiveGenerator != nil {
		promptScenarios := make(map[models.ForecastScenarioKey]map[string]any, len(result.Scenarios))
		for k, s := range result.Scenarios {
			promptScenarios[k] = map[string]any{
				"scenario":          s.Scenario,
				"projected_inflow":  s.ProjectedInflow.String(),
				"projected_outflow": s.ProjectedOutflow.String(),
				"projected_net":     s.ProjectedNet.String(),
				"projected_closing": s.ProjectedClosing.String(),
				"cash_crunch_risk":  s.CashCrunchRisk,
			}
		}
		promptScenariosJSON, _ := json.Marshal(map[string]any{
			"unit":      "IDR_DECIMAL_STRING",
			"scenarios": promptScenarios,
		})
		prompt := "Berikan ringkasan naratif singkat (Bahasa Indonesia) mengenai proyeksi arus kas 1Q berikut. " +
			"Semua angka sudah dalam satuan RUPIAH (string desimal 2 angka di belakang koma). " +
			"WAJIB tandai sebagai ESTIMASI / SKENARIO (conservative, base, optimistic) dan JANGAN mengubah angka:\n" +
			string(promptScenariosJSON)
		if text, genErr := effectiveGenerator.GenerateChat(r.Context(), effectiveSystemRules, prompt); genErr == nil && strings.TrimSpace(text) != "" {
			narrativeText = text
		}
	}
	narrativeJSON, _ := json.Marshal(map[string]any{
		"is_estimate": true,
		"label":       result.Label,
		"summary":     narrativeText,
	})

	run := &models.ForecastRun{
		CompanyID:       ac.CompanyID,
		PeriodID:        strings.TrimSpace(req.PeriodID),
		HorizonDays:     result.HorizonDays,
		IsEstimate:      true,
		Label:           result.Label,
		DataSHA256:      result.DataSHA256,
		RuleVersion:     c.rules.Version,
		RulesSHA256:     c.rules.RulesSHA256,
		ModelName:       c.modelName,
		BaselineJSON:    baselineJSON,
		ScenariosJSON:   scenariosJSON,
		NarrativeJSON:   narrativeJSON,
		TriggeredByCode: ac.UserCode,
		CreatedAt:       time.Now().UTC(),
	}

	if c.store != nil {
		if err := c.store.SaveForecastRun(r.Context(), run); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
	}

	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "forecast.create_1q",
			EntityType: "ai_forecast_run",
			EntityID:   run.ID,
			Metadata: map[string]any{
				"period_id":    run.PeriodID,
				"horizon_days": run.HorizonDays,
				"data_sha256":  run.DataSHA256,
			},
		})
	}

	models.WriteJSON(w, http.StatusCreated, models.APIResponse{
		Success: true,
		Data:    run,
	})
}

// GetByID handles GET /api/v1/forecasts/{id} (admin, supervisor).
func (c *ForecastController) GetByID(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "forecast store not configured"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	run, err := c.store.GetForecastRunByID(r.Context(), ac.CompanyID, id)
	if err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: run})
}
