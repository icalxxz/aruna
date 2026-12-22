package repositories

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// AuditLogEntry represents an append-only row in audit_logs.
type AuditLogEntry struct {
	CompanyID  string
	ActorCode  string
	Action     string
	EntityType string
	EntityID   string
	Metadata   map[string]any
}

// PostgresAuditLogRepo appends audit trail records into audit_logs.
type PostgresAuditLogRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresAuditLogRepo constructs a PostgresAuditLogRepo.
func NewPostgresAuditLogRepo(pool *pgxpool.Pool) *PostgresAuditLogRepo {
	return &PostgresAuditLogRepo{pool: pool}
}

// Record inserts an append-only record into audit_logs.
func (r *PostgresAuditLogRepo) Record(ctx context.Context, entry AuditLogEntry) error {
	if r == nil || r.pool == nil {
		return nil
	}
	meta := entry.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("marshal audit_log metadata: %w", err)
	}
	var entityID *string
	if entry.EntityID != "" {
		entityID = &entry.EntityID
	}
	cid, err := ensureCompanyRow(ctx, r.pool, entry.CompanyID, "")
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO audit_logs (company_id, actor_code, action, entity_type, entity_id, metadata)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)
	`, cid, entry.ActorCode, entry.Action, entry.EntityType, entityID, string(metaJSON))
	if err != nil {
		return fmt.Errorf("insert audit_log: %w", err)
	}
	return nil
}
