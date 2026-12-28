package controllers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/services"
)

// AuditLogger abstracts append-only audit_logs recording.
type AuditLogger interface {
	Record(ctx context.Context, entry repositories.AuditLogEntry) error
}

// JournalController exposes double-entry journal, dual-approval, and reversal endpoints.
type JournalController struct {
	svc      *services.JournalService
	notif    NotificationCreator
	auditLog AuditLogger
}

// NewJournalController constructs a JournalController.
func NewJournalController(svc *services.JournalService) *JournalController {
	return &JournalController{svc: svc}
}

// SetNotifier attaches an optional in-app notification creator.
func (c *JournalController) SetNotifier(n NotificationCreator) {
	c.notif = n
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *JournalController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

func (c *JournalController) logMutation(ctx context.Context, ac *models.AuthContext, action, entityID string, meta map[string]any) {
	if c.auditLog == nil || ac == nil {
		return
	}
	_ = c.auditLog.Record(ctx, repositories.AuditLogEntry{
		CompanyID:  ac.CompanyID,
		ActorCode:  ac.UserCode,
		Action:     action,
		EntityType: "journal_entry",
		EntityID:   entityID,
		Metadata:   meta,
	})
}

type approvalDecisionRequest struct {
	Decision   models.ApprovalDecision `json:"decision"`
	Reason     string                  `json:"reason"`
	ReviewNote string                  `json:"review_note"`
}

type reverseJournalRequest struct {
	ReversalNumber string `json:"reversal_number"`
}

// List handles GET /api/v1/journals.
func (c *JournalController) List(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.svc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "journal service not configured"})
		return
	}
	entries, err := c.svc.List(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: entries})
}

// GetByID handles GET /api/v1/journals/{id}.
func (c *JournalController) GetByID(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.svc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "journal service not configured"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	entry, err := c.svc.GetByID(r.Context(), ac.CompanyID, id)
	if err != nil {
		writeMappedError(w, err, http.StatusNotFound)
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: entry})
}

// UpdateDraft handles PUT /api/v1/journals/{id} for revising draft/rejected journals.
func (c *JournalController) UpdateDraft(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.svc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "journal service not configured"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var entry models.JournalEntry
	if err := json.NewDecoder(r.Body).Decode(&entry); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	entry.ID = id
	entry.CompanyID = ac.CompanyID

	updated, err := c.svc.UpdateDraft(r.Context(), &entry, ac.Role, ac.UserCode)
	if err != nil {
		if strings.Contains(err.Error(), "forbidden:") {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.logMutation(r.Context(), ac, "journal.update_draft", id, map[string]any{
		"journal_number": updated.JournalNumber,
		"period_id":      updated.PeriodID,
		"status":         updated.Status,
	})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: updated})
}

// DeleteDraft handles DELETE /api/v1/journals/{id}.
func (c *JournalController) DeleteDraft(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.svc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "journal service not configured"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := c.svc.DeleteDraft(r.Context(), ac.CompanyID, id, ac.Role, ac.UserCode); err != nil {
		if strings.Contains(err.Error(), "forbidden:") {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.logMutation(r.Context(), ac, "journal.delete", id, map[string]any{
		"role": ac.Role,
	})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    map[string]string{"id": id, "status": "deleted"},
	})
}

// CreateDraft handles POST /api/v1/journals.
func (c *JournalController) CreateDraft(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.svc == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "journal service not configured"})
		return
	}

	var entry models.JournalEntry
	if err := json.NewDecoder(r.Body).Decode(&entry); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	entry.CompanyID = ac.CompanyID
	entry.CreatedByCode = ac.UserCode

	if err := c.svc.CreateDraft(r.Context(), &entry); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.logMutation(r.Context(), ac, "journal.create_draft", entry.ID, map[string]any{
		"journal_number": entry.JournalNumber,
		"period_id":      entry.PeriodID,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: entry})
}

// Submit handles POST /api/v1/journals/{id}/submit.
func (c *JournalController) Submit(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	entry, err := c.svc.SubmitWithActor(r.Context(), ac.CompanyID, id, ac.Role, ac.UserCode)
	if err != nil {
		if strings.Contains(err.Error(), "forbidden:") {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.logMutation(r.Context(), ac, "journal.submit", id, map[string]any{"status": entry.Status})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: entry})
}

// Approve handles POST /api/v1/journals/{id}/approve (admin or supervisor).
func (c *JournalController) Approve(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))

	var req approvalDecisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	note := strings.TrimSpace(req.Reason)
	if note == "" {
		note = strings.TrimSpace(req.ReviewNote)
	}

	newStatus, err := c.svc.DecideApproval(r.Context(), ac.CompanyID, id, ac.Role, ac.UserCode, req.Decision, note)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "forbidden:") {
			code = http.StatusForbidden
		} else if strings.Contains(err.Error(), "gatekeeper:") {
			code = http.StatusConflict
		}
		models.WriteJSON(w, code, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if newStatus == models.JournalPendingAdminApproval && c.notif != nil {
		_ = c.notif.CreateNotification(r.Context(), models.AppNotification{
			ID:            uuid.NewString(),
			CompanyID:     ac.CompanyID,
			RecipientRole: models.RoleAdmin,
			Type:          "journal_pending_admin",
			Title:         "Jurnal Menunggu ACC Final Admin",
			Message:       fmt.Sprintf("Jurnal %s telah di-ACC Supervisor %s dan masuk antrean ACC Admin.", id, ac.UserCode),
			TargetTab:     "journals",
			RefID:         id,
			IsRead:        false,
			CreatedAt:     time.Now().UTC(),
		})
	}
	c.logMutation(r.Context(), ac, "journal.approval_decision", id, map[string]any{
		"role":        ac.Role,
		"decision":    req.Decision,
		"status":      newStatus,
		"reason":      note,
		"review_note": note,
	})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"journal_id":  id,
			"status":      newStatus,
			"reviewed_by": ac.UserCode,
			"review_note": note,
		},
	})
}

// Reverse handles POST /api/v1/journals/{id}/reverse (admin only).
func (c *JournalController) Reverse(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))

	var req reverseJournalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.ReversalNumber) == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "reversal_number is required"})
		return
	}

	rev, err := c.svc.BuildReversal(r.Context(), ac.CompanyID, id, ac.UserCode, req.ReversalNumber)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.logMutation(r.Context(), ac, "journal.reverse", id, map[string]any{
		"reversal_id":     rev.ID,
		"reversal_number": req.ReversalNumber,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: rev})
}
