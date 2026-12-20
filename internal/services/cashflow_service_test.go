package services

import (
	"context"
	"testing"

	"backend/internal/models"
	"backend/internal/utils"
)

type stubCashflowRepo struct {
	snap *models.QuarterlyCashflow
}

func (r stubCashflowRepo) GetQuarterlyCashflow(_ context.Context, _, _ string) (*models.QuarterlyCashflow, error) {
	cp := *r.snap
	cp.TransactionIDs = append([]string(nil), r.snap.TransactionIDs...)
	return &cp, nil
}

func TestCashflowServiceDeterministicSHA256(t *testing.T) {
	svc := NewCashflowService(stubCashflowRepo{
		snap: &models.QuarterlyCashflow{
			CompanyID:      "comp-1",
			PeriodID:       "2026-Q4",
			OpeningCash:    1000000,
			CashInflow:     500000,
			CashOutflow:    200000,
			TransactionIDs: []string{"tx-b", "tx-a"},
		},
	})

	s1, err := svc.GetQuarterly(context.Background(), "comp-1", "2026-Q4")
	if err != nil {
		t.Fatalf("GetQuarterly failed: %v", err)
	}
	s2, err := svc.GetQuarterly(context.Background(), "comp-1", "2026-Q4")
	if err != nil {
		t.Fatalf("GetQuarterly second call failed: %v", err)
	}

	if s1.NetCashflow != 300000 || s1.ClosingCash != 1300000 {
		t.Errorf("unexpected totals: net=%d closing=%d", s1.NetCashflow, s1.ClosingCash)
	}
	if !utils.IsValidSHA256(s1.DataSHA256) {
		t.Fatalf("expected valid SHA-256, got %q", s1.DataSHA256)
	}
	if s1.DataSHA256 != s2.DataSHA256 {
		t.Error("expected identical DataSHA256 across calls")
	}
}
