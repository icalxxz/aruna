-- 20270102174500_mode_approval_schema.sql
-- Sistem Persetujuan Perubahan Mode Operasi (Aruna)
-- Supports single_admin_otp (1 active admin/owner) and dual_approval (SoD, >= 2 active admin/owner).

CREATE TABLE IF NOT EXISTS mode_change_requests (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    from_mode TEXT NOT NULL CHECK (from_mode IN ('lean', 'growth', 'enterprise')),
    to_mode TEXT NOT NULL CHECK (to_mode IN ('lean', 'growth', 'enterprise')),
    requested_by_uid TEXT NOT NULL,
    requested_by_email TEXT NOT NULL,
    approval_mode TEXT NOT NULL CHECK (approval_mode IN ('single_admin_otp', 'dual_approval')),
    status TEXT NOT NULL CHECK (status IN ('awaiting_otp', 'pending_approval', 'approved', 'rejected', 'cancelled', 'expired')),
    terms_version TEXT NOT NULL,
    accepted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    approved_by_uid TEXT,
    approved_by_email TEXT,
    decided_at TIMESTAMPTZ,
    decision_note TEXT,
    otp_hash TEXT,
    otp_expires_at TIMESTAMPTZ,
    otp_attempts INT NOT NULL DEFAULT 0,
    otp_max_attempts INT NOT NULL DEFAULT 5,
    otp_last_sent_at TIMESTAMPTZ,
    otp_resend_count INT NOT NULL DEFAULT 0,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_mode_change_distinct_modes CHECK (from_mode <> to_mode)
);

CREATE INDEX IF NOT EXISTS idx_mode_change_requests_company_status
    ON mode_change_requests (company_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_mode_change_requests_requester
    ON mode_change_requests (company_id, requested_by_uid, created_at DESC);

-- Append-only consent & decision audit log for mode changes
CREATE TABLE IF NOT EXISTS mode_consent_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    request_id UUID NOT NULL REFERENCES mode_change_requests(id) ON DELETE RESTRICT,
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    from_mode TEXT NOT NULL CHECK (from_mode IN ('lean', 'growth', 'enterprise')),
    to_mode TEXT NOT NULL CHECK (to_mode IN ('lean', 'growth', 'enterprise')),
    actor_uid TEXT NOT NULL,
    actor_email TEXT NOT NULL,
    role TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('requested', 'otp_verified', 'approved', 'rejected', 'cancelled', 'mode_applied')),
    terms_version TEXT NOT NULL,
    ip_address TEXT,
    user_agent TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_mode_consent_logs_company_created
    ON mode_consent_logs (company_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_mode_consent_logs_request
    ON mode_consent_logs (request_id, created_at ASC);

-- Enforce append-only semantics on mode_consent_logs
CREATE OR REPLACE FUNCTION prevent_mode_consent_log_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'mode_consent_logs is append-only and cannot be modified or deleted';
END;
$$ LANGUAGE plpgsql;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgname = 'trg_mode_consent_logs_immutable'
          AND tgrelid = 'mode_consent_logs'::regclass
    ) THEN
        CREATE TRIGGER trg_mode_consent_logs_immutable
            BEFORE UPDATE OR DELETE ON mode_consent_logs
            FOR EACH ROW
            EXECUTE FUNCTION prevent_mode_consent_log_mutation();
    END IF;
END $$;

-- Row-Level Security (tenant isolation matching existing migrations)
ALTER TABLE mode_change_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE mode_consent_logs ENABLE ROW LEVEL SECURITY;
