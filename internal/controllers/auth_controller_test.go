package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

type stubRawVerifier struct {
	id  *services.VerifiedIdentity
	err error
}

func (s stubRawVerifier) VerifyIDToken(_ context.Context, _ string) (*services.VerifiedIdentity, error) {
	return s.id, s.err
}

type memOnboardingStore struct {
	companies map[string]models.CompanyProfile
	members   map[string]models.CompanyMember
}

func newMemOnboardingStore() *memOnboardingStore {
	return &memOnboardingStore{
		companies: make(map[string]models.CompanyProfile),
		members:   make(map[string]models.CompanyMember),
	}
}

func (s *memOnboardingStore) SaveCompany(_ context.Context, c models.CompanyProfile) error {
	s.companies[c.ID] = c
	return nil
}

func (s *memOnboardingStore) GetCompany(_ context.Context, id string) (*models.CompanyProfile, error) {
	c, ok := s.companies[id]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	return &c, nil
}

func (s *memOnboardingStore) UpsertMember(_ context.Context, m models.CompanyMember) error {
	s.members[m.CompanyID+"_"+m.FirebaseUID] = m
	return nil
}

func TestAuthBootstrapAndJoin(t *testing.T) {
	store := newMemOnboardingStore()
	cache := middleware.NewMemberCache(1 * time.Minute)
	adminID := &services.VerifiedIdentity{UID: "uid-admin", Email: "admin@aruna.org"}
	ctrl := NewAuthController(stubRawVerifier{id: adminID}, store, cache, "pepper-secret", 7)

	// Bootstrap company + admin
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bootstrap", bytes.NewBufferString(`{"company_name":"PT Aruna"}`))
	req.Header.Set("Authorization", "Bearer valid-token")
	rec := httptest.NewRecorder()
	ctrl.Bootstrap(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("Bootstrap got %d, want 201: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Company     models.CompanyProfile `json:"company"`
			Member      models.CompanyMember  `json:"member"`
			InitialCode string                `json:"initial_code"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode bootstrap response: %v", err)
	}
	if resp.Data.Member.Role != models.RoleAdmin || resp.Data.Member.Status != models.MemberStatusActive {
		t.Fatalf("expected active admin, got %+v", resp.Data.Member)
	}

	// Join with wrong code -> 403
	staffCtrl := NewAuthController(stubRawVerifier{id: &services.VerifiedIdentity{UID: "uid-staff", Email: "staff@aruna.org"}}, store, cache, "pepper-secret", 7)
	badBody := fmt.Sprintf(`{"company_id":%q,"access_code":"WRONG"}`, resp.Data.Company.ID)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/join", bytes.NewBufferString(badBody))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.Join(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("wrong code: got %d, want 403", rec.Code)
	}

	// Join with valid initial code -> 202 pending
	goodBody := fmt.Sprintf(`{"company_id":%q,"access_code":%q}`, resp.Data.Company.ID, resp.Data.InitialCode)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/members/join", bytes.NewBufferString(goodBody))
	req.Header.Set("Authorization", "Bearer staff-token")
	rec = httptest.NewRecorder()
	staffCtrl.Join(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid join: got %d, want 202: %s", rec.Code, rec.Body.String())
	}

	joined := store.members[resp.Data.Company.ID+"_uid-staff"]
	if joined.Status != models.MemberStatusPending || joined.Role != models.RoleStaff {
		t.Errorf("expected pending staff member, got %+v", joined)
	}
}
