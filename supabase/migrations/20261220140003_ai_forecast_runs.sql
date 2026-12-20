-- 003_ai_forecast_runs.sql
-- 1Q (90-day) deterministic + AI narrative forecast storage

CREATE TABLE IF NOT EXISTS ai_forecast_runs (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    horizon_days INT NOT NULL DEFAULT 90 CHECK (horizon_days > 0),
    is_estimate BOOLEAN NOT NULL DEFAULT TRUE,
    label TEXT NOT NULL DEFAULT '1Q Forecast Estimate',
    data_sha256 CHAR(64) NOT NULL,
    rule_version TEXT NOT NULL,
    rules_sha256 CHAR(64) NOT NULL,
    model_name TEXT NOT NULL,
    baseline_json JSONB NOT NULL,
    scenarios_json JSONB NOT NULL,
    narrative_json JSONB NOT NULL,
    triggered_by_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (period_id, company_id) REFERENCES fiscal_periods(id, company_id)
);

ALTER TABLE ai_forecast_runs ENABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation_ai_forecast_runs ON ai_forecast_runs;
CREATE POLICY tenant_isolation_ai_forecast_runs ON ai_forecast_runs
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
