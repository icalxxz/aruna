-- 20261225180001_enterprise_expansion_schema.sql
-- aruna.org Enterprise Expansion (Phase 3 - A.1.0.0.0.md)
-- Clean, idempotent migration respecting existing RLS, composite FKs, and tenant isolation via company_id.

-- ============================================================================
-- 1. TENANT CONFIGURATION EXTENSION (companies)
-- ============================================================================
ALTER TABLE companies
    ADD COLUMN IF NOT EXISTS operating_mode TEXT NOT NULL DEFAULT 'lean';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'chk_companies_operating_mode'
          AND conrelid = 'companies'::regclass
    ) THEN
        ALTER TABLE companies
            ADD CONSTRAINT chk_companies_operating_mode
            CHECK (operating_mode IN ('lean', 'growth', 'enterprise'));
    END IF;
END $$;

ALTER TABLE companies
    ADD COLUMN IF NOT EXISTS active_divisions TEXT[] NOT NULL
    DEFAULT ARRAY['treasury', 'ar_billing', 'ap_procurement', 'accounting_gl'];

CREATE INDEX IF NOT EXISTS idx_companies_operating_mode
    ON companies (operating_mode);

-- ============================================================================
-- 2. MASTER & DIMENSION EXTENSIONS (cost_centers, hierarchical accounts, parties)
-- ============================================================================

-- 2a. Hierarchical Chart of Accounts extension on existing `accounts` table
ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS parent_account_id UUID;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'fk_accounts_parent_account'
          AND conrelid = 'accounts'::regclass
    ) THEN
        ALTER TABLE accounts
            ADD CONSTRAINT fk_accounts_parent_account
            FOREIGN KEY (parent_account_id, company_id)
            REFERENCES accounts (id, company_id)
            ON DELETE RESTRICT;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_accounts_parent_account
    ON accounts (company_id, parent_account_id);

-- 2b. Dedicated `cost_centers` master table (complements generic `dimensions`)
CREATE TABLE IF NOT EXISTS cost_centers (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    parent_cost_center_id UUID,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    division TEXT,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, code),
    FOREIGN KEY (parent_cost_center_id, company_id)
        REFERENCES cost_centers (id, company_id)
        ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_cost_centers_company_division
    ON cost_centers (company_id, division, is_active);

-- 2c. Extend `parties.party_type` CHECK to include 'bank'
DO $$
DECLARE
    v_conname TEXT;
BEGIN
    SELECT c.conname INTO v_conname
    FROM pg_constraint c
    JOIN pg_attribute a
      ON a.attrelid = c.conrelid
     AND a.attnum = ANY (c.conkey)
    WHERE c.conrelid = 'parties'::regclass
      AND c.contype = 'c'
      AND a.attname = 'party_type'
    LIMIT 1;

    IF v_conname IS NOT NULL AND v_conname <> 'chk_parties_party_type' THEN
        EXECUTE format('ALTER TABLE parties DROP CONSTRAINT %I', v_conname);
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'chk_parties_party_type'
          AND conrelid = 'parties'::regclass
    ) THEN
        ALTER TABLE parties
            ADD CONSTRAINT chk_parties_party_type
            CHECK (party_type IN ('customer', 'vendor', 'both', 'employee', 'bank'));
    END IF;
END $$;

-- ============================================================================
-- 3. PERIOD CLOSE CHECKLISTS (Kelompok 3: Final Audit per Division/Module)
-- ============================================================================
CREATE TABLE IF NOT EXISTS period_close_checklists (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    division TEXT NOT NULL,
    module_key TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'PENDING'
        CHECK (status IN ('PENDING', 'IN_PROGRESS', 'READY', 'VERIFIED', 'BLOCKED')),
    checked_by_uid TEXT,
    verified_by_uid TEXT,
    notes TEXT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, period_id, division, module_key),
    FOREIGN KEY (period_id, company_id)
        REFERENCES fiscal_periods (id, company_id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_period_close_checklists_period_status
    ON period_close_checklists (company_id, period_id, status);

-- ============================================================================
-- 4. AI FINANCIAL TRACER & EXECUTIVE SNAPSHOT TABLES
-- ============================================================================

-- 4a. Custom AI Trace Rules (writable only in growth/enterprise; read-only/defaulted in lean)
CREATE TABLE IF NOT EXISTS ai_trace_rules (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    division TEXT NOT NULL,
    rules_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_by TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, division)
);

CREATE INDEX IF NOT EXISTS idx_ai_trace_rules_company_division
    ON ai_trace_rules (company_id, division);

-- Defense-in-depth trigger: block custom rule writes when tenant operating_mode is 'lean'
CREATE OR REPLACE FUNCTION fn_guard_ai_trace_rules_mode() RETURNS TRIGGER AS $$
DECLARE
    v_mode TEXT;
    v_company_id UUID;
BEGIN
    IF TG_OP = 'DELETE' THEN
        v_company_id := OLD.company_id;
    ELSE
        v_company_id := NEW.company_id;
    END IF;

    SELECT operating_mode INTO v_mode
    FROM companies
    WHERE id = v_company_id;

    IF v_mode = 'lean' THEN
        RAISE EXCEPTION 'FEATURE_NOT_AVAILABLE_IN_MODE: custom ai_trace_rules cannot be modified in lean mode (company_id=%)', v_company_id;
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_guard_ai_trace_rules_mode ON ai_trace_rules;
CREATE TRIGGER trg_guard_ai_trace_rules_mode
    BEFORE INSERT OR UPDATE OR DELETE ON ai_trace_rules
    FOR EACH ROW EXECUTE FUNCTION fn_guard_ai_trace_rules_mode();

-- 4b. AI Traces (mode-aware trace_depth + deterministic state_hash + STALE tracking)
CREATE TABLE IF NOT EXISTS ai_traces (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    trace_depth TEXT NOT NULL CHECK (trace_depth IN ('basic', 'standard', 'full')),
    state_hash CHAR(64) NOT NULL,
    status TEXT NOT NULL DEFAULT 'RUNNING'
        CHECK (status IN ('RUNNING', 'COMPLETED', 'STALE', 'FAILED')),
    summary TEXT,
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (period_id, company_id)
        REFERENCES fiscal_periods (id, company_id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_ai_traces_company_period_status
    ON ai_traces (company_id, period_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_ai_traces_state_hash
    ON ai_traces (company_id, period_id, state_hash);

-- 4c. AI Findings (human-in-the-loop lifecycle: AI_SUGGESTED -> APPROVED/REJECTED/NEEDS_REVISION/STALE)
CREATE TABLE IF NOT EXISTS ai_findings (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    trace_id UUID NOT NULL,
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    division TEXT NOT NULL,
    category TEXT NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    description TEXT NOT NULL,
    suggested_adjustment JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'AI_SUGGESTED'
        CHECK (status IN ('AI_SUGGESTED', 'APPROVED', 'REJECTED', 'NEEDS_REVISION', 'STALE')),
    reviewed_by TEXT,
    review_note TEXT,
    reviewed_at TIMESTAMPTZ,
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (trace_id, company_id)
        REFERENCES ai_traces (id, company_id)
        ON DELETE CASCADE,
    FOREIGN KEY (period_id, company_id)
        REFERENCES fiscal_periods (id, company_id)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_ai_findings_company_trace_status
    ON ai_findings (company_id, trace_id, status);

CREATE INDEX IF NOT EXISTS idx_ai_findings_company_period_division
    ON ai_findings (company_id, period_id, division, severity);

-- 4d. Executive Snapshots (immutable, published ONLY after period LOCK)
CREATE TABLE IF NOT EXISTS executive_snapshots (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    state_hash CHAR(64) NOT NULL,
    version INT NOT NULL DEFAULT 1 CHECK (version >= 1),
    metrics_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    approved_by TEXT NOT NULL,
    locked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, period_id, version),
    FOREIGN KEY (period_id, company_id)
        REFERENCES fiscal_periods (id, company_id)
        ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_executive_snapshots_company_period
    ON executive_snapshots (company_id, period_id, locked_at DESC);

-- Immutability trigger: locked executive snapshots cannot be modified or deleted
CREATE OR REPLACE FUNCTION fn_guard_executive_snapshot_immutable() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'Executive snapshot % is locked and immutable', OLD.id;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_guard_executive_snapshot_immutable ON executive_snapshots;
CREATE TRIGGER trg_guard_executive_snapshot_immutable
    BEFORE UPDATE OR DELETE ON executive_snapshots
    FOR EACH ROW EXECUTE FUNCTION fn_guard_executive_snapshot_immutable();

-- Guard trigger: executive snapshot may only be inserted for a LOCKED fiscal period
CREATE OR REPLACE FUNCTION fn_guard_executive_snapshot_period_locked() RETURNS TRIGGER AS $$
DECLARE
    v_status TEXT;
BEGIN
    SELECT status INTO v_status
    FROM fiscal_periods
    WHERE id = NEW.period_id AND company_id = NEW.company_id;

    IF v_status IS DISTINCT FROM 'locked' THEN
        RAISE EXCEPTION 'Executive snapshot can only be published for a locked period (%)', NEW.period_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_guard_executive_snapshot_period_locked ON executive_snapshots;
CREATE TRIGGER trg_guard_executive_snapshot_period_locked
    BEFORE INSERT ON executive_snapshots
    FOR EACH ROW EXECUTE FUNCTION fn_guard_executive_snapshot_period_locked();

-- ============================================================================
-- 5. AUDIT LOGS EXTENSION (role/division/operating_mode change tracking)
-- ============================================================================
ALTER TABLE audit_logs
    ADD COLUMN IF NOT EXISTS actor_uid TEXT,
    ADD COLUMN IF NOT EXISTS target_uid TEXT,
    ADD COLUMN IF NOT EXISTS division TEXT,
    ADD COLUMN IF NOT EXISTS old_value JSONB,
    ADD COLUMN IF NOT EXISTS new_value JSONB,
    ADD COLUMN IF NOT EXISTS reason TEXT;

CREATE INDEX IF NOT EXISTS idx_audit_logs_company_created
    ON audit_logs (company_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_audit_logs_company_actor_target
    ON audit_logs (company_id, actor_uid, target_uid);

-- ============================================================================
-- 6. ROW LEVEL SECURITY (RLS) TENANT ISOLATION POLICIES
-- ============================================================================
ALTER TABLE cost_centers ENABLE ROW LEVEL SECURITY;
ALTER TABLE period_close_checklists ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_trace_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_traces ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_findings ENABLE ROW LEVEL SECURITY;
ALTER TABLE executive_snapshots ENABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation_cost_centers ON cost_centers;
CREATE POLICY tenant_isolation_cost_centers ON cost_centers
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_period_close_checklists ON period_close_checklists;
CREATE POLICY tenant_isolation_period_close_checklists ON period_close_checklists
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_ai_trace_rules ON ai_trace_rules;
CREATE POLICY tenant_isolation_ai_trace_rules ON ai_trace_rules
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_ai_traces ON ai_traces;
CREATE POLICY tenant_isolation_ai_traces ON ai_traces
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_ai_findings ON ai_findings;
CREATE POLICY tenant_isolation_ai_findings ON ai_findings
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);

DROP POLICY IF EXISTS tenant_isolation_executive_snapshots ON executive_snapshots;
CREATE POLICY tenant_isolation_executive_snapshots ON executive_snapshots
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
