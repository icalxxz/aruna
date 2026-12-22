package repositories

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/utils"
)

// pgCompanyID normalizes any Firestore company ID (UUID or legacy "comp-...")
// into a valid PostgreSQL UUID string.
func pgCompanyID(raw string) string {
	return utils.CompanyUUID(raw)
}

// PostgresCompanyRepo ensures company tenant rows exist in PostgreSQL.
type PostgresCompanyRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresCompanyRepo constructs a PostgresCompanyRepo.
func NewPostgresCompanyRepo(pool *pgxpool.Pool) *PostgresCompanyRepo {
	return &PostgresCompanyRepo{pool: pool}
}

// EnsureCompany inserts a company row into PostgreSQL if it does not yet exist.
func (r *PostgresCompanyRepo) EnsureCompany(ctx context.Context, rawCompanyID, name string) error {
	if r == nil || r.pool == nil {
		return nil
	}
	_, err := ensureCompanyRow(ctx, r.pool, rawCompanyID, name)
	return err
}

func ensureCompanyRow(ctx context.Context, pool *pgxpool.Pool, rawCompanyID, name string) (string, error) {
	cid := pgCompanyID(rawCompanyID)
	if cid == "" {
		return "", fmt.Errorf("company_id is required")
	}
	companyName := strings.TrimSpace(name)
	if companyName == "" {
		companyName = strings.TrimSpace(rawCompanyID)
	}
	if companyName == "" {
		companyName = cid
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO companies (id, name)
		VALUES ($1, $2)
		ON CONFLICT (id) DO NOTHING
	`, cid, companyName)
	if err != nil {
		return "", fmt.Errorf("ensure company row %s: %w", cid, err)
	}
	return cid, nil
}
