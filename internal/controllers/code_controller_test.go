package controllers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

type stubMemberStore struct {
	upserted *models.CompanyMember
	revoked  string
}

func (s *stubMemberStore) UpsertMember(_ context.Context, m models.CompanyMember) error {
	cp := m
	s.upserted = &cp
	return nil
}

func (s *stubMemberStore) RevokeMember(_ context.Context, _, uid string) error {
	s.revoked = uid
	return nil
}

func TestMemberApproveAndRevokeInvalidatesCache(t *testing.T) {
	store := &stubMemberStore{}
	cache := middleware.NewMemberCache(1 * time.Minute)
	cache.Set("emp-1", &models.AuthContext{FirebaseUID: "emp-1", Status: models.MemberStatusActive})

	ctrl := NewMemberController(store, cache)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	// Approve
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

	// Revoke must invalidate cache immediately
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
}

func TestCodeControllerRotateManual(t *testing.T) {
	rotSvc := services.NewCodeRotationService("test-pepper", 7, nil, nil)
	ctrl := NewCodeController(rotSvc)
	admin := &models.AuthContext{CompanyID: "comp-1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/codes/rotate-manual", bytes.NewBufferString(`{"company_name":"PT Aruna","recipients":["a@aruna.org"]}`))
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec := httptest.NewRecorder()

	ctrl.RotateManual(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RotateManual got %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
