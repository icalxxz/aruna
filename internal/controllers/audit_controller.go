package controllers

import (
	"context"
	"encoding/json"
	"log"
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
	aiResolver  CompanyAIResolver
	reportStore FinancialReportStore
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

// SetAIResolver attaches the unified BYOK multi-provider + custom rules resolver.
func (c *AuditController) SetAIResolver(resolver CompanyAIResolver) {
	c.aiResolver = resolver
}

// SetFinancialReportStore attaches an optional financial report store for richer chat context.
func (c *AuditController) SetFinancialReportStore(store FinancialReportStore) {
	c.reportStore = store
}

// buildChatSystemRules adapts the versioned audit SystemRules for interactive read-only chat.
// It keeps grounding, anti-fabrication, immutability, and estimate-labeling rules while
// explicitly instructing the model to answer in natural Indonesian prose instead of raw JSON.
func buildChatSystemRules(baseRules string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(baseRules))
	b.WriteString("\n\n## Override Format Khusus Chat Interaktif (Read-Only)\n")
	b.WriteString("- Abaikan aturan output JSON/response_schema.json untuk respons chat ini.\n")
	b.WriteString("- Jawab langsung pertanyaan pengguna dalam Bahasa Indonesia yang jelas, ringkas, dan mudah dipahami.\n")
	b.WriteString("- Sesuaikan isi jawaban dengan pertanyaan pengguna (jangan mengembalikan template audit statis yang sama untuk setiap pertanyaan).\n")
	b.WriteString("- Semua nominal pada konteks sudah dalam satuan RUPIAH (string desimal 2 angka di belakang koma, mis. \"10000.00\" berarti Rp 10.000,00). DILARANG mengalikan atau membagi nominal dengan 100.\n")
	b.WriteString("- Jangan menampilkan UUID transaksi mentah di narasi utama kecuali pengguna memintanya secara eksplisit.\n")
	b.WriteString("- Jika data yang ditanyakan tidak tersedia atau bernilai 0, sampaikan dengan jujur berdasarkan konteks resmi.\n")
	return b.String()
}

func formatSnapshotForAI(snap *models.QuarterlyCashflow) map[string]any {
	if snap == nil {
		return nil
	}
	return map[string]any{
		"unit":            "IDR_DECIMAL_STRING",
		"company_id":      snap.CompanyID,
		"period_id":       snap.PeriodID,
		"opening_cash":    snap.OpeningCash.String(),
		"cash_inflow":     snap.CashInflow.String(),
		"cash_outflow":    snap.CashOutflow.String(),
		"net_cashflow":    snap.NetCashflow.String(),
		"closing_cash":    snap.ClosingCash.String(),
		"transaction_ids": snap.TransactionIDs,
		"data_sha256":     snap.DataSHA256,
	}
}

func formatReportForAI(report *models.FinancialReport) map[string]any {
	if report == nil {
		return nil
	}
	periodName := ""
	periodStatus := ""
	if report.Period != nil {
		periodName = report.Period.Name
		periodStatus = report.Period.Status
	}
	return map[string]any{
		"unit":                "IDR_DECIMAL_STRING",
		"period_found":        report.PeriodFound,
		"period_name":         periodName,
		"period_status":       periodStatus,
		"has_posted_journals": report.HasPostedJournals,
		"journal_count":       report.JournalCount,
		"income_statement": map[string]any{
			"revenue":      report.IncomeStatement.Revenue.String(),
			"cogs":         report.IncomeStatement.COGS.String(),
			"gross_profit": report.IncomeStatement.GrossProfit.String(),
			"opex":         report.IncomeStatement.OPEX.String(),
			"ebit":         report.IncomeStatement.EBIT.String(),
			"net_income":   report.IncomeStatement.NetIncome.String(),
		},
		"balance_sheet": map[string]any{
			"current_assets":      report.BalanceSheet.CurrentAssets.String(),
			"non_current_assets":  report.BalanceSheet.NonCurrentAssets.String(),
			"total_assets":        report.BalanceSheet.TotalAssets.String(),
			"current_liabilities": report.BalanceSheet.CurrentLiabilities.String(),
			"total_liabilities":   report.BalanceSheet.TotalLiabilities.String(),
			"total_equity":        report.BalanceSheet.TotalEquity.String(),
			"balanced":            report.BalanceSheet.Balanced,
			"delta":               report.BalanceSheet.Delta.String(),
		},
		"cash_flow": map[string]any{
			"opening_cash":        report.CashFlow.OpeningCash.String(),
			"cash_inflow":         report.CashFlow.CashInflow.String(),
			"cash_outflow":        report.CashFlow.CashOutflow.String(),
			"net_cashflow":        report.CashFlow.NetCashflow.String(),
			"operating_cash_flow": report.CashFlow.OperatingCashFlow.String(),
			"ending_cash":         report.CashFlow.EndingCash.String(),
		},
		"journal_queue_status": map[string]any{
			"draft":                       report.ReviewQueue.Draft,
			"pending_supervisor_approval": report.ReviewQueue.PendingSupervisorApproval,
			"pending_admin_approval":      report.ReviewQueue.PendingAdminApproval,
			"needs_revision":              report.ReviewQueue.NeedsRevision,
			"approved_posted":             report.ReviewQueue.ApprovedPosted,
			"rejected":                    report.ReviewQueue.Rejected,
			"reversed":                    report.ReviewQueue.Reversed,
			"total":                       report.ReviewQueue.Total,
			"pending_total":               report.ReviewQueue.PendingTotal,
		},
	}
}

func (c *AuditController) resolveCompanyAI(ctx context.Context, companyID string) (*ai.GeminiClient, *ai.RuleBundle) {
	if c.aiResolver != nil {
		return c.aiResolver(ctx, companyID, c.gemini, c.rules)
	}
	client := c.gemini
	rules := c.rules
	if c.aiSettings == nil || companyID == "" {
		return client, rules
	}
	settings, err := c.aiSettings.GetCompanyAISettings(ctx, companyID)
	if err != nil || settings == nil {
		return client, rules
	}
	if (client == nil || !client.External()) && strings.TrimSpace(settings.GeminiAPIKey) != "" {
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
		log.Printf("audit: cashflow snapshot failed company=%s period=%s: %v", ac.CompanyID, req.PeriodID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat snapshot arus kas"})
		return
	}

	customGemini, customRules := c.resolveCompanyAI(r.Context(), ac.CompanyID)
	run, findings, err := c.auditSvc.RunAuditWithConfig(r.Context(), *snapshot, ac.UserCode, customRules, customGemini)
	if err != nil {
		log.Printf("audit: run failed company=%s period=%s: %v", ac.CompanyID, req.PeriodID, err)
		models.WriteJSON(w, http.StatusBadGateway, models.APIResponse{Success: false, Error: "gagal menjalankan audit AI"})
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
		log.Printf("audit: list runs failed company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat riwayat audit"})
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
		log.Printf("audit: get run failed company=%s run=%s: %v", ac.CompanyID, runID, err)
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "riwayat audit tidak ditemukan"})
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
		log.Printf("audit: list findings failed company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat temuan audit"})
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
		log.Printf("audit: update finding failed company=%s finding=%s: %v", ac.CompanyID, findingID, err)
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "temuan audit tidak ditemukan"})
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
		"unit":       "IDR_DECIMAL_STRING",
	}
	periodID := strings.TrimSpace(req.PeriodID)
	runID := strings.TrimSpace(req.RunID)

	var dataSHA256 string
	var txIDs []string
	var findingsPayload []models.AuditFinding
	var queueStatus map[string]any
	var forecastBase map[string]any
	var auditSummary string
	var hasAnomalies bool

	if runID != "" && c.store != nil {
		if run, findings, err := c.store.GetAuditRunByID(r.Context(), ac.CompanyID, runID); err == nil && run != nil {
			ctxPayload["audit_run"] = map[string]any{
				"id":           run.ID,
				"period_id":    run.PeriodID,
				"rule_version": run.RuleVersion,
				"data_sha256":  run.DataSHA256,
				"summary_json": json.RawMessage(run.SummaryJSON),
			}
			ctxPayload["findings"] = findings
			dataSHA256 = run.DataSHA256
			findingsPayload = findings
			if periodID == "" {
				periodID = run.PeriodID
			}
			if len(findings) > 0 {
				hasAnomalies = true
				auditSummary = "Ditemukan temuan audit yang perlu ditinjau lebih lanjut."
			}
			for _, f := range findings {
				txIDs = append(txIDs, f.TransactionIDs...)
			}
		}
	}

	if periodID != "" && c.cashflowSvc != nil {
		if snap, err := c.cashflowSvc.GetQuarterly(r.Context(), ac.CompanyID, periodID); err == nil && snap != nil {
			ctxPayload["cashflow_snapshot"] = formatSnapshotForAI(snap)
			if dataSHA256 == "" {
				dataSHA256 = snap.DataSHA256
			}
			if len(txIDs) == 0 && len(snap.TransactionIDs) > 0 {
				txIDs = snap.TransactionIDs
			}
			// Projected 1Q base estimate uses exact decimal Rupiah strings matching PDF/report units.
			projectedEnding := snap.OpeningCash + snap.NetCashflow
			forecastBase = map[string]any{
				"cash_inflow":           snap.CashInflow.String(),
				"cash_outflow":          snap.CashOutflow.String(),
				"net_cashflow":          snap.NetCashflow.String(),
				"projected_ending_cash": projectedEnding.String(),
			}
		}
	}

	if periodID != "" && c.reportStore != nil {
		if report, err := c.reportStore.GetFinancialReport(r.Context(), *ac, periodID, models.ModeEnterprise); err == nil && report != nil {
			reportCtx := formatReportForAI(report)
			ctxPayload["financial_report"] = reportCtx
			if q, ok := reportCtx["journal_queue_status"].(map[string]any); ok {
				queueStatus = q
			}
			if forecastBase == nil {
				forecastBase = map[string]any{
					"cash_inflow":           report.CashFlow.CashInflow.String(),
					"cash_outflow":          report.CashFlow.CashOutflow.String(),
					"net_cashflow":          report.CashFlow.NetCashflow.String(),
					"projected_ending_cash": report.CashFlow.EndingCash.String(),
				}
			}
			if !report.BalanceSheet.Balanced && report.HasPostedJournals {
				hasAnomalies = true
				if auditSummary == "" {
					auditSummary = "Neraca periode ini belum seimbang (terdapat selisih yang perlu diperiksa)."
				}
			}
		}
	}

	if auditSummary == "" {
		if hasAnomalies {
			auditSummary = "Ditemukan beberapa poin yang memerlukan peninjauan lebih lanjut."
		} else {
			auditSummary = "Tidak ditemukan anomali pada data resmi periode ini."
		}
	}

	rawCtx, _ := json.Marshal(ctxPayload)
	prompt := "Jawab pertanyaan pengguna secara langsung, relevan, akurat, dan read-only dalam Bahasa Indonesia berdasarkan konteks resmi berikut:\n" +
		string(rawCtx) + "\n\nPertanyaan pengguna: " + question

	chatRules := buildChatSystemRules(effectiveRules.SystemRules)
	answer, err := effectiveGemini.GenerateChat(r.Context(), chatRules, prompt)
	if err != nil {
		log.Printf("ai_chat: provider failed company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusBadGateway, models.APIResponse{Success: false, Error: "layanan AI chat sedang tidak tersedia"})
		return
	}

	respData := map[string]any{
		"answer":        answer,
		"rules_version": effectiveRules.Version,
		"rule_version":  effectiveRules.Version,
		"data_sha256":   dataSHA256,
		"audit_findings": map[string]any{
			"has_anomalies":   hasAnomalies,
			"summary":         auditSummary,
			"items":           findingsPayload,
			"transaction_ids": txIDs,
		},
	}
	if queueStatus != nil {
		respData["journal_queue_status"] = queueStatus
	}
	if forecastBase != nil {
		respData["quarterly_forecast_1q"] = map[string]any{
			"base":       forecastBase,
			"disclaimer": "Estimasi proyeksi 1 kuartal berbasis data kas resmi periode aktif (bukan kepastian maupun data historis aktual).",
		}
	}
	if len(txIDs) > 0 {
		respData["transaction_ids"] = txIDs
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    respData,
	})
}
