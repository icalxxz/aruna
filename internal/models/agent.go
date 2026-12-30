package models

import "time"

type AgentStep struct {
	Tool   string `json:"tool"`
	Result string `json:"result"`
}
type AgentProposal struct {
	Title  string `json:"title"`
	Reason string `json:"reason"`
}
type AgentMetrics struct {
	JournalCount int    `json:"journal_count"`
	CashIn       string `json:"cash_in"`
	CashOut      string `json:"cash_out"`
	NetCash      string `json:"net_cash"`
	ClosingCash  string `json:"closing_cash"`
}

type AgentRun struct {
	Summary    string         `json:"summary,omitempty"`
	Metrics    *AgentMetrics  `json:"metrics,omitempty"`
	ID         string         `json:"id"`
	CompanyID  string         `json:"company_id"`
	PeriodID   string         `json:"period_id"`
	Goal       string         `json:"goal"`
	Plan       []string       `json:"plan"`
	Steps      []AgentStep    `json:"steps"`
	Proposal   *AgentProposal `json:"proposal,omitempty"`
	Status     string         `json:"status"`
	ReviewNote string         `json:"review_note,omitempty"`
	ReviewedBy string         `json:"reviewed_by,omitempty"`
	TaskID     string         `json:"task_id,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}
