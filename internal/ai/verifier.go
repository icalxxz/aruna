package ai

import (
	"fmt"
	"strings"

	"backend/internal/utils"
)

// AuditFindingOutput represents a single finding returned by the AI model.
type AuditFindingOutput struct {
	Severity       string   `json:"severity"`
	Category       string   `json:"category"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	TransactionIDs []string `json:"transaction_ids"`
}

// AuditOutput represents the structured JSON output from Gemini for an audit run.
type AuditOutput struct {
	RuleVersion         string               `json:"rule_version"`
	DataSHA256          string               `json:"data_sha256"`
	ExecutiveSummary    string               `json:"executive_summary"`
	ReportedNetCashflow string               `json:"reported_net_cashflow"`
	Findings            []AuditFindingOutput `json:"findings"`
}

// VerificationInput defines the deterministic ground truth used by verifier.go.
type VerificationInput struct {
	ExpectedRuleVersion string
	ExpectedDataSHA256  string
	ExpectedNetCashflow utils.Money
	AllowedTxIDs        map[string]struct{}
}

// VerifyAuditOutput strictly validates AI output against deterministic DB ground truth.
// It rejects outputs with mismatched rule_version, data_sha256, fabricated transaction IDs,
// or summary figures that drift from SQL/Go calculations.
func VerifyAuditOutput(out AuditOutput, truth VerificationInput) error {
	if strings.TrimSpace(out.RuleVersion) != truth.ExpectedRuleVersion {
		return fmt.Errorf("rule_version mismatch: got %q, want %q", out.RuleVersion, truth.ExpectedRuleVersion)
	}
	if !strings.EqualFold(strings.TrimSpace(out.DataSHA256), strings.TrimSpace(truth.ExpectedDataSHA256)) {
		return fmt.Errorf("data_sha256 mismatch: got %q, want %q", out.DataSHA256, truth.ExpectedDataSHA256)
	}
	if strings.TrimSpace(out.ExecutiveSummary) == "" {
		return fmt.Errorf("executive_summary cannot be empty")
	}

	reportedNet, err := utils.ParseMoney(out.ReportedNetCashflow)
	if err != nil {
		return fmt.Errorf("invalid reported_net_cashflow %q: %w", out.ReportedNetCashflow, err)
	}
	if reportedNet != truth.ExpectedNetCashflow {
		return fmt.Errorf("net cashflow drift detected: AI reported %s, DB ground truth is %s",
			reportedNet.String(), truth.ExpectedNetCashflow.String())
	}

	for i, f := range out.Findings {
		if len(f.TransactionIDs) == 0 {
			return fmt.Errorf("finding[%d] (%q) must cite at least one transaction_id", i, f.Title)
		}
		for _, txID := range f.TransactionIDs {
			id := strings.TrimSpace(txID)
			if _, ok := truth.AllowedTxIDs[id]; !ok {
				return fmt.Errorf("finding[%d] cites unknown/fabricated transaction_id %q", i, id)
			}
		}
	}

	return nil
}
