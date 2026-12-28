package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

type stubCompanyModeStore struct {
	modes map[string]models.OperatingMode
}

func (s *stubCompanyModeStore) LoadOperatingMode(_ context.Context, companyID string) (models.OperatingMode, bool, error) {
	m, ok := s.modes[companyID]
	return m, ok, nil
}

func (s *stubCompanyModeStore) SaveOperatingMode(_ context.Context, companyID string, mode models.OperatingMode) error {
	s.modes[companyID] = mode
	return nil
}

func TestOperatingModeSyncAcrossAdminAndStaffSessions(t *testing.T) {
	modeStore := &stubCompanyModeStore{
		modes: map[string]models.OperatingMode{
			"comp-1": models.ModeLean,
		},
	}
	svc := services.NewEnterpriseService(nil, nil, nil)
	svc.SetModeStore(modeStore)
	ctrl := NewEnterpriseController(svc)

	// Simulate Admin switching operating mode to growth in DB
	modeStore.modes["comp-1"] = models.ModeGrowth

	// Staff calls GET /api/v1/companies/comp-1/mode and MUST see "growth" (not stale "lean")
	staff := &models.AuthContext{
		CompanyID: "comp-1",
		UserCode:  "STF-001",
		Role:      models.RoleStaff,
		Scopes:    []models.Scope{models.ScopeSales},
		Status:    models.MemberStatusActive,
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/companies/comp-1/mode", nil)
	req.SetPathValue("id", "comp-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), staff))
	rec := httptest.NewRecorder()
	ctrl.GetMode(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("staff GetMode got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Data struct {
			OperatingMode string `json:"operating_mode"`
		} `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&resp)
	if resp.Data.OperatingMode != string(models.ModeGrowth) {
		t.Fatalf("staff GetMode returned %q, want %q", resp.Data.OperatingMode, models.ModeGrowth)
	}

	// Cross-company access must be forbidden (403)
	otherStaff := &models.AuthContext{CompanyID: "comp-2", UserCode: "STF-X", Role: models.RoleStaff, Status: models.MemberStatusActive}
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/companies/comp-1/mode", nil)
	req2.SetPathValue("id", "comp-1")
	req2 = req2.WithContext(middleware.WithAuthContext(req2.Context(), otherStaff))
	rec2 := httptest.NewRecorder()
	ctrl.GetMode(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("cross-company GetMode got %d, want 403", rec2.Code)
	}
}
