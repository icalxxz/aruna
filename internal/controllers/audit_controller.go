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
)

// AuditQueryStore abstracts reading and triaging persisted AI audit runs and findings.
type AuditQueryStore interface {
	ListAuditRuns(ctx context.Context, companyID, periodID string) ([]models.AuditRun, error)
	GetAuditRunByID(ctx context.Context, companyID, runID string) (*models.AuditRun, []models.AuditFinding, error)
	ListFindings(ctx context.Context, companyID, runID, severity, category, status string) ([]models.AuditFinding, error)
	UpdateFindingStatus(ctx context.Context, companyID, findingID string, status models.FindingStatus, note, reviewerCode string) error
}

// AuditController exposes /api/v1/audits/* and /api/v1/ai/chat.
type AuditController struct {
	auditSvc    *services.AuditService
	cashflowSvc *services.CashflowService
	store       AuditQueryStore
	gemini      *ai.GeminiClient
	rules       *ai.RuleBundle
	aiSettings  AISettingsStore
	auditLog    AuditLogger
}

// NewAuditController constructs an AuditController.
func NewAuditController(
	auditSvc *services.AuditService,
	cashflowSvc *services.CashflowService,
	store AuditQueryStore,
	gemini *ai.GeminiClient,
	rules *ai.RuleBundle,
) *AuditController {
	return &AuditController{
		auditSvc:    auditSvc,
		cashflowSvc: cashflowSvc,
		store:       store,
		gemini:      gemini,
		rules:       rules,
	}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *AuditController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

// SetAISettingsStore attaches an optional per-company AI settings store.
func (c *AuditController) SetAISettingsStore(store AISettingsStore) {
	c.aiSettings = store
}

func (c *AuditController) resolveCompanyAI(ctx context.Context, companyID string) (*ai.GeminiClient, *ai.RuleBundle) {
	client := c.gemini
	rules := c.rules
	if c.aiSettings == nil || companyID == "" {
		return client, rules
	}
	settings, err := c.aiSettings.GetCompanyAISettings(ctx, companyID)
	if err != nil || settings == nil {
		return client, rules
	}
	if strings.TrimSpace(settings.GeminiAPIKey) != "" {
		model := ""
		if client != nil {
			model = client.Model
		}
		var timeout time.Duration
		retries := 1
		if client != nil {
			timeout = client.Timeout
			retries = client.MaxRetries
		}
		client = ai.NewGeminiClient(settings.GeminiAPIKey, model, timeout, retries)
	}
	if settings.UseCustomRules && rules != nil {
		cloned := *rules
		cloned.SystemRules = models.BuildCustomSystemRules(rules.SystemRules, settings)
		rules = &cloned
	}
	return client, rules
}

type runAuditRequest struct {
	PeriodID string `json:"period_id"`
}

type updateFindingRequest struct {
	Status       models.FindingStatus `json:"status"`
	ReviewerNote string               `json:"reviewer_note"`
}

type aiChatRequest struct {
	RunID    string `json:"run_id"`
	PeriodID string `json:"period_id"`
	Question string `json:"question"`
}

// RunAudit handles POST /api/v1/audits/run (admin, supervisor).
func (c *AuditController) RunAudit(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.auditSvc == nil || c.cashflowSvc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "audit service not configured"})
		return
	}

	var req runAuditRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.PeriodID) == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_id is required"})
		return
	}

	snapshot, err := c.cashflowSvc.GetQuarterly(r.Context(), ac.CompanyID, req.PeriodID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	customGemini, customRules := c.resolveCompanyAI(r.Context(), ac.CompanyID)
	run, findings, err := c.auditSvc.RunAuditWithConfig(r.Context(), *snapshot, ac.UserCode, customRules, customGemini)
	if err != nil {
		models.WriteJSON(w, http.StatusBadGateway, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "audit.run",
			EntityType: "ai_audit_run",
			EntityID:   run.ID,
			Metadata: map[string]any{
				"period_id":     run.PeriodID,
				"data_sha256":   run.DataSHA256,
				"rule_version":  run.RuleVersion,
				"finding_count": len(findings),
			},
		})
	}

	models.WriteJSON(w, http.StatusCreated, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"run":      run,
			"findings": findings,
		},
	})
}

// ListRuns handles GET /api/v1/audits/runs (admin, supervisor).
func (c *AuditController) ListRuns(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "audit store not configured"})
		return
	}
	periodID := strings.TrimSpace(r.URL.Query().Get("period_id"))
	runs, err := c.store.ListAuditRuns(r.Context(), ac.CompanyID, periodID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: runs})
}

// GetRunDetail handles GET /api/v1/audits/runs/{run_id} (admin, supervisor).
func (c *AuditController) GetRunDetail(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "audit store not configured"})
		return
	}
	runID := strings.TrimSpace(r.PathValue("run_id"))
	run, findings, err := c.store.GetAuditRunByID(r.Context(), ac.CompanyID, runID)
	if err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"run":      run,
			"findings": findings,
		},
	})
}

// ListFindings handles GET /api/v1/audits/findings (admin, supervisor).
func (c *AuditController) ListFindings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "audit store not configured"})
		return
	}
	q := r.URL.Query()
	findings, err := c.store.ListFindings(
		r.Context(),
		ac.CompanyID,
		strings.TrimSpace(q.Get("run_id")),
		strings.TrimSpace(q.Get("severity")),
		strings.TrimSpace(q.Get("category")),
		strings.TrimSpace(q.Get("status")),
	)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: findings})
}

// UpdateFinding handles PATCH /api/v1/audits/findings/{finding_id} (admin, supervisor).
func (c *AuditController) UpdateFinding(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "audit store not configured"})
		return
	}
	findingID := strings.TrimSpace(r.PathValue("finding_id"))

	var req updateFindingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	switch req.Status {
	case models.FindingOpen, models.FindingAcknowledged, models.FindingResolved, models.FindingFalsePositive:
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid finding status"})
		return
	}

	if err := c.store.UpdateFindingStatus(r.Context(), ac.CompanyID, findingID, req.Status, strings.TrimSpace(req.ReviewerNote), ac.UserCode); err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "audit.finding_update",
			EntityType: "ai_audit_finding",
			EntityID:   findingID,
			Metadata: map[string]any{
				"status":        req.Status,
				"reviewer_note": strings.TrimSpace(req.ReviewerNote),
			},
		})
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"finding_id": findingID,
			"status":     req.Status,
		},
	})
}

// Chat handles POST /api/v1/ai/chat (admin, supervisor) — read-only Q&A grounded in snapshot context.
func (c *AuditController) Chat(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	effectiveGemini, effectiveRules := c.resolveCompanyAI(r.Context(), ac.CompanyID)
	if effectiveGemini == nil || effectiveRules == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "AI chat is not configured"})
		return
	}

	var req aiChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	question := strings.TrimSpace(req.Question)
	if question == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "question is required"})
		return
	}

	ctxPayload := map[string]any{
		"company_id": ac.CompanyID,
	}
	if strings.TrimSpace(req.RunID) != "" && c.store != nil {
		if run, findings, err := c.store.GetAuditRunByID(r.Context(), ac.CompanyID, strings.TrimSpace(req.RunID)); err == nil {
			ctxPayload["audit_run"] = run
			ctxPayload["findings"] = findings
		}
	} else if strings.TrimSpace(req.PeriodID) != "" && c.cashflowSvc != nil {
		if snap, err := c.cashflowSvc.GetQuarterly(r.Context(), ac.CompanyID, strings.TrimSpace(req.PeriodID)); err == nil {
			ctxPayload["cashflow_snapshot"] = snap
		}
	}

	rawCtx, _ := json.Marshal(ctxPayload)
	prompt := "Jawab pertanyaan pengguna secara singkat, akurat, dan read-only HANYA berdasarkan konteks berikut:\n" +
		string(rawCtx) + "\n\nPertanyaan: " + question

	answer, err := effectiveGemini.GenerateChat(r.Context(), effectiveRules.SystemRules, prompt)
	if err != nil {
		models.WriteJSON(w, http.StatusBadGateway, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"answer":        answer,
			"rules_version": effectiveRules.Version,
		},
	})
}
