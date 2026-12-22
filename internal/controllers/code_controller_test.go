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
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/services"
)

type stubAuditLogger struct {
	entries []repositories.AuditLogEntry
}

func (l *stubAuditLogger) Record(_ context.Context, entry repositories.AuditLogEntry) error {
	l.entries = append(l.entries, entry)
	return nil
}

type stubMemberStore struct {
	members   map[string]models.CompanyMember
	upserted  *models.CompanyMember
	revoked   string
	userRoles map[string]string
}

func newStubMemberStore() *stubMemberStore {
	return &stubMemberStore{
		members:   make(map[string]models.CompanyMember),
		userRoles: make(map[string]string),
	}
}

func (s *stubMemberStore) UpsertMember(_ context.Context, m models.CompanyMember) error {
	cp := m
	cp.Email = strings.ToLower(strings.TrimSpace(cp.Email))
	s.upserted = &cp
	s.members[cp.CompanyID+"_"+cp.FirebaseUID] = cp
	return nil
}

func (s *stubMemberStore) RevokeMember(_ context.Context, companyID, uid string) error {
	s.revoked = uid
	if m, ok := s.members[companyID+"_"+uid]; ok {
		m.Status = models.MemberStatusRevoked
		s.members[companyID+"_"+uid] = m
	}
	return nil
}

func (s *stubMemberStore) ListMembersByCompany(_ context.Context, companyID, statusFilter string) ([]models.CompanyMember, error) {
	out := make([]models.CompanyMember, 0)
	for _, m := range s.members {
		if m.CompanyID != companyID {
			continue
		}
		if statusFilter != "" && string(m.Status) != statusFilter {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *stubMemberStore) GetMemberByCompanyEmail(_ context.Context, companyID, email string) (*models.CompanyMember, error) {
	target := strings.ToLower(strings.TrimSpace(email))
	for _, m := range s.members {
		if m.CompanyID == companyID && strings.ToLower(strings.TrimSpace(m.Email)) == target {
			cp := m
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("not found")
}

func (s *stubMemberStore) UpdateUserRole(_ context.Context, uid, role string) error {
	s.userRoles[uid] = role
	return nil
}

func (s *stubMemberStore) UpdateUserPhoto(_ context.Context, _, _ string) error {
	return nil
}

func (s *stubMemberStore) UpdateUserDisplayName(_ context.Context, _, _, _ string) error {
	return nil
}

func (s *stubMemberStore) UserDisplayNameExistsExcludingUID(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}

func TestMemberApproveAndRevokeInvalidatesCache(t *testing.T) {
	store := newStubMemberStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	cache.Set("emp-1", &models.AuthContext{FirebaseUID: "emp-1", Status: models.MemberStatusActive})

	auditLog := &stubAuditLogger{}
	ctrl := NewMemberController(store, cache)
	ctrl.SetAuditLogger(auditLog)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	// Approve by UID
	body := bytes.NewBufferString(`{"email":"emp@aruna.org","user_code":"EMP-1","role":"staff","scopes":["sales"],"broadcast_opted_in":true}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/members/emp-2/approve", body)
	req.SetPathValue("uid", "emp-2")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec := httptest.NewRecorder()

	ctrl.ApproveMember(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ApproveMember got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.upserted == nil || store.upserted.CompanyID != "comp-1" || store.upserted.Status != models.MemberStatusActive {
		t.Fatalf("unexpected upserted member: %+v", store.upserted)
	}

	// Seed pending member, list, approve by email (no UID), revoke by email
	store.members["comp-1_emp-pending"] = models.CompanyMember{
		CompanyID:   "comp-1",
		FirebaseUID: "emp-pending",
		DisplayName: "Budi Pending",
		Email:       "budi@aruna.org",
		Role:        models.RoleStaff,
		Status:      models.MemberStatusPending,
	}
	cache.Set("emp-pending", &models.AuthContext{FirebaseUID: "emp-pending", Status: models.MemberStatusPending})

	req = httptest.NewRequest(http.MethodGet, "/api/v1/members?status=pending", nil)
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec = httptest.NewRecorder()
	ctrl.ListMembers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ListMembers got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Data []models.CompanyMember `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listResp.Data) != 1 || listResp.Data[0].Email != "budi@aruna.org" {
		t.Fatalf("unexpected pending list: %+v", listResp.Data)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/approve-by-email", bytes.NewBufferString(`{"email":"BUDI@aruna.org","role":"staff","scopes":["treasury"],"broadcast_opted_in":true}`))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec = httptest.NewRecorder()
	ctrl.ApproveMemberByEmail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ApproveMemberByEmail got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.members["comp-1_emp-pending"].Status != models.MemberStatusActive {
		t.Errorf("expected budi active, got %+v", store.members["comp-1_emp-pending"])
	}
	if store.userRoles["emp-pending"] != "user" {
		t.Errorf("expected user role synced as 'user', got %q", store.userRoles["emp-pending"])
	}

	// Revoke by email must invalidate cache
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/members/by-email?email=budi@aruna.org", nil)
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec = httptest.NewRecorder()
	ctrl.RevokeMemberByEmail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RevokeMemberByEmail got %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Revoke by UID must invalidate cache immediately
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/members/emp-1", nil)
	req.SetPathValue("uid", "emp-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec = httptest.NewRecorder()

	ctrl.RevokeMember(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RevokeMember got %d, want 200", rec.Code)
	}
	if store.revoked != "emp-1" {
		t.Errorf("expected emp-1 revoked, got %q", store.revoked)
	}
	if _, ok := cache.Get("emp-1"); ok {
		t.Error("expected emp-1 to be evicted from MemberCache immediately on revoke")
	}
	if len(auditLog.entries) != 4 {
		t.Fatalf("expected 4 audit_log entries, got %d", len(auditLog.entries))
	}
}

func TestCodeControllerRotateManual(t *testing.T) {
	rotSvc := services.NewCodeRotationService("test-pepper", 7, nil, nil)
	auditLog := &stubAuditLogger{}
	ctrl := NewCodeController(rotSvc)
	ctrl.SetAuditLogger(auditLog)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/codes/rotate-manual", bytes.NewBufferString(`{"company_name":"PT Aruna","recipients":["a@aruna.org"]}`))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec := httptest.NewRecorder()

	ctrl.RotateManual(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RotateManual got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "code.rotate_manual" {
		t.Fatalf("expected 1 code.rotate_manual audit log, got %+v", auditLog.entries)
	}
}
