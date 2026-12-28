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
)

// SubledgerWorkflowStore abstracts approval workflow transitions & revision history persistence.
type SubledgerWorkflowStore interface {
	GetWorkflowState(ctx context.Context, companyID, entityType, entityID string) (*repositories.SubledgerWorkflowState, error)
	TransitionWorkflow(
		ctx context.Context,
		companyID, entityType, entityID, action, fromStatus, toStatus string,
		expectedVersion int,
		actorCode, actorRole, note string,
	) (int, error)
	EditEntityWithRevision(
		ctx context.Context,
		companyID, entityType, entityID string,
		expectedVersion int,
		currentStatus string,
		actorCode, actorRole, note string,
		patch map[string]any,
		beforeSnapshot map[string]any,
	) (int, map[string]any, error)
	HardDeleteEntity(ctx context.Context, companyID, entityType, entityID, currentStatus string, expectedVersion int) error
	ListRevisions(ctx context.Context, companyID, entityType, entityID string) ([]models.SubledgerRevision, error)
}

// NotificationCreator persists an in-app notification (e.g. Firestore app_notifications).
type NotificationCreator interface {
	CreateNotification(ctx context.Context, n models.AppNotification) error
}

// SubledgerWorkflowController handles multi-step approval workflow, optimistic-locked edits,
// hard-delete guards, and revision history endpoints for all 4 sub-ledger tabs.
type SubledgerWorkflowController struct {
	store    SubledgerWorkflowStore
	notif    NotificationCreator
	auditLog AuditLogger
}

// NewSubledgerWorkflowController constructs a SubledgerWorkflowController.
func NewSubledgerWorkflowController(store SubledgerWorkflowStore) *SubledgerWorkflowController {
	return &SubledgerWorkflowController{store: store}
}

// SetNotifier attaches an optional in-app notification creator.
func (c *SubledgerWorkflowController) SetNotifier(n NotificationCreator) {
	c.notif = n
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *SubledgerWorkflowController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

type workflowActionBody struct {
	Version int    `json:"version"`
	Note    string `json:"note"`
	Reason  string `json:"reason"`
}

func isStaffScopeAllowedForEntity(ac *models.AuthContext, entityType string) bool {
	if ac.Role == models.RoleAdmin || ac.Role == models.RoleSupervisor {
		return true
	}
	if ac.Role != models.RoleStaff {
		return false
	}
	switch entityType {
	case models.SubledgerEntityDocument, models.SubledgerEntityParty:
		return ac.HasScope(models.ScopeSales) || ac.HasScope(models.ScopeProcurement)
	case models.SubledgerEntityPayment:
		return ac.HasScope(models.ScopeTreasury)
	case models.SubledgerEntityFixedAsset:
		return ac.HasScope(models.ScopeAssets)
	default:
		return false
	}
}

func (c *SubledgerWorkflowController) resolveParams(w http.ResponseWriter, r *http.Request) (*models.AuthContext, string, string, bool) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return nil, "", "", false
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "workflow store not configured"})
		return nil, "", "", false
	}
	entityType, valid := models.NormalizeSubledgerEntityType(r.PathValue("entity_type"))
	if !valid {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "entity_type harus documents, payments, parties, atau fixed_assets"})
		return nil, "", "", false
	}
	if !isStaffScopeAllowedForEntity(ac, entityType) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   fmt.Sprintf("akses ditolak: scope Anda tidak memiliki izin pada tab %s", entityType),
		})
		return nil, "", "", false
	}
	entityID := strings.TrimSpace(r.PathValue("id"))
	if entityID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "id record wajib diisi"})
		return nil, "", "", false
	}
	return ac, entityType, entityID, true
}

func (c *SubledgerWorkflowController) recordAudit(ctx context.Context, ac *models.AuthContext, action, entityType, entityID string, meta map[string]any) {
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

func (c *SubledgerWorkflowController) handleTransition(
	w http.ResponseWriter,
	r *http.Request,
	action string,
	toStatus string,
	requireNote bool,
	noteErrMsg string,
	notifyAdmin bool,
) {
	ac, entityType, entityID, ok := c.resolveParams(w, r)
	if !ok {
		return
	}
	var body workflowActionBody
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	note := strings.TrimSpace(body.Note)
	if note == "" {
		note = strings.TrimSpace(body.Reason)
	}
	if requireNote && note == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: noteErrMsg})
		return
	}

	state, err := c.store.GetWorkflowState(r.Context(), ac.CompanyID, entityType, entityID)
	if err != nil {
		writeMappedError(w, err, http.StatusNotFound)
		return
	}
	fromStatus := state.WorkflowStatus
	if fromStatus == "" {
		fromStatus = models.WorkflowDraft
	}

	if err := models.ValidateWorkflowActor(ac, action, fromStatus, state.CreatedByCode, state.SubmittedByCode, state.SupervisorByCode); err != nil {
		status := http.StatusForbidden
		if strings.Contains(err.Error(), "status") || strings.Contains(err.Error(), "hanya record") || strings.Contains(err.Error(), "data harus") || strings.Contains(err.Error(), "loncatan") || strings.Contains(err.Error(), "penolakan") {
			status = http.StatusConflict
		}
		models.WriteJSON(w, status, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if !models.CanTransitionWorkflow(fromStatus, toStatus) {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{
			Success: false,
			Error:   fmt.Sprintf("transisi status tidak valid dari %s ke %s", fromStatus, toStatus),
		})
		return
	}

	newVersion, err := c.store.TransitionWorkflow(
		r.Context(), ac.CompanyID, entityType, entityID, action, fromStatus, toStatus,
		body.Version, ac.UserCode, string(ac.Role), note,
	)
	if err != nil {
		writeMappedError(w, err, http.StatusConflict)
		return
	}

	if notifyAdmin && c.notif != nil {
		_ = c.notif.CreateNotification(r.Context(), models.AppNotification{
			ID:            uuid.NewString(),
			CompanyID:     ac.CompanyID,
			RecipientRole: models.RoleAdmin,
			Type:          "subledger_pending_admin",
			Title:         "Pengajuan Sub-Ledger Menunggu ACC Admin",
			Message:       fmt.Sprintf("%s (%s) diajukan oleh Supervisor %s untuk ACC akhir.", state.Label, entityType, ac.UserCode),
			TargetTab:     "subledger",
			RefID:         entityID,
			IsRead:        false,
			CreatedAt:     time.Now().UTC(),
		})
	}

	c.recordAudit(r.Context(), ac, "subledger."+action, entityType, entityID, map[string]any{
		"from_status": fromStatus,
		"to_status":   toStatus,
		"version":     newVersion,
		"note":        note,
	})

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"id":              entityID,
			"entity_type":     entityType,
			"workflow_status": toStatus,
			"version":         newVersion,
			"review_note":     note,
		},
	})
}

// SubmitToSupervisor handles POST /api/v1/subledger/{entity_type}/{id}/submit-to-supervisor.
func (c *SubledgerWorkflowController) SubmitToSupervisor(w http.ResponseWriter, r *http.Request) {
	c.handleTransition(w, r, models.RevActionSubmitToSupervisor, models.WorkflowPendingSupervisor, false, "", false)
}

// RequestRevision handles POST /api/v1/subledger/{entity_type}/{id}/request-revision.
func (c *SubledgerWorkflowController) RequestRevision(w http.ResponseWriter, r *http.Request) {
	c.handleTransition(w, r, models.RevActionRequestRevision, models.WorkflowNeedsRevision, true, "catatan revisi wajib diisi", false)
}

// SubmitToAdmin handles POST /api/v1/subledger/{entity_type}/{id}/submit-to-admin.
func (c *SubledgerWorkflowController) SubmitToAdmin(w http.ResponseWriter, r *http.Request) {
	c.handleTransition(w, r, models.RevActionSubmitToAdmin, models.WorkflowPendingAdmin, false, "", true)
}

// ApproveAndPost handles POST /api/v1/subledger/{entity_type}/{id}/approve.
func (c *SubledgerWorkflowController) ApproveAndPost(w http.ResponseWriter, r *http.Request) {
	c.handleTransition(w, r, models.RevActionApprovePost, models.WorkflowApprovedPosted, false, "", false)
}

// Reject handles POST /api/v1/subledger/{entity_type}/{id}/reject.
func (c *SubledgerWorkflowController) Reject(w http.ResponseWriter, r *http.Request) {
	c.handleTransition(w, r, models.RevActionReject, models.WorkflowRejected, true, "alasan penolakan (reject) wajib diisi", false)
}

// GetRevisions handles GET /api/v1/subledger/{entity_type}/{id}/revisions.
func (c *SubledgerWorkflowController) GetRevisions(w http.ResponseWriter, r *http.Request) {
	ac, entityType, entityID, ok := c.resolveParams(w, r)
	if !ok {
		return
	}
	revs, err := c.store.ListRevisions(r.Context(), ac.CompanyID, entityType, entityID)
	if err != nil {
		writeMappedError(w, err, http.StatusInternalServerError)
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: revs})
}

// EditRecord handles PATCH /api/v1/subledger/{entity_type}/{id} with optimistic lock & revision history.
func (c *SubledgerWorkflowController) EditRecord(w http.ResponseWriter, r *http.Request) {
	ac, entityType, entityID, ok := c.resolveParams(w, r)
	if !ok {
		return
	}
	var payload map[string]any
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	// Block direct workflow_status override via edit endpoint!
	if rawStatus, hasStatus := payload["workflow_status"]; hasStatus {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Error:   fmt.Sprintf("perubahan workflow_status langsung (%v) diblokir; gunakan endpoint workflow resmi", rawStatus),
		})
		return
	}
	expectedVersion := 0
	if rawV, ok := payload["version"].(float64); ok {
		expectedVersion = int(rawV)
	}
	note := ""
	if rawNote, ok := payload["note"].(string); ok {
		note = strings.TrimSpace(rawNote)
	}

	state, err := c.store.GetWorkflowState(r.Context(), ac.CompanyID, entityType, entityID)
	if err != nil {
		writeMappedError(w, err, http.StatusNotFound)
		return
	}
	if err := models.CanEditSubledgerRecord(ac, state.WorkflowStatus, state.CreatedByCode); err != nil {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if expectedVersion > 0 && state.Version > 0 && expectedVersion != state.Version {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{
			Success: false,
			Error:   fmt.Sprintf("konflik versi: Anda mengedit v%d tetapi versi terbaru adalah v%d. Muat ulang data terlebih dahulu.", expectedVersion, state.Version),
		})
		return
	}

	newVersion, diff, err := c.store.EditEntityWithRevision(
		r.Context(), ac.CompanyID, entityType, entityID,
		expectedVersion, state.WorkflowStatus, ac.UserCode, string(ac.Role), note,
		payload, state.Snapshot,
	)
	if err != nil {
		writeMappedError(w, err, http.StatusConflict)
		return
	}

	c.recordAudit(r.Context(), ac, "subledger.edit", entityType, entityID, map[string]any{
		"version": newVersion,
		"changes": diff,
		"note":    note,
	})

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"id":          entityID,
			"entity_type": entityType,
			"version":     newVersion,
			"changes":     diff,
		},
	})
}

// DeleteRecord handles DELETE /api/v1/subledger/{entity_type}/{id} with strict hard-delete RBAC guard.
func (c *SubledgerWorkflowController) DeleteRecord(w http.ResponseWriter, r *http.Request) {
	ac, entityType, entityID, ok := c.resolveParams(w, r)
	if !ok {
		return
	}
	state, err := c.store.GetWorkflowState(r.Context(), ac.CompanyID, entityType, entityID)
	if err != nil {
		writeMappedError(w, err, http.StatusNotFound)
		return
	}
	if err := models.CanDeleteSubledgerRecord(ac, state.WorkflowStatus, state.CreatedByCode); err != nil {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	expectedVersion := 0
	if rawV := strings.TrimSpace(r.URL.Query().Get("version")); rawV != "" {
		_, _ = fmt.Sscanf(rawV, "%d", &expectedVersion)
	}
	if err := c.store.HardDeleteEntity(r.Context(), ac.CompanyID, entityType, entityID, state.WorkflowStatus, expectedVersion); err != nil {
		writeMappedError(w, err, http.StatusConflict)
		return
	}
	c.recordAudit(r.Context(), ac, "subledger.delete", entityType, entityID, map[string]any{
		"workflow_status": state.WorkflowStatus,
		"label":           state.Label,
	})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    map[string]any{"id": entityID, "deleted": true},
	})
}
