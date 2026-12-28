package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/utils"
)

type stubSubledgerMasterStore struct {
	parties map[string]models.Party
	periods map[string]models.FiscalPeriod
	usage   map[string]int
}

func (s *stubSubledgerMasterStore) ListParties(_ context.Context, companyID, partyType string) ([]models.Party, error) {
	out := []models.Party{}
	for _, p := range s.parties {
		if p.CompanyID == companyID && (partyType == "" || p.PartyType == partyType) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *stubSubledgerMasterStore) GetPartyByID(_ context.Context, companyID, partyID string) (*models.Party, error) {
	p, ok := s.parties[partyID]
	if !ok || p.CompanyID != companyID {
		return nil, fmt.Errorf("party not found")
	}
	cp := p
	return &cp, nil
}

func (s *stubSubledgerMasterStore) CreateParty(_ context.Context, p *models.Party) error {
	p.ID = "party-1"
	s.parties[p.ID] = *p
	return nil
}

func (s *stubSubledgerMasterStore) UpdateParty(_ context.Context, p *models.Party) error {
	existing, ok := s.parties[p.ID]
	if !ok || existing.CompanyID != p.CompanyID {
		return fmt.Errorf("party not found")
	}
	p.Code = existing.Code
	s.parties[p.ID] = *p
	return nil
}

func (s *stubSubledgerMasterStore) ListDimensions(_ context.Context, _, _ string) ([]models.Dimension, error) {
	return nil, nil
}
func (s *stubSubledgerMasterStore) CreateDimension(_ context.Context, d *models.Dimension) error {
	d.ID = "dim-1"
	return nil
}
func (s *stubSubledgerMasterStore) ListTaxCodes(_ context.Context, _ string) ([]models.TaxCode, error) {
	return nil, nil
}
func (s *stubSubledgerMasterStore) CreateTaxCode(_ context.Context, tc *models.TaxCode) error {
	tc.ID = "tax-1"
	return nil
}
func (s *stubSubledgerMasterStore) ListFXRates(_ context.Context, _, _, _ string) ([]models.FXRate, error) {
	return nil, nil
}
func (s *stubSubledgerMasterStore) CreateFXRate(_ context.Context, fx *models.FXRate) error {
	fx.ID = "fx-1"
	return nil
}
func (s *stubSubledgerMasterStore) ListPeriods(_ context.Context, companyID, status string) ([]models.FiscalPeriod, error) {
	out := []models.FiscalPeriod{}
	for _, p := range s.periods {
		if p.CompanyID == companyID && (status == "" || p.Status == status) {
			out = append(out, p)
		}
	}
	return out, nil
}
func (s *stubSubledgerMasterStore) GetPeriodByID(_ context.Context, companyID, periodID string) (*models.FiscalPeriod, error) {
	p, ok := s.periods[periodID]
	if !ok || p.CompanyID != companyID {
		return nil, fmt.Errorf("fiscal period not found")
	}
	cp := p
	return &cp, nil
}
func (s *stubSubledgerMasterStore) CountPeriodUsage(_ context.Context, _, periodID string) (int, error) {
	return s.usage[periodID], nil
}
func (s *stubSubledgerMasterStore) CreatePeriod(_ context.Context, p *models.FiscalPeriod) error {
	if s.periods == nil {
		s.periods = map[string]models.FiscalPeriod{}
	}
	p.ID = fmt.Sprintf("period-%d", len(s.periods)+1)
	s.periods[p.ID] = *p
	return nil
}
func (s *stubSubledgerMasterStore) UpdatePeriod(_ context.Context, p *models.FiscalPeriod) error {
	if _, ok := s.periods[p.ID]; !ok {
		return fmt.Errorf("fiscal period not found")
	}
	s.periods[p.ID] = *p
	return nil
}
func (s *stubSubledgerMasterStore) DeletePeriod(_ context.Context, _, periodID string) error {
	if _, ok := s.periods[periodID]; !ok {
		return fmt.Errorf("fiscal period not found")
	}
	delete(s.periods, periodID)
	return nil
}
func (s *stubSubledgerMasterStore) ListAccounts(_ context.Context, _, _ string, _ bool) ([]models.Account, error) {
	return nil, nil
}
func (s *stubSubledgerMasterStore) CreateAccount(_ context.Context, a *models.Account) error {
	a.ID = "acct-1"
	return nil
}

type stubSubledgerDocStore struct {
	docs        map[string]models.Document
	attachments []models.Attachment
}

func (s *stubSubledgerDocStore) ListDocuments(_ context.Context, companyID, docType, status string) ([]models.Document, error) {
	out := []models.Document{}
	for _, d := range s.docs {
		if d.CompanyID != companyID {
			continue
		}
		if docType != "" && d.DocType != docType {
			continue
		}
		if status != "" && d.Status != status {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *stubSubledgerDocStore) GetDocumentByID(_ context.Context, companyID, docID string) (*models.Document, error) {
	d, ok := s.docs[docID]
	if !ok || d.CompanyID != companyID {
		return nil, fmt.Errorf("document not found")
	}
	cp := d
	return &cp, nil
}

func (s *stubSubledgerDocStore) CreateDocument(_ context.Context, d *models.Document) error {
	d.ID = "doc-new"
	s.docs[d.ID] = *d
	return nil
}

func (s *stubSubledgerDocStore) UpdateDocumentStatus(_ context.Context, companyID, docID, status string) error {
	d, ok := s.docs[docID]
	if !ok || d.CompanyID != companyID {
		return fmt.Errorf("document not found")
	}
	d.Status = status
	s.docs[docID] = d
	return nil
}

func (s *stubSubledgerDocStore) ListAttachments(_ context.Context, _, _, _ string) ([]models.Attachment, error) {
	return s.attachments, nil
}

func (s *stubSubledgerDocStore) CreateAttachment(_ context.Context, a *models.Attachment) error {
	a.ID = "att-1"
	s.attachments = append(s.attachments, *a)
	return nil
}

type stubSubledgerTreasuryStore struct {
	payments []models.Payment
	allocs   []models.PaymentAllocation
	accounts []models.BankAccount
	txs      []models.BankTransaction
	matches  []models.ReconciliationMatch
}

func (s *stubSubledgerTreasuryStore) ListPayments(_ context.Context, _, _ string) ([]models.Payment, error) {
	return s.payments, nil
}
func (s *stubSubledgerTreasuryStore) CreatePayment(_ context.Context, p *models.Payment) error {
	p.ID = "pay-1"
	s.payments = append(s.payments, *p)
	return nil
}
func (s *stubSubledgerTreasuryStore) CreatePaymentAllocation(_ context.Context, a *models.PaymentAllocation) error {
	a.ID = "alloc-1"
	s.allocs = append(s.allocs, *a)
	return nil
}
func (s *stubSubledgerTreasuryStore) ListBankAccounts(_ context.Context, _ string) ([]models.BankAccount, error) {
	return s.accounts, nil
}
func (s *stubSubledgerTreasuryStore) CreateBankAccount(_ context.Context, b *models.BankAccount) error {
	b.ID = "bank-1"
	s.accounts = append(s.accounts, *b)
	return nil
}
func (s *stubSubledgerTreasuryStore) ListBankTransactions(_ context.Context, _, _, _ string) ([]models.BankTransaction, error) {
	return s.txs, nil
}
func (s *stubSubledgerTreasuryStore) CreateBankTransaction(_ context.Context, bt *models.BankTransaction) error {
	bt.ID = "btx-1"
	s.txs = append(s.txs, *bt)
	return nil
}
func (s *stubSubledgerTreasuryStore) CreateReconciliationMatch(_ context.Context, m *models.ReconciliationMatch) error {
	m.ID = "rec-1"
	s.matches = append(s.matches, *m)
	return nil
}

type stubJournalDraftCreator struct {
	created *models.JournalEntry
}

func (j *stubJournalDraftCreator) CreateDraft(_ context.Context, entry *models.JournalEntry) error {
	entry.ID = "jv-pay-1"
	entry.Status = models.JournalDraft
	cp := *entry
	j.created = &cp
	return nil
}

type stubSubledgerAssetStore struct {
	assets map[string]models.FixedAsset
	deps   []models.DepreciationEntry
}

func (s *stubSubledgerAssetStore) ListFixedAssets(_ context.Context, _ string) ([]models.FixedAsset, error) {
	out := []models.FixedAsset{}
	for _, a := range s.assets {
		out = append(out, a)
	}
	return out, nil
}
func (s *stubSubledgerAssetStore) GetFixedAssetByID(_ context.Context, companyID, assetID string) (*models.FixedAsset, error) {
	a, ok := s.assets[assetID]
	if !ok || a.CompanyID != companyID {
		return nil, fmt.Errorf("fixed asset not found")
	}
	cp := a
	return &cp, nil
}
func (s *stubSubledgerAssetStore) CreateFixedAsset(_ context.Context, fa *models.FixedAsset) error {
	fa.ID = "fa-1"
	s.assets[fa.ID] = *fa
	return nil
}
func (s *stubSubledgerAssetStore) ListDepreciationEntries(_ context.Context, _, _ string) ([]models.DepreciationEntry, error) {
	return s.deps, nil
}
func (s *stubSubledgerAssetStore) CreateDepreciationEntry(_ context.Context, de *models.DepreciationEntry) error {
	de.ID = "dep-1"
	s.deps = append(s.deps, *de)
	return nil
}

func TestSubledgerMasterControllerPartyPreserveIsActiveAndFXValidation(t *testing.T) {
	store := &stubSubledgerMasterStore{parties: map[string]models.Party{
		"p-1": {ID: "p-1", CompanyID: "comp-1", PartyType: "customer", Code: "CUST-01", Name: "PT Lama", IsActive: true},
	}}
	auditLog := &stubAuditLogger{}
	ctrl := NewSubledgerMasterController(store)
	ctrl.SetAuditLogger(auditLog)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	// UpdateParty omitting is_active must preserve existing IsActive=true and return Code.
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/parties/p-1", bytes.NewBufferString(`{"party_type":"both","name":"PT Baru"}`))
	req.SetPathValue("id", "p-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec := httptest.NewRecorder()
	ctrl.UpdateParty(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateParty got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !store.parties["p-1"].IsActive || store.parties["p-1"].Code != "CUST-01" {
		t.Fatalf("expected IsActive=true and Code preserved, got %+v", store.parties["p-1"])
	}

	// UpdateParty cross-tenant must fail 404.
	otherAdmin := &models.AuthContext{CompanyID: "comp-2", UserCode: "ADM-2", Role: models.RoleAdmin, Status: models.MemberStatusActive}
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/parties/p-1", bytes.NewBufferString(`{"party_type":"vendor","name":"Hack"}`))
	req.SetPathValue("id", "p-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), otherAdmin))
	rec = httptest.NewRecorder()
	ctrl.UpdateParty(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant UpdateParty got %d, want 404", rec.Code)
	}

	// FX rate must reject non-positive or non-decimal strings.
	for _, bad := range []string{"0", "-15000", "abc", "12.3.4", ".5", "5."} {
		body := fmt.Sprintf(`{"base_currency":"USD","quote_currency":"IDR","rate_numeric":"%s","effective_date":"2026-12-20"}`, bad)
		req = httptest.NewRequest(http.MethodPost, "/api/v1/fx-rates", bytes.NewBufferString(body))
		req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
		rec = httptest.NewRecorder()
		ctrl.CreateFXRate(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("rate_numeric=%q got %d, want 400", bad, rec.Code)
		}
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/fx-rates", bytes.NewBufferString(`{"base_currency":"usd","quote_currency":"idr","rate_numeric":"16250.500000","effective_date":"2026-12-20"}`))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec = httptest.NewRecorder()
	ctrl.CreateFXRate(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid CreateFXRate got %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if len(auditLog.entries) != 2 {
		t.Fatalf("expected 2 audit logs (party.update + fx_rate.create), got %+v", auditLog.entries)
	}
}

func TestSubledgerDocControllerScopeAndLifecycle(t *testing.T) {
	store := &stubSubledgerDocStore{
		docs: map[string]models.Document{
			"ar-1": {ID: "ar-1", CompanyID: "comp-1", DocType: "sales_invoice", Status: "draft"},
			"ap-1": {ID: "ap-1", CompanyID: "comp-1", DocType: "purchase_bill", Status: "draft"},
			"ap-v": {ID: "ap-v", CompanyID: "comp-1", DocType: "purchase_bill", Status: "void"},
		},
	}
	auditLog := &stubAuditLogger{}
	ctrl := NewSubledgerDocController(store)
	ctrl.SetAuditLogger(auditLog)

	salesStaff := &models.AuthContext{CompanyID: "comp-1", UserCode: "SLS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive}
	assetStaff := &models.AuthContext{CompanyID: "comp-1", UserCode: "AST-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeAssets}, Status: models.MemberStatusActive}

	// ListDocuments without doc_type filters strictly to allowed scope.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/documents", nil)
	req = req.WithContext(middleware.WithAuthContext(req.Context(), salesStaff))
	rec := httptest.NewRecorder()
	ctrl.ListDocuments(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sales ListDocuments got %d, want 200", rec.Code)
	}
	var listResp struct {
		Data []models.Document `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&listResp)
	if len(listResp.Data) != 1 || listResp.Data[0].ID != "ar-1" {
		t.Fatalf("expected only ar-1 for sales staff, got %+v", listResp.Data)
	}

	// Staff without sales/procurement scope gets 403.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/documents", nil)
	req = req.WithContext(middleware.WithAuthContext(req.Context(), assetStaff))
	rec = httptest.NewRecorder()
	ctrl.ListDocuments(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("asset staff ListDocuments got %d, want 403", rec.Code)
	}

	// Sales staff cannot update status of purchase_bill (403).
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/documents/ap-1/status", bytes.NewBufferString(`{"status":"issued"}`))
	req.SetPathValue("id", "ap-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), salesStaff))
	rec = httptest.NewRecorder()
	ctrl.UpdateDocumentStatus(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sales staff updating purchase_bill got %d, want 403", rec.Code)
	}

	// Sales staff can issue sales_invoice (200) and audit log is written.
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/documents/ar-1/status", bytes.NewBufferString(`{"status":"issued"}`))
	req.SetPathValue("id", "ar-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), salesStaff))
	rec = httptest.NewRecorder()
	ctrl.UpdateDocumentStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sales staff issuing sales_invoice got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Cannot transition void -> issued (400).
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/documents/ap-v/status", bytes.NewBufferString(`{"status":"issued"}`))
	req.SetPathValue("id", "ap-v")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec = httptest.NewRecorder()
	ctrl.UpdateDocumentStatus(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("void -> issued got %d, want 400", rec.Code)
	}

	// CreateDocument sums lines and tax automatically.
	docBody := `{"period_id":"per-1","party_id":"p-1","doc_type":"sales_invoice","doc_number":"INV-001","issue_date":"2026-12-01","due_date":"2026-12-31","tax_amount":11000,"lines":[{"account_id":"acc-1","description":"Service","quantity":"1","unit_price":100000,"line_total":100000}]}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/documents", bytes.NewBufferString(docBody))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), salesStaff))
	rec = httptest.NewRecorder()
	ctrl.CreateDocument(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateDocument got %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if store.docs["doc-new"].TotalAmount != utils.Money(111000) {
		t.Fatalf("expected computed total 111000, got %d", store.docs["doc-new"].TotalAmount)
	}

	// CreateAttachment defaults content_type when empty and rejects invalid sha256.
	badAtt := `{"entity_type":"document","entity_id":"ar-1","file_name":"a.pdf","storage_path":"p/a.pdf","sha256_hash":"short"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/attachments", bytes.NewBufferString(badAtt))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), salesStaff))
	rec = httptest.NewRecorder()
	ctrl.CreateAttachment(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid attachment sha256 got %d, want 400", rec.Code)
	}
	okAtt := fmt.Sprintf(`{"entity_type":"document","entity_id":"ar-1","file_name":"a.pdf","storage_path":"p/a.pdf","sha256_hash":"%s"}`, strings.Repeat("a", 64))
	req = httptest.NewRequest(http.MethodPost, "/api/v1/attachments", bytes.NewBufferString(okAtt))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), salesStaff))
	rec = httptest.NewRecorder()
	ctrl.CreateAttachment(rec, req)
	if rec.Code != http.StatusCreated || store.attachments[0].ContentType != "application/octet-stream" {
		t.Fatalf("expected 201 with default content_type, got %d %+v", rec.Code, store.attachments)
	}
	if len(auditLog.entries) != 3 {
		t.Fatalf("expected 3 audit log entries, got %+v", auditLog.entries)
	}
}

func TestSubledgerTreasuryControllerAutoDraftJournal(t *testing.T) {
	store := &stubSubledgerTreasuryStore{}
	jc := &stubJournalDraftCreator{}
	auditLog := &stubAuditLogger{}
	ctrl := NewSubledgerTreasuryController(store)
	ctrl.SetJournalCreator(jc)
	ctrl.SetAuditLogger(auditLog)

	treasury := &models.AuthContext{CompanyID: "comp-1", UserCode: "TRS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive}
	body := `{"party_id":"p-1","direction":"inbound","payment_number":"PAY-001","payment_date":"2026-12-20","method":"bank_transfer","amount":250000,"create_journal_draft":true,"period_id":"per-1","debit_account_id":"acc-cash","credit_account_id":"acc-ar"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/payments", bytes.NewBufferString(body))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), treasury))
	rec := httptest.NewRecorder()
	ctrl.CreatePayment(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("CreatePayment got %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if jc.created == nil || jc.created.JournalNumber != "PAY-PAY-001" || len(jc.created.Lines) != 2 {
		t.Fatalf("expected balanced draft journal created, got %+v", jc.created)
	}
	if jc.created.Lines[0].Debit != 250000 || jc.created.Lines[1].Credit != 250000 {
		t.Fatalf("expected exact debit/credit 250000, got %+v", jc.created.Lines)
	}
	if len(store.payments) != 1 || store.payments[0].JournalID == nil || *store.payments[0].JournalID != "jv-pay-1" {
		t.Fatalf("expected payment linked to jv-pay-1, got %+v", store.payments)
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Metadata["journal_id"] != "jv-pay-1" {
		t.Fatalf("expected audit log with journal_id, got %+v", auditLog.entries)
	}

	// Bank transaction rejects zero/negative amount.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bank-transactions", bytes.NewBufferString(`{"bank_account_id":"b-1","tx_date":"2026-12-20","description":"fee","amount":0,"direction":"debit"}`))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), treasury))
	rec = httptest.NewRecorder()
	ctrl.CreateBankTransaction(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zero amount bank tx got %d, want 400", rec.Code)
	}
}

func TestSubledgerAssetControllerStraightLineDepreciation(t *testing.T) {
	if got := ComputeStraightLineMonthly(12000000, 0, 12); got != 1000000 {
		t.Fatalf("ComputeStraightLineMonthly got %d, want 1000000", got)
	}
	if got := ComputeStraightLineMonthly(100000, 120000, 12); got != 0 {
		t.Fatalf("salvage > cost should yield 0, got %d", got)
	}

	store := &stubSubledgerAssetStore{assets: map[string]models.FixedAsset{
		"fa-1": {ID: "fa-1", CompanyID: "comp-1", AcquisitionCost: 24000000, SalvageValue: 0, UsefulLifeMonths: 24},
	}}
	auditLog := &stubAuditLogger{}
	ctrl := NewSubledgerAssetController(store)
	ctrl.SetAuditLogger(auditLog)

	assetStaff := &models.AuthContext{CompanyID: "comp-1", UserCode: "AST-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeAssets}, Status: models.MemberStatusActive}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fixed-assets/fa-1/depreciations", bytes.NewBufferString(`{"period_id":"per-1","depreciation_date":"2026-12-31"}`))
	req.SetPathValue("id", "fa-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), assetStaff))
	rec := httptest.NewRecorder()
	ctrl.CreateDepreciationEntry(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateDepreciationEntry got %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if len(store.deps) != 1 || store.deps[0].Amount != 1000000 {
		t.Fatalf("expected computed depreciation 1000000, got %+v", store.deps)
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "depreciation.record" {
		t.Fatalf("expected depreciation.record audit log, got %+v", auditLog.entries)
	}
}

func TestFiscalPeriodOverlapAndControlledLifecycle(t *testing.T) {
	store := &stubSubledgerMasterStore{
		periods: map[string]models.FiscalPeriod{},
		usage:   map[string]int{},
	}
	auditLog := &stubAuditLogger{}
	ctrl := NewSubledgerMasterController(store)
	ctrl.SetAuditLogger(auditLog)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	call := func(method, path, id, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if id != "" {
			req.SetPathValue("id", id)
		}
		req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
		rec := httptest.NewRecorder()
		switch method {
		case http.MethodPost:
			ctrl.CreatePeriod(rec, req)
		case http.MethodPatch:
			ctrl.UpdatePeriod(rec, req)
		case http.MethodDelete:
			ctrl.DeletePeriod(rec, req)
		}
		return rec
	}

	// 1. Create ANNUAL FY 2026 -> 201
	rec := call(http.MethodPost, "/api/v1/periods", "", `{"name":"FY 2026","period_type":"ANNUAL","start_date":"2026-01-01","end_date":"2026-12-31","status":"open"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create FY 2026 got %d, want 201: %s", rec.Code, rec.Body.String())
	}

	// 2. Duplicate/overlapping ANNUAL 2026 -> 409 Conflict
	rec = call(http.MethodPost, "/api/v1/periods", "", `{"name":"FY 2026 Dup","period_type":"ANNUAL","start_date":"2026-06-01","end_date":"2026-12-31"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("overlapping ANNUAL got %d, want 409", rec.Code)
	}

	// 3. MONTHLY 2026-01 overlapping ANNUAL FY 2026 is allowed -> 201
	rec = call(http.MethodPost, "/api/v1/periods", "", `{"name":"Jan 2026","period_type":"MONTHLY","start_date":"2026-01-01","end_date":"2026-01-31"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create MONTHLY Jan 2026 got %d, want 201: %s", rec.Code, rec.Body.String())
	}

	// 4. Overlapping MONTHLY -> 409 Conflict
	rec = call(http.MethodPost, "/api/v1/periods", "", `{"name":"Jan 2026 B","period_type":"MONTHLY","start_date":"2026-01-15","end_date":"2026-02-15"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("overlapping MONTHLY got %d, want 409", rec.Code)
	}

	// 5. Lock period-1 and block date edits & hard-delete
	rec = call(http.MethodPatch, "/api/v1/periods/period-1", "period-1", `{"status":"locked"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("lock period-1 got %d, want 200", rec.Code)
	}
	rec = call(http.MethodPatch, "/api/v1/periods/period-1", "period-1", `{"end_date":"2026-11-30"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("edit date on LOCKED got %d, want 409", rec.Code)
	}
	rec = call(http.MethodDelete, "/api/v1/periods/period-1", "period-1", ``)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete LOCKED got %d, want 409", rec.Code)
	}

	// 6. Block delete & date edit on period used by journals/documents
	store.usage["period-2"] = 3
	rec = call(http.MethodDelete, "/api/v1/periods/period-2", "period-2", ``)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete used period got %d, want 409", rec.Code)
	}
	rec = call(http.MethodPatch, "/api/v1/periods/period-2", "period-2", `{"end_date":"2026-02-28"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("edit date on used period got %d, want 409", rec.Code)
	}

	// 7. Reopen period-1 (logs period.reopen) & archive period-2
	rec = call(http.MethodPatch, "/api/v1/periods/period-1", "period-1", `{"status":"open"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reopen period-1 got %d, want 200", rec.Code)
	}
	rec = call(http.MethodPatch, "/api/v1/periods/period-2", "period-2", `{"status":"archived"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("archive period-2 got %d, want 200", rec.Code)
	}

	// 8. Delete empty open period-1 -> 200
	rec = call(http.MethodDelete, "/api/v1/periods/period-1", "period-1", ``)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete empty period-1 got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(auditLog.entries) < 5 {
		t.Fatalf("expected >=5 audit log entries, got %d", len(auditLog.entries))
	}
}
