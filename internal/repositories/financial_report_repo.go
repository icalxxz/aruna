package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
	"backend/internal/utils"
)

// PostgresFinancialReportRepo computes tenant-scoped financial statements directly
// from approved/posted double-entry journals in PostgreSQL using exact NUMERIC strings.
type PostgresFinancialReportRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresFinancialReportRepo constructs a PostgresFinancialReportRepo.
func NewPostgresFinancialReportRepo(pool *pgxpool.Pool) *PostgresFinancialReportRepo {
	return &PostgresFinancialReportRepo{pool: pool}
}

type accountAggRow struct {
	code        string
	name        string
	accountType string
	isCash      bool
	opening     utils.Money
	debit       utils.Money
	credit      utils.Money
}

// GetFinancialReport aggregates Laba Rugi, Neraca, Arus Kas, and journal review queue
// for the given tenant and fiscal period. Empty result sets safely produce zeroed metrics.
func (r *PostgresFinancialReportRepo) GetFinancialReport(
	ctx context.Context,
	ac models.AuthContext,
	periodID string,
	mode models.OperatingMode,
) (*models.FinancialReport, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}
	cid := pgCompanyID(ac.CompanyID)
	now := time.Now().UTC()

	period, err := r.resolvePeriod(ctx, cid, strings.TrimSpace(periodID))
	if err != nil {
		return nil, err
	}

	canExport := ac.Role == models.RoleAdmin || ac.Role == models.RoleSupervisor || ac.Role == models.RoleExecutive
	queueScope := "company"
	if ac.Role == models.RoleStaff {
		queueScope = "own"
	}

	report := &models.FinancialReport{
		CompanyID: ac.CompanyID,
		Mode:      mode,
		RoleScope: string(ac.Role),
		CanExport: canExport,
		Currency:  "IDR",
		IncomeStatement: models.ReportIncomeStatement{
			Lines: make([]models.ReportLineItem, 0),
		},
		BalanceSheet: models.ReportBalanceSheet{
			Balanced: true,
			Lines:    make([]models.ReportLineItem, 0),
		},
		ReviewQueue: models.ReportReviewQueue{
			Scope: queueScope,
		},
		GeneratedAt: now,
	}

	if period == nil {
		report.PeriodFound = false
		report.HasData = false
		report.Message = "Belum ada periode fiskal untuk perusahaan ini."
		return report, nil
	}

	report.PeriodFound = true
	report.Period = period

	// 1) Aggregate journal lines per account (only approved_posted / posted).
	rows, err := r.pool.Query(ctx, `
		SELECT
			a.code,
			a.name,
			a.account_type,
			a.is_cash_account,
			COALESCE(pb.opening_balance, 0)::numeric(18,2)::text,
			COALESCE(agg.total_debit, 0)::numeric(18,2)::text,
			COALESCE(agg.total_credit, 0)::numeric(18,2)::text
		FROM accounts a
		LEFT JOIN period_balances pb
			ON pb.company_id = a.company_id
		   AND pb.period_id = $2
		   AND pb.account_id = a.id
		LEFT JOIN (
			SELECT
				jl.account_id,
				SUM(jl.debit) AS total_debit,
				SUM(jl.credit) AS total_credit
			FROM journal_lines jl
			JOIN journal_entries je
			  ON je.id = jl.journal_id
			 AND je.company_id = jl.company_id
			WHERE je.company_id = $1
			  AND je.period_id = $2
			  AND je.status IN ('posted', 'approved_posted')
			GROUP BY jl.account_id
		) agg ON agg.account_id = a.id
		WHERE a.company_id = $1
		  AND a.is_active = TRUE
		ORDER BY a.code ASC
	`, cid, period.ID)
	if err != nil {
		return nil, fmt.Errorf("query account report aggregates: %w", err)
	}
	defer rows.Close()

	var (
		revenue        utils.Money
		cogs           utils.Money
		opex           utils.Money
		interestAndTax utils.Money

		currentAssets      utils.Money
		nonCurrentAssets   utils.Money
		currentLiabilities utils.Money
		longTermLiabs      utils.Money
		totalEquity        utils.Money

		openingCash utils.Money
		cashInflow  utils.Money
		cashOutflow utils.Money

		hasMovement bool
	)

	incomeLines := make([]models.ReportLineItem, 0)
	balanceLines := make([]models.ReportLineItem, 0)

	for rows.Next() {
		var row accountAggRow
		var openStr, debStr, credStr string
		if err := rows.Scan(&row.code, &row.name, &row.accountType, &row.isCash, &openStr, &debStr, &credStr); err != nil {
			return nil, fmt.Errorf("scan report account row: %w", err)
		}
		var parseErr error
		row.opening, parseErr = utils.ParseMoney(openStr)
		if parseErr != nil {
			return nil, fmt.Errorf("parse opening balance %q: %w", openStr, parseErr)
		}
		row.debit, parseErr = utils.ParseMoney(debStr)
		if parseErr != nil {
			return nil, fmt.Errorf("parse debit %q: %w", debStr, parseErr)
		}
		row.credit, parseErr = utils.ParseMoney(credStr)
		if parseErr != nil {
			return nil, fmt.Errorf("parse credit %q: %w", credStr, parseErr)
		}

		if row.debit != 0 || row.credit != 0 || row.opening != 0 {
			hasMovement = true
		}

		if row.isCash {
			openingCash += row.opening
			cashInflow += row.debit
			cashOutflow += row.credit
		}

		lowerName := strings.ToLower(row.name)
		switch row.accountType {
		case "revenue":
			bal := row.credit - row.debit
			revenue += bal
			if bal != 0 {
				incomeLines = append(incomeLines, models.ReportLineItem{
					Code:    row.code,
					Label:   row.name,
					Amount:  bal,
					Section: "Pendapatan",
				})
			}
		case "expense":
			bal := row.debit - row.credit
			section := "Beban Operasional"
			if strings.HasPrefix(row.code, "51") || strings.Contains(lowerName, "hpp") || strings.Contains(lowerName, "pokok") || strings.Contains(lowerName, "cogs") {
				cogs += bal
				section = "Harga Pokok Penjualan"
			} else if strings.Contains(lowerName, "pajak") || strings.Contains(lowerName, "tax") || strings.Contains(lowerName, "bunga") || strings.Contains(lowerName, "interest") {
				interestAndTax += bal
				section = "Bunga & Pajak"
			} else {
				opex += bal
			}
			if bal != 0 {
				incomeLines = append(incomeLines, models.ReportLineItem{
					Code:    row.code,
					Label:   row.name,
					Amount:  bal,
					Section: section,
				})
			}
		case "asset":
			bal := row.opening + (row.debit - row.credit)
			section := "Aset Lancar"
			if strings.HasPrefix(row.code, "15") || strings.HasPrefix(row.code, "16") || strings.HasPrefix(row.code, "17") || strings.Contains(lowerName, "tetap") || strings.Contains(lowerName, "akumulasi") || strings.Contains(lowerName, "aset tetap") {
				nonCurrentAssets += bal
				section = "Aset Tidak Lancar"
			} else {
				currentAssets += bal
			}
			if bal != 0 {
				balanceLines = append(balanceLines, models.ReportLineItem{
					Code:    row.code,
					Label:   row.name,
					Amount:  bal,
					Section: section,
				})
			}
		case "liability":
			bal := row.opening + (row.credit - row.debit)
			section := "Liabilitas Jangka Pendek"
			if strings.HasPrefix(row.code, "25") || strings.HasPrefix(row.code, "26") || strings.Contains(lowerName, "panjang") {
				longTermLiabs += bal
				section = "Liabilitas Jangka Panjang"
			} else {
				currentLiabilities += bal
			}
			if bal != 0 {
				balanceLines = append(balanceLines, models.ReportLineItem{
					Code:    row.code,
					Label:   row.name,
					Amount:  bal,
					Section: section,
				})
			}
		case "equity":
			bal := row.opening + (row.credit - row.debit)
			totalEquity += bal
			if bal != 0 {
				balanceLines = append(balanceLines, models.ReportLineItem{
					Code:    row.code,
					Label:   row.name,
					Amount:  bal,
					Section: "Ekuitas",
				})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate account report rows: %w", err)
	}

	totalAssets := currentAssets + nonCurrentAssets
	totalLiabilities := currentLiabilities + longTermLiabs

	// Deterministic exact-integer financial calculations (no float64, no services import cycle).
	grossProfit := revenue - cogs
	ebit := grossProfit - opex
	netIncome := ebit - interestAndTax

	// Include current-period net income in equity for Neraca balance check display
	// when books are open and closing entries have not yet transferred P&L to retained earnings.
	equityWithNI := totalEquity + netIncome
	balanceDelta := totalAssets - (totalLiabilities + equityWithNI)

	netCashflow := cashInflow - cashOutflow
	endingCash := openingCash + netCashflow

	// 2) Aggregate journal review queue counts aligned with JournalsTab.jsx.
	queue, err := r.queryReviewQueue(ctx, cid, period.ID, ac)
	if err != nil {
		return nil, err
	}

	report.HasPostedJournals = queue.ApprovedPosted > 0
	report.JournalCount = queue.Total
	report.HasData = hasMovement || queue.ApprovedPosted > 0
	if !report.HasData {
		if queue.Total > 0 {
			report.Message = fmt.Sprintf("Belum ada jurnal berstatus approved_posted pada periode ini (ditemukan %d jurnal masih dalam antrean review/draft).", queue.Total)
		} else {
			report.Message = "Belum ada jurnal yang disetujui & diposting (approved_posted) pada periode ini."
		}
	}

	report.Summary = models.FinancialReportSummary{
		Revenue:          revenue,
		TotalExpense:     cogs + opex + interestAndTax,
		NetIncome:        netIncome,
		TotalAssets:      totalAssets,
		TotalLiabilities: totalLiabilities,
		TotalEquity:      equityWithNI,
		EndingCash:       endingCash,
		PostedJournals:   queue.ApprovedPosted,
	}

	report.IncomeStatement = models.ReportIncomeStatement{
		Revenue:        revenue,
		COGS:           cogs,
		GrossProfit:    grossProfit,
		OPEX:           opex,
		EBIT:           ebit,
		InterestAndTax: interestAndTax,
		NetIncome:      netIncome,
		Lines:          incomeLines,
	}

	report.BalanceSheet = models.ReportBalanceSheet{
		CurrentAssets:      currentAssets,
		NonCurrentAssets:   nonCurrentAssets,
		TotalAssets:        totalAssets,
		CurrentLiabilities: currentLiabilities,
		LongTermLiabs:      longTermLiabs,
		TotalLiabilities:   totalLiabilities,
		TotalEquity:        equityWithNI,
		Balanced:           balanceDelta == 0,
		Delta:              balanceDelta,
		Lines:              balanceLines,
	}

	report.CashFlow = models.ReportCashFlow{
		OpeningCash:       openingCash,
		CashInflow:        cashInflow,
		CashOutflow:       cashOutflow,
		NetCashflow:       netCashflow,
		OperatingCashFlow: netCashflow,
		EndingCash:        endingCash,
	}

	report.Ratios = models.ReportRatios{
		CurrentRatioBPS: calcRatioBPS(int64(currentAssets), int64(currentLiabilities)),
		DARBPS:          calcRatioBPS(int64(totalLiabilities), int64(totalAssets)),
		DERBPS:          calcRatioBPS(int64(totalLiabilities), int64(equityWithNI)),
		GPMBPS:          calcRatioBPS(int64(grossProfit), int64(revenue)),
		OPMBPS:          calcRatioBPS(int64(ebit), int64(revenue)),
		NPMBPS:          calcRatioBPS(int64(netIncome), int64(revenue)),
		ROEBPS:          calcRatioBPS(int64(netIncome), int64(equityWithNI)),
	}

	report.ReviewQueue = queue
	return report, nil
}

func calcRatioBPS(numerator, denominator int64) *int64 {
	if denominator == 0 {
		return nil
	}
	num := new(big.Int).Mul(big.NewInt(numerator), big.NewInt(10000))
	den := big.NewInt(denominator)
	q := new(big.Int).Quo(num, den)
	val := q.Int64()
	return &val
}

func (r *PostgresFinancialReportRepo) resolvePeriod(ctx context.Context, companyID, periodID string) (*models.ReportPeriodInfo, error) {
	var (
		id, name, status string
		startDate, endDate time.Time
		err error
	)

	if periodID != "" {
		err = r.pool.QueryRow(ctx, `
			SELECT id::text, name, start_date, end_date, status
			FROM fiscal_periods
			WHERE company_id = $1 AND id = $2
		`, companyID, periodID).Scan(&id, &name, &startDate, &endDate, &status)
	} else {
		err = r.pool.QueryRow(ctx, `
			SELECT id::text, name, start_date, end_date, status
			FROM fiscal_periods
			WHERE company_id = $1
			ORDER BY CASE WHEN status = 'open' THEN 0 ELSE 1 END, end_date DESC
			LIMIT 1
		`, companyID).Scan(&id, &name, &startDate, &endDate, &status)
	}

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("resolve fiscal period: %w", err)
	}

	return &models.ReportPeriodInfo{
		ID:        id,
		Name:      name,
		StartDate: startDate.Format("2006-01-02"),
		EndDate:   endDate.Format("2006-01-02"),
		Status:    status,
	}, nil
}

func (r *PostgresFinancialReportRepo) queryReviewQueue(ctx context.Context, companyID, periodID string, ac models.AuthContext) (models.ReportReviewQueue, error) {
	q := models.ReportReviewQueue{Scope: "company"}
	var rows pgx.Rows
	var err error

	if ac.Role == models.RoleStaff {
		q.Scope = "own"
		rows, err = r.pool.Query(ctx, `
			SELECT status, COUNT(*)::int
			FROM journal_entries
			WHERE company_id = $1 AND period_id = $2 AND created_by_code = $3
			GROUP BY status
		`, companyID, periodID, ac.UserCode)
	} else {
		rows, err = r.pool.Query(ctx, `
			SELECT status, COUNT(*)::int
			FROM journal_entries
			WHERE company_id = $1 AND period_id = $2
			GROUP BY status
		`, companyID, periodID)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return q, nil
		}
		return q, fmt.Errorf("query journal review queue: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return q, fmt.Errorf("scan review queue row: %w", err)
		}
		q.Total += count
		switch strings.ToLower(strings.TrimSpace(status)) {
		case "draft":
			q.Draft += count
		case "pending_review", "pending_supervisor_approval":
			q.PendingSupervisorApproval += count
		case "pending_admin_approval":
			q.PendingAdminApproval += count
		case "needs_revision":
			q.NeedsRevision += count
		case "posted", "approved_posted":
			q.ApprovedPosted += count
		case "rejected":
			q.Rejected += count
		case "reversed":
			q.Reversed += count
		}
	}
	if err := rows.Err(); err != nil {
		return q, fmt.Errorf("iterate review queue rows: %w", err)
	}

	q.PendingTotal = q.PendingSupervisorApproval + q.PendingAdminApproval + q.NeedsRevision
	return q, nil
}
