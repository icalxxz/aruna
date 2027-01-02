package repositories

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
	"backend/internal/utils"
)

// SubledgerWorkflowState captures the current approval workflow state of a sub-ledger row.
type SubledgerWorkflowState struct {
	ID               string
	CompanyID        string
	EntityType       string
	Label            string
	WorkflowStatus   string
	Version          int
	CreatedByCode    string
	SubmittedByCode  string
	SupervisorByCode string
	Snapshot         map[string]any
}

// PostgresSubledgerWorkflowRepo manages approval workflow transitions, optimistic locking,
// edits with before/after revision logs, and revision queries for all 4 sub-ledger tables.
type PostgresSubledgerWorkflowRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresSubledgerWorkflowRepo constructs a PostgresSubledgerWorkflowRepo.
func NewPostgresSubledgerWorkflowRepo(pool *pgxpool.Pool) *PostgresSubledgerWorkflowRepo {
	return &PostgresSubledgerWorkflowRepo{pool: pool}
}

func tableNameForEntity(entityType string) (string, error) {
	switch entityType {
	case models.SubledgerEntityDocument:
		return "documents", nil
	case models.SubledgerEntityPayment:
		return "payments", nil
	case models.SubledgerEntityParty:
		return "parties", nil
	case models.SubledgerEntityFixedAsset:
		return "fixed_assets", nil
	default:
		return "", &ValidationError{Field: "entity_type", Message: "entity_type tidak didukung", StatusCode: http.StatusBadRequest}
	}
}

// GetWorkflowState reads the current workflow state and snapshot of a sub-ledger record.
func (r *PostgresSubledgerWorkflowRepo) GetWorkflowState(ctx context.Context, companyID, entityType, entityID string) (*SubledgerWorkflowState, error) {
	if !utils.IsUUID(entityID) {
		return nil, newUUIDValidationError("id", entityID)
	}
	cid := pgCompanyID(companyID)
	st := &SubledgerWorkflowState{
		ID:         entityID,
		CompanyID:  cid,
		EntityType: entityType,
	}

	switch entityType {
	case models.SubledgerEntityDocument:
		var docNumber, issueDate, dueDate, subStr, taxStr, totStr, docStatus string
		err := r.pool.QueryRow(ctx, `
			SELECT doc_number, issue_date::text, due_date::text, subtotal::text, tax_amount::text, total_amount::text,
			       status, workflow_status, version, created_by_code,
			       COALESCE(submitted_by_code,''), COALESCE(supervisor_by_code,'')
			FROM documents WHERE company_id = $1 AND id = $2
		`, cid, entityID).Scan(
			&docNumber, &issueDate, &dueDate, &subStr, &taxStr, &totStr,
			&docStatus, &st.WorkflowStatus, &st.Version, &st.CreatedByCode,
			&st.SubmittedByCode, &st.SupervisorByCode,
		)
		if err != nil {
			return nil, fmt.Errorf("document not found: %w", err)
		}
		st.Label = docNumber
		st.Snapshot = map[string]any{
			"doc_number":   docNumber,
			"issue_date":   issueDate,
			"due_date":     dueDate,
			"subtotal":     subStr,
			"tax_amount":   taxStr,
			"total_amount": totStr,
			"status":       docStatus,
		}

	case models.SubledgerEntityPayment:
		var payNumber, payDate, method, amtStr, ref string
		err := r.pool.QueryRow(ctx, `
			SELECT payment_number, payment_date::text, method, amount::text, COALESCE(reference,''),
			       workflow_status, version, created_by_code,
			       COALESCE(submitted_by_code,''), COALESCE(supervisor_by_code,'')
			FROM payments WHERE company_id = $1 AND id = $2
		`, cid, entityID).Scan(
			&payNumber, &payDate, &method, &amtStr, &ref,
			&st.WorkflowStatus, &st.Version, &st.CreatedByCode,
			&st.SubmittedByCode, &st.SupervisorByCode,
		)
		if err != nil {
			return nil, fmt.Errorf("payment not found: %w", err)
		}
		st.Label = payNumber
		st.Snapshot = map[string]any{
			"payment_number": payNumber,
			"payment_date":   payDate,
			"method":         method,
			"amount":         amtStr,
			"reference":      ref,
		}

	case models.SubledgerEntityParty:
		var code, name, partyType, email, taxID string
		var isActive bool
		err := r.pool.QueryRow(ctx, `
			SELECT code, name, party_type, COALESCE(email,''), COALESCE(tax_id,''), is_active,
			       workflow_status, version, COALESCE(created_by_code,''),
			       COALESCE(submitted_by_code,''), COALESCE(supervisor_by_code,'')
			FROM parties WHERE company_id = $1 AND id = $2
		`, cid, entityID).Scan(
			&code, &name, &partyType, &email, &taxID, &isActive,
			&st.WorkflowStatus, &st.Version, &st.CreatedByCode,
			&st.SubmittedByCode, &st.SupervisorByCode,
		)
		if err != nil {
			return nil, fmt.Errorf("party not found: %w", err)
		}
		st.Label = code + " - " + name
		st.Snapshot = map[string]any{
			"code":       code,
			"name":       name,
			"party_type": partyType,
			"email":      email,
			"tax_id":     taxID,
			"is_active":  isActive,
		}

	case models.SubledgerEntityFixedAsset:
		var code, name, acqDate, costStr, salvStr string
		var lifeMonths int
		err := r.pool.QueryRow(ctx, `
			SELECT asset_code, name, acquisition_date::text, acquisition_cost::text, salvage_value::text, useful_life_months,
			       workflow_status, version, COALESCE(created_by_code,''),
			       COALESCE(submitted_by_code,''), COALESCE(supervisor_by_code,'')
			FROM fixed_assets WHERE company_id = $1 AND id = $2
		`, cid, entityID).Scan(
			&code, &name, &acqDate, &costStr, &salvStr, &lifeMonths,
			&st.WorkflowStatus, &st.Version, &st.CreatedByCode,
			&st.SubmittedByCode, &st.SupervisorByCode,
		)
		if err != nil {
			return nil, fmt.Errorf("fixed asset not found: %w", err)
		}
		st.Label = code + " - " + name
		st.Snapshot = map[string]any{
			"asset_code":         code,
			"name":               name,
			"acquisition_date":   acqDate,
			"acquisition_cost":   costStr,
			"salvage_value":      salvStr,
			"useful_life_months": lifeMonths,
		}

	default:
		return nil, &ValidationError{Field: "entity_type", Message: "entity_type tidak didukung", StatusCode: http.StatusBadRequest}
	}
	return st, nil
}

// TransitionWorkflow atomically updates workflow_status with optimistic lock check and appends a subledger_revisions row.
func (r *PostgresSubledgerWorkflowRepo) TransitionWorkflow(
	ctx context.Context,
	companyID, entityType, entityID, action, fromStatus, toStatus string,
	expectedVersion int,
	actorCode, actorRole, note string,
) (int, error) {
	tbl, err := tableNameForEntity(entityType)
	if err != nil {
		return 0, err
	}
	if !utils.IsUUID(entityID) {
		return 0, newUUIDValidationError("id", entityID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Build actor column updates based on action.
	setExtra := ""
	switch action {
	case models.RevActionSubmitToSupervisor:
		setExtra = ", submitted_by_code = $6, submitted_at = NOW()"
	case models.RevActionSubmitToAdmin:
		setExtra = ", supervisor_by_code = $6, supervisor_at = NOW()"
	case models.RevActionApprovePost:
		setExtra = ", approved_by_code = $6, approved_at = NOW()"
		if entityType == models.SubledgerEntityDocument {
			setExtra += ", status = CASE WHEN status = 'draft' THEN 'issued' ELSE status END"
		}
	case models.RevActionReject:
		setExtra = ", rejected_by_code = $6, rejected_at = NOW()"
	}

	versionClause := ""
	args := []any{cid, entityID, toStatus, fromStatus, strings.TrimSpace(note)}
	if action == models.RevActionSubmitToSupervisor || action == models.RevActionSubmitToAdmin || action == models.RevActionApprovePost || action == models.RevActionReject {
		args = append(args, actorCode)
	}
	if expectedVersion > 0 {
		args = append(args, expectedVersion)
		versionClause = fmt.Sprintf(" AND version = $%d", len(args))
	}

	query := fmt.Sprintf(`
		UPDATE %s
		SET workflow_status = $3,
		    review_note = CASE WHEN $5 <> '' THEN $5 ELSE review_note END,
		    version = version + 1,
		    updated_at = NOW()
		    %s
		WHERE company_id = $1 AND id = $2 AND workflow_status = $4 %s
		RETURNING version
	`, tbl, setExtra, versionClause)

	var newVersion int
	if err := tx.QueryRow(ctx, query, args...).Scan(&newVersion); err != nil {
		return 0, &ValidationError{
			Field:      "version",
			Message:    "konflik status atau versi data berubah oleh pengguna lain; muat ulang data lalu coba lagi",
			StatusCode: http.StatusConflict,
		}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO subledger_revisions (
			company_id, entity_type, entity_id, version, action,
			from_status, to_status, actor_code, actor_role, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10,''))
	`, cid, entityType, entityID, newVersion, action, fromStatus, toStatus, actorCode, actorRole, strings.TrimSpace(note)); err != nil {
		return 0, fmt.Errorf("insert revision: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit workflow transition: %w", err)
	}
	return newVersion, nil
}

// EditEntityWithRevision updates editable fields with optimistic lock check and records before/after diff in subledger_revisions.
func (r *PostgresSubledgerWorkflowRepo) EditEntityWithRevision(
	ctx context.Context,
	companyID, entityType, entityID string,
	expectedVersion int,
	currentStatus string,
	actorCode, actorRole, note string,
	patch map[string]any,
	beforeSnapshot map[string]any,
) (int, map[string]any, error) {
	if !utils.IsUUID(entityID) {
		return 0, nil, newUUIDValidationError("id", entityID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	afterSnapshot := map[string]any{}
	for k, v := range beforeSnapshot {
		afterSnapshot[k] = v
	}

	var newVersion int
	switch entityType {
	case models.SubledgerEntityDocument:
		docNumber := pickStr(patch, "doc_number", beforeSnapshot["doc_number"])
		issueDate := pickStr(patch, "issue_date", beforeSnapshot["issue_date"])
		dueDate := pickStr(patch, "due_date", beforeSnapshot["due_date"])
		subtotal := pickStr(patch, "subtotal", beforeSnapshot["subtotal"])
		taxAmount := pickStr(patch, "tax_amount", beforeSnapshot["tax_amount"])
		totalAmount := pickStr(patch, "total_amount", beforeSnapshot["total_amount"])
		afterSnapshot["doc_number"] = docNumber
		afterSnapshot["issue_date"] = issueDate
		afterSnapshot["due_date"] = dueDate
		afterSnapshot["subtotal"] = subtotal
		afterSnapshot["tax_amount"] = taxAmount
		afterSnapshot["total_amount"] = totalAmount
		err = tx.QueryRow(ctx, `
			UPDATE documents
			SET doc_number = $3,
			    issue_date = $4::date,
			    due_date = $5::date,
			    subtotal = $6::numeric,
			    tax_amount = $7::numeric,
			    total_amount = $8::numeric,
			    version = version + 1,
			    updated_at = NOW()
			WHERE company_id = $1 AND id = $2 AND ($9 = 0 OR version = $9) AND workflow_status = $10
			RETURNING version
		`, cid, entityID, docNumber, issueDate, dueDate, subtotal, taxAmount, totalAmount, expectedVersion, currentStatus).Scan(&newVersion)

	case models.SubledgerEntityPayment:
		payNumber := pickStr(patch, "payment_number", beforeSnapshot["payment_number"])
		payDate := pickStr(patch, "payment_date", beforeSnapshot["payment_date"])
		method := pickStr(patch, "method", beforeSnapshot["method"])
		amount := pickStr(patch, "amount", beforeSnapshot["amount"])
		ref := pickStr(patch, "reference", beforeSnapshot["reference"])
		afterSnapshot["payment_number"] = payNumber
		afterSnapshot["payment_date"] = payDate
		afterSnapshot["method"] = method
		afterSnapshot["amount"] = amount
		afterSnapshot["reference"] = ref
		err = tx.QueryRow(ctx, `
			UPDATE payments
			SET payment_number = $3,
			    payment_date = $4::date,
			    method = $5,
			    amount = $6::numeric,
			    reference = NULLIF($7,''),
			    version = version + 1,
			    updated_at = NOW()
			WHERE company_id = $1 AND id = $2 AND ($8 = 0 OR version = $8) AND workflow_status = $9
			RETURNING version
		`, cid, entityID, payNumber, payDate, method, amount, ref, expectedVersion, currentStatus).Scan(&newVersion)

	case models.SubledgerEntityParty:
		name := pickStr(patch, "name", beforeSnapshot["name"])
		partyType := pickStr(patch, "party_type", beforeSnapshot["party_type"])
		email := pickStr(patch, "email", beforeSnapshot["email"])
		taxID := pickStr(patch, "tax_id", beforeSnapshot["tax_id"])
		afterSnapshot["name"] = name
		afterSnapshot["party_type"] = partyType
		afterSnapshot["email"] = email
		afterSnapshot["tax_id"] = taxID
		err = tx.QueryRow(ctx, `
			UPDATE parties
			SET name = $3,
			    party_type = $4,
			    email = NULLIF($5,''),
			    tax_id = NULLIF($6,''),
			    version = version + 1,
			    updated_at = NOW()
			WHERE company_id = $1 AND id = $2 AND ($7 = 0 OR version = $7) AND workflow_status = $8
			RETURNING version
		`, cid, entityID, name, partyType, email, taxID, expectedVersion, currentStatus).Scan(&newVersion)

	case models.SubledgerEntityFixedAsset:
		code := pickStr(patch, "asset_code", beforeSnapshot["asset_code"])
		name := pickStr(patch, "name", beforeSnapshot["name"])
		cost := pickStr(patch, "acquisition_cost", beforeSnapshot["acquisition_cost"])
		salvage := pickStr(patch, "salvage_value", beforeSnapshot["salvage_value"])
		life := pickInt(patch, "useful_life_months", beforeSnapshot["useful_life_months"])
		afterSnapshot["asset_code"] = code
		afterSnapshot["name"] = name
		afterSnapshot["acquisition_cost"] = cost
		afterSnapshot["salvage_value"] = salvage
		afterSnapshot["useful_life_months"] = life
		err = tx.QueryRow(ctx, `
			UPDATE fixed_assets
			SET asset_code = $3,
			    name = $4,
			    acquisition_cost = $5::numeric,
			    salvage_value = $6::numeric,
			    useful_life_months = $7,
			    version = version + 1,
			    updated_at = NOW()
			WHERE company_id = $1 AND id = $2 AND ($8 = 0 OR version = $8) AND workflow_status = $9
			RETURNING version
		`, cid, entityID, code, name, cost, salvage, life, expectedVersion, currentStatus).Scan(&newVersion)

	default:
		return 0, nil, &ValidationError{Field: "entity_type", Message: "entity_type tidak didukung", StatusCode: http.StatusBadRequest}
	}

	if err != nil {
		return 0, nil, &ValidationError{
			Field:      "version",
			Message:    "gagal menyimpan koreksi karena konflik versi atau status berubah; muat ulang data terlebih dahulu",
			StatusCode: http.StatusConflict,
		}
	}

	diff := models.BuildFieldDiff(beforeSnapshot, afterSnapshot)
	diffJSON, _ := json.Marshal(diff)
	if _, err := tx.Exec(ctx, `
		INSERT INTO subledger_revisions (
			company_id, entity_type, entity_id, version, action,
			from_status, to_status, actor_code, actor_role, note, changes_json
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10,''), $11::jsonb)
	`, cid, entityType, entityID, newVersion, models.RevActionEdit,
		currentStatus, currentStatus, actorCode, actorRole, strings.TrimSpace(note), string(diffJSON)); err != nil {
		return 0, nil, fmt.Errorf("insert edit revision: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, nil, fmt.Errorf("commit edit revision: %w", err)
	}
	return newVersion, diff, nil
}

// HardDeleteEntity deletes a sub-ledger record with version & status guard.
func (r *PostgresSubledgerWorkflowRepo) HardDeleteEntity(ctx context.Context, companyID, entityType, entityID, currentStatus string, expectedVersion int) error {
	tbl, err := tableNameForEntity(entityType)
	if err != nil {
		return err
	}
	if !utils.IsUUID(entityID) {
		return newUUIDValidationError("id", entityID)
	}
	cid := pgCompanyID(companyID)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if entityType == models.SubledgerEntityDocument {
		_, _ = tx.Exec(ctx, `DELETE FROM document_lines WHERE company_id = $1 AND document_id = $2`, cid, entityID)
	} else if entityType == models.SubledgerEntityPayment {
		_, _ = tx.Exec(ctx, `DELETE FROM payment_allocations WHERE company_id = $1 AND payment_id = $2`, cid, entityID)
	} else if entityType == models.SubledgerEntityFixedAsset {
		_, _ = tx.Exec(ctx, `DELETE FROM depreciation_entries WHERE company_id = $1 AND fixed_asset_id = $2`, cid, entityID)
	}

	tag, err := tx.Exec(ctx, fmt.Sprintf(`
		DELETE FROM %s WHERE company_id = $1 AND id = $2 AND workflow_status = $3 AND ($4 = 0 OR version = $4)
	`, tbl), cid, entityID, currentStatus, expectedVersion)
	if err != nil {
		return fmt.Errorf("delete %s: %w", tbl, err)
	}
	if tag.RowsAffected() == 0 {
		return &ValidationError{
			Field:      "version",
			Message:    "record tidak ditemukan atau status/versi sudah berubah",
			StatusCode: http.StatusConflict,
		}
	}
	return tx.Commit(ctx)
}

// ListRevisions returns immutable revision history sorted newest first.
func (r *PostgresSubledgerWorkflowRepo) ListRevisions(ctx context.Context, companyID, entityType, entityID string) ([]models.SubledgerRevision, error) {
	if !utils.IsUUID(entityID) {
		return nil, newUUIDValidationError("id", entityID)
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, entity_type, entity_id, version, action,
		       COALESCE(from_status,''), COALESCE(to_status,''), actor_code, actor_role,
		       COALESCE(note,''), changes_json, created_at
		FROM subledger_revisions
		WHERE company_id = $1 AND entity_type = $2 AND entity_id = $3
		ORDER BY created_at DESC, version DESC
		LIMIT 200
	`, pgCompanyID(companyID), entityType, entityID)
	if err != nil {
		return nil, fmt.Errorf("list subledger_revisions: %w", err)
	}
	defer rows.Close()

	out := []models.SubledgerRevision{}
	for rows.Next() {
		var rev models.SubledgerRevision
		var rawChanges []byte
		if err := rows.Scan(
			&rev.ID, &rev.CompanyID, &rev.EntityType, &rev.EntityID, &rev.Version, &rev.Action,
			&rev.FromStatus, &rev.ToStatus, &rev.ActorCode, &rev.ActorRole,
			&rev.Note, &rawChanges, &rev.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan subledger_revision: %w", err)
		}
		if len(rawChanges) > 0 {
			var parsed map[string]any
			if json.Unmarshal(rawChanges, &parsed) == nil {
				rev.Changes = parsed
			}
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}

func pickStr(patch map[string]any, key string, fallback any) string {
	if v, ok := patch[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
	if fallback == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", fallback))
}

func pickInt(patch map[string]any, key string, fallback any) int {
	if v, ok := patch[key]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
	}
	if n, ok := fallback.(int); ok {
		return n
	}
	return 0
}
