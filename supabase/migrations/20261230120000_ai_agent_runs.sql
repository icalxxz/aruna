CREATE TABLE IF NOT EXISTS ai_agent_runs (
 id text PRIMARY KEY,
 company_id text NOT NULL,
 period_id text NOT NULL,
 status text NOT NULL,
 payload jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ai_agent_runs_company_created ON ai_agent_runs(company_id, created_at DESC);
