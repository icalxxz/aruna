package ai

import (
	"testing"

	"backend/internal/utils"
)

func TestLoadRules(t *testing.T) {
	bundle, err := LoadRules("./rules", "")
	if err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if bundle.Version != "v1.0.0" {
		t.Errorf("got version %q, want v1.0.0", bundle.Version)
	}
	if !utils.IsValidSHA256(bundle.RulesSHA256) {
		t.Errorf("expected valid rules SHA-256, got %q", bundle.RulesSHA256)
	}
	if bundle.SystemRules == "" {
		t.Error("expected non-empty system rules")
	}
}

func TestVerifyAuditOutput(t *testing.T) {
	truth := VerificationInput{
		ExpectedRuleVersion: "v1.0.0",
		ExpectedDataSHA256:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ExpectedNetCashflow: 1250050, // 12500.50
		AllowedTxIDs: map[string]struct{}{
			"tx-100": {},
			"tx-200": {},
		},
	}

	valid := AuditOutput{
		RuleVersion:         "v1.0.0",
		DataSHA256:          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ExecutiveSummary:    "Arus kas kuartalan stabil.",
		ReportedNetCashflow: "12500.50",
		Findings: []AuditFindingOutput{
			{
				Severity:       "medium",
				Category:       "outlier_amount",
				Title:          "Lonjakan nominal transaksi",
				Description:    "Periksa bukti transaksi tx-100.",
				TransactionIDs: []string{"tx-100"},
			},
		},
	}

	if err := VerifyAuditOutput(valid, truth); err != nil {
		t.Fatalf("expected valid output to pass, got: %v", err)
	}

	// Fabricated ID must fail
	badID := valid
	badID.Findings = []AuditFindingOutput{
		{Severity: "high", Category: "duplicate_entry", Title: "Fake", TransactionIDs: []string{"tx-999"}},
	}
	if err := VerifyAuditOutput(badID, truth); err == nil {
		t.Error("expected fabricated transaction_id to be rejected")
	}

	// Cashflow drift must fail
	badMoney := valid
	badMoney.ReportedNetCashflow = "12500.99"
	if err := VerifyAuditOutput(badMoney, truth); err == nil {
		t.Error("expected net cashflow drift to be rejected")
	}

	// Rule version mismatch must fail
	badVersion := valid
	badVersion.RuleVersion = "v0.9.0"
	if err := VerifyAuditOutput(badVersion, truth); err == nil {
		t.Error("expected rule_version mismatch to be rejected")
	}

	// Hash mismatch must fail
	badHash := valid
	badHash.DataSHA256 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := VerifyAuditOutput(badHash, truth); err == nil {
		t.Error("expected data_sha256 mismatch to be rejected")
	}
}
