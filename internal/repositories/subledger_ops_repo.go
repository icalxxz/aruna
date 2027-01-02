package repositories

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
	"backend/internal/utils"
)

// PostgresSubledgerOpsRepo persists AR/AP documents, attachments, payments, bank reconciliation, and fixed assets.
type PostgresSubledgerOpsRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresSubledgerOpsRepo constructs a PostgresSubledgerOpsRepo.
func NewPostgresSubledgerOpsRepo(pool *pgxpool.Pool) *PostgresSubledgerOpsRepo {
	return &PostgresSubledgerOpsRepo{pool: pool}
}

func scanMoneyStr(raw string) (utils.Money, error) {
	return utils.ParseMoney(raw)
}

// --- Documents & Lines ---

func (r *PostgresSubledgerOpsRepo) ListDocuments(ctx context.Context, companyID, docType, status string) ([]models.Document, error) {
	query := `SELECT id, company_id, period_id, party_id, journal_id, doc_type, doc_number,
		issue_date::text, due_date::text, currency, subtotal::text, tax_amount::text, total_amount::text,
		status, COALESCE(workflow_status,'draft'), COALESCE(version,1), COALESCE(review_note,''),
		created_by_code, created_at, updated_at
		FROM documents WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if docType != "" {
		args = append(args, docType)
		query += fmt.Sprintf(` AND doc_type = $%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		query += fmt.Sprintf(` AND status = $%d`, len(args))
	}
	query += ` ORDER BY issue_date DESC, created_at DESC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	defer rows.Close()

	out := []models.Document{}
	for rows.Next() {
		var d models.Document
		var subStr, taxStr, totStr string
		if err := rows.Scan(&d.ID, &d.CompanyID, &d.PeriodID, &d.PartyID, &d.JournalID, &d.DocType, &d.DocNumber,
			&d.IssueDate, &d.DueDate, &d.Currency, &subStr, &taxStr, &totStr,
			&d.Status, &d.WorkflowStatus, &d.Version, &d.ReviewNote,
			&d.CreatedByCode, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		if d.Subtotal, err = scanMoneyStr(subStr); err != nil {
			return nil, err
		}
		if d.TaxAmount, err = scanMoneyStr(taxStr); err != nil {
			return nil, err
		}
		if d.TotalAmount, err = scanMoneyStr(totStr); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) GetDocumentByID(ctx context.Context, companyID, docID string) (*models.Document, error) {
	if !utils.IsUUID(docID) {
		return nil, newUUIDValidationError("document_id", docID)
	}
	cid := pgCompanyID(companyID)
	var d models.Document
	var subStr, taxStr, totStr string
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, period_id, party_id, journal_id, doc_type, doc_number,
			issue_date::text, due_date::text, currency, subtotal::text, tax_amount::text, total_amount::text,
			status, COALESCE(workflow_status,'draft'), COALESCE(version,1), COALESCE(review_note,''),
			created_by_code, created_at, updated_at
		FROM documents WHERE company_id = $1 AND id = $2
	`, cid, docID).Scan(&d.ID, &d.CompanyID, &d.PeriodID, &d.PartyID, &d.JournalID, &d.DocType, &d.DocNumber,
		&d.IssueDate, &d.DueDate, &d.Currency, &subStr, &taxStr, &totStr,
		&d.Status, &d.WorkflowStatus, &d.Version, &d.ReviewNote,
		&d.CreatedByCode, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("document not found: %w", err)
	}
	if d.Subtotal, err = scanMoneyStr(subStr); err != nil {
		return nil, err
	}
	if d.TaxAmount, err = scanMoneyStr(taxStr); err != nil {
		return nil, err
	}
	if d.TotalAmount, err = scanMoneyStr(totStr); err != nil {
		return nil, err
	}

	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, document_id, account_id, tax_code_id, dimension_id,
			description, quantity::text, unit_price::text, line_total::text
		FROM document_lines WHERE company_id = $1 AND document_id = $2
	`, cid, docID)
	if err != nil {
		return nil, fmt.Errorf("list document lines: %w", err)
	}
	defer rows.Close()

	d.Lines = []models.DocumentLine{}
	for rows.Next() {
		var l models.DocumentLine
		var unitStr, lineStr string
		if err := rows.Scan(&l.ID, &l.CompanyID, &l.DocumentID, &l.AccountID, &l.TaxCodeID, &l.DimensionID,
			&l.Description, &l.Quantity, &unitStr, &lineStr); err != nil {
			return nil, fmt.Errorf("scan document line: %w", err)
		}
		if l.UnitPrice, err = scanMoneyStr(unitStr); err != nil {
			return nil, err
		}
		if l.LineTotal, err = scanMoneyStr(lineStr); err != nil {
			return nil, err
		}
		d.Lines = append(d.Lines, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &d, nil
}

func (r *PostgresSubledgerOpsRepo) CreateDocument(ctx context.Context, d *models.Document) error {
	if !utils.IsUUID(d.PeriodID) {
		return newUUIDValidationError("period_id", d.PeriodID)
	}
	if !utils.IsUUID(d.PartyID) {
		return newUUIDValidationError("party_id", d.PartyID)
	}
	normJournalID, err := utils.NormalizeOptionalUUID(d.JournalID, "journal_id")
	if err != nil {
		return &ValidationError{Field: "journal_id", Message: err.Error(), StatusCode: 400}
	}
	d.JournalID = normJournalID
	for i := range d.Lines {
		l := &d.Lines[i]
		if !utils.IsUUID(l.AccountID) {
			return newUUIDValidationError(fmt.Sprintf("lines[%d].account_id", i), l.AccountID)
		}
		if l.TaxCodeID, err = utils.NormalizeOptionalUUID(l.TaxCodeID, fmt.Sprintf("lines[%d].tax_code_id", i)); err != nil {
			return &ValidationError{Field: "tax_code_id", Message: err.Error(), StatusCode: 400}
		}
		if l.DimensionID, err = utils.NormalizeOptionalUUID(l.DimensionID, fmt.Sprintf("lines[%d].dimension_id", i)); err != nil {
			return &ValidationError{Field: "dimension_id", Message: err.Error(), StatusCode: 400}
		}
	}

	cid, err := ensureCompanyRow(ctx, r.pool, d.CompanyID, "")
	if err != nil {
		return err
	}
	d.CompanyID = cid
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := tx.QueryRow(ctx, `
		INSERT INTO documents (
			company_id, period_id, party_id, journal_id, doc_type, doc_number,
			issue_date, due_date, currency, subtotal, tax_amount, total_amount, status, created_by_code
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7::date, $8::date, $9, $10::numeric, $11::numeric, $12::numeric, $13, $14
		) RETURNING id, created_at, updated_at
	`, d.CompanyID, d.PeriodID, d.PartyID, d.JournalID, d.DocType, d.DocNumber,
		d.IssueDate, d.DueDate, d.Currency, d.Subtotal.String(), d.TaxAmount.String(), d.TotalAmount.String(),
		d.Status, d.CreatedByCode).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return fmt.Errorf("insert document: %w", err)
	}

	for i := range d.Lines {
		l := &d.Lines[i]
		l.CompanyID = d.CompanyID
		l.DocumentID = d.ID
		if l.Quantity == "" {
			l.Quantity = "1"
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO document_lines (
				company_id, document_id, account_id, tax_code_id, dimension_id,
				description, quantity, unit_price, line_total
			) VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8::numeric, $9::numeric)
			RETURNING id
		`, l.CompanyID, l.DocumentID, l.AccountID, l.TaxCodeID, l.DimensionID,
			l.Description, l.Quantity, l.UnitPrice.String(), l.LineTotal.String()).Scan(&l.ID); err != nil {
			return fmt.Errorf("insert document line %d: %w", i, err)
		}
	}

	return tx.Commit(ctx)
}

func (r *PostgresSubledgerOpsRepo) UpdateDocumentStatus(ctx context.Context, companyID, docID, status string) error {
	if !utils.IsUUID(docID) {
		return newUUIDValidationError("document_id", docID)
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE documents SET status = $3, updated_at = NOW()
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), docID, status)
	if err != nil {
		return fmt.Errorf("update document status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("document not found")
	}
	return nil
}

func (r *PostgresSubledgerOpsRepo) UpdateDocument(ctx context.Context, d *models.Document) error {
	if !utils.IsUUID(d.ID) {
		return newUUIDValidationError("document_id", d.ID)
	}
	cid := pgCompanyID(d.CompanyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE documents
		SET doc_number = COALESCE(NULLIF($3,''), doc_number),
		    issue_date = COALESCE(NULLIF($4,'')::date, issue_date),
		    due_date = COALESCE(NULLIF($5,'')::date, due_date),
		    subtotal = $6::numeric,
		    tax_amount = $7::numeric,
		    total_amount = $8::numeric,
		    status = COALESCE(NULLIF($9,''), status),
		    updated_at = NOW()
		WHERE company_id = $1 AND id = $2
	`, cid, d.ID, d.DocNumber, d.IssueDate, d.DueDate,
		d.Subtotal.String(), d.TaxAmount.String(), d.TotalAmount.String(), d.Status)
	if err != nil {
		return fmt.Errorf("update document: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("document not found")
	}
	return tx.Commit(ctx)
}

func (r *PostgresSubledgerOpsRepo) DeleteDocument(ctx context.Context, companyID, docID string) error {
	if !utils.IsUUID(docID) {
		return newUUIDValidationError("document_id", docID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM document_lines WHERE company_id = $1 AND document_id = $2`, cid, docID); err != nil {
		return fmt.Errorf("delete document lines: %w", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM documents WHERE company_id = $1 AND id = $2`, cid, docID)
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("document not found")
	}
	return tx.Commit(ctx)
}

// --- Attachments ---

func (r *PostgresSubledgerOpsRepo) ListAttachments(ctx context.Context, companyID, entityType, entityID string) ([]models.Attachment, error) {
	query := `SELECT id, company_id, entity_type, entity_id, file_name, storage_path, content_type, sha256_hash, uploaded_by_code, created_at
		FROM attachments WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if entityType != "" {
		args = append(args, entityType)
		query += fmt.Sprintf(` AND entity_type = $%d`, len(args))
	}
	if entityID != "" {
		args = append(args, entityID)
		query += fmt.Sprintf(` AND entity_id = $%d`, len(args))
	}
	query += ` ORDER BY created_at DESC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list attachments: %w", err)
	}
	defer rows.Close()

	out := []models.Attachment{}
	for rows.Next() {
		var a models.Attachment
		if err := rows.Scan(&a.ID, &a.CompanyID, &a.EntityType, &a.EntityID, &a.FileName, &a.StoragePath,
			&a.ContentType, &a.SHA256Hash, &a.UploadedByCode, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan attachment: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) CreateAttachment(ctx context.Context, a *models.Attachment) error {
	if !utils.IsUUID(a.EntityID) {
		return newUUIDValidationError("entity_id", a.EntityID)
	}
	cid, err := ensureCompanyRow(ctx, r.pool, a.CompanyID, "")
	if err != nil {
		return err
	}
	a.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO attachments (company_id, entity_type, entity_id, file_name, storage_path, content_type, sha256_hash, uploaded_by_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at
	`, a.CompanyID, a.EntityType, a.EntityID, a.FileName, a.StoragePath, a.ContentType, a.SHA256Hash, a.UploadedByCode).Scan(&a.ID, &a.CreatedAt)
}

// --- Payments & Allocations ---

func (r *PostgresSubledgerOpsRepo) ListPayments(ctx context.Context, companyID, direction string) ([]models.Payment, error) {
	query := `SELECT id, company_id, party_id, journal_id, direction, payment_number, payment_date::text,
		method, amount::text, currency, COALESCE(reference,''),
		COALESCE(workflow_status,'draft'), COALESCE(version,1), COALESCE(review_note,''),
		created_by_code, created_at
		FROM payments WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if direction != "" {
		args = append(args, direction)
		query += fmt.Sprintf(` AND direction = $%d`, len(args))
	}
	query += ` ORDER BY payment_date DESC, created_at DESC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list payments: %w", err)
	}
	defer rows.Close()

	out := []models.Payment{}
	for rows.Next() {
		var p models.Payment
		var amtStr string
		if err := rows.Scan(&p.ID, &p.CompanyID, &p.PartyID, &p.JournalID, &p.Direction, &p.PaymentNumber,
			&p.PaymentDate, &p.Method, &amtStr, &p.Currency, &p.Reference,
			&p.WorkflowStatus, &p.Version, &p.ReviewNote,
			&p.CreatedByCode, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan payment: %w", err)
		}
		if p.Amount, err = scanMoneyStr(amtStr); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) CreatePayment(ctx context.Context, p *models.Payment) error {
	if !utils.IsUUID(p.PartyID) {
		return newUUIDValidationError("party_id", p.PartyID)
	}
	normJournalID, err := utils.NormalizeOptionalUUID(p.JournalID, "journal_id")
	if err != nil {
		return &ValidationError{Field: "journal_id", Message: err.Error(), StatusCode: 400}
	}
	p.JournalID = normJournalID
	cid, err := ensureCompanyRow(ctx, r.pool, p.CompanyID, "")
	if err != nil {
		return err
	}
	p.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO payments (
			company_id, party_id, journal_id, direction, payment_number, payment_date,
			method, amount, currency, reference, created_by_code
		) VALUES (
			$1, $2, $3, $4, $5, $6::date,
			$7, $8::numeric, $9, NULLIF($10,''), $11
		) RETURNING id, created_at
	`, p.CompanyID, p.PartyID, p.JournalID, p.Direction, p.PaymentNumber, p.PaymentDate,
		p.Method, p.Amount.String(), p.Currency, p.Reference, p.CreatedByCode).Scan(&p.ID, &p.CreatedAt)
}

func (r *PostgresSubledgerOpsRepo) GetPaymentByID(ctx context.Context, companyID, paymentID string) (*models.Payment, error) {
	if !utils.IsUUID(paymentID) {
		return nil, newUUIDValidationError("payment_id", paymentID)
	}
	var p models.Payment
	var amtStr string
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, party_id, journal_id, direction, payment_number, payment_date::text,
			method, amount::text, currency, COALESCE(reference,''), created_by_code, created_at
		FROM payments WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), paymentID).Scan(&p.ID, &p.CompanyID, &p.PartyID, &p.JournalID, &p.Direction, &p.PaymentNumber,
		&p.PaymentDate, &p.Method, &amtStr, &p.Currency, &p.Reference, &p.CreatedByCode, &p.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("payment not found: %w", err)
	}
	if p.Amount, err = scanMoneyStr(amtStr); err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *PostgresSubledgerOpsRepo) UpdatePayment(ctx context.Context, p *models.Payment) error {
	if !utils.IsUUID(p.ID) {
		return newUUIDValidationError("payment_id", p.ID)
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE payments
		SET payment_number = COALESCE(NULLIF($3,''), payment_number),
		    payment_date = COALESCE(NULLIF($4,'')::date, payment_date),
		    method = COALESCE(NULLIF($5,''), method),
		    amount = $6::numeric,
		    reference = NULLIF($7,'')
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(p.CompanyID), p.ID, p.PaymentNumber, p.PaymentDate, p.Method, p.Amount.String(), p.Reference)
	if err != nil {
		return fmt.Errorf("update payment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("payment not found")
	}
	return nil
}

func (r *PostgresSubledgerOpsRepo) DeletePayment(ctx context.Context, companyID, paymentID string) error {
	if !utils.IsUUID(paymentID) {
		return newUUIDValidationError("payment_id", paymentID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM payment_allocations WHERE company_id = $1 AND payment_id = $2`, cid, paymentID); err != nil {
		return fmt.Errorf("delete payment allocations: %w", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM payments WHERE company_id = $1 AND id = $2`, cid, paymentID)
	if err != nil {
		return fmt.Errorf("delete payment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("payment not found")
	}
	return tx.Commit(ctx)
}

func (r *PostgresSubledgerOpsRepo) CreatePaymentAllocation(ctx context.Context, alloc *models.PaymentAllocation) error {
	if !utils.IsUUID(alloc.PaymentID) {
		return newUUIDValidationError("payment_id", alloc.PaymentID)
	}
	if !utils.IsUUID(alloc.DocumentID) {
		return newUUIDValidationError("document_id", alloc.DocumentID)
	}
	alloc.CompanyID = pgCompanyID(alloc.CompanyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock and verify payment exists with sufficient unallocated balance.
	var payAmtStr, payAllocSumStr string
	if err := tx.QueryRow(ctx, `SELECT amount::text FROM payments WHERE company_id = $1 AND id = $2 FOR UPDATE`, alloc.CompanyID, alloc.PaymentID).Scan(&payAmtStr); err != nil {
		return fmt.Errorf("payment not found: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(allocated_amount), 0)::text FROM payment_allocations WHERE company_id = $1 AND payment_id = $2`, alloc.CompanyID, alloc.PaymentID).Scan(&payAllocSumStr); err != nil {
		return fmt.Errorf("sum payment allocations: %w", err)
	}
	payAmt, err := scanMoneyStr(payAmtStr)
	if err != nil {
		return err
	}
	payAllocSum, err := scanMoneyStr(payAllocSumStr)
	if err != nil {
		return err
	}
	if payAllocSum+alloc.AllocatedAmount > payAmt {
		return fmt.Errorf("allocation exceeds payment amount")
	}

	// Lock and verify document exists, is not void, and won't be over-allocated.
	var docTotalStr, docStatus, docAllocSumStr string
	if err := tx.QueryRow(ctx, `SELECT total_amount::text, status FROM documents WHERE company_id = $1 AND id = $2 FOR UPDATE`, alloc.CompanyID, alloc.DocumentID).Scan(&docTotalStr, &docStatus); err != nil {
		return fmt.Errorf("document not found: %w", err)
	}
	if docStatus == "void" {
		return fmt.Errorf("cannot allocate payment to void document")
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(allocated_amount), 0)::text FROM payment_allocations WHERE company_id = $1 AND document_id = $2`, alloc.CompanyID, alloc.DocumentID).Scan(&docAllocSumStr); err != nil {
		return fmt.Errorf("sum document allocations: %w", err)
	}
	docTotal, err := scanMoneyStr(docTotalStr)
	if err != nil {
		return err
	}
	docAllocSum, err := scanMoneyStr(docAllocSumStr)
	if err != nil {
		return err
	}
	newAllocSum := docAllocSum + alloc.AllocatedAmount
	if newAllocSum > docTotal {
		return fmt.Errorf("allocation exceeds document total amount")
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO payment_allocations (company_id, payment_id, document_id, allocated_amount)
		VALUES ($1, $2, $3, $4::numeric)
		RETURNING id, created_at
	`, alloc.CompanyID, alloc.PaymentID, alloc.DocumentID, alloc.AllocatedAmount.String()).Scan(&alloc.ID, &alloc.CreatedAt); err != nil {
		return fmt.Errorf("insert payment allocation: %w", err)
	}

	newStatus := "partially_paid"
	if newAllocSum >= docTotal {
		newStatus = "paid"
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = $3, updated_at = NOW() WHERE company_id = $1 AND id = $2`, alloc.CompanyID, alloc.DocumentID, newStatus); err != nil {
		return fmt.Errorf("update document status after allocation: %w", err)
	}

	return tx.Commit(ctx)
}

// --- Bank Accounts, Transactions & Reconciliation ---

func (r *PostgresSubledgerOpsRepo) ListBankAccounts(ctx context.Context, companyID string) ([]models.BankAccount, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, account_id, bank_name, account_number, account_holder, currency, is_active, created_at
		FROM bank_accounts WHERE company_id = $1 ORDER BY bank_name, account_number LIMIT 500
	`, pgCompanyID(companyID))
	if err != nil {
		return nil, fmt.Errorf("list bank_accounts: %w", err)
	}
	defer rows.Close()

	out := []models.BankAccount{}
	for rows.Next() {
		var b models.BankAccount
		if err := rows.Scan(&b.ID, &b.CompanyID, &b.AccountID, &b.BankName, &b.AccountNumber, &b.AccountHolder, &b.Currency, &b.IsActive, &b.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan bank_account: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) CreateBankAccount(ctx context.Context, b *models.BankAccount) error {
	if !utils.IsUUID(b.AccountID) {
		return newUUIDValidationError("account_id", b.AccountID)
	}
	cid, err := ensureCompanyRow(ctx, r.pool, b.CompanyID, "")
	if err != nil {
		return err
	}
	b.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO bank_accounts (company_id, account_id, bank_name, account_number, account_holder, currency, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, created_at
	`, b.CompanyID, b.AccountID, b.BankName, b.AccountNumber, b.AccountHolder, b.Currency, b.IsActive).Scan(&b.ID, &b.CreatedAt)
}

func (r *PostgresSubledgerOpsRepo) ListBankTransactions(ctx context.Context, companyID, bankAccountID, status string) ([]models.BankTransaction, error) {
	query := `SELECT id, company_id, bank_account_id, tx_date::text, COALESCE(external_ref,''), description, amount::text, direction, status, imported_at
		FROM bank_transactions WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if bankAccountID != "" {
		args = append(args, bankAccountID)
		query += fmt.Sprintf(` AND bank_account_id = $%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		query += fmt.Sprintf(` AND status = $%d`, len(args))
	}
	query += ` ORDER BY tx_date DESC, imported_at DESC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list bank_transactions: %w", err)
	}
	defer rows.Close()

	out := []models.BankTransaction{}
	for rows.Next() {
		var bt models.BankTransaction
		var amtStr string
		if err := rows.Scan(&bt.ID, &bt.CompanyID, &bt.BankAccountID, &bt.TxDate, &bt.ExternalRef, &bt.Description, &amtStr, &bt.Direction, &bt.Status, &bt.ImportedAt); err != nil {
			return nil, fmt.Errorf("scan bank_transaction: %w", err)
		}
		if bt.Amount, err = scanMoneyStr(amtStr); err != nil {
			return nil, err
		}
		out = append(out, bt)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) CreateBankTransaction(ctx context.Context, bt *models.BankTransaction) error {
	if !utils.IsUUID(bt.BankAccountID) {
		return newUUIDValidationError("bank_account_id", bt.BankAccountID)
	}
	bt.CompanyID = pgCompanyID(bt.CompanyID)
	return r.pool.QueryRow(ctx, `
		INSERT INTO bank_transactions (company_id, bank_account_id, tx_date, external_ref, description, amount, direction, status)
		VALUES ($1, $2, $3::date, NULLIF($4,''), $5, $6::numeric, $7, $8)
		RETURNING id, imported_at
	`, bt.CompanyID, bt.BankAccountID, bt.TxDate, bt.ExternalRef, bt.Description, bt.Amount.String(), bt.Direction, bt.Status).Scan(&bt.ID, &bt.ImportedAt)
}

func (r *PostgresSubledgerOpsRepo) CreateReconciliationMatch(ctx context.Context, m *models.ReconciliationMatch) error {
	if !utils.IsUUID(m.BankTransactionID) {
		return newUUIDValidationError("bank_transaction_id", m.BankTransactionID)
	}
	if !utils.IsUUID(m.JournalLineID) {
		return newUUIDValidationError("journal_line_id", m.JournalLineID)
	}
	m.CompanyID = pgCompanyID(m.CompanyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var btStatus string
	if err := tx.QueryRow(ctx, `SELECT status FROM bank_transactions WHERE company_id = $1 AND id = $2 FOR UPDATE`, m.CompanyID, m.BankTransactionID).Scan(&btStatus); err != nil {
		return fmt.Errorf("bank transaction not found: %w", err)
	}
	if btStatus != "unmatched" {
		return fmt.Errorf("bank transaction is already %s", btStatus)
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO reconciliation_matches (company_id, bank_transaction_id, journal_line_id, matched_amount, matched_by_code)
		VALUES ($1, $2, $3, $4::numeric, $5)
		RETURNING id, matched_at
	`, m.CompanyID, m.BankTransactionID, m.JournalLineID, m.MatchedAmount.String(), m.MatchedByCode).Scan(&m.ID, &m.MatchedAt); err != nil {
		return fmt.Errorf("insert reconciliation match: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE bank_transactions SET status = 'matched' WHERE company_id = $1 AND id = $2`, m.CompanyID, m.BankTransactionID); err != nil {
		return fmt.Errorf("mark bank_transaction matched: %w", err)
	}
	return tx.Commit(ctx)
}

// --- Fixed Assets & Depreciation ---

func (r *PostgresSubledgerOpsRepo) ListFixedAssets(ctx context.Context, companyID string) ([]models.FixedAsset, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, asset_account_id, expense_account_id, accum_depr_account_id,
			asset_code, name, acquisition_date::text, acquisition_cost::text, salvage_value::text,
			useful_life_months, method, status,
			COALESCE(workflow_status,'draft'), COALESCE(version,1), COALESCE(review_note,''), COALESCE(created_by_code,''),
			created_at
		FROM fixed_assets WHERE company_id = $1 ORDER BY asset_code LIMIT 500
	`, pgCompanyID(companyID))
	if err != nil {
		return nil, fmt.Errorf("list fixed_assets: %w", err)
	}
	defer rows.Close()

	out := []models.FixedAsset{}
	for rows.Next() {
		var fa models.FixedAsset
		var costStr, salvStr string
		if err := rows.Scan(&fa.ID, &fa.CompanyID, &fa.AssetAccountID, &fa.ExpenseAccountID, &fa.AccumDeprAccountID,
			&fa.AssetCode, &fa.Name, &fa.AcquisitionDate, &costStr, &salvStr,
			&fa.UsefulLifeMonths, &fa.Method, &fa.Status,
			&fa.WorkflowStatus, &fa.Version, &fa.ReviewNote, &fa.CreatedByCode,
			&fa.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan fixed_asset: %w", err)
		}
		if fa.AcquisitionCost, err = scanMoneyStr(costStr); err != nil {
			return nil, err
		}
		if fa.SalvageValue, err = scanMoneyStr(salvStr); err != nil {
			return nil, err
		}
		out = append(out, fa)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) GetFixedAssetByID(ctx context.Context, companyID, assetID string) (*models.FixedAsset, error) {
	if !utils.IsUUID(assetID) {
		return nil, newUUIDValidationError("fixed_asset_id", assetID)
	}
	var fa models.FixedAsset
	var costStr, salvStr string
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, asset_account_id, expense_account_id, accum_depr_account_id,
			asset_code, name, acquisition_date::text, acquisition_cost::text, salvage_value::text,
			useful_life_months, method, status, created_at
		FROM fixed_assets WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), assetID).Scan(&fa.ID, &fa.CompanyID, &fa.AssetAccountID, &fa.ExpenseAccountID, &fa.AccumDeprAccountID,
		&fa.AssetCode, &fa.Name, &fa.AcquisitionDate, &costStr, &salvStr,
		&fa.UsefulLifeMonths, &fa.Method, &fa.Status, &fa.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("fixed asset not found: %w", err)
	}
	if fa.AcquisitionCost, err = scanMoneyStr(costStr); err != nil {
		return nil, err
	}
	if fa.SalvageValue, err = scanMoneyStr(salvStr); err != nil {
		return nil, err
	}
	return &fa, nil
}

func (r *PostgresSubledgerOpsRepo) CreateFixedAsset(ctx context.Context, fa *models.FixedAsset) error {
	if !utils.IsUUID(fa.AssetAccountID) {
		return newUUIDValidationError("asset_account_id", fa.AssetAccountID)
	}
	if !utils.IsUUID(fa.ExpenseAccountID) {
		return newUUIDValidationError("expense_account_id", fa.ExpenseAccountID)
	}
	if !utils.IsUUID(fa.AccumDeprAccountID) {
		return newUUIDValidationError("accum_depr_account_id", fa.AccumDeprAccountID)
	}
	cid, err := ensureCompanyRow(ctx, r.pool, fa.CompanyID, "")
	if err != nil {
		return err
	}
	fa.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO fixed_assets (
			company_id, asset_account_id, expense_account_id, accum_depr_account_id,
			asset_code, name, acquisition_date, acquisition_cost, salvage_value, useful_life_months, method, status, created_by_code
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7::date, $8::numeric, $9::numeric, $10, $11, $12, $13
		) RETURNING id, created_at
	`, fa.CompanyID, fa.AssetAccountID, fa.ExpenseAccountID, fa.AccumDeprAccountID,
		fa.AssetCode, fa.Name, fa.AcquisitionDate, fa.AcquisitionCost.String(), fa.SalvageValue.String(),
		fa.UsefulLifeMonths, fa.Method, fa.Status, fa.CreatedByCode).Scan(&fa.ID, &fa.CreatedAt)
}

func (r *PostgresSubledgerOpsRepo) UpdateFixedAsset(ctx context.Context, fa *models.FixedAsset) error {
	if !utils.IsUUID(fa.ID) {
		return newUUIDValidationError("fixed_asset_id", fa.ID)
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE fixed_assets
		SET asset_code = COALESCE(NULLIF($3,''), asset_code),
		    name = COALESCE(NULLIF($4,''), name),
		    acquisition_cost = $5::numeric,
		    salvage_value = $6::numeric,
		    useful_life_months = $7,
		    status = COALESCE(NULLIF($8,''), status)
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(fa.CompanyID), fa.ID, fa.AssetCode, fa.Name,
		fa.AcquisitionCost.String(), fa.SalvageValue.String(), fa.UsefulLifeMonths, fa.Status)
	if err != nil {
		return fmt.Errorf("update fixed asset: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("fixed asset not found")
	}
	return nil
}

func (r *PostgresSubledgerOpsRepo) DeleteFixedAsset(ctx context.Context, companyID, assetID string) error {
	if !utils.IsUUID(assetID) {
		return newUUIDValidationError("fixed_asset_id", assetID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM depreciation_entries WHERE company_id = $1 AND fixed_asset_id = $2`, cid, assetID); err != nil {
		return fmt.Errorf("delete depreciation entries: %w", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM fixed_assets WHERE company_id = $1 AND id = $2`, cid, assetID)
	if err != nil {
		return fmt.Errorf("delete fixed asset: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("fixed asset not found")
	}
	return tx.Commit(ctx)
}

func (r *PostgresSubledgerOpsRepo) ListDepreciationEntries(ctx context.Context, companyID, fixedAssetID string) ([]models.DepreciationEntry, error) {
	query := `SELECT id, company_id, fixed_asset_id, period_id, journal_id, depreciation_date::text, amount::text, created_at
		FROM depreciation_entries WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if fixedAssetID != "" {
		args = append(args, fixedAssetID)
		query += fmt.Sprintf(` AND fixed_asset_id = $%d`, len(args))
	}
	query += ` ORDER BY depreciation_date DESC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list depreciation_entries: %w", err)
	}
	defer rows.Close()

	out := []models.DepreciationEntry{}
	for rows.Next() {
		var de models.DepreciationEntry
		var amtStr string
		if err := rows.Scan(&de.ID, &de.CompanyID, &de.FixedAssetID, &de.PeriodID, &de.JournalID, &de.DepreciationDate, &amtStr, &de.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan depreciation_entry: %w", err)
		}
		if de.Amount, err = scanMoneyStr(amtStr); err != nil {
			return nil, err
		}
		out = append(out, de)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerOpsRepo) CreateDepreciationEntry(ctx context.Context, de *models.DepreciationEntry) error {
	if !utils.IsUUID(de.FixedAssetID) {
		return newUUIDValidationError("fixed_asset_id", de.FixedAssetID)
	}
	if !utils.IsUUID(de.PeriodID) {
		return newUUIDValidationError("period_id", de.PeriodID)
	}
	normJournalID, err := utils.NormalizeOptionalUUID(de.JournalID, "journal_id")
	if err != nil {
		return &ValidationError{Field: "journal_id", Message: err.Error(), StatusCode: 400}
	}
	de.JournalID = normJournalID
	de.CompanyID = pgCompanyID(de.CompanyID)
	return r.pool.QueryRow(ctx, `
		INSERT INTO depreciation_entries (company_id, fixed_asset_id, period_id, journal_id, depreciation_date, amount)
		VALUES ($1, $2, $3, $4, $5::date, $6::numeric)
		RETURNING id, created_at
	`, de.CompanyID, de.FixedAssetID, de.PeriodID, de.JournalID, de.DepreciationDate, de.Amount.String()).Scan(&de.ID, &de.CreatedAt)
}
