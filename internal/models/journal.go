package models

import (
	"time"

	"backend/internal/utils"
)

// JournalStatus defines the lifecycle states of a double-entry journal.
type JournalStatus string

const (
	JournalDraft                      JournalStatus = "draft"
	JournalPendingReview              JournalStatus = "pending_review" // legacy alias
	JournalPendingSupervisorApproval  JournalStatus = "pending_supervisor_approval"
	JournalPendingAdminApproval       JournalStatus = "pending_admin_approval"
	JournalNeedsRevision              JournalStatus = "needs_revision"
	JournalPosted                     JournalStatus = "posted" // legacy alias
	JournalApprovedPosted             JournalStatus = "approved_posted"
	JournalRejected                   JournalStatus = "rejected"
	JournalReversed                   JournalStatus = "reversed"
)

// ApprovalDecision represents an admin or supervisor decision on a journal.
type ApprovalDecision string

const (
	DecisionApproved ApprovalDecision = "approved"
	DecisionRejected ApprovalDecision = "rejected"
)

// JournalEntry represents a journal header in Supabase PostgreSQL.
type JournalEntry struct {
	ID              string        `json:"id"`
	CompanyID       string        `json:"company_id"`
	PeriodID        string        `json:"period_id"`
	JournalNumber   string        `json:"journal_number"`
	EntryDate       time.Time     `json:"entry_date"`
	Description     string        `json:"description"`
	Status          JournalStatus `json:"status"`
	RejectionReason string        `json:"rejection_reason,omitempty"`
	ReversalOfID    *string       `json:"reversal_of_id,omitempty"`
	CreatedByCode   string        `json:"created_by_code"`
	TotalDebit      utils.Money   `json:"total_debit"`
	TotalCredit     utils.Money   `json:"total_credit"`
	Lines           []JournalLine `json:"lines,omitempty"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
}

// JournalLine uses exact integer minor units (utils.Money) for debit and credit.
type JournalLine struct {
	ID          string      `json:"id"`
	CompanyID   string      `json:"company_id"`
	JournalID   string      `json:"journal_id"`
	AccountID   string      `json:"account_id"`
	Description string      `json:"description,omitempty"`
	Debit       utils.Money `json:"debit"`
	Credit      utils.Money `json:"credit"`
}

// JournalApproval records dual-approval decisions by admin and supervisor.
type JournalApproval struct {
	ID           string           `json:"id"`
	CompanyID    string           `json:"company_id"`
	JournalID    string           `json:"journal_id"`
	ApproverRole Role             `json:"approver_role"`
	ApproverCode string           `json:"approver_code"`
	Decision     ApprovalDecision `json:"decision"`
	Reason       string           `json:"reason,omitempty"`
	DecidedAt    time.Time        `json:"decided_at"`
}
