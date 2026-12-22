package repositories

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
)

// PostgresForecastRepo persists and retrieves 1Q forecast runs in ai_forecast_runs.
type PostgresForecastRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresForecastRepo constructs a PostgresForecastRepo.
func NewPostgresForecastRepo(pool *pgxpool.Pool) *PostgresForecastRepo {
	return &PostgresForecastRepo{pool: pool}
}

// SaveForecastRun inserts a forecast run into ai_forecast_runs.
func (r *PostgresForecastRepo) SaveForecastRun(ctx context.Context, run *models.ForecastRun) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}

	cid, err := ensureCompanyRow(ctx, r.pool, run.CompanyID, "")
	if err != nil {
		return err
	}
	run.CompanyID = cid

	err = r.pool.QueryRow(ctx, `
		INSERT INTO ai_forecast_runs
		    (company_id, period_id, horizon_days, is_estimate, label, data_sha256, rule_version, rules_sha256,
		     model_name, baseline_json, scenarios_json, narrative_json, triggered_by_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11::jsonb, $12::jsonb, $13)
		RETURNING id, created_at
	`, run.CompanyID, run.PeriodID, run.HorizonDays, run.IsEstimate, run.Label,
		run.DataSHA256, run.RuleVersion, run.RulesSHA256, run.ModelName,
		string(run.BaselineJSON), string(run.ScenariosJSON), string(run.NarrativeJSON),
		run.TriggeredByCode,
	).Scan(&run.ID, &run.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert ai_forecast_run: %w", err)
	}
	return nil
}

// GetForecastRunByID retrieves a forecast run scoped by companyID.
func (r *PostgresForecastRepo) GetForecastRunByID(ctx context.Context, companyID, forecastID string) (*models.ForecastRun, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}

	var run models.ForecastRun
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, period_id, horizon_days, is_estimate, label, data_sha256,
		       rule_version, rules_sha256, model_name, baseline_json, scenarios_json,
		       narrative_json, triggered_by_code, created_at
		FROM ai_forecast_runs
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), forecastID).Scan(
		&run.ID, &run.CompanyID, &run.PeriodID, &run.HorizonDays, &run.IsEstimate,
		&run.Label, &run.DataSHA256, &run.RuleVersion, &run.RulesSHA256, &run.ModelName,
		&run.BaselineJSON, &run.ScenariosJSON, &run.NarrativeJSON, &run.TriggeredByCode,
		&run.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("get ai_forecast_run %s: %w", forecastID, err)
	}
	return &run, nil
}
