package repositories

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
	"backend/internal/utils"
)

// PostgresCashflowRepo computes deterministic quarterly cashflow snapshots directly from PostgreSQL.
// All monetary values are read as exact NUMERIC::text strings and parsed into utils.Money (zero float64).
type PostgresCashflowRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresCashflowRepo constructs a PostgresCashflowRepo.
func NewPostgresCashflowRepo(pool *pgxpool.Pool) *PostgresCashflowRepo {
	return &PostgresCashflowRepo{pool: pool}
}

// GetQuarterlyCashflow aggregates posted cash-account journal lines for (companyID, periodID).
func (r *PostgresCashflowRepo) GetQuarterlyCashflow(ctx context.Context, companyID, periodID string) (*models.QuarterlyCashflow, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}
	cid := pgCompanyID(companyID)

	var openingStr string
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(pb.opening_balance), 0)::numeric(18,2)::text
		FROM period_balances pb
		JOIN accounts a ON a.id = pb.account_id AND a.company_id = pb.company_id
		WHERE pb.company_id = $1 AND pb.period_id = $2 AND a.is_cash_account = TRUE
	`, cid, periodID).Scan(&openingStr)
	if err != nil {
		return nil, fmt.Errorf("query opening cash: %w", err)
	}
	openingCash, err := utils.ParseMoney(openingStr)
	if err != nil {
		return nil, fmt.Errorf("parse opening cash %q: %w", openingStr, err)
	}

	var inflowStr, outflowStr string
	err = r.pool.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(jl.debit), 0)::numeric(18,2)::text,
			COALESCE(SUM(jl.credit), 0)::numeric(18,2)::text
		FROM journal_lines jl
		JOIN journal_entries je ON je.id = jl.journal_id AND je.company_id = jl.company_id
		JOIN accounts a ON a.id = jl.account_id AND a.company_id = jl.company_id
		WHERE je.company_id = $1
		  AND je.period_id = $2
		  AND je.status IN ('posted', 'approved_posted')
		  AND a.is_cash_account = TRUE
	`, cid, periodID).Scan(&inflowStr, &outflowStr)
	if err != nil {
		return nil, fmt.Errorf("query period cashflow: %w", err)
	}
	cashInflow, err := utils.ParseMoney(inflowStr)
	if err != nil {
		return nil, fmt.Errorf("parse cash inflow %q: %w", inflowStr, err)
	}
	cashOutflow, err := utils.ParseMoney(outflowStr)
	if err != nil {
		return nil, fmt.Errorf("parse cash outflow %q: %w", outflowStr, err)
	}

	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT je.id::text
		FROM journal_lines jl
		JOIN journal_entries je ON je.id = jl.journal_id AND je.company_id = jl.company_id
		JOIN accounts a ON a.id = jl.account_id AND a.company_id = jl.company_id
		WHERE je.company_id = $1
		  AND je.period_id = $2
		  AND je.status IN ('posted', 'approved_posted')
		  AND a.is_cash_account = TRUE
		ORDER BY je.id::text ASC
	`, cid, periodID)
	if err != nil {
		return nil, fmt.Errorf("query cashflow tx ids: %w", err)
	}
	defer rows.Close()

	txIDs := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan tx id: %w", err)
		}
		txIDs = append(txIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(txIDs)

	netCashflow := cashInflow - cashOutflow
	closingCash := openingCash + netCashflow

	return &models.QuarterlyCashflow{
		CompanyID:      companyID,
		PeriodID:       periodID,
		OpeningCash:    openingCash,
		CashInflow:     cashInflow,
		CashOutflow:    cashOutflow,
		NetCashflow:    netCashflow,
		ClosingCash:    closingCash,
		TransactionIDs: txIDs,
		CalculatedAt:   time.Now().UTC(),
	}, nil
}
