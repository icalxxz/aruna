-- 004_sub_ledger_schema.sql
-- aruna.org sub-ledger tables (AR/AP, payments, bank reconciliation, fixed assets) + RLS

-- Parties (customers, vendors, employees)
CREATE TABLE IF NOT EXISTS parties (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    party_type TEXT NOT NULL CHECK (party_type IN ('customer', 'vendor', 'both', 'employee')),
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    email TEXT,
    tax_id TEXT,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, code)
);

-- Dimensions (cost center, department, project)
CREATE TABLE IF NOT EXISTS dimensions (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    dimension_type TEXT NOT NULL CHECK (dimension_type IN ('department', 'cost_center', 'project', 'branch')),
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, dimension_type, code)
);

-- Tax Codes
CREATE TABLE IF NOT EXISTS tax_codes (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    rate_bps INT NOT NULL CHECK (rate_bps >= 0 AND rate_bps <= 10000),
    is_inclusive BOOLEAN NOT NULL DEFAULT FALSE,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, code)
);

-- FX Rates (stored as integer scaled micro-rate to avoid floating point drift)
CREATE TABLE IF NOT EXISTS fx_rates (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    base_currency CHAR(3) NOT NULL,
    quote_currency CHAR(3) NOT NULL,
    rate_numeric NUMERIC(18, 6) NOT NULL CHECK (rate_numeric > 0),
    effective_date DATE NOT NULL,
    source TEXT NOT NULL DEFAULT 'manual',
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, base_currency, quote_currency, effective_date)
);

-- Attachments (receipts, invoices, supporting evidence metadata)
CREATE TABLE IF NOT EXISTS attachments (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    entity_type TEXT NOT NULL,
    entity_id UUID NOT NULL,
    file_name TEXT NOT NULL,
    storage_path TEXT NOT NULL,
    content_type TEXT NOT NULL,
    sha256_hash CHAR(64) NOT NULL,
    uploaded_by_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id)
);

-- Documents (sales invoices / AR, purchase bills / AP, credit/debit notes)
CREATE TABLE IF NOT EXISTS documents (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    period_id UUID NOT NULL,
    party_id UUID NOT NULL,
    journal_id UUID,
    doc_type TEXT NOT NULL CHECK (doc_type IN ('sales_invoice', 'purchase_bill', 'credit_note', 'debit_note')),
    doc_number TEXT NOT NULL,
    issue_date DATE NOT NULL,
    due_date DATE NOT NULL,
    currency CHAR(3) NOT NULL DEFAULT 'IDR',
    subtotal NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (subtotal >= 0),
    tax_amount NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (tax_amount >= 0),
    total_amount NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (total_amount >= 0),
    status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'issued', 'partially_paid', 'paid', 'void')),
    created_by_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, doc_type, doc_number),
    FOREIGN KEY (period_id, company_id) REFERENCES fiscal_periods(id, company_id),
    FOREIGN KEY (party_id, company_id) REFERENCES parties(id, company_id),
    FOREIGN KEY (journal_id, company_id) REFERENCES journal_entries(id, company_id)
);

-- Document Lines
CREATE TABLE IF NOT EXISTS document_lines (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    document_id UUID NOT NULL,
    account_id UUID NOT NULL,
    tax_code_id UUID,
    dimension_id UUID,
    description TEXT NOT NULL,
    quantity NUMERIC(18, 4) NOT NULL DEFAULT 1 CHECK (quantity > 0),
    unit_price NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (unit_price >= 0),
    line_total NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (line_total >= 0),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (document_id, company_id) REFERENCES documents(id, company_id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, company_id) REFERENCES accounts(id, company_id),
    FOREIGN KEY (tax_code_id, company_id) REFERENCES tax_codes(id, company_id),
    FOREIGN KEY (dimension_id, company_id) REFERENCES dimensions(id, company_id)
);

-- Payments (incoming AR / outgoing AP)
CREATE TABLE IF NOT EXISTS payments (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    party_id UUID NOT NULL,
    journal_id UUID,
    direction TEXT NOT NULL CHECK (direction IN ('inbound', 'outbound')),
    payment_number TEXT NOT NULL,
    payment_date DATE NOT NULL,
    method TEXT NOT NULL CHECK (method IN ('bank_transfer', 'cash', 'card', 'other')),
    amount NUMERIC(18, 2) NOT NULL CHECK (amount > 0),
    currency CHAR(3) NOT NULL DEFAULT 'IDR',
    reference TEXT,
    created_by_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, payment_number),
    FOREIGN KEY (party_id, company_id) REFERENCES parties(id, company_id),
    FOREIGN KEY (journal_id, company_id) REFERENCES journal_entries(id, company_id)
);

-- Payment Allocations (links payments to documents)
CREATE TABLE IF NOT EXISTS payment_allocations (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    payment_id UUID NOT NULL,
    document_id UUID NOT NULL,
    allocated_amount NUMERIC(18, 2) NOT NULL CHECK (allocated_amount > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, payment_id, document_id),
    FOREIGN KEY (payment_id, company_id) REFERENCES payments(id, company_id) ON DELETE CASCADE,
    FOREIGN KEY (document_id, company_id) REFERENCES documents(id, company_id) ON DELETE CASCADE
);

-- Bank Accounts
CREATE TABLE IF NOT EXISTS bank_accounts (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    account_id UUID NOT NULL,
    bank_name TEXT NOT NULL,
    account_number TEXT NOT NULL,
    account_holder TEXT NOT NULL,
    currency CHAR(3) NOT NULL DEFAULT 'IDR',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, bank_name, account_number),
    FOREIGN KEY (account_id, company_id) REFERENCES accounts(id, company_id)
);

-- Bank Transactions (imported bank statements)
CREATE TABLE IF NOT EXISTS bank_transactions (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    bank_account_id UUID NOT NULL,
    tx_date DATE NOT NULL,
    external_ref TEXT,
    description TEXT NOT NULL,
    amount NUMERIC(18, 2) NOT NULL,
    direction TEXT NOT NULL CHECK (direction IN ('credit', 'debit')),
    status TEXT NOT NULL DEFAULT 'unmatched' CHECK (status IN ('unmatched', 'matched', 'ignored')),
    imported_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    FOREIGN KEY (bank_account_id, company_id) REFERENCES bank_accounts(id, company_id) ON DELETE CASCADE
);

-- Reconciliation Matches
CREATE TABLE IF NOT EXISTS reconciliation_matches (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    bank_transaction_id UUID NOT NULL,
    journal_line_id UUID NOT NULL,
    matched_amount NUMERIC(18, 2) NOT NULL CHECK (matched_amount > 0),
    matched_by_code TEXT NOT NULL,
    matched_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, bank_transaction_id, journal_line_id),
    FOREIGN KEY (bank_transaction_id, company_id) REFERENCES bank_transactions(id, company_id) ON DELETE CASCADE,
    FOREIGN KEY (journal_line_id, company_id) REFERENCES journal_lines(id, company_id)
);

-- Fixed Assets
CREATE TABLE IF NOT EXISTS fixed_assets (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    asset_account_id UUID NOT NULL,
    expense_account_id UUID NOT NULL,
    accum_depr_account_id UUID NOT NULL,
    asset_code TEXT NOT NULL,
    name TEXT NOT NULL,
    acquisition_date DATE NOT NULL,
    acquisition_cost NUMERIC(18, 2) NOT NULL CHECK (acquisition_cost > 0),
    salvage_value NUMERIC(18, 2) NOT NULL DEFAULT 0 CHECK (salvage_value >= 0),
    useful_life_months INT NOT NULL CHECK (useful_life_months > 0),
    method TEXT NOT NULL DEFAULT 'straight_line' CHECK (method IN ('straight_line')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disposed', 'fully_depreciated')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, asset_code),
    FOREIGN KEY (asset_account_id, company_id) REFERENCES accounts(id, company_id),
    FOREIGN KEY (expense_account_id, company_id) REFERENCES accounts(id, company_id),
    FOREIGN KEY (accum_depr_account_id, company_id) REFERENCES accounts(id, company_id)
);

-- Depreciation Entries
CREATE TABLE IF NOT EXISTS depreciation_entries (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    fixed_asset_id UUID NOT NULL,
    period_id UUID NOT NULL,
    journal_id UUID,
    depreciation_date DATE NOT NULL,
    amount NUMERIC(18, 2) NOT NULL CHECK (amount > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, company_id),
    UNIQUE (company_id, fixed_asset_id, period_id),
    FOREIGN KEY (fixed_asset_id, company_id) REFERENCES fixed_assets(id, company_id) ON DELETE CASCADE,
    FOREIGN KEY (period_id, company_id) REFERENCES fiscal_periods(id, company_id),
    FOREIGN KEY (journal_id, company_id) REFERENCES journal_entries(id, company_id)
);

-- Enable RLS & tenant isolation policies for all sub-ledger tables
ALTER TABLE parties ENABLE ROW LEVEL SECURITY;
ALTER TABLE dimensions ENABLE ROW LEVEL SECURITY;
ALTER TABLE tax_codes ENABLE ROW LEVEL SECURITY;
ALTER TABLE fx_rates ENABLE ROW LEVEL SECURITY;
ALTER TABLE attachments ENABLE ROW LEVEL SECURITY;
ALTER TABLE documents ENABLE ROW LEVEL SECURITY;
ALTER TABLE document_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments ENABLE ROW LEVEL SECURITY;
ALTER TABLE payment_allocations ENABLE ROW LEVEL SECURITY;
ALTER TABLE bank_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE bank_transactions ENABLE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_matches ENABLE ROW LEVEL SECURITY;
ALTER TABLE fixed_assets ENABLE ROW LEVEL SECURITY;
ALTER TABLE depreciation_entries ENABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation_parties ON parties;
CREATE POLICY tenant_isolation_parties ON parties
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_dimensions ON dimensions;
CREATE POLICY tenant_isolation_dimensions ON dimensions
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_tax_codes ON tax_codes;
CREATE POLICY tenant_isolation_tax_codes ON tax_codes
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_fx_rates ON fx_rates;
CREATE POLICY tenant_isolation_fx_rates ON fx_rates
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_attachments ON attachments;
CREATE POLICY tenant_isolation_attachments ON attachments
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_documents ON documents;
CREATE POLICY tenant_isolation_documents ON documents
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_document_lines ON document_lines;
CREATE POLICY tenant_isolation_document_lines ON document_lines
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_payments ON payments;
CREATE POLICY tenant_isolation_payments ON payments
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_payment_allocations ON payment_allocations;
CREATE POLICY tenant_isolation_payment_allocations ON payment_allocations
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_bank_accounts ON bank_accounts;
CREATE POLICY tenant_isolation_bank_accounts ON bank_accounts
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_bank_transactions ON bank_transactions;
CREATE POLICY tenant_isolation_bank_transactions ON bank_transactions
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_reconciliation_matches ON reconciliation_matches;
CREATE POLICY tenant_isolation_reconciliation_matches ON reconciliation_matches
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_fixed_assets ON fixed_assets;
CREATE POLICY tenant_isolation_fixed_assets ON fixed_assets
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
DROP POLICY IF EXISTS tenant_isolation_depreciation_entries ON depreciation_entries;
CREATE POLICY tenant_isolation_depreciation_entries ON depreciation_entries
    USING (company_id = NULLIF(current_setting('app.current_company_id', true), '')::uuid);
