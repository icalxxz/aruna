//go:build integration

package repositories

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/config"
)

func openIntegrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	// Load .env from repo root when running inside internal/repositories.
	origDir, _ := os.Getwd()
	if err := os.Chdir("../.."); err == nil {
		defer func() { _ = os.Chdir(origDir) }()
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if cfg.DatabaseURL == "" {
		t.Skip("DATABASE_URL not configured; skipping live Supabase integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := config.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatalf("NewPostgresPool failed: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestLedgerTriggersAndImmutability(t *testing.T) {
	pool := openIntegrationPool(t)
	ctx := context.Background()

	// Create an isolated test company and always clean it up.
	var companyID string
	if err := pool.QueryRow(ctx, `INSERT INTO companies (name) VALUES ('__it_aruna_triggers__') RETURNING id`).Scan(&companyID); err != nil {
		t.Fatalf("insert company failed: %v", err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, companyID)
	}()

	var openPeriodID, lockedPeriodID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fiscal_periods (company_id, name, start_date, end_date, status)
		VALUES ($1, '2026-Q4', '2026-10-01', '2026-12-31', 'open') RETURNING id
	`, companyID).Scan(&openPeriodID); err != nil {
		t.Fatalf("insert open period: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fiscal_periods (company_id, name, start_date, end_date, status)
		VALUES ($1, '2026-Q3', '2026-07-01', '2026-09-30', 'locked') RETURNING id
	`, companyID).Scan(&lockedPeriodID); err != nil {
		t.Fatalf("insert locked period: %v", err)
	}

	var cashAcctID, revAcctID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO accounts (company_id, code, name, account_type, is_cash_account)
		VALUES ($1, '1101', 'Cash', 'asset', true) RETURNING id
	`, companyID).Scan(&cashAcctID); err != nil {
		t.Fatalf("insert cash account: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO accounts (company_id, code, name, account_type, is_cash_account)
		VALUES ($1, '4101', 'Revenue', 'revenue', false) RETURNING id
	`, companyID).Scan(&revAcctID); err != nil {
		t.Fatalf("insert revenue account: %v", err)
	}

	// 1. Trigger: trg_guard_journal_period rejects inserts into locked period.
	_, err := pool.Exec(ctx, `
		INSERT INTO journal_entries (company_id, period_id, journal_number, entry_date, description, status, created_by_code)
		VALUES ($1, $2, 'JV-LOCKED', '2026-08-01', 'Should fail', 'draft', 'ADM-IT')
	`, companyID, lockedPeriodID)
	if err == nil || !strings.Contains(err.Error(), "locked fiscal period") {
		t.Fatalf("expected locked fiscal period error, got: %v", err)
	}

	// 2. Trigger: trg_check_journal_balanced rejects unbalanced posted journal at commit.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	var badJournalID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO journal_entries (company_id, period_id, journal_number, entry_date, description, status, created_by_code)
		VALUES ($1, $2, 'JV-UNBAL', '2026-10-15', 'Unbalanced', 'draft', 'ADM-IT') RETURNING id
	`, companyID, openPeriodID).Scan(&badJournalID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert bad journal: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO journal_lines (company_id, journal_id, account_id, debit, credit)
		VALUES ($1, $2, $3, 100.00, 0), ($1, $2, $4, 0, 90.00)
	`, companyID, badJournalID, cashAcctID, revAcctID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert bad lines: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE journal_entries SET status = 'posted' WHERE id = $1 AND company_id = $2`, badJournalID, companyID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("update bad journal to posted: %v", err)
	}
	if err := tx.Commit(ctx); err == nil || !strings.Contains(err.Error(), "unbalanced") {
		t.Fatalf("expected unbalanced journal error on commit, got: %v", err)
	}

	// 3. Trigger: trg_check_journal_balanced rejects posted journal without dual approval.
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	var noAppJournalID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO journal_entries (company_id, period_id, journal_number, entry_date, description, status, created_by_code)
		VALUES ($1, $2, 'JV-NOAPP', '2026-10-16', 'No approval', 'draft', 'ADM-IT') RETURNING id
	`, companyID, openPeriodID).Scan(&noAppJournalID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert no-approval journal: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO journal_lines (company_id, journal_id, account_id, debit, credit)
		VALUES ($1, $2, $3, 100.00, 0), ($1, $2, $4, 0, 100.00)
	`, companyID, noAppJournalID, cashAcctID, revAcctID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert balanced lines: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO journal_approvals (company_id, journal_id, approver_role, approver_code, decision)
		VALUES ($1, $2, 'admin', 'ADM-IT', 'approved')
	`, companyID, noAppJournalID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert single approval: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE journal_entries SET status = 'posted' WHERE id = $1 AND company_id = $2`, noAppJournalID, companyID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("update no-approval journal to posted: %v", err)
	}
	if err := tx.Commit(ctx); err == nil || !strings.Contains(err.Error(), "both admin and supervisor") {
		t.Fatalf("expected dual approval error on commit, got: %v", err)
	}

	// 4. Valid balanced + dual-approved posted journal succeeds, then is immutable.
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	var goodJournalID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO journal_entries (company_id, period_id, journal_number, entry_date, description, status, created_by_code)
		VALUES ($1, $2, 'JV-GOOD', '2026-10-17', 'Valid posted', 'draft', 'ADM-IT') RETURNING id
	`, companyID, openPeriodID).Scan(&goodJournalID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert good journal: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO journal_lines (company_id, journal_id, account_id, debit, credit)
		VALUES ($1, $2, $3, 250.00, 0), ($1, $2, $4, 0, 250.00)
	`, companyID, goodJournalID, cashAcctID, revAcctID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert good lines: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO journal_approvals (company_id, journal_id, approver_role, approver_code, decision)
		VALUES ($1, $2, 'admin', 'ADM-IT', 'approved'), ($1, $2, 'supervisor', 'SUP-IT', 'approved')
	`, companyID, goodJournalID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert dual approvals: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE journal_entries SET status = 'posted' WHERE id = $1 AND company_id = $2`, goodJournalID, companyID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("update good journal to posted: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("expected valid posted journal commit to succeed, got: %v", err)
	}

	// 5. Trigger: trg_guard_posted_journal_mutation blocks UPDATE description & DELETE.
	if _, err := pool.Exec(ctx, `UPDATE journal_entries SET description = 'Tampered' WHERE id = $1 AND company_id = $2`, goodJournalID, companyID); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("expected immutability error on UPDATE, got: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM journal_entries WHERE id = $1 AND company_id = $2`, goodJournalID, companyID); err == nil || !strings.Contains(err.Error(), "cannot be deleted") {
		t.Fatalf("expected delete guard error on DELETE, got: %v", err)
	}

	// 6. Trigger: trg_guard_posted_journal_lines blocks modifying lines of posted journal.
	if _, err := pool.Exec(ctx, `
		INSERT INTO journal_lines (company_id, journal_id, account_id, debit, credit)
		VALUES ($1, $2, $3, 1.00, 0)
	`, companyID, goodJournalID, cashAcctID); err == nil || !strings.Contains(err.Error(), "Cannot modify lines") {
		t.Fatalf("expected posted line guard error, got: %v", err)
	}

	// 7. Allowed transition: posted -> reversed succeeds.
	if _, err := pool.Exec(ctx, `UPDATE journal_entries SET status = 'reversed' WHERE id = $1 AND company_id = $2`, goodJournalID, companyID); err != nil {
		t.Fatalf("expected posted -> reversed transition to succeed, got: %v", err)
	}

	// Clean up posted/reversed journal lines before deleting company (trigger already allows once reversed).
	_, _ = pool.Exec(ctx, `DELETE FROM journal_entries WHERE id = $1 AND company_id = $2`, goodJournalID, companyID)
}

func TestRLSTenantIsolation(t *testing.T) {
	pool := openIntegrationPool(t)
	ctx := context.Background()

	var compA, compB string
	if err := pool.QueryRow(ctx, `INSERT INTO companies (name) VALUES ('__it_rls_a__') RETURNING id`).Scan(&compA); err != nil {
		t.Fatalf("insert company A: %v", err)
	}
	defer func() { _, _ = pool.Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, compA) }()
	if err := pool.QueryRow(ctx, `INSERT INTO companies (name) VALUES ('__it_rls_b__') RETURNING id`).Scan(&compB); err != nil {
		t.Fatalf("insert company B: %v", err)
	}
	defer func() { _, _ = pool.Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, compB) }()

	// Seed one account per tenant.
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (company_id, code, name, account_type) VALUES ($1, '1001', 'A Cash', 'asset'), ($2, '1001', 'B Cash', 'asset')`, compA, compB); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	// Verify RLS is enabled on key tables in pg_tables.
	var rlsCount int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pg_tables
		WHERE schemaname = 'public'
		  AND tablename IN ('companies','fiscal_periods','accounts','journal_entries','journal_lines','journal_approvals','audit_logs','ai_audit_runs','ai_audit_findings','ai_forecast_runs')
		  AND rowsecurity = true
	`).Scan(&rlsCount); err != nil {
		t.Fatalf("query pg_tables: %v", err)
	}
	if rlsCount != 10 {
		t.Fatalf("expected RLS enabled on all 10 core tables, got %d", rlsCount)
	}

	// Verify policy enforcement using a non-BYPASSRLS role if authenticated exists.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_company_id', $1, true)`, compA); err != nil {
		t.Fatalf("set_config failed: %v", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE authenticated`); err != nil {
		t.Skipf("role 'authenticated' not available for RLS enforcement test: %v", err)
	}
	var visibleCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM accounts WHERE company_id IN ($1, $2)`, compA, compB).Scan(&visibleCount); err != nil {
		t.Fatalf("query accounts as authenticated: %v", err)
	}
	if visibleCount != 1 {
		t.Fatalf("expected tenant A to see exactly 1 account under RLS, got %d", visibleCount)
	}
}
