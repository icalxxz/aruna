package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/ai"
	"backend/internal/middleware"
	"backend/internal/models"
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
