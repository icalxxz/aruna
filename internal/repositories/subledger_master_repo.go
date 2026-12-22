package repositories

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"backend/internal/models"
)

// PostgresSubledgerMasterRepo persists parties, dimensions, tax_codes, and fx_rates.
type PostgresSubledgerMasterRepo struct {
	pool *pgxpool.Pool
}

// NewPostgresSubledgerMasterRepo constructs a PostgresSubledgerMasterRepo.
func NewPostgresSubledgerMasterRepo(pool *pgxpool.Pool) *PostgresSubledgerMasterRepo {
	return &PostgresSubledgerMasterRepo{pool: pool}
}

// --- Parties ---

func (r *PostgresSubledgerMasterRepo) ListParties(ctx context.Context, companyID, partyType string) ([]models.Party, error) {
	query := `SELECT id, company_id, party_type, code, name, COALESCE(email,''), COALESCE(tax_id,''), is_active, created_at
		FROM parties WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if partyType != "" {
		query += ` AND party_type = $2`
		args = append(args, partyType)
	}
	query += ` ORDER BY code`
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list parties: %w", err)
	}
	defer rows.Close()

	out := []models.Party{}
	for rows.Next() {
		var p models.Party
		if err := rows.Scan(&p.ID, &p.CompanyID, &p.PartyType, &p.Code, &p.Name, &p.Email, &p.TaxID, &p.IsActive, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan party: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerMasterRepo) CreateParty(ctx context.Context, p *models.Party) error {
	cid, err := ensureCompanyRow(ctx, r.pool, p.CompanyID, "")
	if err != nil {
		return err
	}
	p.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO parties (company_id, party_type, code, name, email, tax_id, is_active)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), NULLIF($6,''), $7)
		RETURNING id, created_at
	`, p.CompanyID, p.PartyType, p.Code, p.Name, p.Email, p.TaxID, p.IsActive).Scan(&p.ID, &p.CreatedAt)
}

func (r *PostgresSubledgerMasterRepo) GetPartyByID(ctx context.Context, companyID, partyID string) (*models.Party, error) {
	var p models.Party
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, party_type, code, name, COALESCE(email,''), COALESCE(tax_id,''), is_active, created_at
		FROM parties WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), partyID).Scan(&p.ID, &p.CompanyID, &p.PartyType, &p.Code, &p.Name, &p.Email, &p.TaxID, &p.IsActive, &p.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("party not found: %w", err)
	}
	return &p, nil
}

func (r *PostgresSubledgerMasterRepo) UpdateParty(ctx context.Context, p *models.Party) error {
	p.CompanyID = pgCompanyID(p.CompanyID)
	err := r.pool.QueryRow(ctx, `
		UPDATE parties
		SET party_type = $3, name = $4, email = NULLIF($5,''), tax_id = NULLIF($6,''), is_active = $7
		WHERE company_id = $1 AND id = $2
		RETURNING code, created_at
	`, p.CompanyID, p.ID, p.PartyType, p.Name, p.Email, p.TaxID, p.IsActive).Scan(&p.Code, &p.CreatedAt)
	if err != nil {
		return fmt.Errorf("update party: %w", err)
	}
	return nil
}

// --- Dimensions ---

func (r *PostgresSubledgerMasterRepo) ListDimensions(ctx context.Context, companyID, dimType string) ([]models.Dimension, error) {
	query := `SELECT id, company_id, dimension_type, code, name, is_active FROM dimensions WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if dimType != "" {
		query += ` AND dimension_type = $2`
		args = append(args, dimType)
	}
	query += ` ORDER BY dimension_type, code`
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list dimensions: %w", err)
	}
	defer rows.Close()

	out := []models.Dimension{}
	for rows.Next() {
		var d models.Dimension
		if err := rows.Scan(&d.ID, &d.CompanyID, &d.DimensionType, &d.Code, &d.Name, &d.IsActive); err != nil {
			return nil, fmt.Errorf("scan dimension: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerMasterRepo) CreateDimension(ctx context.Context, d *models.Dimension) error {
	cid, err := ensureCompanyRow(ctx, r.pool, d.CompanyID, "")
	if err != nil {
		return err
	}
	d.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO dimensions (company_id, dimension_type, code, name, is_active)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id
	`, d.CompanyID, d.DimensionType, d.Code, d.Name, d.IsActive).Scan(&d.ID)
}

// --- Tax Codes ---

func (r *PostgresSubledgerMasterRepo) ListTaxCodes(ctx context.Context, companyID string) ([]models.TaxCode, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, company_id, code, name, rate_bps, is_inclusive, is_active
		FROM tax_codes WHERE company_id = $1 ORDER BY code
	`, pgCompanyID(companyID))
	if err != nil {
		return nil, fmt.Errorf("list tax_codes: %w", err)
	}
	defer rows.Close()

	out := []models.TaxCode{}
	for rows.Next() {
		var tc models.TaxCode
		if err := rows.Scan(&tc.ID, &tc.CompanyID, &tc.Code, &tc.Name, &tc.RateBPS, &tc.IsInclusive, &tc.IsActive); err != nil {
			return nil, fmt.Errorf("scan tax_code: %w", err)
		}
		out = append(out, tc)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerMasterRepo) CreateTaxCode(ctx context.Context, tc *models.TaxCode) error {
	cid, err := ensureCompanyRow(ctx, r.pool, tc.CompanyID, "")
	if err != nil {
		return err
	}
	tc.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO tax_codes (company_id, code, name, rate_bps, is_inclusive, is_active)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`, tc.CompanyID, tc.Code, tc.Name, tc.RateBPS, tc.IsInclusive, tc.IsActive).Scan(&tc.ID)
}

// --- FX Rates ---

func (r *PostgresSubledgerMasterRepo) ListFXRates(ctx context.Context, companyID, baseCurrency, quoteCurrency string) ([]models.FXRate, error) {
	query := `SELECT id, company_id, base_currency, quote_currency, rate_numeric::text, effective_date::text, source
		FROM fx_rates WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if baseCurrency != "" {
		args = append(args, baseCurrency)
		query += fmt.Sprintf(` AND base_currency = $%d`, len(args))
	}
	if quoteCurrency != "" {
		args = append(args, quoteCurrency)
		query += fmt.Sprintf(` AND quote_currency = $%d`, len(args))
	}
	query += ` ORDER BY effective_date DESC`
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list fx_rates: %w", err)
	}
	defer rows.Close()

	out := []models.FXRate{}
	for rows.Next() {
		var fx models.FXRate
		if err := rows.Scan(&fx.ID, &fx.CompanyID, &fx.BaseCurrency, &fx.QuoteCurrency, &fx.RateNumeric, &fx.EffectiveDate, &fx.Source); err != nil {
			return nil, fmt.Errorf("scan fx_rate: %w", err)
		}
		out = append(out, fx)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerMasterRepo) CreateFXRate(ctx context.Context, fx *models.FXRate) error {
	cid, err := ensureCompanyRow(ctx, r.pool, fx.CompanyID, "")
	if err != nil {
		return err
	}
	fx.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO fx_rates (company_id, base_currency, quote_currency, rate_numeric, effective_date, source)
		VALUES ($1, $2, $3, $4::numeric, $5::date, $6)
		RETURNING id
	`, fx.CompanyID, fx.BaseCurrency, fx.QuoteCurrency, fx.RateNumeric, fx.EffectiveDate, fx.Source).Scan(&fx.ID)
}
