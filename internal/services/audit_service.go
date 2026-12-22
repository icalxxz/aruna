package services

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"backend/internal/ai"
	"backend/internal/models"
)

// AuditGenerator abstracts Gemini structured output generation (implemented by *ai.GeminiClient).
type AuditGenerator interface {
	GenerateAudit(ctx context.Context, rules *ai.RuleBundle, prompt string) (*ai.AuditOutput, error)
}

// AuditStore abstracts persistence of verified AI audit runs and findings.
type AuditStore interface {
	SaveAuditRun(ctx context.Context, run *models.AuditRun, findings []models.AuditFinding) error
}

// AuditService orchestrates grounded AI audit runs:
// deterministic snapshot -> Gemini structured output -> strict verifier.go -> DB persistence.
type AuditService struct {
	rules     *ai.RuleBundle
	modelName string
	generator AuditGenerator
	store     AuditStore
}

// NewAuditService constructs an AuditService.
func NewAuditService(rules *ai.RuleBundle, modelName string, generator AuditGenerator, store AuditStore) *AuditService {
	return &AuditService{
		rules:     rules,
		modelName: modelName,
		generator: generator,
		store:     store,
	}
}

// RunAudit executes a grounded audit over a deterministic QuarterlyCashflow snapshot.
// Outputs failing ai.VerifyAuditOutput are strictly rejected and never persisted.
func (s *AuditService) RunAudit(
	ctx context.Context,
	snapshot models.QuarterlyCashflow,
	triggeredByCode string,
) (*models.AuditRun, []models.AuditFinding, error) {
	return s.RunAuditWithConfig(ctx, snapshot, triggeredByCode, nil, nil)
}

// RunAuditWithConfig executes a grounded audit using optional per-company custom rules and generator.
func (s *AuditService) RunAuditWithConfig(
	ctx context.Context,
	snapshot models.QuarterlyCashflow,
	triggeredByCode string,
	customRules *ai.RuleBundle,
	customGenerator AuditGenerator,
) (*models.AuditRun, []models.AuditFinding, error) {
	rules := s.rules
	if customRules != nil {
		rules = customRules
	}
	generator := s.generator
	if customGenerator != nil {
		generator = customGenerator
	}
	if s == nil || rules == nil {
		return nil, nil, fmt.Errorf("AI rule bundle not loaded")
	}
	if generator == nil {
		return nil, nil, fmt.Errorf("AI generator not configured")
	}
	if snapshot.DataSHA256 == "" {
		return nil, nil, fmt.Errorf("snapshot data_sha256 is required")
	}

	allowed := make(map[string]struct{}, len(snapshot.TransactionIDs))
	for _, id := range snapshot.TransactionIDs {
		allowed[id] = struct{}{}
	}

	promptPayload, err := json.Marshal(map[string]any{
		"rule_version":          rules.Version,
		"data_sha256":           snapshot.DataSHA256,
		"period_id":             snapshot.PeriodID,
		"opening_cash":          snapshot.OpeningCash.String(),
		"cash_inflow":           snapshot.CashInflow.String(),
		"cash_outflow":          snapshot.CashOutflow.String(),
		"reported_net_cashflow": snapshot.NetCashflow.String(),
		"closing_cash":          snapshot.ClosingCash.String(),
		"allowed_tx_ids":        snapshot.TransactionIDs,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("marshal audit prompt payload: %w", err)
	}

	prompt := "Audit snapshot keuangan kuartalan berikut sesuai aturan sistem. " +
		"Kembalikan JSON sesuai response_schema.json tanpa mengarang ID atau mengubah angka:\n" +
		string(promptPayload)

	out, err := generator.GenerateAudit(ctx, rules, prompt)
	if err != nil {
		return nil, nil, fmt.Errorf("generate audit: %w", err)
	}

	// Hard anti-hallucination gate before persistence
	if err := ai.VerifyAuditOutput(*out, ai.VerificationInput{
		ExpectedRuleVersion: rules.Version,
		ExpectedDataSHA256:  snapshot.DataSHA256,
		ExpectedNetCashflow: snapshot.NetCashflow,
		AllowedTxIDs:        allowed,
	}); err != nil {
		return nil, nil, fmt.Errorf("AI output failed verification: %w", err)
	}

	summaryBytes, err := json.Marshal(map[string]any{
		"executive_summary":     out.ExecutiveSummary,
		"reported_net_cashflow": out.ReportedNetCashflow,
		"finding_count":         len(out.Findings),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("marshal summary_json: %w", err)
	}

	now := time.Now().UTC()
	run := &models.AuditRun{
		CompanyID:       snapshot.CompanyID,
		PeriodID:        snapshot.PeriodID,
		DataSHA256:      snapshot.DataSHA256,
		RuleVersion:     s.rules.Version,
		RulesSHA256:     s.rules.RulesSHA256,
		ModelName:       s.modelName,
		SummaryJSON:     summaryBytes,
		TriggeredByCode: triggeredByCode,
		CreatedAt:       now,
	}

	findings := make([]models.AuditFinding, len(out.Findings))
	for i, f := range out.Findings {
		findings[i] = models.AuditFinding{
			CompanyID:      snapshot.CompanyID,
			Severity:       f.Severity,
			Category:       f.Category,
			Title:          f.Title,
			Description:    f.Description,
			TransactionIDs: f.TransactionIDs,
			Status:         models.FindingOpen,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
	}

	if s.store != nil {
		if err := s.store.SaveAuditRun(ctx, run, findings); err != nil {
			return nil, nil, fmt.Errorf("save verified audit run: %w", err)
		}
	}

	return run, findings, nil
}
