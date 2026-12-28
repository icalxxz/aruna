package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

// SubledgerDocStore abstracts persistence for AR/AP documents and attachments.
type SubledgerDocStore interface {
	ListDocuments(ctx context.Context, companyID, docType, status string) ([]models.Document, error)
	GetDocumentByID(ctx context.Context, companyID, docID string) (*models.Document, error)
	CreateDocument(ctx context.Context, d *models.Document) error
	UpdateDocumentStatus(ctx context.Context, companyID, docID, status string) error

	ListAttachments(ctx context.Context, companyID, entityType, entityID string) ([]models.Attachment, error)
	CreateAttachment(ctx context.Context, a *models.Attachment) error
}

// SubledgerDocController handles AR/AP document and attachment endpoints.
type SubledgerDocController struct {
	store    SubledgerDocStore
	auditLog AuditLogger
}

// NewSubledgerDocController constructs a SubledgerDocController.
func NewSubledgerDocController(store SubledgerDocStore) *SubledgerDocController {
	return &SubledgerDocController{store: store}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *SubledgerDocController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

func isValidDocType(t string) bool {
	return t == "sales_invoice" || t == "purchase_bill" || t == "credit_note" || t == "debit_note"
}

func isValidDocStatus(s string) bool {
	return s == "draft" || s == "issued" || s == "partially_paid" || s == "paid" || s == "void"
}

func isValidDocStatusTransition(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case "draft":
		return to == "issued" || to == "void"
	case "issued":
		return to == "partially_paid" || to == "paid" || to == "void"
	case "partially_paid":
		return to == "paid" || to == "void"
	case "paid", "void":
		return false
	default:
		return false
	}
}

func docScopeAllowed(ac *models.AuthContext, docType string) bool {
	if ac.Role == models.RoleAdmin {
		return true
	}
	if ac.Role == models.RoleSupervisor && len(ac.Scopes) == 0 {
		return true
	}
	if docType == "sales_invoice" || docType == "credit_note" {
		return ac.HasScope(models.ScopeSales)
	}
	return ac.HasScope(models.ScopeProcurement)
}

// ListDocuments handles GET /api/v1/documents.
func (c *SubledgerDocController) ListDocuments(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "document store not configured"})
		return
	}
	q := r.URL.Query()
	docType := strings.TrimSpace(q.Get("doc_type"))
	if docType != "" && !docScopeAllowed(ac, docType) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient scope permissions for doc_type"})
		return
	}
	if docType == "" && ac.Role == models.RoleStaff && !ac.HasScope(models.ScopeSales) && !ac.HasScope(models.ScopeProcurement) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient scope permissions for documents"})
		return
	}
	items, err := c.store.ListDocuments(r.Context(), ac.CompanyID, docType, strings.TrimSpace(q.Get("status")))
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if docType == "" && ac.Role == models.RoleStaff {
		filtered := make([]models.Document, 0, len(items))
		for _, item := range items {
			if docScopeAllowed(ac, item.DocType) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// GetDocument handles GET /api/v1/documents/{id}.
func (c *SubledgerDocController) GetDocument(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "document store not configured"})
		return
	}
	docID := strings.TrimSpace(r.PathValue("id"))
	if docID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "document id is required"})
		return
	}
	doc, err := c.store.GetDocumentByID(r.Context(), ac.CompanyID, docID)
	if err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if !docScopeAllowed(ac, doc.DocType) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient scope permissions for doc_type"})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: doc})
}

// CreateDocument handles POST /api/v1/documents.
func (c *SubledgerDocController) CreateDocument(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "document store not configured"})
		return
	}
	var d models.Document
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	d.DocType = strings.TrimSpace(d.DocType)
	d.DocNumber = strings.TrimSpace(d.DocNumber)
	d.PeriodID = strings.TrimSpace(d.PeriodID)
	d.PartyID = strings.TrimSpace(d.PartyID)
	d.IssueDate = strings.TrimSpace(d.IssueDate)
	d.DueDate = strings.TrimSpace(d.DueDate)
	if !isValidDocType(d.DocType) || d.DocNumber == "" || d.PeriodID == "" || d.PartyID == "" || d.IssueDate == "" || d.DueDate == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid doc_type, doc_number, period_id, party_id, issue_date, and due_date are required"})
		return
	}
	normIssue, err := utils.NormalizeDateYYYYMMDD(d.IssueDate)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "issue_date: " + err.Error()})
		return
	}
	normDue, err := utils.NormalizeDateYYYYMMDD(d.DueDate)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "due_date: " + err.Error()})
		return
	}
	d.IssueDate = normIssue
	d.DueDate = normDue
	if d.JournalID, err = utils.NormalizeOptionalUUID(d.JournalID, "journal_id"); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	for i := range d.Lines {
		d.Lines[i].AccountID = strings.TrimSpace(d.Lines[i].AccountID)
		if d.Lines[i].TaxCodeID, err = utils.NormalizeOptionalUUID(d.Lines[i].TaxCodeID, "tax_code_id"); err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		if d.Lines[i].DimensionID, err = utils.NormalizeOptionalUUID(d.Lines[i].DimensionID, "dimension_id"); err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
	}
	if !docScopeAllowed(ac, d.DocType) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient scope permissions for doc_type"})
		return
	}
	if d.Subtotal < 0 || d.TaxAmount < 0 || d.TotalAmount < 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "document amounts cannot be negative"})
		return
	}
	var lineSum utils.Money
	for _, l := range d.Lines {
		if l.UnitPrice < 0 || l.LineTotal < 0 {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "document line amounts cannot be negative"})
			return
		}
		lineSum += l.LineTotal
	}
	if d.Subtotal == 0 && lineSum > 0 {
		d.Subtotal = lineSum
	}
	if strings.TrimSpace(d.Currency) == "" {
		d.Currency = "IDR"
	}
	d.CompanyID = ac.CompanyID
	d.Status = "draft"
	d.CreatedByCode = ac.UserCode
	if d.TotalAmount == 0 && (d.Subtotal > 0 || d.TaxAmount > 0) {
		d.TotalAmount = d.Subtotal + d.TaxAmount
	}

	if err := c.store.CreateDocument(r.Context(), &d); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "document.create",
			EntityType: "document",
			EntityID:   d.ID,
			Metadata: map[string]any{
				"doc_type":     d.DocType,
				"doc_number":   d.DocNumber,
				"total_amount": d.TotalAmount.String(),
			},
		})
	}
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: d})
}

// UpdateDocumentStatus handles PATCH /api/v1/documents/{id}/status.
func (c *SubledgerDocController) UpdateDocumentStatus(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "document store not configured"})
		return
	}
	docID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	req.Status = strings.TrimSpace(req.Status)
	if req.Status == models.WorkflowApprovedPosted || req.Status == models.WorkflowPendingAdmin || req.Status == models.WorkflowPendingSupervisor || req.Status == models.WorkflowNeedsRevision || req.Status == models.WorkflowRejected {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "status workflow harus diubah melalui endpoint workflow resmi"})
		return
	}
	if docID == "" || !isValidDocStatus(req.Status) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid document id and status are required"})
		return
	}
	existing, err := c.store.GetDocumentByID(r.Context(), ac.CompanyID, docID)
	if err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if !docScopeAllowed(ac, existing.DocType) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "insufficient scope permissions for doc_type"})
		return
	}
	if !isValidDocStatusTransition(existing.Status, req.Status) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid document status transition"})
		return
	}
	if err := c.store.UpdateDocumentStatus(r.Context(), ac.CompanyID, docID, req.Status); err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "document.status_update",
			EntityType: "document",
			EntityID:   docID,
			Metadata:   map[string]any{"status": req.Status},
		})
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    map[string]string{"id": docID, "status": req.Status},
	})
}

// ListAttachments handles GET /api/v1/attachments.
func (c *SubledgerDocController) ListAttachments(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "document store not configured"})
		return
	}
	q := r.URL.Query()
	items, err := c.store.ListAttachments(r.Context(), ac.CompanyID, strings.TrimSpace(q.Get("entity_type")), strings.TrimSpace(q.Get("entity_id")))
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateAttachment handles POST /api/v1/attachments.
func (c *SubledgerDocController) CreateAttachment(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "document store not configured"})
		return
	}
	var a models.Attachment
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	a.EntityType = strings.TrimSpace(a.EntityType)
	a.EntityID = strings.TrimSpace(a.EntityID)
	a.FileName = strings.TrimSpace(a.FileName)
	a.StoragePath = strings.TrimSpace(a.StoragePath)
	a.SHA256Hash = strings.TrimSpace(a.SHA256Hash)
	if a.EntityType == "" || a.EntityID == "" || a.FileName == "" || a.StoragePath == "" || !utils.IsValidSHA256(a.SHA256Hash) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "entity_type, entity_id, file_name, storage_path, and valid sha256_hash are required"})
		return
	}
	a.ContentType = strings.TrimSpace(a.ContentType)
	if a.ContentType == "" {
		a.ContentType = "application/octet-stream"
	}
	a.CompanyID = ac.CompanyID
	a.UploadedByCode = ac.UserCode
	if err := c.store.CreateAttachment(r.Context(), &a); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "attachment.create",
			EntityType: a.EntityType,
			EntityID:   a.EntityID,
			Metadata:   map[string]any{"attachment_id": a.ID, "file_name": a.FileName, "sha256_hash": a.SHA256Hash},
		})
	}
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: a})
}
