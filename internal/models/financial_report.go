package models

import (
	"time"

	"backend/internal/utils"
)

// ReportLineItem represents a single human-readable line inside a financial statement.
type ReportLineItem struct {
	Code    string      `json:"code"`
	Label   string      `json:"label"`
	Amount  utils.Money `json:"amount"`
	Section string      `json:"section,omitempty"`
}

// ReportPeriodInfo summarizes the fiscal period associated with a financial report.
type ReportPeriodInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Status    string `json:"status"`
}

// ReportIncomeStatement contains the Laba Rugi breakdown in exact integer minor units.
type ReportIncomeStatement struct {
	Revenue        utils.Money      `json:"revenue"`
	COGS           utils.Money      `json:"cogs"`
	GrossProfit    utils.Money      `json:"gross_profit"`
	OPEX           utils.Money      `json:"opex"`
	EBIT           utils.Money      `json:"ebit"`
	InterestAndTax utils.Money      `json:"interest_and_tax"`
	NetIncome      utils.Money      `json:"net_income"`
	Lines          []ReportLineItem `json:"lines"`
}

// ReportBalanceSheet contains the Neraca breakdown and accounting equation verification.
type ReportBalanceSheet struct {
	CurrentAssets      utils.Money      `json:"current_assets"`
	NonCurrentAssets   utils.Money      `json:"non_current_assets"`
	TotalAssets        utils.Money      `json:"total_assets"`
	CurrentLiabilities utils.Money      `json:"current_liabilities"`
	LongTermLiabs      utils.Money      `json:"long_term_liabilities"`
	TotalLiabilities   utils.Money      `json:"total_liabilities"`
	TotalEquity        utils.Money      `json:"total_equity"`
	Balanced           bool             `json:"balanced"`
	Delta              utils.Money      `json:"delta"`
	Lines              []ReportLineItem `json:"lines"`
}

// ReportCashFlow contains the Arus Kas summary for the selected period.
type ReportCashFlow struct {
	OpeningCash       utils.Money `json:"opening_cash"`
	CashInflow        utils.Money `json:"cash_inflow"`
	CashOutflow       utils.Money `json:"cash_outflow"`
	NetCashflow       utils.Money `json:"net_cashflow"`
	OperatingCashFlow utils.Money `json:"operating_cash_flow"`
	EndingCash        utils.Money `json:"ending_cash"`
}

// ReportReviewQueue mirrors journal workflow statuses used by JournalsTab.jsx.
type ReportReviewQueue struct {
	Draft                     int    `json:"draft"`
	PendingSupervisorApproval int    `json:"pending_supervisor_approval"`
	PendingAdminApproval      int    `json:"pending_admin_approval"`
	NeedsRevision             int    `json:"needs_revision"`
	ApprovedPosted            int    `json:"approved_posted"`
	Rejected                  int    `json:"rejected"`
	Reversed                  int    `json:"reversed"`
	Total                     int    `json:"total"`
	PendingTotal              int    `json:"pending_total"`
	Scope                     string `json:"scope"` // "company" or "own"
}

// ReportRatios holds deterministic financial ratios scaled in basis points (10000 = 100%).
type ReportRatios struct {
	CurrentRatioBPS *int64 `json:"current_ratio_bps"`
	DARBPS          *int64 `json:"dar_bps"`
	DERBPS          *int64 `json:"der_bps"`
	GPMBPS          *int64 `json:"gpm_bps"`
	OPMBPS          *int64 `json:"opm_bps"`
	NPMBPS          *int64 `json:"npm_bps"`
	ROEBPS          *int64 `json:"roe_bps"`
}

// FinancialReport is the unified payload for GET /api/v1/reports/financial.
type FinancialReport struct {
	CompanyID         string                `json:"company_id"`
	Mode              OperatingMode         `json:"mode"`
	PeriodFound       bool                  `json:"period_found"`
	Period            *ReportPeriodInfo     `json:"period,omitempty"`
	HasData           bool                   `json:"has_data"`
	HasPostedJournals bool                   `json:"has_posted_journals"`
	JournalCount      int                    `json:"journal_count"`
	Message           string                 `json:"message,omitempty"`
	RoleScope         string                `json:"role_scope"`
	CanExport         bool                  `json:"can_export"`
	Currency          string                `json:"currency"`
	Summary           FinancialReportSummary `json:"summary"`
	IncomeStatement   ReportIncomeStatement `json:"income_statement"`
	BalanceSheet      ReportBalanceSheet    `json:"balance_sheet"`
	CashFlow          ReportCashFlow        `json:"cash_flow"`
	Ratios            ReportRatios          `json:"ratios"`
	ReviewQueue       ReportReviewQueue     `json:"review_queue"`
	GeneratedAt       time.Time             `json:"generated_at"`
}

// FinancialReportSummary surfaces top-level headline figures for the report cards.
type FinancialReportSummary struct {
	Revenue          utils.Money `json:"revenue"`
	TotalExpense     utils.Money `json:"total_expense"`
	NetIncome        utils.Money `json:"net_income"`
	TotalAssets      utils.Money `json:"total_assets"`
	TotalLiabilities utils.Money `json:"total_liabilities"`
	TotalEquity      utils.Money `json:"total_equity"`
	EndingCash       utils.Money `json:"ending_cash"`
	PostedJournals   int         `json:"posted_journals"`
}
