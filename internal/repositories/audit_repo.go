package repositories

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
)

// PostgresAuditRepo persists and queries verified AI audit runs and findings.
type PostgresAuditRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresAuditRepo constructs a PostgresAuditRepo.
func NewPostgresAuditRepo(pool *pgxpool.Pool) *PostgresAuditRepo {
	return &PostgresAuditRepo{pool: pool}
}

// SaveAuditRun atomically inserts an audit run and its verified findings.
func (r *PostgresAuditRepo) SaveAuditRun(ctx context.Context, run *models.AuditRun, findings []models.AuditFinding) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}

	cid, err := ensureCompanyRow(ctx, r.pool, run.CompanyID, "")
	if err != nil {
		return err
	}
	run.CompanyID = cid

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx, `
		INSERT INTO ai_audit_runs
		    (company_id, period_id, data_sha256, rule_version, rules_sha256, model_name, summary_json, triggered_by_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)
		RETURNING id, created_at
	`, run.CompanyID, run.PeriodID, run.DataSHA256, run.RuleVersion, run.RulesSHA256,
		run.ModelName, string(run.SummaryJSON), run.TriggeredByCode,
	).Scan(&run.ID, &run.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert ai_audit_run: %w", err)
	}

	for i := range findings {
		f := &findings[i]
		f.CompanyID = run.CompanyID
		f.RunID = run.ID
		txIDsJSON, err := json.Marshal(f.TransactionIDs)
		if err != nil {
			return fmt.Errorf("marshal transaction_ids[%d]: %w", i, err)
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO ai_audit_findings
			    (company_id, run_id, severity, category, title, description, transaction_ids, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)
			RETURNING id, created_at, updated_at
		`, f.CompanyID, f.RunID, f.Severity, f.Category, f.Title, f.Description, string(txIDsJSON), f.Status,
		).Scan(&f.ID, &f.CreatedAt, &f.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert ai_audit_finding[%d]: %w", i, err)
		}
	}

	return tx.Commit(ctx)
}

// ListAuditRuns returns AI audit runs for a company (optionally filtered by periodID).
func (r *PostgresAuditRepo) ListAuditRuns(ctx context.Context, companyID, periodID string) ([]models.AuditRun, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}

	var rows pgx.Rows
	var err error
	cid := pgCompanyID(companyID)
	if strings.TrimSpace(periodID) != "" {
		rows, err = r.pool.Query(ctx, `
			SELECT id, company_id, period_id, data_sha256, rule_version, rules_sha256, model_name, summary_json, triggered_by_code, created_at
			FROM ai_audit_runs
			WHERE company_id = $1 AND period_id = $2
			ORDER BY created_at DESC
			LIMIT 50
		`, cid, periodID)
	} else {
		rows, err = r.pool.Query(ctx, `
			SELECT id, company_id, period_id, data_sha256, rule_version, rules_sha256, model_name, summary_json, triggered_by_code, created_at
			FROM ai_audit_runs
			WHERE company_id = $1
			ORDER BY created_at DESC
			LIMIT 50
		`, cid)
	}
	if err != nil {
		return nil, fmt.Errorf("list ai_audit_runs: %w", err)
	}
	defer rows.Close()

	var runs []models.AuditRun
	for rows.Next() {
		var run models.AuditRun
		if err := rows.Scan(
			&run.ID, &run.CompanyID, &run.PeriodID, &run.DataSHA256,
			&run.RuleVersion, &run.RulesSHA256, &run.ModelName,
			&run.SummaryJSON, &run.TriggeredByCode, &run.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan ai_audit_run: %w", err)
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// GetAuditRunByID returns an audit run and its findings for a company.
func (r *PostgresAuditRepo) GetAuditRunByID(ctx context.Context, companyID, runID string) (*models.AuditRun, []models.AuditFinding, error) {
	if r == nil || r.pool == nil {
		return nil, nil, fmt.Errorf("postgres pool is not initialized")
	}

	cid := pgCompanyID(companyID)
	var run models.AuditRun
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, period_id, data_sha256, rule_version, rules_sha256, model_name, summary_json, triggered_by_code, created_at
		FROM ai_audit_runs
		WHERE company_id = $1 AND id = $2
	`, cid, runID).Scan(
		&run.ID, &run.CompanyID, &run.PeriodID, &run.DataSHA256,
		&run.RuleVersion, &run.RulesSHA256, &run.ModelName,
		&run.SummaryJSON, &run.TriggeredByCode, &run.CreatedAt,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("get ai_audit_run %s: %w", runID, err)
	}

	findings, err := r.ListFindings(ctx, companyID, runID, "", "", "")
	if err != nil {
		return nil, nil, err
	}
	return &run, findings, nil
}

// ListFindings queries AI audit findings filtered by optional runID, severity, category, and status.
func (r *PostgresAuditRepo) ListFindings(ctx context.Context, companyID, runID, severity, category, status string) ([]models.AuditFinding, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}

	query := `
		SELECT id, company_id, run_id, severity, category, title, description,
		       transaction_ids, status, COALESCE(reviewer_note, ''), COALESCE(reviewed_by_code, ''),
		       created_at, updated_at
		FROM ai_audit_findings
		WHERE company_id = $1
	`
	args := []any{pgCompanyID(companyID)}
	idx := 2
	if strings.TrimSpace(runID) != "" {
		query += fmt.Sprintf(" AND run_id = $%d", idx)
		args = append(args, runID)
		idx++
	}
	if strings.TrimSpace(severity) != "" {
		query += fmt.Sprintf(" AND severity = $%d", idx)
		args = append(args, severity)
		idx++
	}
	if strings.TrimSpace(category) != "" {
		query += fmt.Sprintf(" AND category = $%d", idx)
		args = append(args, category)
		idx++
	}
	if strings.TrimSpace(status) != "" {
		query += fmt.Sprintf(" AND status = $%d", idx)
		args = append(args, status)
		idx++
	}
	query += " ORDER BY created_at DESC LIMIT 100"

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list ai_audit_findings: %w", err)
	}
	defer rows.Close()

	var findings []models.AuditFinding
	for rows.Next() {
		var f models.AuditFinding
		var txIDsRaw []byte
		if err := rows.Scan(
			&f.ID, &f.CompanyID, &f.RunID, &f.Severity, &f.Category,
			&f.Title, &f.Description, &txIDsRaw, &f.Status,
			&f.ReviewerNote, &f.ReviewedByCode, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan ai_audit_finding: %w", err)
		}
		if len(txIDsRaw) > 0 {
			_ = json.Unmarshal(txIDsRaw, &f.TransactionIDs)
		}
		findings = append(findings, f)
	}
	return findings, rows.Err()
}

// UpdateFindingStatus updates triage status, note, and reviewer code on a finding.
func (r *PostgresAuditRepo) UpdateFindingStatus(
	ctx context.Context,
	companyID, findingID string,
	status models.FindingStatus,
	note, reviewerCode string,
) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}

	tag, err := r.pool.Exec(ctx, `
		UPDATE ai_audit_findings
		SET status = $3, reviewer_note = $4, reviewed_by_code = $5, updated_at = NOW()
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), findingID, status, note, reviewerCode)
	if err != nil {
		return fmt.Errorf("update ai_audit_finding: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("finding %s not found", findingID)
	}
	return nil
}
