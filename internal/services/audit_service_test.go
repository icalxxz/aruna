package services

import (
	"context"
	"testing"

	"backend/internal/ai"
	"backend/internal/models"
)

type stubAuditGen struct {
	out *ai.AuditOutput
}

func (g stubAuditGen) GenerateAudit(_ context.Context, _ *ai.RuleBundle, _ string) (*ai.AuditOutput, error) {
	return g.out, nil
}

type stubAuditStore struct {
	saved bool
}

func (s *stubAuditStore) SaveAuditRun(_ context.Context, run *models.AuditRun, _ []models.AuditFinding) error {
	run.ID = "run-1"
	s.saved = true
	return nil
}

func TestAuditServiceVerifiesBeforeSaving(t *testing.T) {
	rules, err := ai.LoadRules("../ai/rules", "v1.0.0")
	if err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}

	snapshot := models.QuarterlyCashflow{
		CompanyID:      "comp-1",
		PeriodID:       "2026-Q4",
		OpeningCash:    1000000,
		CashInflow:     500000,
		CashOutflow:    200000,
		NetCashflow:    300000, // 3000.00
		ClosingCash:    1300000,
		TransactionIDs: []string{"tx-1", "tx-2"},
		DataSHA256:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}

	// Hallucinated output MUST NOT be saved
	badStore := &stubAuditStore{}
	badSvc := NewAuditService(rules, "gemini-2.5-flash", stubAuditGen{
		out: &ai.AuditOutput{
			RuleVersion:         rules.Version,
			DataSHA256:          snapshot.DataSHA256,
			ExecutiveSummary:    "Ringkasan.",
			ReportedNetCashflow: "3000.00",
			Findings: []ai.AuditFindingOutput{
				{Severity: "high", Category: "duplicate_entry", Title: "Fake", TransactionIDs: []string{"tx-fake"}},
			},
		},
	}, badStore)
	if _, _, err := badSvc.RunAudit(context.Background(), snapshot, "ADM-1"); err == nil {
		t.Fatal("expected hallucinated output to be rejected")
	}
	if badStore.saved {
		t.Fatal("unverified output MUST NOT be persisted")
	}

	// Valid output MUST be saved
	goodStore := &stubAuditStore{}
	goodSvc := NewAuditService(rules, "gemini-2.5-flash", stubAuditGen{
		out: &ai.AuditOutput{
			RuleVersion:         rules.Version,
			DataSHA256:          snapshot.DataSHA256,
			ExecutiveSummary:    "Arus kas kuartalan stabil.",
			ReportedNetCashflow: "3000.00",
			Findings: []ai.AuditFindingOutput{
				{Severity: "low", Category: "unusual_timing", Title: "Cek waktu", TransactionIDs: []string{"tx-1"}},
			},
		},
	}, goodStore)
	run, findings, err := goodSvc.RunAudit(context.Background(), snapshot, "ADM-1")
	if err != nil {
		t.Fatalf("expected valid audit run to succeed, got: %v", err)
	}
	if !goodStore.saved || run.ID != "run-1" || len(findings) != 1 {
		t.Errorf("unexpected result: saved=%v run=%+v findings=%d", goodStore.saved, run, len(findings))
	}
}
