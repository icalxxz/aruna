package models

import (
	"encoding/json"
	"time"
)

// FindingStatus represents the triage state of an AI audit finding.
type FindingStatus string

const (
	FindingOpen          FindingStatus = "open"
	FindingAcknowledged  FindingStatus = "acknowledged"
	FindingResolved      FindingStatus = "resolved"
	FindingFalsePositive FindingStatus = "false_positive"
)

// AuditRun mirrors ai_audit_runs in Supabase PostgreSQL.
type AuditRun struct {
	ID              string          `json:"id"`
	CompanyID       string          `json:"company_id"`
	PeriodID        string          `json:"period_id"`
	DataSHA256      string          `json:"data_sha256"`
	RuleVersion     string          `json:"rule_version"`
	RulesSHA256     string          `json:"rules_sha256"`
	ModelName       string          `json:"model_name"`
	SummaryJSON     json.RawMessage `json:"summary_json"`
	TriggeredByCode string          `json:"triggered_by_code"`
	CreatedAt       time.Time       `json:"created_at"`
}

// AuditFinding mirrors ai_audit_findings in Supabase PostgreSQL.
type AuditFinding struct {
	ID             string        `json:"id"`
	CompanyID      string        `json:"company_id"`
	RunID          string        `json:"run_id"`
	Severity       string        `json:"severity"`
	Category       string        `json:"category"`
	Title          string        `json:"title"`
	Description    string        `json:"description"`
	TransactionIDs []string      `json:"transaction_ids"`
	Status         FindingStatus `json:"status"`
	ReviewerNote   string        `json:"reviewer_note,omitempty"`
	ReviewedByCode string        `json:"reviewed_by_code,omitempty"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}
