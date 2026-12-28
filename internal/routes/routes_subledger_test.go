package routes

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/config"
	"backend/internal/controllers"
	"backend/internal/models"
)

type staticVerifier struct {
	ac *models.AuthContext
}

func (v staticVerifier) VerifyAndResolve(_ context.Context, _ string) (*models.AuthContext, error) {
	return v.ac, nil
}

func TestSubledgerRoutesRBACAndScopes(t *testing.T) {
	cfg := &config.Config{AppEnv: "test", AIRulesVersion: "v1.0.0"}
	masterCtrl := controllers.NewSubledgerMasterController(nil)
	docCtrl := controllers.NewSubledgerDocController(nil)
	treasuryCtrl := controllers.NewSubledgerTreasuryController(nil)
	assetCtrl := controllers.NewSubledgerAssetController(nil)

	cases := []struct {
		name       string
		ac         *models.AuthContext
		method     string
		path       string
		wantStatus int
	}{
		{
			name:       "sales staff allowed past guard to create party (503 nil store)",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive},
			method:     http.MethodPost,
			path:       "/api/v1/parties",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "treasury staff blocked from creating party",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			method:     http.MethodPost,
			path:       "/api/v1/parties",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "sales staff blocked from treasury payments",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeSales}, Status: models.MemberStatusActive},
			method:     http.MethodGet,
			path:       "/api/v1/payments",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "treasury staff allowed past guard to payments (503 nil store)",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			method:     http.MethodGet,
			path:       "/api/v1/payments",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "supervisor allowed read-only on payments (503 nil store)",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleSupervisor, Status: models.MemberStatusActive},
			method:     http.MethodGet,
			path:       "/api/v1/payments",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "supervisor allowed past guard to create payment (503 nil store)",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleSupervisor, Status: models.MemberStatusActive},
			method:     http.MethodPost,
			path:       "/api/v1/payments",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "treasury staff blocked from fixed assets",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeTreasury}, Status: models.MemberStatusActive},
			method:     http.MethodGet,
			path:       "/api/v1/fixed-assets",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "assets staff allowed past guard to fixed assets (503 nil store)",
			ac:         &models.AuthContext{CompanyID: "c1", Role: models.RoleStaff, Scopes: []models.Scope{models.ScopeAssets}, Status: models.MemberStatusActive},
			method:     http.MethodPost,
			path:       "/api/v1/fixed-assets",
			wantStatus: http.StatusServiceUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := NewRouter(Dependencies{
				Config:                      cfg,
				Verifier:                    staticVerifier{ac: tc.ac},
				SubledgerMasterController:   masterCtrl,
				SubledgerDocController:      docCtrl,
				SubledgerTreasuryController: treasuryCtrl,
				SubledgerAssetController:    assetCtrl,
			})
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
			req.Header.Set("Authorization", "Bearer dummy")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s %s got %d, want %d: %s", tc.method, tc.path, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}
