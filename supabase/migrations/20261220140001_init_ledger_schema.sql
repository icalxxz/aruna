-- 001_init_ledger_schema.sql
-- aruna.org core double-entry ledger, dual-approval, immutability triggers & AI audit tables

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Companies (tenant root)
CREATE TABLE IF NOT EXISTS companies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    base_currency CHAR(3) NOT NULL DEFAULT 'IDR',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Fiscal Periods
CREATE TABLE IF NOT EXISTS fiscal_periods (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'locked')),
    locked_at TIMESTAMPTZ,
    locked_by_code TEXT,
    PRIMARY KEY (id, company_id),
    CHECK (end_date >= start_date)
);

-- Chart of Accounts
CREATE TABLE IF NOT EXISTS accounts (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    account_type TEXT NOT NULL CHECK (account_type IN ('asset', 'liability', 'equity', 'revenue', 'expense')),
    is_cash_account BOOLEAN NOT NULL DEFAULT FALSE,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, code)
);

-- Journal Entries (header)
CREATE TABLE IF NOT EXISTS journal_entries (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    journal_number TEXT NOT NULL,
    entry_date DATE NOT NULL,
    description TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'pending_review', 'posted', 'rejected', 'reversed')),
    rejection_reason TEXT,
    reversal_of_id UUID,
    created_by_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, journal_number),
    FOREIGN KEY (period_id, company_id) REFERENCES fiscal_periods(id, company_id),
    FOREIGN KEY (reversal_of_id, company_id) REFERENCES journal_entries(id, company_id)
);

-- Journal Lines (double-entry detail, exact NUMERIC(18, 2))
CREATE TABLE IF NOT EXISTS journal_lines (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    journal_id UUID NOT NULL,
    account_id UUID NOT NULL,
    description TEXT,
    debit NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (debit >= 0),
    credit NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (credit >= 0),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (journal_id, company_id) REFERENCES journal_entries(id, company_id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, company_id) REFERENCES accounts(id, company_id),
    CHECK ((debit > 0 AND credit = 0) OR (credit > 0 AND debit = 0))
);

-- Dual-Approval records (admin + supervisor)
CREATE TABLE IF NOT EXISTS journal_approvals (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    journal_id UUID NOT NULL,
    approver_role TEXT NOT NULL CHECK (approver_role IN ('admin', 'supervisor')),
    approver_code TEXT NOT NULL,
    decision TEXT NOT NULL CHECK (decision IN ('approved', 'rejected')),
    reason TEXT,
    decided_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, journal_id, approver_role),
    FOREIGN KEY (journal_id, company_id) REFERENCES journal_entries(id, company_id) ON DELETE CASCADE
);

-- Period Balances snapshot
CREATE TABLE IF NOT EXISTS period_balances (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    period_id UUID NOT NULL,
    account_id UUID NOT NULL,
    opening_balance NUMERIC(18, 2) NOT NULL DEFAULT 0,
    total_debit NUMERIC(18, 2) NOT NULL DEFAULT 0,
    total_credit NUMERIC(18, 2) NOT NULL DEFAULT 0,
    closing_balance NUMERIC(18, 2) NOT NULL DEFAULT 0,
    computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, period_id, account_id),
    FOREIGN KEY (period_id, company_id) REFERENCES fiscal_periods(id, company_id),
    FOREIGN KEY (account_id, company_id) REFERENCES accounts(id, company_id)
);

-- AI Audit Runs & Findings
CREATE TABLE IF NOT EXISTS ai_audit_runs (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    data_sha256 CHAR(64) NOT NULL,
    rule_version TEXT NOT NULL,
    rules_sha256 CHAR(64) NOT NULL,
    model_name TEXT NOT NULL,
    summary_json JSONB NOT NULL,
    triggered_by_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (period_id, company_id) REFERENCES fiscal_periods(id, company_id)
);

CREATE TABLE IF NOT EXISTS ai_audit_findings (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    run_id UUID NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    category TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    transaction_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'acknowledged', 'resolved', 'false_positive')),
    reviewer_note TEXT,
    reviewed_by_code TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (run_id, company_id) REFERENCES ai_audit_runs(id, company_id) ON DELETE CASCADE
);

-- Audit Logs (append-only trail)
CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    actor_code TEXT NOT NULL,
    action TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Triggers: guard locked period
CREATE OR REPLACE FUNCTION fn_guard_journal_period() RETURNS TRIGGER AS $$
DECLARE
    v_status TEXT;
BEGIN
    SELECT status INTO v_status
    FROM fiscal_periods
    WHERE id = NEW.period_id AND company_id = NEW.company_id;

    IF v_status = 'locked' THEN
        RAISE EXCEPTION 'Cannot mutate journal in a locked fiscal period (%)', NEW.period_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_guard_journal_period ON journal_entries;
CREATE TRIGGER trg_guard_journal_period
    BEFORE INSERT OR UPDATE ON journal_entries
    FOR EACH ROW EXECUTE FUNCTION fn_guard_journal_period();

-- Triggers: guard posted journal mutation (immutability)
CREATE OR REPLACE FUNCTION fn_guard_posted_journal_mutation() RETURNS TRIGGER AS $$
BEGIN
    IF OLD.status = 'posted' THEN
        IF TG_OP = 'DELETE' THEN
            RAISE EXCEPTION 'Posted journal % cannot be deleted; create a reversal entry instead', OLD.id;
        END IF;
        IF NEW.status <> 'reversed' THEN
            RAISE EXCEPTION 'Posted journal % is immutable; only status transition to reversed is allowed', OLD.id;
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_guard_posted_journal_mutation ON journal_entries;
CREATE TRIGGER trg_guard_posted_journal_mutation
    BEFORE UPDATE OR DELETE ON journal_entries
    FOR EACH ROW EXECUTE FUNCTION fn_guard_posted_journal_mutation();

-- Triggers: guard posted journal lines
CREATE OR REPLACE FUNCTION fn_guard_posted_journal_lines() RETURNS TRIGGER AS $$
DECLARE
    v_status TEXT;
    v_journal_id UUID;
    v_company_id UUID;
BEGIN
    IF TG_OP = 'DELETE' THEN
        v_journal_id := OLD.journal_id;
        v_company_id := OLD.company_id;
    ELSE
        v_journal_id := NEW.journal_id;
        v_company_id := NEW.company_id;
    END IF;

    SELECT status INTO v_status
    FROM journal_entries
    WHERE id = v_journal_id AND company_id = v_company_id;

    IF v_status = 'posted' THEN
        RAISE EXCEPTION 'Cannot modify lines of posted journal %', v_journal_id;
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_guard_posted_journal_lines ON journal_lines;
CREATE TRIGGER trg_guard_posted_journal_lines
    BEFORE INSERT OR UPDATE OR DELETE ON journal_lines
    FOR EACH ROW EXECUTE FUNCTION fn_guard_posted_journal_lines();

-- Deferred constraint trigger: posted journal must be balanced with >= 2 lines
CREATE OR REPLACE FUNCTION fn_check_journal_balanced() RETURNS TRIGGER AS $$
DECLARE
    v_line_count INT;
    v_debit NUMERIC(18, 2);
    v_credit NUMERIC(18, 2);
    v_approval_count INT;
BEGIN
    IF NEW.status = 'posted' THEN
        SELECT COUNT(*), COALESCE(SUM(debit), 0), COALESCE(SUM(credit), 0)
        INTO v_line_count, v_debit, v_credit
        FROM journal_lines
        WHERE journal_id = NEW.id AND company_id = NEW.company_id;

        IF v_line_count < 2 THEN
            RAISE EXCEPTION 'Posted journal % must have at least 2 lines', NEW.id;
        END IF;
        IF v_debit <> v_credit OR v_debit <= 0 THEN
            RAISE EXCEPTION 'Posted journal % is unbalanced (debit=%, credit=%)', NEW.id, v_debit, v_credit;
        END IF;

        SELECT COUNT(*) INTO v_approval_count
        FROM journal_approvals
        WHERE journal_id = NEW.id
          AND company_id = NEW.company_id
          AND decision = 'approved'
          AND approver_role IN ('admin', 'supervisor');

        IF v_approval_count < 2 THEN
            RAISE EXCEPTION 'Posted journal % requires approved decisions from both admin and supervisor', NEW.id;
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_check_journal_balanced ON journal_entries;
CREATE CONSTRAINT TRIGGER trg_check_journal_balanced
    AFTER INSERT OR UPDATE OF status ON journal_entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION fn_check_journal_balanced();
