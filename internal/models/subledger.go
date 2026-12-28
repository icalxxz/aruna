package models

import (
	"time"

	"backend/internal/utils"
)

// Fiscal period types and controlled lifecycle statuses.
const (
	PeriodTypeAnnual    = "ANNUAL"
	PeriodTypeMonthly   = "MONTHLY"
	PeriodTypeSubPeriod = "SUB_PERIOD"

	PeriodStatusOpen      = "open"
	PeriodStatusSoftClose = "soft_close"
	PeriodStatusLocked    = "locked"
	PeriodStatusArchived  = "archived"
)

// FiscalPeriod represents an accounting fiscal period for a company.
type FiscalPeriod struct {
	ID         string `json:"id"`
	CompanyID  string `json:"company_id"`
	Name       string `json:"name"`
	PeriodType string `json:"period_type"` // ANNUAL | MONTHLY | SUB_PERIOD
	StartDate  string `json:"start_date"`  // YYYY-MM-DD
	EndDate    string `json:"end_date"`    // YYYY-MM-DD
	Status     string `json:"status"`      // open | soft_close | locked | archived
}

// IsValidPeriodType checks whether t is a supported fiscal period type.
func IsValidPeriodType(t string) bool {
	return t == PeriodTypeAnnual || t == PeriodTypeMonthly || t == PeriodTypeSubPeriod
}

// IsValidPeriodStatus checks whether s is a supported fiscal period lifecycle status.
func IsValidPeriodStatus(s string) bool {
	return s == PeriodStatusOpen || s == PeriodStatusSoftClose || s == PeriodStatusLocked || s == PeriodStatusArchived
}

// PeriodsOverlap reports whether inclusive date ranges [startA, endA] and [startB, endB] intersect.
func PeriodsOverlap(startA, endA, startB, endB string) bool {
	return startA <= endB && startB <= endA
}

// Account represents a Chart of Accounts (COA) entry for a company.
type Account struct {
	ID            string    `json:"id"`
	CompanyID     string    `json:"company_id"`
	Code          string    `json:"code"`
	Name          string    `json:"name"`
	AccountType   string    `json:"account_type"` // asset | liability | equity | revenue | expense
	IsCashAccount bool      `json:"is_cash_account"`
	IsActive      bool      `json:"is_active"`
	CreatedAt     time.Time `json:"created_at"`
}

// Party represents a customer, vendor, employee, or combined counterparty.
type Party struct {
	ID        string    `json:"id"`
	CompanyID string    `json:"company_id"`
	PartyType string    `json:"party_type"` // customer | vendor | both | employee
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Email     string    `json:"email,omitempty"`
	TaxID     string    `json:"tax_id,omitempty"`
	IsActive  bool      `json:"is_active"`
	CreatedByCode  string `json:"created_by_code,omitempty"`
	WorkflowStatus string `json:"workflow_status,omitempty"`
	Version        int    `json:"version,omitempty"`
	ReviewNote     string `json:"review_note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Dimension represents a reporting tag (department, cost_center, project, branch).
type Dimension struct {
	ID            string `json:"id"`
	CompanyID     string `json:"company_id"`
	DimensionType string `json:"dimension_type"` // department | cost_center | project | branch
	Code          string `json:"code"`
	Name          string `json:"name"`
	IsActive      bool   `json:"is_active"`
}

// TaxCode defines a tax rate in integer basis points (0..10000).
type TaxCode struct {
	ID          string `json:"id"`
	CompanyID   string `json:"company_id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	RateBPS     int    `json:"rate_bps"`
	IsInclusive bool   `json:"is_inclusive"`
	IsActive    bool   `json:"is_active"`
}

// FXRate stores an exchange rate as an exact decimal string (NUMERIC(18,6)).
type FXRate struct {
	ID            string `json:"id"`
	CompanyID     string `json:"company_id"`
	BaseCurrency  string `json:"base_currency"`
	QuoteCurrency string `json:"quote_currency"`
	RateNumeric   string `json:"rate_numeric"`
	EffectiveDate string `json:"effective_date"` // YYYY-MM-DD
	Source        string `json:"source"`
}

// Attachment stores metadata for supporting evidence linked to a sub-ledger entity.
type Attachment struct {
	ID             string    `json:"id"`
	CompanyID      string    `json:"company_id"`
	EntityType     string    `json:"entity_type"`
	EntityID       string    `json:"entity_id"`
	FileName       string    `json:"file_name"`
	StoragePath    string    `json:"storage_path"`
	ContentType    string    `json:"content_type"`
	SHA256Hash     string    `json:"sha256_hash"`
	UploadedByCode string    `json:"uploaded_by_code"`
	CreatedAt      time.Time `json:"created_at"`
}

// Document represents an AR/AP document (sales_invoice, purchase_bill, credit_note, debit_note).
type Document struct {
	ID            string         `json:"id"`
	CompanyID     string         `json:"company_id"`
	PeriodID      string         `json:"period_id"`
	PartyID       string         `json:"party_id"`
	JournalID     *string        `json:"journal_id,omitempty"`
	DocType       string         `json:"doc_type"` // sales_invoice | purchase_bill | credit_note | debit_note
	DocNumber     string         `json:"doc_number"`
	IssueDate     string         `json:"issue_date"` // YYYY-MM-DD
	DueDate       string         `json:"due_date"`   // YYYY-MM-DD
	Currency      string         `json:"currency"`
	Subtotal      utils.Money    `json:"subtotal"`
	TaxAmount     utils.Money    `json:"tax_amount"`
	TotalAmount   utils.Money    `json:"total_amount"`
	Status         string         `json:"status"` // draft | issued | partially_paid | paid | void
	WorkflowStatus string         `json:"workflow_status,omitempty"`
	Version        int            `json:"version,omitempty"`
	ReviewNote     string         `json:"review_note,omitempty"`
	CreatedByCode  string         `json:"created_by_code"`
	Lines         []DocumentLine `json:"lines,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// DocumentLine represents a line item on an AR/AP document.
type DocumentLine struct {
	ID          string      `json:"id"`
	CompanyID   string      `json:"company_id"`
	DocumentID  string      `json:"document_id"`
	AccountID   string      `json:"account_id"`
	TaxCodeID   *string     `json:"tax_code_id,omitempty"`
	DimensionID *string     `json:"dimension_id,omitempty"`
	Description string      `json:"description"`
	Quantity    string      `json:"quantity"` // NUMERIC(18,4)
	UnitPrice   utils.Money `json:"unit_price"`
	LineTotal   utils.Money `json:"line_total"`
}

// Payment represents an inbound (AR) or outbound (AP) cash payment.
type Payment struct {
	ID            string              `json:"id"`
	CompanyID     string              `json:"company_id"`
	PartyID       string              `json:"party_id"`
	JournalID     *string             `json:"journal_id,omitempty"`
	Direction     string              `json:"direction"` // inbound | outbound
	PaymentNumber string              `json:"payment_number"`
	PaymentDate   string              `json:"payment_date"` // YYYY-MM-DD
	Method        string              `json:"method"`       // bank_transfer | cash | card | other
	Amount        utils.Money         `json:"amount"`
	Currency      string              `json:"currency"`
	Reference      string              `json:"reference,omitempty"`
	WorkflowStatus string              `json:"workflow_status,omitempty"`
	Version        int                 `json:"version,omitempty"`
	ReviewNote     string              `json:"review_note,omitempty"`
	CreatedByCode  string              `json:"created_by_code"`
	Allocations   []PaymentAllocation `json:"allocations,omitempty"`
	CreatedAt     time.Time           `json:"created_at"`
}

// PaymentAllocation links a payment amount to a document.
type PaymentAllocation struct {
	ID              string      `json:"id"`
	CompanyID       string      `json:"company_id"`
	PaymentID       string      `json:"payment_id"`
	DocumentID      string      `json:"document_id"`
	AllocatedAmount utils.Money `json:"allocated_amount"`
	CreatedAt       time.Time   `json:"created_at"`
}

// BankAccount maps a real bank account to a GL cash account.
type BankAccount struct {
	ID            string    `json:"id"`
	CompanyID     string    `json:"company_id"`
	AccountID     string    `json:"account_id"`
	BankName      string    `json:"bank_name"`
	AccountNumber string    `json:"account_number"`
	AccountHolder string    `json:"account_holder"`
	Currency      string    `json:"currency"`
	IsActive      bool      `json:"is_active"`
	CreatedAt     time.Time `json:"created_at"`
}

// BankTransaction represents an imported bank statement entry.
type BankTransaction struct {
	ID            string      `json:"id"`
	CompanyID     string      `json:"company_id"`
	BankAccountID string      `json:"bank_account_id"`
	TxDate        string      `json:"tx_date"` // YYYY-MM-DD
	ExternalRef   string      `json:"external_ref,omitempty"`
	Description   string      `json:"description"`
	Amount        utils.Money `json:"amount"`
	Direction     string      `json:"direction"` // credit | debit
	Status        string      `json:"status"`    // unmatched | matched | ignored
	ImportedAt    time.Time   `json:"imported_at"`
}

// ReconciliationMatch links a bank transaction to a posted journal line.
type ReconciliationMatch struct {
	ID                string      `json:"id"`
	CompanyID         string      `json:"company_id"`
	BankTransactionID string      `json:"bank_transaction_id"`
	JournalLineID     string      `json:"journal_line_id"`
	MatchedAmount     utils.Money `json:"matched_amount"`
	MatchedByCode     string      `json:"matched_by_code"`
	MatchedAt         time.Time   `json:"matched_at"`
}

// FixedAsset represents a depreciable company asset.
type FixedAsset struct {
	ID                 string      `json:"id"`
	CompanyID          string      `json:"company_id"`
	AssetAccountID     string      `json:"asset_account_id"`
	ExpenseAccountID   string      `json:"expense_account_id"`
	AccumDeprAccountID string      `json:"accum_depr_account_id"`
	AssetCode          string      `json:"asset_code"`
	Name               string      `json:"name"`
	AcquisitionDate    string      `json:"acquisition_date"` // YYYY-MM-DD
	AcquisitionCost    utils.Money `json:"acquisition_cost"`
	SalvageValue       utils.Money `json:"salvage_value"`
	UsefulLifeMonths   int         `json:"useful_life_months"`
	Method             string      `json:"method"` // straight_line
	Status             string      `json:"status"` // active | disposed | fully_depreciated
	WorkflowStatus     string      `json:"workflow_status,omitempty"`
	Version            int         `json:"version,omitempty"`
	ReviewNote         string      `json:"review_note,omitempty"`
	CreatedByCode      string      `json:"created_by_code,omitempty"`
	CreatedAt          time.Time   `json:"created_at"`
}

// DepreciationEntry represents a periodic depreciation charge for a fixed asset.
type DepreciationEntry struct {
	ID               string      `json:"id"`
	CompanyID        string      `json:"company_id"`
	FixedAssetID     string      `json:"fixed_asset_id"`
	PeriodID         string      `json:"period_id"`
	JournalID        *string     `json:"journal_id,omitempty"`
	DepreciationDate string      `json:"depreciation_date"` // YYYY-MM-DD
	Amount           utils.Money `json:"amount"`
	CreatedAt        time.Time   `json:"created_at"`
}
