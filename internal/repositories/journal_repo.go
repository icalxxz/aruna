package repositories

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
	"backend/internal/utils"
)

// PostgresJournalRepo implements services.JournalRepository using pgxpool.
// Every query is strictly scoped by company_id and converts NUMERIC(18,2) via exact strings (zero float64).
type PostgresJournalRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresJournalRepo constructs a PostgresJournalRepo.
func NewPostgresJournalRepo(pool *pgxpool.Pool) *PostgresJournalRepo {
	return &PostgresJournalRepo{pool: pool}
}

// GetJournalByID retrieves a journal header and its lines for a specific tenant.
func (r *PostgresJournalRepo) GetJournalByID(ctx context.Context, companyID, journalID string) (*models.JournalEntry, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}
	if !utils.IsUUID(journalID) {
		return nil, newUUIDValidationError("journal_id", journalID)
	}

	cid := pgCompanyID(companyID)
	var entry models.JournalEntry
	var rejectionReason *string
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, period_id, journal_number, entry_date, description,
		       status, rejection_reason, reversal_of_id, created_by_code, created_at, updated_at
		FROM journal_entries
		WHERE company_id = $1 AND id = $2
	`, cid, journalID).Scan(
		&entry.ID, &entry.CompanyID, &entry.PeriodID, &entry.JournalNumber,
		&entry.EntryDate, &entry.Description, &entry.Status, &rejectionReason,
		&entry.ReversalOfID, &entry.CreatedByCode, &entry.CreatedAt, &entry.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &ValidationError{Field: "journal_id", Message: fmt.Sprintf("jurnal %s tidak ditemukan pada perusahaan aktif", journalID), StatusCode: http.StatusNotFound}
		}
		return nil, fmt.Errorf("get journal %s: %w", journalID, err)
	}
	if rejectionReason != nil {
		entry.RejectionReason = *rejectionReason
	}

	lines, err := r.listLines(ctx, companyID, journalID)
	if err != nil {
		return nil, err
	}
	entry.Lines = lines
	var td, tc utils.Money
	for _, l := range lines {
		td += l.Debit
		tc += l.Credit
	}
	entry.TotalDebit = td
	entry.TotalCredit = tc
	return &entry, nil
}

// ListJournals returns journal headers for a tenant ordered by newest first, hydrated with total_debit and total_credit.
func (r *PostgresJournalRepo) ListJournals(ctx context.Context, companyID string) ([]models.JournalEntry, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}

	rows, err := r.pool.Query(ctx, `
		SELECT je.id, je.company_id, je.period_id, je.journal_number, je.entry_date, je.description,
		       je.status, je.rejection_reason, je.reversal_of_id, je.created_by_code,
		       COALESCE(agg.total_debit, 0)::numeric(18,2)::text,
		       COALESCE(agg.total_credit, 0)::numeric(18,2)::text,
		       je.created_at, je.updated_at
		FROM journal_entries je
		LEFT JOIN (
			SELECT company_id, journal_id,
			       SUM(debit) AS total_debit,
			       SUM(credit) AS total_credit
			FROM journal_lines
			WHERE company_id = $1
			GROUP BY company_id, journal_id
		) agg ON agg.company_id = je.company_id AND agg.journal_id = je.id
		WHERE je.company_id = $1
		ORDER BY je.entry_date DESC, je.created_at DESC
		LIMIT 100
	`, pgCompanyID(companyID))
	if err != nil {
		return nil, fmt.Errorf("list journals: %w", err)
	}
	defer rows.Close()

	var result []models.JournalEntry
	for rows.Next() {
		var entry models.JournalEntry
		var rejectionReason *string
		var debitStr, creditStr string
		if err := rows.Scan(
			&entry.ID, &entry.CompanyID, &entry.PeriodID, &entry.JournalNumber,
			&entry.EntryDate, &entry.Description, &entry.Status, &rejectionReason,
			&entry.ReversalOfID, &entry.CreatedByCode,
			&debitStr, &creditStr,
			&entry.CreatedAt, &entry.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan journal: %w", err)
		}
		if rejectionReason != nil {
			entry.RejectionReason = *rejectionReason
		}
		if entry.TotalDebit, err = utils.ParseMoney(debitStr); err != nil {
			return nil, fmt.Errorf("parse total_debit %q: %w", debitStr, err)
		}
		if entry.TotalCredit, err = utils.ParseMoney(creditStr); err != nil {
			return nil, fmt.Errorf("parse total_credit %q: %w", creditStr, err)
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}

// CreateJournal atomically inserts a journal header and all its lines inside a DB transaction.
func (r *PostgresJournalRepo) CreateJournal(ctx context.Context, entry *models.JournalEntry) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	if !utils.IsUUID(entry.PeriodID) {
		return newUUIDValidationError("period_id", entry.PeriodID)
	}
	normRevID, err := utils.NormalizeOptionalUUID(entry.ReversalOfID, "reversal_of_id")
	if err != nil {
		return &ValidationError{Field: "reversal_of_id", Message: err.Error(), StatusCode: 400}
	}
	entry.ReversalOfID = normRevID
	for i := range entry.Lines {
		if !utils.IsUUID(entry.Lines[i].AccountID) {
			return newUUIDValidationError(fmt.Sprintf("lines[%d].account_id", i), entry.Lines[i].AccountID)
		}
	}

	cid, err := ensureCompanyRow(ctx, r.pool, entry.CompanyID, "")
	if err != nil {
		return err
	}
	entry.CompanyID = cid

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx, `
		INSERT INTO journal_entries
		    (company_id, period_id, journal_number, entry_date, description, status, reversal_of_id, created_by_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at, updated_at
	`, entry.CompanyID, entry.PeriodID, entry.JournalNumber, entry.EntryDate,
		entry.Description, entry.Status, entry.ReversalOfID, entry.CreatedByCode,
	).Scan(&entry.ID, &entry.CreatedAt, &entry.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert journal_entry: %w", err)
	}

	for i := range entry.Lines {
		l := &entry.Lines[i]
		l.CompanyID = entry.CompanyID
		l.JournalID = entry.ID
		err = tx.QueryRow(ctx, `
			INSERT INTO journal_lines (company_id, journal_id, account_id, description, debit, credit)
			VALUES ($1, $2, $3, $4, $5::numeric(18,2), $6::numeric(18,2))
			RETURNING id
		`, l.CompanyID, l.JournalID, l.AccountID, l.Description, l.Debit.String(), l.Credit.String(),
		).Scan(&l.ID)
		if err != nil {
			return fmt.Errorf("insert journal_line[%d]: %w", i, err)
		}
	}

	return tx.Commit(ctx)
}

// UpdateJournal atomically updates a draft/rejected journal header and replaces its lines.
func (r *PostgresJournalRepo) UpdateJournal(ctx context.Context, entry *models.JournalEntry) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	if !utils.IsUUID(entry.ID) {
		return newUUIDValidationError("journal_id", entry.ID)
	}
	if !utils.IsUUID(entry.PeriodID) {
		return newUUIDValidationError("period_id", entry.PeriodID)
	}
	for i := range entry.Lines {
		if !utils.IsUUID(entry.Lines[i].AccountID) {
			return newUUIDValidationError(fmt.Sprintf("lines[%d].account_id", i), entry.Lines[i].AccountID)
		}
	}

	cid := pgCompanyID(entry.CompanyID)
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx, `
		UPDATE journal_entries
		SET period_id = $3,
		    journal_number = $4,
		    entry_date = $5,
		    description = $6,
		    updated_at = NOW()
		WHERE company_id = $1 AND id = $2
		  AND status IN ('draft', 'rejected', 'needs_revision', 'pending_review', 'pending_supervisor_approval', 'pending_admin_approval')
		RETURNING updated_at
	`, cid, entry.ID, entry.PeriodID, entry.JournalNumber, entry.EntryDate, entry.Description,
	).Scan(&entry.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var curStatus string
			checkErr := tx.QueryRow(ctx, `
				SELECT status FROM journal_entries WHERE company_id = $1 AND id = $2
			`, cid, entry.ID).Scan(&curStatus)
			if errors.Is(checkErr, pgx.ErrNoRows) {
				return &ValidationError{
					Field:      "journal_id",
					Message:    fmt.Sprintf("jurnal %s tidak ditemukan pada perusahaan aktif", entry.ID),
					StatusCode: http.StatusNotFound,
				}
			}
			return &ValidationError{
				Field:      "status",
				Message:    fmt.Sprintf("jurnal %s tidak dapat diperbarui pada status %q (konflik status atau sudah diposting)", entry.ID, curStatus),
				StatusCode: http.StatusConflict,
			}
		}
		return fmt.Errorf("update journal_entry %s: %w", entry.ID, err)
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM journal_lines
		WHERE company_id = $1 AND journal_id = $2
	`, cid, entry.ID); err != nil {
		return fmt.Errorf("clear journal_lines: %w", err)
	}

	for i := range entry.Lines {
		l := &entry.Lines[i]
		l.CompanyID = entry.CompanyID
		l.JournalID = entry.ID
		err = tx.QueryRow(ctx, `
			INSERT INTO journal_lines (company_id, journal_id, account_id, description, debit, credit)
			VALUES ($1, $2, $3, $4, $5::numeric(18,2), $6::numeric(18,2))
			RETURNING id
		`, cid, l.JournalID, l.AccountID, l.Description, l.Debit.String(), l.Credit.String(),
		).Scan(&l.ID)
		if err != nil {
			return fmt.Errorf("insert journal_line[%d]: %w", i, err)
		}
	}

	return tx.Commit(ctx)
}

// DeleteJournal atomically deletes a non-posted journal along with its lines and approvals.
func (r *PostgresJournalRepo) DeleteJournal(ctx context.Context, companyID, journalID string) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	if !utils.IsUUID(journalID) {
		return newUUIDValidationError("journal_id", journalID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		DELETE FROM journal_approvals
		WHERE company_id = $1 AND journal_id = $2
	`, cid, journalID); err != nil {
		return fmt.Errorf("delete journal_approvals: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM journal_lines
		WHERE company_id = $1 AND journal_id = $2
	`, cid, journalID); err != nil {
		return fmt.Errorf("delete journal_lines: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM journal_entries
		WHERE company_id = $1 AND id = $2
		  AND status IN ('draft', 'rejected', 'needs_revision', 'pending_review', 'pending_supervisor_approval')
	`, cid, journalID)
	if err != nil {
		return fmt.Errorf("delete journal_entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var curStatus string
		checkErr := tx.QueryRow(ctx, `SELECT status FROM journal_entries WHERE company_id = $1 AND id = $2`, cid, journalID).Scan(&curStatus)
		if errors.Is(checkErr, pgx.ErrNoRows) {
			return &ValidationError{Field: "journal_id", Message: fmt.Sprintf("jurnal %s tidak ditemukan pada perusahaan aktif", journalID), StatusCode: http.StatusNotFound}
		}
		return &ValidationError{Field: "status", Message: fmt.Sprintf("jurnal %s tidak dapat dihapus pada status %q", journalID, curStatus), StatusCode: http.StatusConflict}
	}
	return tx.Commit(ctx)
}

// UpdateJournalStatus updates a journal's status and optional rejection reason.
func (r *PostgresJournalRepo) UpdateJournalStatus(
	ctx context.Context,
	companyID, journalID string,
	status models.JournalStatus,
	reason string,
) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}

	var reasonPtr *string
	if reason != "" {
		reasonPtr = &reason
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE journal_entries
		SET status = $3, rejection_reason = $4, updated_at = NOW()
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), journalID, status, reasonPtr)
	if err != nil {
		return fmt.Errorf("update journal status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return &ValidationError{Field: "journal_id", Message: fmt.Sprintf("jurnal %s tidak ditemukan pada perusahaan aktif", journalID), StatusCode: http.StatusNotFound}
	}
	return nil
}

// UpsertApproval inserts or updates a dual-approval record for (company_id, journal_id, approver_role).
func (r *PostgresJournalRepo) UpsertApproval(ctx context.Context, a models.JournalApproval) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}

	var reasonPtr *string
	if a.Reason != "" {
		reasonPtr = &a.Reason
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO journal_approvals (company_id, journal_id, approver_role, approver_code, decision, reason, decided_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (company_id, journal_id, approver_role)
		DO UPDATE SET approver_code = EXCLUDED.approver_code,
		              decision = EXCLUDED.decision,
		              reason = EXCLUDED.reason,
		              decided_at = NOW()
	`, pgCompanyID(a.CompanyID), a.JournalID, a.ApproverRole, a.ApproverCode, a.Decision, reasonPtr)
	if err != nil {
		return fmt.Errorf("upsert journal_approval: %w", err)
	}
	return nil
}

// ListApprovals returns all approval decisions for a journal.
func (r *PostgresJournalRepo) ListApprovals(ctx context.Context, companyID, journalID string) ([]models.JournalApproval, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}

	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, journal_id, approver_role, approver_code, decision, reason, decided_at
		FROM journal_approvals
		WHERE company_id = $1 AND journal_id = $2
	`, pgCompanyID(companyID), journalID)
	if err != nil {
		return nil, fmt.Errorf("list journal_approvals: %w", err)
	}
	defer rows.Close()

	var approvals []models.JournalApproval
	for rows.Next() {
		var a models.JournalApproval
		var reason *string
		if err := rows.Scan(&a.ID, &a.CompanyID, &a.JournalID, &a.ApproverRole, &a.ApproverCode, &a.Decision, &reason, &a.DecidedAt); err != nil {
			return nil, fmt.Errorf("scan journal_approval: %w", err)
		}
		if reason != nil {
			a.Reason = *reason
		}
		approvals = append(approvals, a)
	}
	return approvals, rows.Err()
}

func (r *PostgresJournalRepo) listLines(ctx context.Context, companyID, journalID string) ([]models.JournalLine, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, journal_id, account_id, COALESCE(description, ''), debit::text, credit::text
		FROM journal_lines
		WHERE company_id = $1 AND journal_id = $2
	`, pgCompanyID(companyID), journalID)
	if err != nil {
		return nil, fmt.Errorf("list journal_lines: %w", err)
	}
	defer rows.Close()

	var lines []models.JournalLine
	for rows.Next() {
		var l models.JournalLine
		var debitStr, creditStr string
		if err := rows.Scan(&l.ID, &l.CompanyID, &l.JournalID, &l.AccountID, &l.Description, &debitStr, &creditStr); err != nil {
			return nil, fmt.Errorf("scan journal_line: %w", err)
		}
		debit, err := utils.ParseMoney(debitStr)
		if err != nil {
			return nil, fmt.Errorf("parse debit %q: %w", debitStr, err)
		}
		credit, err := utils.ParseMoney(creditStr)
		if err != nil {
			return nil, fmt.Errorf("parse credit %q: %w", creditStr, err)
		}
		l.Debit = debit
		l.Credit = credit
		lines = append(lines, l)
	}
	return lines, rows.Err()
}
