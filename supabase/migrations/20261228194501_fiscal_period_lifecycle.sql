-- 20261228194501_fiscal_period_lifecycle.sql
-- Adds period_type (ANNUAL | MONTHLY | SUB_PERIOD), expanded controlled lifecycle statuses
-- (open | soft_close | locked | archived), updated_at, and anti-overlap lookup index on fiscal_periods.

ALTER TABLE fiscal_periods
    ADD COLUMN IF NOT EXISTS period_type TEXT NOT NULL DEFAULT 'MONTHLY',
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

DO $$
BEGIN
    ALTER TABLE fiscal_periods DROP CONSTRAINT IF EXISTS fiscal_periods_period_type_check;
    ALTER TABLE fiscal_periods
        ADD CONSTRAINT fiscal_periods_period_type_check
        CHECK (period_type IN ('ANNUAL', 'MONTHLY', 'SUB_PERIOD'));

    ALTER TABLE fiscal_periods DROP CONSTRAINT IF EXISTS fiscal_periods_status_check;
    ALTER TABLE fiscal_periods
        ADD CONSTRAINT fiscal_periods_status_check
        CHECK (status IN ('open', 'soft_close', 'locked', 'archived'));
END $$;

CREATE INDEX IF NOT EXISTS idx_fiscal_periods_company_type_dates
    ON fiscal_periods (company_id, period_type, start_date, end_date);
