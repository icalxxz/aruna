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
	query := `SELECT id, company_id, party_type, code, name, COALESCE(email,''), COALESCE(tax_id,''), is_active,
		COALESCE(created_by_code,''), COALESCE(workflow_status,'draft'), COALESCE(version,1), COALESCE(review_note,''),
		created_at
		FROM parties WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if partyType != "" {
		query += ` AND party_type = $2`
		args = append(args, partyType)
	}
	query += ` ORDER BY code LIMIT 500`
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list parties: %w", err)
	}
	defer rows.Close()

	out := []models.Party{}
	for rows.Next() {
		var p models.Party
		if err := rows.Scan(&p.ID, &p.CompanyID, &p.PartyType, &p.Code, &p.Name, &p.Email, &p.TaxID, &p.IsActive,
			&p.CreatedByCode, &p.WorkflowStatus, &p.Version, &p.ReviewNote,
			&p.CreatedAt); err != nil {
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
		INSERT INTO parties (company_id, party_type, code, name, email, tax_id, is_active, created_by_code)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), NULLIF($6,''), $7, $8)
		RETURNING id, created_at
	`, p.CompanyID, p.PartyType, p.Code, p.Name, p.Email, p.TaxID, p.IsActive, p.CreatedByCode).Scan(&p.ID, &p.CreatedAt)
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

func (r *PostgresSubledgerMasterRepo) DeleteParty(ctx context.Context, companyID, partyID string) error {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM parties WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), partyID)
	if err != nil {
		return fmt.Errorf("delete party: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("party not found")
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
	query += ` ORDER BY dimension_type, code LIMIT 500`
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
		FROM tax_codes WHERE company_id = $1 ORDER BY code LIMIT 500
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
	query += ` ORDER BY effective_date DESC LIMIT 500`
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

// --- Fiscal Periods ---

func (r *PostgresSubledgerMasterRepo) ListPeriods(ctx context.Context, companyID, status string) ([]models.FiscalPeriod, error) {
	query := `SELECT id, company_id, name, COALESCE(period_type,'MONTHLY'), start_date::text, end_date::text, status
		FROM fiscal_periods WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if status != "" {
		args = append(args, status)
		query += fmt.Sprintf(` AND status = $%d`, len(args))
	}
	query += ` ORDER BY start_date DESC, name ASC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list fiscal_periods: %w", err)
	}
	defer rows.Close()

	out := []models.FiscalPeriod{}
	for rows.Next() {
		var p models.FiscalPeriod
		if err := rows.Scan(&p.ID, &p.CompanyID, &p.Name, &p.PeriodType, &p.StartDate, &p.EndDate, &p.Status); err != nil {
			return nil, fmt.Errorf("scan fiscal_period: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerMasterRepo) GetPeriodByID(ctx context.Context, companyID, periodID string) (*models.FiscalPeriod, error) {
	var p models.FiscalPeriod
	err := r.pool.QueryRow(ctx, `
		SELECT id, company_id, name, COALESCE(period_type,'MONTHLY'), start_date::text, end_date::text, status
		FROM fiscal_periods WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), periodID).Scan(&p.ID, &p.CompanyID, &p.Name, &p.PeriodType, &p.StartDate, &p.EndDate, &p.Status)
	if err != nil {
		return nil, fmt.Errorf("fiscal period not found: %w", err)
	}
	return &p, nil
}

func (r *PostgresSubledgerMasterRepo) CountPeriodUsage(ctx context.Context, companyID, periodID string) (int, error) {
	cid := pgCompanyID(companyID)
	var jCount, dCount int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM journal_entries WHERE company_id = $1 AND period_id = $2`, cid, periodID).Scan(&jCount); err != nil {
		return 0, fmt.Errorf("count period journals: %w", err)
	}
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM documents WHERE company_id = $1 AND period_id = $2`, cid, periodID).Scan(&dCount); err != nil {
		return 0, fmt.Errorf("count period documents: %w", err)
	}
	return jCount + dCount, nil
}

func (r *PostgresSubledgerMasterRepo) CreatePeriod(ctx context.Context, p *models.FiscalPeriod) error {
	cid, err := ensureCompanyRow(ctx, r.pool, p.CompanyID, "")
	if err != nil {
		return err
	}
	p.CompanyID = cid
	if p.PeriodType == "" {
		p.PeriodType = models.PeriodTypeMonthly
	}
	return r.pool.QueryRow(ctx, `
		INSERT INTO fiscal_periods (company_id, name, period_type, start_date, end_date, status)
		VALUES ($1, $2, $3, $4::date, $5::date, $6)
		RETURNING id
	`, p.CompanyID, p.Name, p.PeriodType, p.StartDate, p.EndDate, p.Status).Scan(&p.ID)
}

func (r *PostgresSubledgerMasterRepo) UpdatePeriod(ctx context.Context, p *models.FiscalPeriod) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE fiscal_periods
		SET name = $3,
		    period_type = $4,
		    start_date = $5::date,
		    end_date = $6::date,
		    status = $7,
		    updated_at = NOW()
		WHERE company_id = $1 AND id = $2
	`, pgCompanyID(p.CompanyID), p.ID, p.Name, p.PeriodType, p.StartDate, p.EndDate, p.Status)
	if err != nil {
		return fmt.Errorf("update fiscal_period: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("fiscal period not found")
	}
	return nil
}

func (r *PostgresSubledgerMasterRepo) DeletePeriod(ctx context.Context, companyID, periodID string) error {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM fiscal_periods WHERE company_id = $1 AND id = $2
	`, pgCompanyID(companyID), periodID)
	if err != nil {
		return fmt.Errorf("delete fiscal_period: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("fiscal period not found")
	}
	return nil
}

// --- Chart of Accounts ---

func (r *PostgresSubledgerMasterRepo) ListAccounts(ctx context.Context, companyID, accountType string, activeOnly bool) ([]models.Account, error) {
	query := `SELECT id, company_id, code, name, account_type, is_cash_account, is_active, created_at
		FROM accounts WHERE company_id = $1`
	args := []any{pgCompanyID(companyID)}
	if accountType != "" {
		args = append(args, accountType)
		query += fmt.Sprintf(` AND account_type = $%d`, len(args))
	}
	if activeOnly {
		query += ` AND is_active = TRUE`
	}
	query += ` ORDER BY code ASC LIMIT 500`

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	defer rows.Close()

	out := []models.Account{}
	for rows.Next() {
		var a models.Account
		if err := rows.Scan(&a.ID, &a.CompanyID, &a.Code, &a.Name, &a.AccountType, &a.IsCashAccount, &a.IsActive, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan account: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *PostgresSubledgerMasterRepo) CreateAccount(ctx context.Context, a *models.Account) error {
	cid, err := ensureCompanyRow(ctx, r.pool, a.CompanyID, "")
	if err != nil {
		return err
	}
	a.CompanyID = cid
	return r.pool.QueryRow(ctx, `
		INSERT INTO accounts (company_id, code, name, account_type, is_cash_account, is_active)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, created_at
	`, a.CompanyID, a.Code, a.Name, a.AccountType, a.IsCashAccount, a.IsActive).Scan(&a.ID, &a.CreatedAt)
}
