package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/middleware"
	"backend/internal/models"
)

type stubWorkspaceOpsStore struct {
	users        map[string]models.UserProfile
	members      map[string]models.CompanyMember
	nameRequests map[string]models.NameChangeRequest
	tasks        map[string]models.TaskItem
	notifs       map[string]models.AppNotification
}

func newStubWorkspaceOpsStore() *stubWorkspaceOpsStore {
	return &stubWorkspaceOpsStore{
		users:        make(map[string]models.UserProfile),
		members:      make(map[string]models.CompanyMember),
		nameRequests: make(map[string]models.NameChangeRequest),
		tasks:        make(map[string]models.TaskItem),
		notifs:       make(map[string]models.AppNotification),
	}
}

func (s *stubWorkspaceOpsStore) GetUserByUID(_ context.Context, uid string) (*models.UserProfile, error) {
	u, ok := s.users[uid]
	if !ok {
		return nil, nil
	}
	return &u, nil
}

func (s *stubWorkspaceOpsStore) GetMemberByCompanyEmail(_ context.Context, companyID, email string) (*models.CompanyMember, error) {
	for _, m := range s.members {
		if m.CompanyID == companyID && m.Email == email {
			cp := m
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("not found")
}

func (s *stubWorkspaceOpsStore) UpdateUserDisplayName(_ context.Context, uid, _, displayName string) error {
	u := s.users[uid]
	u.UID = uid
	u.DisplayName = displayName
	s.users[uid] = u
	return nil
}

func (s *stubWorkspaceOpsStore) UserDisplayNameExistsExcludingUID(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}

func (s *stubWorkspaceOpsStore) CreateNameChangeRequest(_ context.Context, req models.NameChangeRequest) error {
	s.nameRequests[req.ID] = req
	return nil
}

func (s *stubWorkspaceOpsStore) GetNameChangeRequest(_ context.Context, id string) (*models.NameChangeRequest, error) {
	r, ok := s.nameRequests[id]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	return &r, nil
}

func (s *stubWorkspaceOpsStore) ListNameChangeRequests(_ context.Context, companyID, statusFilter string) ([]models.NameChangeRequest, error) {
	var out []models.NameChangeRequest
	for _, r := range s.nameRequests {
		if r.CompanyID == companyID && (statusFilter == "" || string(r.Status) == statusFilter) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *stubWorkspaceOpsStore) GetLatestUserNameChangeRequest(_ context.Context, companyID, uid string) (*models.NameChangeRequest, error) {
	var latest *models.NameChangeRequest
	for _, r := range s.nameRequests {
		if r.CompanyID == companyID && r.FirebaseUID == uid {
			cp := r
			latest = &cp
		}
	}
	return latest, nil
}

func (s *stubWorkspaceOpsStore) SaveTask(_ context.Context, t models.TaskItem) error {
	s.tasks[t.ID] = t
	return nil
}

func (s *stubWorkspaceOpsStore) GetTask(_ context.Context, id string) (*models.TaskItem, error) {
	t, ok := s.tasks[id]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	return &t, nil
}

func (s *stubWorkspaceOpsStore) ListTasks(_ context.Context, companyID string) ([]models.TaskItem, error) {
	var out []models.TaskItem
	for _, t := range s.tasks {
		if t.CompanyID == companyID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *stubWorkspaceOpsStore) CreateNotification(_ context.Context, n models.AppNotification) error {
	s.notifs[n.ID] = n
	return nil
}

func (s *stubWorkspaceOpsStore) ListNotificationsForUser(_ context.Context, companyID, uid string, role models.Role) ([]models.AppNotification, error) {
	var out []models.AppNotification
	for _, n := range s.notifs {
		if n.CompanyID == companyID && (n.RecipientUID == uid || (n.RecipientUID == "" && n.RecipientRole == role)) {
			out = append(out, n)
		}
	}
	return out, nil
}

func (s *stubWorkspaceOpsStore) MarkNotificationRead(_ context.Context, _ string, id string) error {
	n := s.notifs[id]
	n.IsRead = true
	s.notifs[id] = n
	return nil
}

func (s *stubWorkspaceOpsStore) MarkAllNotificationsRead(_ context.Context, _ string, _ string, _ models.Role) error {
	for id, n := range s.notifs {
		n.IsRead = true
		s.notifs[id] = n
	}
	return nil
}

func TestNameChangeAndTaskWorkflowWithNotifications(t *testing.T) {
	store := newStubWorkspaceOpsStore()
	store.users["staff-1"] = models.UserProfile{UID: "staff-1", Email: "staff@aruna.org", DisplayName: "Budi Lama"}
	ctrl := NewWorkspaceOpsController(store)

	adminCtx := &models.AuthContext{FirebaseUID: "adm-1", Email: "admin@aruna.org", CompanyID: "comp-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}
	staffCtx := &models.AuthContext{FirebaseUID: "staff-1", Email: "staff@aruna.org", CompanyID: "comp-1", Role: models.RoleStaff, Status: models.MemberStatusActive}

	// 1. Staff requests name change -> creates pending request & notifies Admin
	reqBody := bytes.NewBufferString(`{"requested_name":"Budi Baru"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/profile/name-request", reqBody)
	req = req.WithContext(middleware.WithAuthContext(req.Context(), staffCtx))
	rec := httptest.NewRecorder()
	ctrl.RequestNameChange(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var reqResp struct {
		Data models.NameChangeRequest `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reqResp)

	// 2. Admin rejects name change -> user still has old name & gets notification
	revReq := httptest.NewRequest(http.MethodPost, "/api/v1/members/name-requests/"+reqResp.Data.ID+"/review", bytes.NewBufferString(`{"action":"reject"}`))
	revReq.SetPathValue("id", reqResp.Data.ID)
	revReq = revReq.WithContext(middleware.WithAuthContext(revReq.Context(), adminCtx))
	revRec := httptest.NewRecorder()
	ctrl.ReviewNameChangeRequest(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reject, got %d", revRec.Code)
	}
	if store.users["staff-1"].DisplayName != "Budi Lama" {
		t.Fatalf("expected name unchanged on reject")
	}

	// 3. Admin creates task -> Staff submits -> Admin warns & approves
	taskReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks", bytes.NewBufferString(`{"title":"Rekonsiliasi Kas","assigned_role":"staff"}`))
	taskReq = taskReq.WithContext(middleware.WithAuthContext(taskReq.Context(), adminCtx))
	taskRec := httptest.NewRecorder()
	ctrl.CreateTask(taskRec, taskReq)
	if taskRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on create task, got %d", taskRec.Code)
	}
	var taskResp struct {
		Data models.TaskItem `json:"data"`
	}
	_ = json.Unmarshal(taskRec.Body.Bytes(), &taskResp)

	// Staff submits
	subReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+taskResp.Data.ID+"/submit", bytes.NewBufferString(`{"note":"Selesai"}`))
	subReq.SetPathValue("id", taskResp.Data.ID)
	subReq = subReq.WithContext(middleware.WithAuthContext(subReq.Context(), staffCtx))
	subRec := httptest.NewRecorder()
	ctrl.SubmitTask(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on submit, got %d", subRec.Code)
	}

	// Admin approves
	appReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+taskResp.Data.ID+"/review", bytes.NewBufferString(`{"status":"approved"}`))
	appReq.SetPathValue("id", taskResp.Data.ID)
	appReq = appReq.WithContext(middleware.WithAuthContext(appReq.Context(), adminCtx))
	appRec := httptest.NewRecorder()
	ctrl.ReviewTask(appRec, appReq)
	if appRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on approve, got %d", appRec.Code)
	}
	if store.tasks[taskResp.Data.ID].Status != models.TaskApproved {
		t.Fatalf("expected task approved")
	}

	// Check notifications exist for both Admin and Staff
	staffNotifs, _ := store.ListNotificationsForUser(context.Background(), "comp-1", "staff-1", models.RoleStaff)
	adminNotifs, _ := store.ListNotificationsForUser(context.Background(), "comp-1", "adm-1", models.RoleAdmin)
	if len(staffNotifs) == 0 || len(adminNotifs) == 0 {
		t.Fatalf("expected notifications for both staff (%d) and admin (%d)", len(staffNotifs), len(adminNotifs))
	}
}
