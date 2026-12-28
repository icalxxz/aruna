-- 20261228190001_gatekeeper_workflow_statuses.sql
-- Adds Supervisor-as-gatekeeper statuses to journal_entries and sub-ledger tables
-- while keeping legacy statuses valid for backward compatibility.

DO $$
BEGIN
    ALTER TABLE journal_entries DROP CONSTRAINT IF EXISTS journal_entries_status_check;
    ALTER TABLE journal_entries
        ADD CONSTRAINT journal_entries_status_check
        CHECK (status IN (
            'draft',
            'pending_review',
            'pending_supervisor_approval',
            'pending_admin_approval',
            'needs_revision',
            'posted',
            'approved_posted',
            'rejected',
            'reversed'
        ));
END $$;

DO $$
BEGIN
    ALTER TABLE documents DROP CONSTRAINT IF EXISTS documents_workflow_status_check;
    ALTER TABLE documents
        ADD CONSTRAINT documents_workflow_status_check
        CHECK (workflow_status IN (
            'draft',
            'pending_supervisor_review',
            'pending_supervisor_approval',
            'needs_revision',
            'pending_admin_approval',
            'approved_posted',
            'rejected'
        ));

    ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_workflow_status_check;
    ALTER TABLE payments
        ADD CONSTRAINT payments_workflow_status_check
        CHECK (workflow_status IN (
            'draft',
            'pending_supervisor_review',
            'pending_supervisor_approval',
            'needs_revision',
            'pending_admin_approval',
            'approved_posted',
            'rejected'
        ));

    ALTER TABLE parties DROP CONSTRAINT IF EXISTS parties_workflow_status_check;
    ALTER TABLE parties
        ADD CONSTRAINT parties_workflow_status_check
        CHECK (workflow_status IN (
            'draft',
            'pending_supervisor_review',
            'pending_supervisor_approval',
            'needs_revision',
            'pending_admin_approval',
            'approved_posted',
            'rejected'
        ));

    ALTER TABLE fixed_assets DROP CONSTRAINT IF EXISTS fixed_assets_workflow_status_check;
    ALTER TABLE fixed_assets
        ADD CONSTRAINT fixed_assets_workflow_status_check
        CHECK (workflow_status IN (
            'draft',
            'pending_supervisor_review',
            'pending_supervisor_approval',
            'needs_revision',
            'pending_admin_approval',
            'approved_posted',
            'rejected'
        ));
END $$;
