-- 002_rls_policies.sql
-- Row Level Security (RLS) tenant isolation policies for aruna.org

ALTER TABLE companies ENABLE ROW LEVEL SECURITY;
ALTER TABLE fiscal_periods ENABLE ROW LEVEL SECURITY;
ALTER TABLE accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE journal_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE journal_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE journal_approvals ENABLE ROW LEVEL SECURITY;
ALTER TABLE period_balances ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_audit_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_audit_findings ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_logs ENABLE ROW LEVEL SECURITY;

-- Policies enforce isolation by session setting app.current_company_id
DROP POLICY IF EXISTS tenant_isolation_companies ON companies;
CREATE POLICY tenant_isolation_companies ON companies
    USING (id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_fiscal_periods ON fiscal_periods;
CREATE POLICY tenant_isolation_fiscal_periods ON fiscal_periods
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_accounts ON accounts;
CREATE POLICY tenant_isolation_accounts ON accounts
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_journal_entries ON journal_entries;
CREATE POLICY tenant_isolation_journal_entries ON journal_entries
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_journal_lines ON journal_lines;
CREATE POLICY tenant_isolation_journal_lines ON journal_lines
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_journal_approvals ON journal_approvals;
CREATE POLICY tenant_isolation_journal_approvals ON journal_approvals
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_period_balances ON period_balances;
CREATE POLICY tenant_isolation_period_balances ON period_balances
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_ai_audit_runs ON ai_audit_runs;
CREATE POLICY tenant_isolation_ai_audit_runs ON ai_audit_runs
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_ai_audit_findings ON ai_audit_findings;
CREATE POLICY tenant_isolation_ai_audit_findings ON ai_audit_findings
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_audit_logs ON audit_logs;
CREATE POLICY tenant_isolation_audit_logs ON audit_logs
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);