package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
)

type stubWorkflowStore struct {
	state       *repositories.SubledgerWorkflowState
	revs        []models.SubledgerRevision
	deleted     bool
	lastEditVer int
}

func (s *stubWorkflowStore) GetWorkflowState(_ context.Context, _, _, _ string) (*repositories.SubledgerWorkflowState, error) {
	cp := *s.state
	return &cp, nil
}

func (s *stubWorkflowStore) TransitionWorkflow(
	_ context.Context,
	_, entityType, entityID, action, fromStatus, toStatus string,
	expectedVersion int,
	actorCode, actorRole, note string,
) (int, error) {
	if expectedVersion > 0 && expectedVersion != s.state.Version {
		return 0, &repositories.ValidationError{Field: "version", Message: "conflict", StatusCode: http.StatusConflict}
	}
	s.state.WorkflowStatus = toStatus
	s.state.Version++
	if action == models.RevActionSubmitToSupervisor {
		s.state.SubmittedByCode = actorCode
	}
	if action == models.RevActionSubmitToAdmin {
		s.state.SupervisorByCode = actorCode
	}
	s.revs = append(s.revs, models.SubledgerRevision{
		EntityType: entityType,
		EntityID:   entityID,
		Version:    s.state.Version,
		Action:     action,
		FromStatus: fromStatus,
		ToStatus:   toStatus,
		ActorCode:  actorCode,
		ActorRole:  actorRole,
		Note:       note,
	})
	return s.state.Version, nil
}

func (s *stubWorkflowStore) EditEntityWithRevision(
	_ context.Context,
	_, entityType, entityID string,
	expectedVersion int,
	currentStatus, actorCode, actorRole, note string,
	patch, before map[string]any,
) (int, map[string]any, error) {
	s.lastEditVer = expectedVersion
	if expectedVersion > 0 && expectedVersion != s.state.Version {
		return 0, nil, &repositories.ValidationError{Field: "version", Message: "conflict", StatusCode: http.StatusConflict}
	}
	s.state.Version++
	diff := models.BuildFieldDiff(before, patch)
	s.revs = append(s.revs, models.SubledgerRevision{
		EntityType: entityType,
		EntityID:   entityID,
		Version:    s.state.Version,
		Action:     models.RevActionEdit,
		FromStatus: currentStatus,
		ToStatus:   currentStatus,
		ActorCode:  actorCode,
		ActorRole:  actorRole,
		Note:       note,
		Changes:    diff,
	})
	return s.state.Version, diff, nil
}

func (s *stubWorkflowStore) HardDeleteEntity(_ context.Context, _, _, _, _ string, _ int) error {
	s.deleted = true
	return nil
}

func (s *stubWorkflowStore) ListRevisions(_ context.Context, _, _, _ string) ([]models.SubledgerRevision, error) {
	return s.revs, nil
}

type stubNotifier struct {
	sent []models.AppNotification
}

func (n *stubNotifier) CreateNotification(_ context.Context, item models.AppNotification) error {
	n.sent = append(n.sent, item)
	return nil
}

func wfReq(method, path, entityType, id, body string, ac *models.AuthContext) *http.Request {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.SetPathValue("entity_type", entityType)
	req.SetPathValue("id", id)
	return req.WithContext(middleware.WithAuthContext(req.Context(), ac))
}

func TestSubledgerWorkflowStateMachineRBACAndSoD(t *testing.T) {
	staff := &models.AuthContext{CompanyID: "c1", UserCode: "STF-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive}
	otherStaff := &models.AuthContext{CompanyID: "c1", UserCode: "STF-2", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive}
	sup := &models.AuthContext{CompanyID: "c1", UserCode: "SUP-1", Role: models.RoleSupervisor, Status: models.MemberStatusActive}
	admin := &models.AuthContext{CompanyID: "c1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	store := &stubWorkflowStore{
		state: &repositories.SubledgerWorkflowState{
			ID:             "11111111-1111-1111-1111-111111111111",
			CompanyID:      "c1",
			EntityType:     models.SubledgerEntityDocument,
			Label:          "INV-001",
			WorkflowStatus: models.WorkflowDraft,
			Version:        1,
			CreatedByCode:  "STF-1",
			Snapshot:       map[string]any{"doc_number": "INV-001", "total_amount": "1000.00"},
		},
	}
	notifier := &stubNotifier{}
	ctrl := NewSubledgerWorkflowController(store)
	ctrl.SetNotifier(notifier)

	// 1. Direct jump draft -> approved_posted must be blocked
	rec := httptest.NewRecorder()
	ctrl.ApproveAndPost(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":1}`, admin))
	if rec.Code != http.StatusConflict {
		t.Fatalf("direct jump draft->approved_posted got %d, want 409", rec.Code)
	}

	// 2. Direct override of workflow_status via edit endpoint must be blocked (403)
	rec = httptest.NewRecorder()
	ctrl.EditRecord(rec, wfReq(http.MethodPatch, "/x", "documents", store.state.ID, `{"workflow_status":"approved_posted"}`, sup))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("workflow_status override via edit got %d, want 403", rec.Code)
	}

	// 3. Another staff cannot submit someone else's draft
	rec = httptest.NewRecorder()
	ctrl.SubmitToSupervisor(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":1}`, otherStaff))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("other staff submit got %d, want 403", rec.Code)
	}

	// 4. Owner staff submits draft -> pending_supervisor_review
	rec = httptest.NewRecorder()
	ctrl.SubmitToSupervisor(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":1}`, staff))
	if rec.Code != http.StatusOK || store.state.WorkflowStatus != models.WorkflowPendingSupervisor {
		t.Fatalf("staff submit got %d status=%s, want 200 pending_supervisor_review", rec.Code, store.state.WorkflowStatus)
	}

	// 5. Staff cannot hard-delete submitted record
	rec = httptest.NewRecorder()
	ctrl.DeleteRecord(rec, wfReq(http.MethodDelete, "/x", "documents", store.state.ID, ``, staff))
	if rec.Code != http.StatusForbidden || store.deleted {
		t.Fatalf("staff hard-delete submitted got %d deleted=%v, want 403 false", rec.Code, store.deleted)
	}

	// 6. Supervisor requests revision without note -> 400
	rec = httptest.NewRecorder()
	ctrl.RequestRevision(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":2}`, sup))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("request-revision without note got %d, want 400", rec.Code)
	}

	// 7. Supervisor requests revision with note -> needs_revision
	rec = httptest.NewRecorder()
	ctrl.RequestRevision(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":2,"note":"Perbaiki nomor faktur"}`, sup))
	if rec.Code != http.StatusOK || store.state.WorkflowStatus != models.WorkflowNeedsRevision {
		t.Fatalf("request-revision got %d status=%s, want 200 needs_revision", rec.Code, store.state.WorkflowStatus)
	}

	// 8. Staff re-submits -> pending_supervisor_review (v4)
	rec = httptest.NewRecorder()
	ctrl.SubmitToSupervisor(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":3}`, staff))
	if rec.Code != http.StatusOK || store.state.Version != 4 {
		t.Fatalf("resubmit got %d v=%d, want 200 v4", rec.Code, store.state.Version)
	}

	// 9. Supervisor edits with stale version -> 409 conflict
	rec = httptest.NewRecorder()
	ctrl.EditRecord(rec, wfReq(http.MethodPatch, "/x", "documents", store.state.ID, `{"version":1,"total_amount":"1200.00"}`, sup))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale version edit got %d, want 409", rec.Code)
	}

	// 10. Supervisor edits with current version -> records revision diff (v5)
	rec = httptest.NewRecorder()
	ctrl.EditRecord(rec, wfReq(http.MethodPatch, "/x", "documents", store.state.ID, `{"version":4,"total_amount":"1200.00","note":"Koreksi pajak"}`, sup))
	if rec.Code != http.StatusOK || store.state.Version != 5 {
		t.Fatalf("supervisor edit got %d v=%d, want 200 v5", rec.Code, store.state.Version)
	}

	// 11. Supervisor CANNOT approve/post final (403)
	rec = httptest.NewRecorder()
	ctrl.ApproveAndPost(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":5}`, sup))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("supervisor approve got %d, want 403", rec.Code)
	}

	// 12. Supervisor submits to Admin -> pending_admin_approval + sends Admin notification
	rec = httptest.NewRecorder()
	ctrl.SubmitToAdmin(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":5,"note":"Siap ACC"}`, sup))
	if rec.Code != http.StatusOK || store.state.WorkflowStatus != models.WorkflowPendingAdmin {
		t.Fatalf("submit-to-admin got %d status=%s, want 200 pending_admin_approval", rec.Code, store.state.WorkflowStatus)
	}
	if len(notifier.sent) != 1 || notifier.sent[0].RecipientRole != models.RoleAdmin {
		t.Fatalf("expected 1 admin notification, got %+v", notifier.sent)
	}

	// 13. Admin reject without reason -> 400
	rec = httptest.NewRecorder()
	ctrl.Reject(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":6}`, admin))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reject without reason got %d, want 400", rec.Code)
	}

	// 14. Admin approves & posts (different user from creator/submitter/supervisor) -> 200
	rec = httptest.NewRecorder()
	ctrl.ApproveAndPost(rec, wfReq(http.MethodPost, "/x", "documents", store.state.ID, `{"version":6}`, admin))
	if rec.Code != http.StatusOK || store.state.WorkflowStatus != models.WorkflowApprovedPosted {
		t.Fatalf("admin approve got %d status=%s, want 200 approved_posted", rec.Code, store.state.WorkflowStatus)
	}

	// 15. Get revisions returns full audit trail
	rec = httptest.NewRecorder()
	ctrl.GetRevisions(rec, wfReq(http.MethodGet, "/x", "documents", store.state.ID, ``, admin))
	if rec.Code != http.StatusOK {
		t.Fatalf("get revisions got %d, want 200", rec.Code)
	}
	var revResp struct {
		Data []models.SubledgerRevision `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&revResp)
	if len(revResp.Data) < 5 {
		t.Fatalf("expected >=5 revision entries, got %d", len(revResp.Data))
	}
}

func TestSubledgerWorkflowSoDSelfApprovalBlocked(t *testing.T) {
	admin := &models.AuthContext{CompanyID: "c1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}
	if err := models.ValidateWorkflowActor(admin, models.RevActionApprovePost, models.WorkflowPendingAdmin, "ADM-1", "ADM-1", "SUP-1"); err == nil {
		t.Fatalf("expected self-approval error when admin is creator/submitter")
	}
	if err := models.ValidateWorkflowActor(admin, models.RevActionApprovePost, models.WorkflowPendingAdmin, "STF-1", "STF-1", "ADM-1"); err == nil {
		t.Fatalf("expected self-approval error when admin acted as supervisor")
	}
	if err := models.ValidateWorkflowActor(admin, models.RevActionApprovePost, models.WorkflowPendingAdmin, "STF-1", "STF-1", "SUP-1"); err != nil {
		t.Fatalf("expected distinct admin to approve, got %v", err)
	}
}

func TestSubledgerWorkflowStaffScopeEnforcement(t *testing.T) {
	cases := []struct {
		name       string
		ac         *models.AuthContext
		entityType string
		wantStatus int
	}{
		{
			name:       "sales staff allowed on documents",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "SLS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive},
			entityType: "documents",
			wantStatus: http.StatusOK,
		},
		{
			name:       "sales staff allowed on parties",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "SLS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive},
			entityType: "parties",
			wantStatus: http.StatusOK,
		},
		{
			name:       "sales staff forbidden on payments",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "SLS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive},
			entityType: "payments",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "sales staff forbidden on fixed_assets",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "SLS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive},
			entityType: "fixed_assets",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "procurement staff allowed on parties",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "PRC-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeProcurement}, Status: models.MemberStatusActive},
			entityType: "parties",
			wantStatus: http.StatusOK,
		},
		{
			name:       "treasury staff allowed on payments",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "TRS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			entityType: "payments",
			wantStatus: http.StatusOK,
		},
		{
			name:       "treasury staff forbidden on documents",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "TRS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			entityType: "documents",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "treasury staff forbidden on parties write",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "TRS-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			entityType: "parties",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "assets staff allowed on fixed_assets",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "AST-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeAssets}, Status: models.MemberStatusActive},
			entityType: "fixed_assets",
			wantStatus: http.StatusOK,
		},
		{
			name:       "assets staff forbidden on payments",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "AST-1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeAssets}, Status: models.MemberStatusActive},
			entityType: "payments",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "no-scope staff forbidden on documents",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "NON-1", Role: models.RoleStaff, Status: models.MemberStatusActive},
			entityType: "documents",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "supervisor allowed on all 4 tabs",
			ac:         &models.AuthContext{CompanyID: "c1", UserCode: "SUP-1", Role: models.RoleSupervisor, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			entityType: "fixed_assets",
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubWorkflowStore{
				state: &repositories.SubledgerWorkflowState{
					ID:             "22222222-2222-2222-2222-222222222222",
					CompanyID:      "c1",
					EntityType:     tc.entityType,
					Label:          "REC-1",
					WorkflowStatus: models.WorkflowDraft,
					Version:        1,
					CreatedByCode:  tc.ac.UserCode,
					Snapshot:       map[string]any{"name": "Old"},
				},
			}
			ctrl := NewSubledgerWorkflowController(store)
			rec := httptest.NewRecorder()
			ctrl.EditRecord(rec, wfReq(http.MethodPatch, "/x", tc.entityType, store.state.ID, `{"version":1,"name":"New"}`, tc.ac))
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s: got %d, want %d: %s", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}
