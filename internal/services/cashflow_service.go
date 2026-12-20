package services

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"backend/internal/models"
	"backend/internal/utils"
)

// CashflowRepository abstracts deterministic PostgreSQL cashflow aggregation.
type CashflowRepository interface {
	GetQuarterlyCashflow(ctx context.Context, companyID, periodID string) (*models.QuarterlyCashflow, error)
}

// CashflowService wraps CashflowRepository and stamps canonical SHA-256 checksums.
type CashflowService struct {
	repo CashflowRepository
}

// NewCashflowService constructs a CashflowService.
func NewCashflowService(repo CashflowRepository) *CashflowService {
	return &CashflowService{repo: repo}
}

// GetQuarterly returns the deterministic quarterly cashflow snapshot with DataSHA256 populated.
func (s *CashflowService) GetQuarterly(ctx context.Context, companyID, periodID string) (*models.QuarterlyCashflow, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("cashflow repository not configured")
	}
	if strings.TrimSpace(companyID) == "" || strings.TrimSpace(periodID) == "" {
		return nil, fmt.Errorf("company_id and period_id are required")
	}

	snap, err := s.repo.GetQuarterlyCashflow(ctx, companyID, periodID)
	if err != nil {
		return nil, err
	}

	snap.NetCashflow = snap.CashInflow - snap.CashOutflow
	snap.ClosingCash = snap.OpeningCash + snap.NetCashflow
	if snap.CalculatedAt.IsZero() {
		snap.CalculatedAt = time.Now().UTC()
	}

	sha, err := ComputeCashflowSHA256(*snap)
	if err != nil {
		return nil, err
	}
	snap.DataSHA256 = sha
	return snap, nil
}

// ComputeCashflowSHA256 computes a reproducible SHA-256 hash over canonical snapshot fields.
func ComputeCashflowSHA256(snap models.QuarterlyCashflow) (string, error) {
	sortedIDs := append([]string(nil), snap.TransactionIDs...)
	sort.Strings(sortedIDs)

	canonical := struct {
		CompanyID      string   `json:"company_id"`
		PeriodID       string   `json:"period_id"`
		OpeningCash    string   `json:"opening_cash"`
		CashInflow     string   `json:"cash_inflow"`
		CashOutflow    string   `json:"cash_outflow"`
		NetCashflow    string   `json:"net_cashflow"`
		ClosingCash    string   `json:"closing_cash"`
		TransactionIDs []string `json:"transaction_ids"`
	}{
		CompanyID:      snap.CompanyID,
		PeriodID:       snap.PeriodID,
		OpeningCash:    snap.OpeningCash.String(),
		CashInflow:     snap.CashInflow.String(),
		CashOutflow:    snap.CashOutflow.String(),
		NetCashflow:    snap.NetCashflow.String(),
		ClosingCash:    snap.ClosingCash.String(),
		TransactionIDs: sortedIDs,
	}

	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("marshal canonical cashflow snapshot: %w", err)
	}
	return utils.SHA256Hex(raw), nil
}
