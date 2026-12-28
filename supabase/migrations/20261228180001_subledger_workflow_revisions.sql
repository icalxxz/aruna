-- 20261228180001_subledger_workflow_revisions.sql
-- Adds multi-step approval workflow state machine, optimistic locking (version),
-- audit revision history table, and RLS tenant isolation for the 4 sub-ledger tables:
-- documents, payments, parties, fixed_assets.

-- 1. Documents workflow columns
ALTER TABLE documents
    ADD COLUMN IF NOT EXISTS workflow_status TEXT NOT NULL DEFAULT 'draft',
    ADD COLUMN IF NOT EXISTS version INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS submitted_by_code TEXT,
    ADD COLUMN IF NOT EXISTS submitted_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS supervisor_by_code TEXT,
    ADD COLUMN IF NOT EXISTS supervisor_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS approved_by_code TEXT,
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rejected_by_code TEXT,
    ADD COLUMN IF NOT EXISTS rejected_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS review_note TEXT;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'documents_workflow_status_check'
    ) THEN
        ALTER TABLE documents
            ADD CONSTRAINT documents_workflow_status_check
            CHECK (workflow_status IN (
                'draft',
                'pending_supervisor_review',
                'needs_revision',
                'pending_admin_approval',
                'approved_posted',
                'rejected'
            ));
    END IF;
END $$;

-- 2. Payments workflow columns
ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS workflow_status TEXT NOT NULL DEFAULT 'draft',
    ADD COLUMN IF NOT EXISTS version INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS submitted_by_code TEXT,
    ADD COLUMN IF NOT EXISTS submitted_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS supervisor_by_code TEXT,
    ADD COLUMN IF NOT EXISTS supervisor_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS approved_by_code TEXT,
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rejected_by_code TEXT,
    ADD COLUMN IF NOT EXISTS rejected_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS review_note TEXT,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'payments_workflow_status_check'
    ) THEN
        ALTER TABLE payments
            ADD CONSTRAINT payments_workflow_status_check
            CHECK (workflow_status IN (
                'draft',
                'pending_supervisor_review',
                'needs_revision',
                'pending_admin_approval',
                'approved_posted',
                'rejected'
            ));
    END IF;
END $$;

-- 3. Parties workflow columns
ALTER TABLE parties
    ADD COLUMN IF NOT EXISTS workflow_status TEXT NOT NULL DEFAULT 'draft',
    ADD COLUMN IF NOT EXISTS version INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS created_by_code TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS submitted_by_code TEXT,
    ADD COLUMN IF NOT EXISTS submitted_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS supervisor_by_code TEXT,
    ADD COLUMN IF NOT EXISTS supervisor_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS approved_by_code TEXT,
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rejected_by_code TEXT,
    ADD COLUMN IF NOT EXISTS rejected_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS review_note TEXT,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'parties_workflow_status_check'
    ) THEN
        ALTER TABLE parties
            ADD CONSTRAINT parties_workflow_status_check
            CHECK (workflow_status IN (
                'draft',
                'pending_supervisor_review',
                'needs_revision',
                'pending_admin_approval',
                'approved_posted',
                'rejected'
            ));
    END IF;
END $$;

-- 4. Fixed Assets workflow columns
ALTER TABLE fixed_assets
    ADD COLUMN IF NOT EXISTS workflow_status TEXT NOT NULL DEFAULT 'draft',
    ADD COLUMN IF NOT EXISTS version INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS created_by_code TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS submitted_by_code TEXT,
    ADD COLUMN IF NOT EXISTS submitted_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS supervisor_by_code TEXT,
    ADD COLUMN IF NOT EXISTS supervisor_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS approved_by_code TEXT,
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rejected_by_code TEXT,
    ADD COLUMN IF NOT EXISTS rejected_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS review_note TEXT,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fixed_assets_workflow_status_check'
    ) THEN
        ALTER TABLE fixed_assets
            ADD CONSTRAINT fixed_assets_workflow_status_check
            CHECK (workflow_status IN (
                'draft',
                'pending_supervisor_review',
                'needs_revision',
                'pending_admin_approval',
                'approved_posted',
                'rejected'
            ));
    END IF;
END $$;

-- 5. Revision history / audit trail table for all 4 sub-ledger tabs
CREATE TABLE IF NOT EXISTS subledger_revisions (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    entity_type TEXT NOT NULL CHECK (entity_type IN ('document', 'payment', 'party', 'fixed_asset')),
    entity_id UUID NOT NULL,
    version INT NOT NULL DEFAULT 1,
    action TEXT NOT NULL CHECK (action IN (
        'create',
        'edit',
        'submit_to_supervisor',
        'request_revision',
        'submit_to_admin',
        'approve_post',
        'reject',
        'delete'
    )),
    from_status TEXT,
    to_status TEXT,
    actor_code TEXT NOT NULL,
    actor_role TEXT NOT NULL,
    note TEXT,
    changes_json JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id)
);

CREATE INDEX IF NOT EXISTS idx_subledger_revisions_entity
    ON subledger_revisions (company_id, entity_type, entity_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_documents_workflow_status
    ON documents (company_id, workflow_status);
CREATE INDEX IF NOT EXISTS idx_payments_workflow_status
    ON payments (company_id, workflow_status);
CREATE INDEX IF NOT EXISTS idx_parties_workflow_status
    ON parties (company_id, workflow_status);
CREATE INDEX IF NOT EXISTS idx_fixed_assets_workflow_status
    ON fixed_assets (company_id, workflow_status);

ALTER TABLE subledger_revisions ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation_subledger_revisions ON subledger_revisions;
CREATE POLICY tenant_isolation_subledger_revisions ON subledger_revisions
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
