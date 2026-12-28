package controllers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

// ChangeRequestStore abstracts Firestore persistence for supervisor change requests & notifications.
type ChangeRequestStore interface {
	SaveDataChangeRequest(ctx context.Context, req models.DataChangeRequest) error
	GetDataChangeRequest(ctx context.Context, id string) (*models.DataChangeRequest, error)
	ListDataChangeRequests(ctx context.Context, companyID string, entityType models.ChangeRequestEntityType, statusFilter models.ChangeRequestStatus) ([]models.DataChangeRequest, error)
	CreateNotification(ctx context.Context, n models.AppNotification) error
}

// ChangeRequestJournalStore abstracts journal operations needed for snapshot & approved apply.
type ChangeRequestJournalStore interface {
	GetJournalByID(ctx context.Context, companyID, journalID string) (*models.JournalEntry, error)
	UpdateJournal(ctx context.Context, entry *models.JournalEntry) error
	DeleteJournal(ctx context.Context, companyID, journalID string) error
}

// ChangeRequestSubledgerStore abstracts sub-ledger snapshot & atomic apply operations.
type ChangeRequestSubledgerStore interface {
	GetDocumentByID(ctx context.Context, companyID, docID string) (*models.Document, error)
	UpdateDocument(ctx context.Context, d *models.Document) error
	DeleteDocument(ctx context.Context, companyID, docID string) error

	GetPaymentByID(ctx context.Context, companyID, paymentID string) (*models.Payment, error)
	UpdatePayment(ctx context.Context, p *models.Payment) error
	DeletePayment(ctx context.Context, companyID, paymentID string) error

	GetFixedAssetByID(ctx context.Context, companyID, assetID string) (*models.FixedAsset, error)
	UpdateFixedAsset(ctx context.Context, fa *models.FixedAsset) error
	DeleteFixedAsset(ctx context.Context, companyID, assetID string) error
}

// ChangeRequestMasterStore abstracts party snapshot & atomic apply operations.
type ChangeRequestMasterStore interface {
	GetPartyByID(ctx context.Context, companyID, partyID string) (*models.Party, error)
	UpdateParty(ctx context.Context, p *models.Party) error
	DeleteParty(ctx context.Context, companyID, partyID string) error
}

// ChangeRequestController manages the PENDING_ADMIN_APPROVAL workflow for Supervisor edit/delete actions.
type ChangeRequestController struct {
	store     ChangeRequestStore
	journals  ChangeRequestJournalStore
	subledger ChangeRequestSubledgerStore
	master    ChangeRequestMasterStore
	auditLog  AuditLogger
}

// NewChangeRequestController constructs a ChangeRequestController.
func NewChangeRequestController(
	store ChangeRequestStore,
	journals ChangeRequestJournalStore,
	subledger ChangeRequestSubledgerStore,
	master ChangeRequestMasterStore,
) *ChangeRequestController {
	return &ChangeRequestController{
		store:     store,
		journals:  journals,
		subledger: subledger,
		master:    master,
	}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *ChangeRequestController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

func (c *ChangeRequestController) logAudit(ctx context.Context, ac *models.AuthContext, action, entityType, entityID string, meta map[string]any) {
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

func (c *ChangeRequestController) notify(ctx context.Context, companyID, recipientUID string, recipientRole models.Role, notifType, title, msg, targetTab, refID string) {
	if c.store == nil {
		return
	}
	id, err := utils.NewUUIDv4()
	if err != nil {
		id = time.Now().UTC().Format("20060102150405.000000000")
	}
	_ = c.store.CreateNotification(ctx, models.AppNotification{
		ID:            id,
		CompanyID:     companyID,
		RecipientUID:  recipientUID,
		RecipientRole: recipientRole,
		Type:          notifType,
		Title:         title,
		Message:       msg,
		TargetTab:     targetTab,
		RefID:         refID,
		IsRead:        false,
		CreatedAt:     time.Now().UTC(),
	})
}

func targetTabForEntity(entityType models.ChangeRequestEntityType) string {
	if entityType == models.ChangeEntityJournal {
		return "journals"
	}
	return "subledger"
}

func isValidChangeEntity(t models.ChangeRequestEntityType) bool {
	switch t {
	case models.ChangeEntityJournal, models.ChangeEntityDocument, models.ChangeEntityPayment, models.ChangeEntityParty, models.ChangeEntityFixedAsset:
		return true
	default:
		return false
	}
}

func toMap(v any) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

func moneyField(m map[string]any, key string, fallback utils.Money) utils.Money {
	if m == nil {
		return fallback
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case float64:
		return utils.Money(int64(v))
	case int64:
		return utils.Money(v)
	case int:
		return utils.Money(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return utils.Money(i)
		}
	case string:
		if parsed, err := utils.ParseMoney(v); err == nil {
			return parsed
		}
	}
	return fallback
}

func intField(m map[string]any, key string, fallback int) int {
	if m == nil {
		return fallback
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return fallback
}

func boolField(m map[string]any, key string, fallback bool) bool {
	if m == nil {
		return fallback
	}
	if v, ok := m[key].(bool); ok {
		return v
	}
	return fallback
}

func (c *ChangeRequestController) checkSupervisorScope(ac *models.AuthContext, entityType models.ChangeRequestEntityType, snapshot map[string]any) bool {
	if ac.Role == models.RoleAdmin {
		return true
	}
	if ac.Role != models.RoleSupervisor {
		return false
	}
	if len(ac.Scopes) == 0 {
		return true
	}
	switch entityType {
	case models.ChangeEntityJournal:
		return true
	case models.ChangeEntityPayment:
		return ac.HasScope(models.ScopeTreasury)
	case models.ChangeEntityFixedAsset:
		return ac.HasScope(models.ScopeAssets)
	case models.ChangeEntityParty:
		return ac.HasScope(models.ScopeSales) || ac.HasScope(models.ScopeProcurement)
	case models.ChangeEntityDocument:
		docType := strField(snapshot, "doc_type")
		if docType == "sales_invoice" || docType == "credit_note" {
			return ac.HasScope(models.ScopeSales)
		}
		return ac.HasScope(models.ScopeProcurement)
	default:
		return false
	}
}

func (c *ChangeRequestController) captureSnapshot(ctx context.Context, companyID string, entityType models.ChangeRequestEntityType, entityID string) (map[string]any, string, error) {
	switch entityType {
	case models.ChangeEntityJournal:
		if c.journals == nil {
			return nil, "", fmt.Errorf("journal store not configured")
		}
		j, err := c.journals.GetJournalByID(ctx, companyID, entityID)
		if err != nil {
			return nil, "", err
		}
		if j.Status == models.JournalPosted || j.Status == models.JournalApprovedPosted || j.Status == models.JournalReversed {
			return nil, "", fmt.Errorf("jurnal berstatus %s tidak dapat diubah/dihapus; gunakan reversal", j.Status)
		}
		return toMap(j), j.JournalNumber, nil
	case models.ChangeEntityDocument:
		if c.subledger == nil {
			return nil, "", fmt.Errorf("subledger store not configured")
		}
		d, err := c.subledger.GetDocumentByID(ctx, companyID, entityID)
		if err != nil {
			return nil, "", err
		}
		return toMap(d), d.DocNumber, nil
	case models.ChangeEntityPayment:
		if c.subledger == nil {
			return nil, "", fmt.Errorf("subledger store not configured")
		}
		p, err := c.subledger.GetPaymentByID(ctx, companyID, entityID)
		if err != nil {
			return nil, "", err
		}
		return toMap(p), p.PaymentNumber, nil
	case models.ChangeEntityParty:
		if c.master == nil {
			return nil, "", fmt.Errorf("master store not configured")
		}
		p, err := c.master.GetPartyByID(ctx, companyID, entityID)
		if err != nil {
			return nil, "", err
		}
		return toMap(p), p.Code + " - " + p.Name, nil
	case models.ChangeEntityFixedAsset:
		if c.subledger == nil {
			return nil, "", fmt.Errorf("subledger store not configured")
		}
		fa, err := c.subledger.GetFixedAssetByID(ctx, companyID, entityID)
		if err != nil {
			return nil, "", err
		}
		return toMap(fa), fa.AssetCode + " - " + fa.Name, nil
	default:
		return nil, "", fmt.Errorf("unsupported entity_type: %s", entityType)
	}
}

type submitChangeRequestBody struct {
	EntityType      models.ChangeRequestEntityType `json:"entity_type"`
	EntityID        string                         `json:"entity_id"`
	Action          models.ChangeRequestAction     `json:"action"`
	Reason          string                         `json:"reason"`
	ProposedPayload map[string]any                 `json:"proposed_payload"`
}

// Submit handles POST /api/v1/change-requests (Supervisor or Admin; Staff -> 403).
func (c *ChangeRequestController) Submit(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if ac.Role != models.RoleSupervisor && ac.Role != models.RoleAdmin {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "hanya supervisor atau admin yang dapat mengajukan perubahan"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "change request store not configured"})
		return
	}

	var body submitChangeRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	body.EntityType = models.ChangeRequestEntityType(strings.ToLower(strings.TrimSpace(string(body.EntityType))))
	body.Action = models.ChangeRequestAction(strings.ToUpper(strings.TrimSpace(string(body.Action))))
	body.EntityID = strings.TrimSpace(body.EntityID)
	body.Reason = strings.TrimSpace(body.Reason)

	if !isValidChangeEntity(body.EntityType) || body.EntityID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid entity_type and entity_id are required"})
		return
	}
	if body.Action != models.ChangeActionUpdate && body.Action != models.ChangeActionDelete {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "action must be UPDATE or DELETE"})
		return
	}
	if body.Reason == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "alasan pengajuan (reason) wajib diisi"})
		return
	}
	if body.Action == models.ChangeActionUpdate && len(body.ProposedPayload) == 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "proposed_payload wajib diisi untuk aksi UPDATE"})
		return
	}

	snapshot, label, err := c.captureSnapshot(r.Context(), ac.CompanyID, body.EntityType, body.EntityID)
	if err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	if !c.checkSupervisorScope(ac, body.EntityType, snapshot) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient supervisor scope permissions for this record"})
		return
	}

	id, err := utils.NewUUIDv4()
	if err != nil {
		id = time.Now().UTC().Format("20060102150405.000000000")
	}
	now := time.Now().UTC()
	reqItem := models.DataChangeRequest{
		ID:               id,
		CompanyID:        ac.CompanyID,
		EntityType:       body.EntityType,
		EntityID:         body.EntityID,
		EntityLabel:      label,
		Action:           body.Action,
		Status:           models.ChangeStatusPendingAdminApproval,
		Reason:           body.Reason,
		BeforeSnapshot:   snapshot,
		ProposedPayload:  body.ProposedPayload,
		RequestedByUID:   ac.FirebaseUID,
		RequestedByCode:  ac.UserCode,
		RequestedByEmail: ac.Email,
		RequestedByRole:  ac.Role,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := c.store.SaveDataChangeRequest(r.Context(), reqItem); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	actionLabel := "Edit"
	if reqItem.Action == models.ChangeActionDelete {
		actionLabel = "Hapus"
	}
	c.notify(
		r.Context(),
		ac.CompanyID,
		"",
		models.RoleAdmin,
		"change_request_pending",
		fmt.Sprintf("Pengajuan %s Supervisor (%s)", actionLabel, label),
		fmt.Sprintf("%s mengajukan %s pada %s. Alasan: %s", ac.UserCode, reqItem.Action, label, reqItem.Reason),
		targetTabForEntity(reqItem.EntityType),
		reqItem.ID,
	)
	c.logAudit(r.Context(), ac, "change_request.submit", string(reqItem.EntityType), reqItem.EntityID, map[string]any{
		"request_id": reqItem.ID,
		"action":     reqItem.Action,
		"status":     reqItem.Status,
		"reason":     reqItem.Reason,
	})

	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: reqItem})
}

// List handles GET /api/v1/change-requests (Admin & Supervisor).
func (c *ChangeRequestController) List(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if ac.Role != models.RoleAdmin && ac.Role != models.RoleSupervisor {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient role permissions"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: []models.DataChangeRequest{}})
		return
	}
	q := r.URL.Query()
	entityType := models.ChangeRequestEntityType(strings.ToLower(strings.TrimSpace(q.Get("entity_type"))))
	statusFilter := models.ChangeRequestStatus(strings.ToUpper(strings.TrimSpace(q.Get("status"))))

	items, err := c.store.ListDataChangeRequests(r.Context(), ac.CompanyID, entityType, statusFilter)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

type reviewChangeRequestBody struct {
	Decision string `json:"decision"` // approve | reject
	Reason   string `json:"reason"`
}

func (c *ChangeRequestController) applyApprovedChange(ctx context.Context, req *models.DataChangeRequest) error {
	switch req.EntityType {
	case models.ChangeEntityJournal:
		if c.journals == nil {
			return fmt.Errorf("journal store not configured")
		}
		if req.Action == models.ChangeActionDelete {
			return c.journals.DeleteJournal(ctx, req.CompanyID, req.EntityID)
		}
		existing, err := c.journals.GetJournalByID(ctx, req.CompanyID, req.EntityID)
		if err != nil {
			return err
		}
		if existing.Status == models.JournalPosted || existing.Status == models.JournalApprovedPosted || existing.Status == models.JournalReversed {
			return fmt.Errorf("cannot update %s journal", existing.Status)
		}
		if v := strField(req.ProposedPayload, "journal_number"); v != "" {
			existing.JournalNumber = v
		}
		if v := strField(req.ProposedPayload, "description"); v != "" {
			existing.Description = v
		}
		if v := strField(req.ProposedPayload, "entry_date"); v != "" {
			if norm, err := utils.NormalizeDateYYYYMMDD(v); err == nil {
				if t, err := time.Parse("2006-01-02", norm); err == nil {
					existing.EntryDate = t
				}
			}
		}
		if rawLines, ok := req.ProposedPayload["lines"]; ok && rawLines != nil {
			b, err := json.Marshal(rawLines)
			if err == nil {
				var lines []models.JournalLine
				if err := json.Unmarshal(b, &lines); err == nil && len(lines) >= 2 {
					existing.Lines = lines
				}
			}
		}
		return c.journals.UpdateJournal(ctx, existing)

	case models.ChangeEntityDocument:
		if c.subledger == nil {
			return fmt.Errorf("subledger store not configured")
		}
		if req.Action == models.ChangeActionDelete {
			return c.subledger.DeleteDocument(ctx, req.CompanyID, req.EntityID)
		}
		existing, err := c.subledger.GetDocumentByID(ctx, req.CompanyID, req.EntityID)
		if err != nil {
			return err
		}
		if v := strField(req.ProposedPayload, "doc_number"); v != "" {
			existing.DocNumber = v
		}
		if v := strField(req.ProposedPayload, "issue_date"); v != "" {
			if norm, err := utils.NormalizeDateYYYYMMDD(v); err == nil {
				existing.IssueDate = norm
			}
		}
		if v := strField(req.ProposedPayload, "due_date"); v != "" {
			if norm, err := utils.NormalizeDateYYYYMMDD(v); err == nil {
				existing.DueDate = norm
			}
		}
		if v := strField(req.ProposedPayload, "status"); v != "" && isValidDocStatus(v) {
			existing.Status = v
		}
		existing.Subtotal = moneyField(req.ProposedPayload, "subtotal", existing.Subtotal)
		existing.TaxAmount = moneyField(req.ProposedPayload, "tax_amount", existing.TaxAmount)
		if _, hasTotal := req.ProposedPayload["total_amount"]; hasTotal {
			existing.TotalAmount = moneyField(req.ProposedPayload, "total_amount", existing.TotalAmount)
		} else {
			existing.TotalAmount = existing.Subtotal + existing.TaxAmount
		}
		return c.subledger.UpdateDocument(ctx, existing)

	case models.ChangeEntityPayment:
		if c.subledger == nil {
			return fmt.Errorf("subledger store not configured")
		}
		if req.Action == models.ChangeActionDelete {
			return c.subledger.DeletePayment(ctx, req.CompanyID, req.EntityID)
		}
		existing, err := c.subledger.GetPaymentByID(ctx, req.CompanyID, req.EntityID)
		if err != nil {
			return err
		}
		if v := strField(req.ProposedPayload, "payment_number"); v != "" {
			existing.PaymentNumber = v
		}
		if v := strField(req.ProposedPayload, "payment_date"); v != "" {
			if norm, err := utils.NormalizeDateYYYYMMDD(v); err == nil {
				existing.PaymentDate = norm
			}
		}
		if v := strField(req.ProposedPayload, "method"); v != "" {
			existing.Method = v
		}
		if v := strField(req.ProposedPayload, "reference"); v != "" {
			existing.Reference = v
		}
		existing.Amount = moneyField(req.ProposedPayload, "amount", existing.Amount)
		return c.subledger.UpdatePayment(ctx, existing)

	case models.ChangeEntityParty:
		if c.master == nil {
			return fmt.Errorf("master store not configured")
		}
		if req.Action == models.ChangeActionDelete {
			return c.master.DeleteParty(ctx, req.CompanyID, req.EntityID)
		}
		existing, err := c.master.GetPartyByID(ctx, req.CompanyID, req.EntityID)
		if err != nil {
			return err
		}
		if v := strField(req.ProposedPayload, "party_type"); v != "" && isValidPartyType(v) {
			existing.PartyType = v
		}
		if v := strField(req.ProposedPayload, "name"); v != "" {
			existing.Name = v
		}
		if _, ok := req.ProposedPayload["email"]; ok {
			existing.Email = strField(req.ProposedPayload, "email")
		}
		if _, ok := req.ProposedPayload["tax_id"]; ok {
			existing.TaxID = strField(req.ProposedPayload, "tax_id")
		}
		existing.IsActive = boolField(req.ProposedPayload, "is_active", existing.IsActive)
		return c.master.UpdateParty(ctx, existing)

	case models.ChangeEntityFixedAsset:
		if c.subledger == nil {
			return fmt.Errorf("subledger store not configured")
		}
		if req.Action == models.ChangeActionDelete {
			return c.subledger.DeleteFixedAsset(ctx, req.CompanyID, req.EntityID)
		}
		existing, err := c.subledger.GetFixedAssetByID(ctx, req.CompanyID, req.EntityID)
		if err != nil {
			return err
		}
		if v := strField(req.ProposedPayload, "asset_code"); v != "" {
			existing.AssetCode = v
		}
		if v := strField(req.ProposedPayload, "name"); v != "" {
			existing.Name = v
		}
		if v := strField(req.ProposedPayload, "status"); v != "" {
			existing.Status = v
		}
		existing.AcquisitionCost = moneyField(req.ProposedPayload, "acquisition_cost", existing.AcquisitionCost)
		existing.SalvageValue = moneyField(req.ProposedPayload, "salvage_value", existing.SalvageValue)
		existing.UsefulLifeMonths = intField(req.ProposedPayload, "useful_life_months", existing.UsefulLifeMonths)
		return c.subledger.UpdateFixedAsset(ctx, existing)
	default:
		return fmt.Errorf("unsupported entity_type: %s", req.EntityType)
	}
}

// Review handles POST /api/v1/change-requests/{id}/review (Admin only).
func (c *ChangeRequestController) Review(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if ac.Role != models.RoleAdmin {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "hanya admin yang dapat menyetujui atau menolak pengajuan"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "change request store not configured"})
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	var body reviewChangeRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	reason := strings.TrimSpace(body.Reason)

	reqItem, err := c.store.GetDataChangeRequest(r.Context(), id)
	if err != nil || reqItem.CompanyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "pengajuan perubahan tidak ditemukan"})
		return
	}
	if reqItem.Status != models.ChangeStatusPendingAdminApproval {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "pengajuan ini sudah diproses sebelumnya"})
		return
	}

	now := time.Now().UTC()
	reqItem.ReviewedByUID = ac.FirebaseUID
	reqItem.ReviewedByCode = ac.UserCode
	reqItem.UpdatedAt = now
	reqItem.DecidedAt = &now

	switch decision {
	case "approve", "approved":
		if err := c.applyApprovedChange(r.Context(), reqItem); err != nil {
			writeMappedError(w, err, http.StatusBadRequest)
			return
		}
		reqItem.Status = models.ChangeStatusApproved
		if err := c.store.SaveDataChangeRequest(r.Context(), *reqItem); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		c.notify(
			r.Context(),
			ac.CompanyID,
			reqItem.RequestedByUID,
			"",
			"change_request_approved",
			fmt.Sprintf("Pengajuan %s Disetujui (%s)", reqItem.Action, reqItem.EntityLabel),
			fmt.Sprintf("Admin menyetujui pengajuan %s pada %s.", reqItem.Action, reqItem.EntityLabel),
			targetTabForEntity(reqItem.EntityType),
			reqItem.ID,
		)
		c.logAudit(r.Context(), ac, "change_request.approve", string(reqItem.EntityType), reqItem.EntityID, map[string]any{
			"request_id": reqItem.ID,
			"action":     reqItem.Action,
			"requested_by": reqItem.RequestedByCode,
		})

	case "reject", "rejected":
		if reason == "" {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "alasan penolakan wajib diisi"})
			return
		}
		reqItem.Status = models.ChangeStatusRejected
		reqItem.RejectionReason = reason
		if err := c.store.SaveDataChangeRequest(r.Context(), *reqItem); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		c.notify(
			r.Context(),
			ac.CompanyID,
			reqItem.RequestedByUID,
			"",
			"change_request_rejected",
			fmt.Sprintf("Pengajuan %s Ditolak (%s)", reqItem.Action, reqItem.EntityLabel),
			fmt.Sprintf("Admin menolak pengajuan %s pada %s. Alasan: %s", reqItem.Action, reqItem.EntityLabel, reason),
			targetTabForEntity(reqItem.EntityType),
			reqItem.ID,
		)
		c.logAudit(r.Context(), ac, "change_request.reject", string(reqItem.EntityType), reqItem.EntityID, map[string]any{
			"request_id":       reqItem.ID,
			"action":           reqItem.Action,
			"requested_by":     reqItem.RequestedByCode,
			"rejection_reason": reason,
		})

	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "decision harus approve atau reject"})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: reqItem})
}
