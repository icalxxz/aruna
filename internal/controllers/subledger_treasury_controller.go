package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

// SubledgerTreasuryStore abstracts persistence for payments, bank accounts/transactions, and reconciliation matches.
type SubledgerTreasuryStore interface {
	ListPayments(ctx context.Context, companyID, direction string) ([]models.Payment, error)
	CreatePayment(ctx context.Context, p *models.Payment) error
	CreatePaymentAllocation(ctx context.Context, alloc *models.PaymentAllocation) error

	ListBankAccounts(ctx context.Context, companyID string) ([]models.BankAccount, error)
	CreateBankAccount(ctx context.Context, b *models.BankAccount) error

	ListBankTransactions(ctx context.Context, companyID, bankAccountID, status string) ([]models.BankTransaction, error)
	CreateBankTransaction(ctx context.Context, bt *models.BankTransaction) error

	CreateReconciliationMatch(ctx context.Context, m *models.ReconciliationMatch) error
}

// JournalDraftCreator abstracts creation of balanced draft journals from treasury operations.
type JournalDraftCreator interface {
	CreateDraft(ctx context.Context, entry *models.JournalEntry) error
}

// SubledgerTreasuryController handles payments, allocations, bank accounts, bank transactions, and reconciliation.
type SubledgerTreasuryController struct {
	store          SubledgerTreasuryStore
	journalCreator JournalDraftCreator
	auditLog       AuditLogger
}

// NewSubledgerTreasuryController constructs a SubledgerTreasuryController.
func NewSubledgerTreasuryController(store SubledgerTreasuryStore) *SubledgerTreasuryController {
	return &SubledgerTreasuryController{store: store}
}

// SetJournalCreator attaches an optional draft journal creator for automatic payment journal entries.
func (c *SubledgerTreasuryController) SetJournalCreator(jc JournalDraftCreator) {
	c.journalCreator = jc
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *SubledgerTreasuryController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

func (c *SubledgerTreasuryController) recordAudit(ctx context.Context, ac *models.AuthContext, action, entityType, entityID string, meta map[string]any) {
	if c.auditLog == nil || ac == nil {
		return
	}
	_ = c.auditLog.Record(ctx, repositories.AuditLogEntry{
		CompanyID:  ac.CompanyID,
		ActorCode:  ac.UserCode,
		Action:     action,
		EntityType: entityType,
		EntityID:   entityID,
		Metadata:   meta,
	})
}

// --- Payments ---

// ListPayments handles GET /api/v1/payments.
func (c *SubledgerTreasuryController) ListPayments(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	items, err := c.store.ListPayments(r.Context(), ac.CompanyID, strings.TrimSpace(r.URL.Query().Get("direction")))
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreatePayment handles POST /api/v1/payments.
func (c *SubledgerTreasuryController) CreatePayment(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	var req struct {
		models.Payment
		CreateJournalDraft bool   `json:"create_journal_draft"`
		PeriodID           string `json:"period_id"`
		DebitAccountID     string `json:"debit_account_id"`
		CreditAccountID    string `json:"credit_account_id"`
		Description        string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	p := req.Payment
	p.Direction = strings.TrimSpace(p.Direction)
	p.Method = strings.TrimSpace(p.Method)
	p.PaymentNumber = strings.TrimSpace(p.PaymentNumber)
	p.PartyID = strings.TrimSpace(p.PartyID)
	p.PaymentDate = strings.TrimSpace(p.PaymentDate)
	if (p.Direction != "inbound" && p.Direction != "outbound") || p.PaymentNumber == "" || p.PartyID == "" || p.PaymentDate == "" || p.Amount <= 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid direction, payment_number, party_id, payment_date, and positive amount are required"})
		return
	}
	normPayDate, err := utils.NormalizeDateYYYYMMDD(p.PaymentDate)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "payment_date: " + err.Error()})
		return
	}
	p.PaymentDate = normPayDate
	if p.JournalID, err = utils.NormalizeOptionalUUID(p.JournalID, "journal_id"); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	switch p.Method {
	case "bank_transfer", "cash", "card", "other":
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid payment method"})
		return
	}
	if strings.TrimSpace(p.Currency) == "" {
		p.Currency = "IDR"
	}
	p.CompanyID = ac.CompanyID
	p.CreatedByCode = ac.UserCode

	if req.CreateJournalDraft {
		if c.journalCreator == nil {
			models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "journal service not configured"})
			return
		}
		periodID := strings.TrimSpace(req.PeriodID)
		debitAcct := strings.TrimSpace(req.DebitAccountID)
		creditAcct := strings.TrimSpace(req.CreditAccountID)
		if periodID == "" || debitAcct == "" || creditAcct == "" {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_id, debit_account_id, and credit_account_id are required when create_journal_draft is true"})
			return
		}
		desc := strings.TrimSpace(req.Description)
		if desc == "" {
			desc = "Payment " + p.PaymentNumber + " (" + p.Direction + ")"
		}
		entryDate, err := time.Parse("2006-01-02", p.PaymentDate)
		if err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "payment_date must be YYYY-MM-DD"})
			return
		}
		je := &models.JournalEntry{
			CompanyID:     ac.CompanyID,
			PeriodID:      periodID,
			JournalNumber: "PAY-" + p.PaymentNumber,
			EntryDate:     entryDate,
			Description:   desc,
			CreatedByCode: ac.UserCode,
			Lines: []models.JournalLine{
				{CompanyID: ac.CompanyID, AccountID: debitAcct, Debit: p.Amount, Credit: 0, Description: desc},
				{CompanyID: ac.CompanyID, AccountID: creditAcct, Debit: 0, Credit: p.Amount, Description: desc},
			},
		}
		if err := c.journalCreator.CreateDraft(r.Context(), je); err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "failed to create draft journal: " + err.Error()})
			return
		}
		p.JournalID = &je.ID
	}

	if err := c.store.CreatePayment(r.Context(), &p); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	meta := map[string]any{
		"payment_number": p.PaymentNumber,
		"direction":      p.Direction,
		"amount":         p.Amount.String(),
	}
	if p.JournalID != nil {
		meta["journal_id"] = *p.JournalID
	}
	c.recordAudit(r.Context(), ac, "payment.create", "payment", p.ID, meta)
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: p})
}

// AllocatePayment handles POST /api/v1/payments/{id}/allocations.
func (c *SubledgerTreasuryController) AllocatePayment(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	paymentID := strings.TrimSpace(r.PathValue("id"))
	var alloc models.PaymentAllocation
	if err := json.NewDecoder(r.Body).Decode(&alloc); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	alloc.PaymentID = paymentID
	alloc.CompanyID = ac.CompanyID
	alloc.DocumentID = strings.TrimSpace(alloc.DocumentID)
	if alloc.PaymentID == "" || alloc.DocumentID == "" || alloc.AllocatedAmount <= 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "payment id, document_id, and positive allocated_amount are required"})
		return
	}
	if err := c.store.CreatePaymentAllocation(r.Context(), &alloc); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "payment.allocate", "payment_allocation", alloc.ID, map[string]any{
		"payment_id":       alloc.PaymentID,
		"document_id":      alloc.DocumentID,
		"allocated_amount": alloc.AllocatedAmount.String(),
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: alloc})
}

// --- Bank Accounts & Transactions ---

// ListBankAccounts handles GET /api/v1/bank-accounts.
func (c *SubledgerTreasuryController) ListBankAccounts(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	items, err := c.store.ListBankAccounts(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateBankAccount handles POST /api/v1/bank-accounts.
func (c *SubledgerTreasuryController) CreateBankAccount(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	var b models.BankAccount
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	b.BankName = strings.TrimSpace(b.BankName)
	b.AccountNumber = strings.TrimSpace(b.AccountNumber)
	b.AccountHolder = strings.TrimSpace(b.AccountHolder)
	b.AccountID = strings.TrimSpace(b.AccountID)
	if b.AccountID == "" || b.BankName == "" || b.AccountNumber == "" || b.AccountHolder == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "account_id, bank_name, account_number, and account_holder are required"})
		return
	}
	if strings.TrimSpace(b.Currency) == "" {
		b.Currency = "IDR"
	}
	b.CompanyID = ac.CompanyID
	b.IsActive = true
	if err := c.store.CreateBankAccount(r.Context(), &b); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "bank_account.create", "bank_account", b.ID, map[string]any{
		"bank_name": b.BankName, "account_number": b.AccountNumber,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: b})
}

// ListBankTransactions handles GET /api/v1/bank-transactions.
func (c *SubledgerTreasuryController) ListBankTransactions(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	q := r.URL.Query()
	items, err := c.store.ListBankTransactions(r.Context(), ac.CompanyID, strings.TrimSpace(q.Get("bank_account_id")), strings.TrimSpace(q.Get("status")))
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateBankTransaction handles POST /api/v1/bank-transactions.
func (c *SubledgerTreasuryController) CreateBankTransaction(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	var bt models.BankTransaction
	if err := json.NewDecoder(r.Body).Decode(&bt); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	bt.BankAccountID = strings.TrimSpace(bt.BankAccountID)
	bt.Direction = strings.TrimSpace(bt.Direction)
	bt.Description = strings.TrimSpace(bt.Description)
	bt.TxDate = strings.TrimSpace(bt.TxDate)
	if bt.BankAccountID == "" || bt.Description == "" || bt.TxDate == "" || bt.Amount <= 0 || (bt.Direction != "credit" && bt.Direction != "debit") {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "bank_account_id, tx_date, description, positive amount, and valid direction (credit/debit) are required"})
		return
	}
	bt.CompanyID = ac.CompanyID
	bt.Status = "unmatched"
	if err := c.store.CreateBankTransaction(r.Context(), &bt); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "bank_transaction.import", "bank_transaction", bt.ID, map[string]any{
		"bank_account_id": bt.BankAccountID, "amount": bt.Amount.String(), "direction": bt.Direction,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: bt})
}

// CreateReconciliationMatch handles POST /api/v1/reconciliations.
func (c *SubledgerTreasuryController) CreateReconciliationMatch(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "treasury store not configured"})
		return
	}
	var m models.ReconciliationMatch
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	m.BankTransactionID = strings.TrimSpace(m.BankTransactionID)
	m.JournalLineID = strings.TrimSpace(m.JournalLineID)
	if m.BankTransactionID == "" || m.JournalLineID == "" || m.MatchedAmount <= 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "bank_transaction_id, journal_line_id, and positive matched_amount are required"})
		return
	}
	m.CompanyID = ac.CompanyID
	m.MatchedByCode = ac.UserCode
	if err := c.store.CreateReconciliationMatch(r.Context(), &m); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "reconciliation.match", "reconciliation_match", m.ID, map[string]any{
		"bank_transaction_id": m.BankTransactionID, "journal_line_id": m.JournalLineID, "matched_amount": m.MatchedAmount.String(),
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: m})
}
