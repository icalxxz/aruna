package repositories

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
)

// PostgresCompanyModeRepo persists and reads companies.operating_mode directly in PostgreSQL.
type PostgresCompanyModeRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresCompanyModeRepo constructs a PostgresCompanyModeRepo.
func NewPostgresCompanyModeRepo(pool *pgxpool.Pool) *PostgresCompanyModeRepo {
	return &PostgresCompanyModeRepo{pool: pool}
}

// LoadOperatingMode reads the latest operating_mode from PostgreSQL companies table.
func (r *PostgresCompanyModeRepo) LoadOperatingMode(ctx context.Context, companyID string) (models.OperatingMode, bool, error) {
	if r == nil || r.pool == nil {
		return "", false, fmt.Errorf("postgres pool is not initialized")
	}
	var raw string
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(operating_mode, 'lean')
		FROM companies
		WHERE id = $1
	`, pgCompanyID(companyID)).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	mode := models.OperatingMode(strings.ToLower(strings.TrimSpace(raw)))
	if !models.IsValidOperatingMode(mode) {
		return models.ModeLean, true, nil
	}
	return mode, true, nil
}

// SaveOperatingMode updates companies.operating_mode in PostgreSQL.
func (r *PostgresCompanyModeRepo) SaveOperatingMode(ctx context.Context, companyID string, mode models.OperatingMode) error {
	if r == nil || r.pool == nil {
		return fmt.Errorf("postgres pool is not initialized")
	}
	if !models.IsValidOperatingMode(mode) {
		return fmt.Errorf("invalid operating_mode: %s", mode)
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE companies
		SET operating_mode = $2
		WHERE id = $1
	`, pgCompanyID(companyID), string(mode))
	return err
}
