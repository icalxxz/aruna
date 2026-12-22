//go:build integration

package repositories

import (
	"context"
	"strings"
	"testing"

	"backend/internal/models"
	"backend/internal/utils"
)

func TestSubledgerRLSAndEndToEndOps(t *testing.T) {
	pool := openIntegrationPool(t)
	ctx := context.Background()

	// Verify RLS is enabled on all 14 sub-ledger tables.
	var rlsCount int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM pg_tables
		WHERE schemaname = 'public'
		  AND tablename IN (
			'parties','dimensions','tax_codes','fx_rates','attachments',
			'documents','document_lines','payments','payment_allocations',
			'bank_accounts','bank_transactions','reconciliation_matches',
			'fixed_assets','depreciation_entries'
		  )
		  AND rowsecurity = true
	`).Scan(&rlsCount); err != nil {
		t.Fatalf("query sub-ledger pg_tables: %v", err)
	}
	if rlsCount != 14 {
		t.Fatalf("expected RLS enabled on all 14 sub-ledger tables, got %d", rlsCount)
	}

	var companyID string
	if err := pool.QueryRow(ctx, `INSERT INTO companies (name) VALUES ('__it_aruna_subledger__') RETURNING id`).Scan(&companyID); err != nil {
		t.Fatalf("insert company: %v", err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM companies WHERE id = $1`, companyID)
	}()

	var periodID, cashAcctID, revAcctID, accumAcctID, expAcctID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fiscal_periods (company_id, name, start_date, end_date, status)
		VALUES ($1, '2026-Q4', '2026-10-01', '2026-12-31', 'open') RETURNING id
	`, companyID).Scan(&periodID); err != nil {
		t.Fatalf("insert period: %v", err)
	}
	mustAcct := func(code, name, typ string, isCash bool) string {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO accounts (company_id, code, name, account_type, is_cash_account)
			VALUES ($1, $2, $3, $4, $5) RETURNING id
		`, companyID, code, name, typ, isCash).Scan(&id); err != nil {
			t.Fatalf("insert account %s: %v", code, err)
		}
		return id
	}
	cashAcctID = mustAcct("1101", "Cash", "asset", true)
	revAcctID = mustAcct("4101", "Revenue", "revenue", false)
	accumAcctID = mustAcct("1299", "Accum Depr", "asset", false)
	expAcctID = mustAcct("5101", "Depr Expense", "expense", false)

	masterRepo := NewPostgresSubledgerMasterRepo(pool)
	opsRepo := NewPostgresSubledgerOpsRepo(pool)

	// Master data CRUD
	party := &models.Party{CompanyID: companyID, PartyType: "customer", Code: "CUST-IT", Name: "PT Test", IsActive: true}
	if err := masterRepo.CreateParty(ctx, party); err != nil {
		t.Fatalf("CreateParty: %v", err)
	}
	party.Name = "PT Test Updated"
	if err := masterRepo.UpdateParty(ctx, party); err != nil {
		t.Fatalf("UpdateParty: %v", err)
	}
	if party.Code != "CUST-IT" {
		t.Fatalf("expected UpdateParty to return Code, got %q", party.Code)
	}

	dim := &models.Dimension{CompanyID: companyID, DimensionType: "department", Code: "ENG", Name: "Engineering", IsActive: true}
	if err := masterRepo.CreateDimension(ctx, dim); err != nil {
		t.Fatalf("CreateDimension: %v", err)
	}
	tc := &models.TaxCode{CompanyID: companyID, Code: "PPN11", Name: "PPN 11%", RateBPS: 1100, IsActive: true}
	if err := masterRepo.CreateTaxCode(ctx, tc); err != nil {
		t.Fatalf("CreateTaxCode: %v", err)
	}
	fx := &models.FXRate{CompanyID: companyID, BaseCurrency: "USD", QuoteCurrency: "IDR", RateNumeric: "16200.500000", EffectiveDate: "2026-12-20", Source: "manual"}
	if err := masterRepo.CreateFXRate(ctx, fx); err != nil {
		t.Fatalf("CreateFXRate: %v", err)
	}

	// Document + Lines + GetDocumentByID
	doc := &models.Document{
		CompanyID:     companyID,
		PeriodID:      periodID,
		PartyID:       party.ID,
		DocType:       "sales_invoice",
		DocNumber:     "INV-IT-001",
		IssueDate:     "2026-12-01",
		DueDate:       "2026-12-31",
		Currency:      "IDR",
		Subtotal:      utils.Money(100000),
		TaxAmount:     utils.Money(0),
		TotalAmount:   utils.Money(100000),
		Status:        "issued",
		CreatedByCode: "ADM-IT",
		Lines: []models.DocumentLine{
			{AccountID: revAcctID, TaxCodeID: &tc.ID, DimensionID: &dim.ID, Description: "Consulting", Quantity: "1", UnitPrice: 100000, LineTotal: 100000},
		},
	}
	if err := opsRepo.CreateDocument(ctx, doc); err != nil {
		t.Fatalf("CreateDocument: %v", err)
	}
	loadedDoc, err := opsRepo.GetDocumentByID(ctx, companyID, doc.ID)
	if err != nil || len(loadedDoc.Lines) != 1 {
		t.Fatalf("GetDocumentByID failed or missing lines: %v %+v", err, loadedDoc)
	}

	// Payment + Partial/Full Allocation + Over-allocation Guard
	pay := &models.Payment{
		CompanyID:     companyID,
		PartyID:       party.ID,
		Direction:     "inbound",
		PaymentNumber: "PAY-IT-001",
		PaymentDate:   "2026-12-10",
		Method:        "bank_transfer",
		Amount:        utils.Money(100000),
		Currency:      "IDR",
		CreatedByCode: "ADM-IT",
	}
	if err := opsRepo.CreatePayment(ctx, pay); err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	overAlloc := &models.PaymentAllocation{CompanyID: companyID, PaymentID: pay.ID, DocumentID: doc.ID, AllocatedAmount: 150000}
	if err := opsRepo.CreatePaymentAllocation(ctx, overAlloc); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected over-allocation error, got: %v", err)
	}
	fullAlloc := &models.PaymentAllocation{CompanyID: companyID, PaymentID: pay.ID, DocumentID: doc.ID, AllocatedAmount: 100000}
	if err := opsRepo.CreatePaymentAllocation(ctx, fullAlloc); err != nil {
		t.Fatalf("CreatePaymentAllocation full: %v", err)
	}
	loadedDoc, _ = opsRepo.GetDocumentByID(ctx, companyID, doc.ID)
	if loadedDoc.Status != "paid" {
		t.Fatalf("expected document status paid after full allocation, got %q", loadedDoc.Status)
	}

	// Bank Account, Bank Transaction, Reconciliation Match (and duplicate guard)
	ba := &models.BankAccount{
		CompanyID: companyID, AccountID: cashAcctID, BankName: "BCA",
		AccountNumber: "1234567890", AccountHolder: "PT Test", Currency: "IDR", IsActive: true,
	}
	if err := opsRepo.CreateBankAccount(ctx, ba); err != nil {
		t.Fatalf("CreateBankAccount: %v", err)
	}
	bt := &models.BankTransaction{
		CompanyID: companyID, BankAccountID: ba.ID, TxDate: "2026-12-10",
		Description: "Transfer masuk", Amount: 100000, Direction: "credit", Status: "unmatched",
	}
	if err := opsRepo.CreateBankTransaction(ctx, bt); err != nil {
		t.Fatalf("CreateBankTransaction: %v", err)
	}
	var jvID, jlID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO journal_entries (company_id, period_id, journal_number, entry_date, description, status, created_by_code)
		VALUES ($1, $2, 'JV-REC-IT', '2026-12-10', 'Draft for recon', 'draft', 'ADM-IT') RETURNING id
	`, companyID, periodID).Scan(&jvID); err != nil {
		t.Fatalf("insert draft journal: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO journal_lines (company_id, journal_id, account_id, debit, credit)
		VALUES ($1, $2, $3, 1000.00, 0) RETURNING id
	`, companyID, jvID, cashAcctID).Scan(&jlID); err != nil {
		t.Fatalf("insert draft journal line: %v", err)
	}
	match := &models.ReconciliationMatch{
		CompanyID: companyID, BankTransactionID: bt.ID, JournalLineID: jlID, MatchedAmount: 100000, MatchedByCode: "TRS-IT",
	}
	if err := opsRepo.CreateReconciliationMatch(ctx, match); err != nil {
		t.Fatalf("CreateReconciliationMatch: %v", err)
	}
	if err := opsRepo.CreateReconciliationMatch(ctx, match); err == nil || !strings.Contains(err.Error(), "already matched") {
		t.Fatalf("expected already matched error, got: %v", err)
	}

	// Fixed Asset & Depreciation Entry
	fa := &models.FixedAsset{
		CompanyID: companyID, AssetAccountID: cashAcctID, ExpenseAccountID: expAcctID, AccumDeprAccountID: accumAcctID,
		AssetCode: "FA-IT-01", Name: "Laptop", AcquisitionDate: "2026-01-01",
		AcquisitionCost: 12000000, SalvageValue: 0, UsefulLifeMonths: 12, Method: "straight_line", Status: "active",
	}
	if err := opsRepo.CreateFixedAsset(ctx, fa); err != nil {
		t.Fatalf("CreateFixedAsset: %v", err)
	}
	de := &models.DepreciationEntry{
		CompanyID: companyID, FixedAssetID: fa.ID, PeriodID: periodID, DepreciationDate: "2026-12-31", Amount: 1000000,
	}
	if err := opsRepo.CreateDepreciationEntry(ctx, de); err != nil {
		t.Fatalf("CreateDepreciationEntry: %v", err)
	}

	// Attachment
	att := &models.Attachment{
		CompanyID: companyID, EntityType: "document", EntityID: doc.ID, FileName: "inv.pdf",
		StoragePath: "comp/inv.pdf", ContentType: "application/pdf", SHA256Hash: strings.Repeat("b", 64), UploadedByCode: "ADM-IT",
	}
	if err := opsRepo.CreateAttachment(ctx, att); err != nil {
		t.Fatalf("CreateAttachment: %v", err)
	}
}
