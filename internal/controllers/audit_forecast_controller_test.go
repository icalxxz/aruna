package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"backend/internal/ai"
	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
	"backend/internal/utils"
)

type stubForecastStore struct {
	saved *models.ForecastRun
}

func (s *stubForecastStore) SaveForecastRun(_ context.Context, run *models.ForecastRun) error {
	run.ID = "fc-1"
	cp := *run
	s.saved = &cp
	return nil
}

func (s *stubForecastStore) GetForecastRunByID(_ context.Context, _, _ string) (*models.ForecastRun, error) {
	return s.saved, nil
}

type stubNarrativeGen struct {
	reply string
}

func (g stubNarrativeGen) GenerateChat(_ context.Context, _, _ string) (string, error) {
	return g.reply, nil
}

func TestForecastControllerCreate1Q(t *testing.T) {
	rules, err := ai.LoadRules("../ai/rules", "v1.0.0")
	if err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	store := &stubForecastStore{}
	auditLog := &stubAuditLogger{}
	ctrl := NewForecastController(rules, "gemini-2.5-flash", stubNarrativeGen{reply: "ESTIMASI: arus kas stabil."}, store)
	ctrl.SetAuditLogger(auditLog)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	body := `{"period_id":"2026-Q4","opening_cash":"100000.00","scheduled_ar":"50000.00","scheduled_ap":"30000.00","fixed_opex":"20000.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/forecasts/1q", bytes.NewBufferString(body))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec := httptest.NewRecorder()

	ctrl.Create1Q(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("Create1Q got %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if store.saved == nil || !store.saved.IsEstimate || store.saved.ID != "fc-1" {
		t.Fatalf("unexpected saved forecast: %+v", store.saved)
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "forecast.create_1q" || auditLog.entries[0].EntityID != "fc-1" {
		t.Fatalf("expected 1 forecast.create_1q audit log, got %+v", auditLog.entries)
	}
}

type stubAuditQueryStore struct {
	updatedStatus models.FindingStatus
}

func (s *stubAuditQueryStore) ListAuditRuns(_ context.Context, _, _ string) ([]models.AuditRun, error) {
	return []models.AuditRun{{ID: "run-1"}}, nil
}

func (s *stubAuditQueryStore) GetAuditRunByID(_ context.Context, _, _ string) (*models.AuditRun, []models.AuditFinding, error) {
	return &models.AuditRun{ID: "run-1"}, nil, nil
}

func (s *stubAuditQueryStore) ListFindings(_ context.Context, _, _, _, _, _ string) ([]models.AuditFinding, error) {
	return []models.AuditFinding{{ID: "f-1", Status: models.FindingOpen}}, nil
}

func (s *stubAuditQueryStore) UpdateFindingStatus(_ context.Context, _, _ string, status models.FindingStatus, _, _ string) error {
	s.updatedStatus = status
	return nil
}

func TestAuditControllerUpdateFinding(t *testing.T) {
	store := &stubAuditQueryStore{}
	auditLog := &stubAuditLogger{}
	ctrl := NewAuditController(nil, nil, store, nil, nil)
	ctrl.SetAuditLogger(auditLog)
	sup := &models.AuthContext{CompanyID: "comp-1", UserCode: "SUP-1", Role: models.RoleSupervisor, Status: models.MemberStatusActive}

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/audits/findings/f-1", bytes.NewBufferString(`{"status":"acknowledged","reviewer_note":"Sedang dicek"}`))
	req.SetPathValue("finding_id", "f-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), sup))
	rec := httptest.NewRecorder()

	ctrl.UpdateFinding(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateFinding got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.updatedStatus != models.FindingAcknowledged {
		t.Errorf("expected acknowledged, got %q", store.updatedStatus)
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "audit.finding_update" || auditLog.entries[0].EntityID != "f-1" {
		t.Fatalf("expected 1 audit.finding_update audit log, got %+v", auditLog.entries)
	}

	// Reject invalid status
	badReq := httptest.NewRequest(http.MethodPatch, "/api/v1/audits/findings/f-1", bytes.NewBufferString(`{"status":"bogus"}`))
	badReq.SetPathValue("finding_id", "f-1")
	badReq = badReq.WithContext(middleware.WithAuthContext(badReq.Context(), sup))
	badRec := httptest.NewRecorder()
	ctrl.UpdateFinding(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid status, got %d", badRec.Code)
	}
	var env models.APIResponse
	_ = json.NewDecoder(badRec.Body).Decode(&env)
	if env.Success {
		t.Error("expected success=false for invalid status")
	}
}

type stubCashflowRepoForAudit struct {
	snap *models.QuarterlyCashflow
}

func (r stubCashflowRepoForAudit) GetQuarterlyCashflow(_ context.Context, _, _ string) (*models.QuarterlyCashflow, error) {
	cp := *r.snap
	return &cp, nil
}

type stubFinancialReportStoreForAudit struct {
	report *models.FinancialReport
}

func (s stubFinancialReportStoreForAudit) GetFinancialReport(_ context.Context, _ models.AuthContext, _ string, _ models.OperatingMode) (*models.FinancialReport, error) {
	cp := *s.report
	return &cp, nil
}

func TestAuditControllerChat_ContextAndUnits(t *testing.T) {
	rules, err := ai.LoadRules("../ai/rules", "v1.0.0")
	if err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}

	var capturedPrompts []string
	var capturedSystems []string
	fakeGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SystemInstruction struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"systemInstruction"`
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		if len(req.SystemInstruction.Parts) > 0 {
			sys = req.SystemInstruction.Parts[0].Text
		}
		prompt := ""
		if len(req.Contents) > 0 && len(req.Contents[0].Parts) > 0 {
			prompt = req.Contents[0].Parts[0].Text
		}
		capturedSystems = append(capturedSystems, sys)
		capturedPrompts = append(capturedPrompts, prompt)

		reply := "Ringkasan keuangan: Kas awal Rp 10.000,00 dengan arus kas masuk Rp 0,00 dan keluar Rp 0,00."
		if strings.Contains(prompt, "Cek anomali & jurnal yang masih antre") {
			reply = "Pemeriksaan anomali: Tidak ada anomali. Antrean jurnal: 1 Draft, 2 Menunggu ACC Supervisor, 1 Approved & Posted."
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]string{{"text": reply}}}},
			},
		})
	}))
	defer fakeGemini.Close()

	geminiClient := ai.NewGeminiClient("test-key", "gemini-2.5-flash", 0, 0)
	geminiClient.BaseURL = fakeGemini.URL

	cashflowSvc := services.NewCashflowService(stubCashflowRepoForAudit{
		snap: &models.QuarterlyCashflow{
			CompanyID:      "comp-1",
			PeriodID:       "period-1",
			OpeningCash:    utils.Money(1000000), // Rp 10.000,00 (minor units)
			CashInflow:     utils.Money(0),
			CashOutflow:    utils.Money(0),
			TransactionIDs: []string{"tx-uuid-1"},
		},
	})
	reportStore := stubFinancialReportStoreForAudit{
		report: &models.FinancialReport{
			CompanyID:         "comp-1",
			PeriodFound:       true,
			HasPostedJournals: true,
			Period:            &models.ReportPeriodInfo{ID: "period-1", Name: "Q4 2026", Status: "open"},
			BalanceSheet:      models.ReportBalanceSheet{Balanced: true},
			CashFlow: models.ReportCashFlow{
				OpeningCash: utils.Money(1000000),
				EndingCash:  utils.Money(1000000),
			},
			ReviewQueue: models.ReportReviewQueue{
				Draft:                     1,
				PendingSupervisorApproval: 2,
				ApprovedPosted:            1,
				Total:                     4,
				PendingTotal:              2,
			},
		},
	}

	ctrl := NewAuditController(nil, cashflowSvc, &stubAuditQueryStore{}, geminiClient, rules)
	ctrl.SetFinancialReportStore(reportStore)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	questions := []string{
		"buat ringkasan keuangan yang ada",
		"Cek anomali & jurnal yang masih antre",
	}
	var answers []string

	for _, q := range questions {
		body, _ := json.Marshal(map[string]string{
			"period_id": "period-1",
			"question":  q,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/chat", bytes.NewReader(body))
		req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
		rec := httptest.NewRecorder()

		ctrl.Chat(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Chat(%q) got %d, want 200: %s", q, rec.Code, rec.Body.String())
		}

		var resp struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal response failed: %v", err)
		}
		if !resp.Success {
			t.Fatalf("expected success=true for %q", q)
		}

		ans, _ := resp.Data["answer"].(string)
		answers = append(answers, ans)

		// Verify projected_ending_cash uses exact decimal Rupiah string "10000.00", NOT raw minor units "1000000".
		qf, ok := resp.Data["quarterly_forecast_1q"].(map[string]any)
		if !ok {
			t.Fatalf("missing quarterly_forecast_1q in response")
		}
		base, ok := qf["base"].(map[string]any)
		if !ok {
			t.Fatalf("missing quarterly_forecast_1q.base in response")
		}
		if got := base["projected_ending_cash"]; got != "10000.00" {
			t.Errorf("projected_ending_cash = %v, want %q", got, "10000.00")
		}
		if _, ok := resp.Data["journal_queue_status"].(map[string]any); !ok {
			t.Errorf("missing journal_queue_status in response")
		}
		if got := resp.Data["rule_version"]; got != "v1.0.0" {
			t.Errorf("rule_version = %v, want %q", got, "v1.0.0")
		}
		if sha, _ := resp.Data["data_sha256"].(string); sha == "" {
			t.Errorf("expected non-empty data_sha256")
		}
	}

	if answers[0] == answers[1] {
		t.Errorf("expected distinct answers for different questions, both got %q", answers[0])
	}
	if !strings.Contains(capturedSystems[0], "Abaikan aturan output JSON") {
		t.Errorf("expected chat system rules to override JSON-only mode")
	}
	if strings.Contains(capturedPrompts[0], `"opening_cash":1000000`) {
		t.Errorf("prompt leaked raw minor-unit integer 1000000 instead of decimal string")
	}
	if !strings.Contains(capturedPrompts[0], `"opening_cash":"10000.00"`) {
		t.Errorf("prompt missing decimal string opening_cash 10000.00: %s", capturedPrompts[0])
	}
}
