package repositories

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
)

// PostgresModeApprovalRepo persists mode_change_requests and append-only mode_consent_logs in PostgreSQL.
type PostgresModeApprovalRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresModeApprovalRepo constructs a PostgresModeApprovalRepo.
func NewPostgresModeApprovalRepo(pool *pgxpool.Pool) *PostgresModeApprovalRepo {
	return &PostgresModeApprovalRepo{pool: pool}
}

// CreateRequest inserts a new mode_change_requests row.
func (r *PostgresModeApprovalRepo) CreateRequest(ctx context.Context, req models.ModeChangeRequest) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	cid, err := ensureCompanyRow(ctx, r.pool, req.CompanyID, "")
	if err != nil {
		return err
	}
	var approvedUID, approvedEmail, decisionNote, otpHash *string
	if req.ApprovedByUID != "" {
		approvedUID = &req.ApprovedByUID
	}
	if req.ApprovedByEmail != "" {
		approvedEmail = &req.ApprovedByEmail
	}
	if req.DecisionNote != "" {
		decisionNote = &req.DecisionNote
	}
	if req.OTPHash != "" {
		otpHash = &req.OTPHash
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO mode_change_requests (
			id, company_id, from_mode, to_mode,
			requested_by_uid, requested_by_email,
			approval_mode, status, terms_version, accepted_at,
			approved_by_uid, approved_by_email, decided_at, decision_note,
			otp_hash, otp_expires_at, otp_attempts, otp_max_attempts, otp_last_sent_at, otp_resend_count,
			expires_at, created_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6,
			$7, $8, $9, $10,
			$11, $12, $13, $14,
			$15, $16, $17, $18, $19, $20,
			$21, $22
		)
	`,
		req.ID, cid, req.FromMode, req.ToMode,
		req.RequestedByUID, req.RequestedByEmail,
		req.ApprovalMode, req.Status, req.TermsVersion, req.AcceptedAt,
		approvedUID, approvedEmail, req.DecidedAt, decisionNote,
		otpHash, req.OTPExpiresAt, req.OTPAttempts, req.OTPMaxAttempts, req.OTPLastSentAt, req.OTPResendCount,
		req.ExpiresAt, req.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert mode_change_request: %w", err)
	}
	return nil
}

// GetRequestByID retrieves a mode_change_requests row scoped to companyID.
func (r *PostgresModeApprovalRepo) GetRequestByID(ctx context.Context, companyID, reqID string) (*models.ModeChangeRequest, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}
	var out models.ModeChangeRequest
	var approvedUID, approvedEmail, decisionNote, otpHash *string
	err := r.pool.QueryRow(ctx, `
		SELECT
			id::text, company_id::text, from_mode, to_mode,
			requested_by_uid, requested_by_email,
			approval_mode, status, terms_version, accepted_at,
			approved_by_uid, approved_by_email, decided_at, decision_note,
			otp_hash, otp_expires_at, otp_attempts, otp_max_attempts, otp_last_sent_at, otp_resend_count,
			expires_at, created_at
		FROM mode_change_requests
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), reqID).Scan(
		&out.ID, &out.CompanyID, &out.FromMode, &out.ToMode,
		&out.RequestedByUID, &out.RequestedByEmail,
		&out.ApprovalMode, &out.Status, &out.TermsVersion, &out.AcceptedAt,
		&approvedUID, &approvedEmail, &out.DecidedAt, &decisionNote,
		&otpHash, &out.OTPExpiresAt, &out.OTPAttempts, &out.OTPMaxAttempts, &out.OTPLastSentAt, &out.OTPResendCount,
		&out.ExpiresAt, &out.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get mode_change_request: %w", err)
	}
	if approvedUID != nil {
		out.ApprovedByUID = *approvedUID
	}
	if approvedEmail != nil {
		out.ApprovedByEmail = *approvedEmail
	}
	if decisionNote != nil {
		out.DecisionNote = *decisionNote
	}
	if otpHash != nil {
		out.OTPHash = *otpHash
	}
	return &out, nil
}

// ListRequestsByCompany lists all mode_change_requests for a company ordered newest first.
func (r *PostgresModeApprovalRepo) ListRequestsByCompany(ctx context.Context, companyID string) ([]models.ModeChangeRequest, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}
	rows, err := r.pool.Query(ctx, `
		SELECT
			id::text, company_id::text, from_mode, to_mode,
			requested_by_uid, requested_by_email,
			approval_mode, status, terms_version, accepted_at,
			approved_by_uid, approved_by_email, decided_at, decision_note,
			otp_hash, otp_expires_at, otp_attempts, otp_max_attempts, otp_last_sent_at, otp_resend_count,
			expires_at, created_at
		FROM mode_change_requests
		WHERE company_id = $1
		ORDER BY created_at DESC
	`, pgCompanyID(companyID))
	if err != nil {
		return nil, fmt.Errorf("list mode_change_requests: %w", err)
	}
	defer rows.Close()

	var out []models.ModeChangeRequest
	for rows.Next() {
		var item models.ModeChangeRequest
		var approvedUID, approvedEmail, decisionNote, otpHash *string
		if err := rows.Scan(
			&item.ID, &item.CompanyID, &item.FromMode, &item.ToMode,
			&item.RequestedByUID, &item.RequestedByEmail,
			&item.ApprovalMode, &item.Status, &item.TermsVersion, &item.AcceptedAt,
			&approvedUID, &approvedEmail, &item.DecidedAt, &decisionNote,
			&otpHash, &item.OTPExpiresAt, &item.OTPAttempts, &item.OTPMaxAttempts, &item.OTPLastSentAt, &item.OTPResendCount,
			&item.ExpiresAt, &item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan mode_change_request: %w", err)
		}
		if approvedUID != nil {
			item.ApprovedByUID = *approvedUID
		}
		if approvedEmail != nil {
			item.ApprovedByEmail = *approvedEmail
		}
		if decisionNote != nil {
			item.DecisionNote = *decisionNote
		}
		if otpHash != nil {
			item.OTPHash = *otpHash
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// UpdateRequest updates mutable status, decision, and OTP metadata on mode_change_requests.
func (r *PostgresModeApprovalRepo) UpdateRequest(ctx context.Context, req models.ModeChangeRequest) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	var approvedUID, approvedEmail, decisionNote, otpHash *string
	if req.ApprovedByUID != "" {
		approvedUID = &req.ApprovedByUID
	}
	if req.ApprovedByEmail != "" {
		approvedEmail = &req.ApprovedByEmail
	}
	if req.DecisionNote != "" {
		decisionNote = &req.DecisionNote
	}
	if req.OTPHash != "" {
		otpHash = &req.OTPHash
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE mode_change_requests
		SET
			status = $3,
			approved_by_uid = $4,
			approved_by_email = $5,
			decided_at = $6,
			decision_note = $7,
			otp_hash = $8,
			otp_expires_at = $9,
			otp_attempts = $10,
			otp_max_attempts = $11,
			otp_last_sent_at = $12,
			otp_resend_count = $13
		WHERE company_id = $1 AND id = $2
	`,
		pgCompanyID(req.CompanyID), req.ID,
		req.Status,
		approvedUID, approvedEmail, req.DecidedAt, decisionNote,
		otpHash, req.OTPExpiresAt, req.OTPAttempts, req.OTPMaxAttempts, req.OTPLastSentAt, req.OTPResendCount,
	)
	if err != nil {
		return fmt.Errorf("update mode_change_request: %w", err)
	}
	return nil
}

// AppendConsentLog inserts an immutable record into mode_consent_logs.
func (r *PostgresModeApprovalRepo) AppendConsentLog(ctx context.Context, entry models.ModeConsentLog) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	cid, err := ensureCompanyRow(ctx, r.pool, entry.CompanyID, "")
	if err != nil {
		return err
	}
	var ipAddr, userAgent *string
	if entry.IPAddress != "" {
		ipAddr = &entry.IPAddress
	}
	if entry.UserAgent != "" {
		userAgent = &entry.UserAgent
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO mode_consent_logs (
			id, request_id, company_id, from_mode, to_mode,
			actor_uid, actor_email, role, action, terms_version,
			ip_address, user_agent, created_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13
		)
	`,
		entry.ID, entry.RequestID, cid, entry.FromMode, entry.ToMode,
		entry.ActorUID, entry.ActorEmail, entry.Role, entry.Action, entry.TermsVersion,
		ipAddr, userAgent, entry.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert mode_consent_log: %w", err)
	}
	return nil
}

// ListConsentLogsByCompany lists append-only consent logs for a company ordered newest first.
func (r *PostgresModeApprovalRepo) ListConsentLogsByCompany(ctx context.Context, companyID string) ([]models.ModeConsentLog, error) {
	if r == nil || r.pool == nil {
		return nil, fmt.Errorf("postgres pool is not initialized")
	}
	rows, err := r.pool.Query(ctx, `
		SELECT
			id::text, request_id::text, company_id::text, from_mode, to_mode,
			actor_uid, actor_email, role, action, terms_version,
			ip_address, user_agent, created_at
		FROM mode_consent_logs
		WHERE company_id = $1
		ORDER BY created_at DESC
	`, pgCompanyID(companyID))
	if err != nil {
		return nil, fmt.Errorf("list mode_consent_logs: %w", err)
	}
	defer rows.Close()

	var out []models.ModeConsentLog
	for rows.Next() {
		var item models.ModeConsentLog
		var ipAddr, userAgent *string
		if err := rows.Scan(
			&item.ID, &item.RequestID, &item.CompanyID, &item.FromMode, &item.ToMode,
			&item.ActorUID, &item.ActorEmail, &item.Role, &item.Action, &item.TermsVersion,
			&ipAddr, &userAgent, &item.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan mode_consent_log: %w", err)
		}
		if ipAddr != nil {
			item.IPAddress = *ipAddr
		}
		if userAgent != nil {
			item.UserAgent = *userAgent
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
