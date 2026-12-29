package controllers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/utils"
)

type fakeFinancialReportStore struct {
	report *models.FinancialReport
	err    error
	lastAC models.AuthContext
	lastID string
	lastMd models.OperatingMode
}

func (f *fakeFinancialReportStore) GetFinancialReport(_ context.Context, ac models.AuthContext, periodID string, mode models.OperatingMode) (*models.FinancialReport, error) {
	f.lastAC = ac
	f.lastID = periodID
	f.lastMd = mode
	if f.err != nil {
		return nil, f.err
	}
	if f.report != nil {
		cp := *f.report
		cp.Mode = mode
		cp.RoleScope = string(ac.Role)
		cp.CanExport = ac.Role != models.RoleStaff
		if ac.Role == models.RoleStaff {
			cp.ReviewQueue.Scope = "own"
		} else {
			cp.ReviewQueue.Scope = "company"
		}
		return &cp, nil
	}
	return &models.FinancialReport{
		CompanyID:   ac.CompanyID,
		Mode:        mode,
		PeriodFound: false,
		HasData:     false,
		Message:     "Belum ada periode fiskal untuk perusahaan ini.",
		RoleScope:   string(ac.Role),
		CanExport:   ac.Role != models.RoleStaff,
		Currency:    "IDR",
		GeneratedAt: time.Now().UTC(),
	}, nil
}

func withAuth(req *http.Request, ac models.AuthContext) *http.Request {
	return req.WithContext(middleware.WithAuthContext(req.Context(), &ac))
}

func TestGetFinancialReport_Unauthorized(t *testing.T) {
	ctrl := NewFinancialReportController(&fakeFinancialReportStore{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial", nil)
	rec := httptest.NewRecorder()

	ctrl.GetFinancialReport(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

func TestGetFinancialReport_InvalidMode(t *testing.T) {
	ctrl := NewFinancialReportController(&fakeFinancialReportStore{})
	req := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial?mode=invalid", nil), models.AuthContext{
		CompanyID: "comp-1",
		Role:      models.RoleAdmin,
		Status:    models.MemberStatusActive,
	})
	rec := httptest.NewRecorder()

	ctrl.GetFinancialReport(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

func TestGetFinancialReport_HandlesSqlErrNoRowsSafely(t *testing.T) {
	store := &fakeFinancialReportStore{err: sql.ErrNoRows}
	ctrl := NewFinancialReportController(store)
	req := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial?period_id=p-empty&mode=growth", nil), models.AuthContext{
		CompanyID: "comp-1",
		Role:      models.RoleAdmin,
		Status:    models.MemberStatusActive,
	})
	rec := httptest.NewRecorder()

	ctrl.GetFinancialReport(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on sql.ErrNoRows, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Success bool                   `json:"success"`
		Data    models.FinancialReport `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Success || resp.Data.PeriodFound || resp.Data.HasData {
		t.Fatalf("unexpected empty report payload: %+v", resp)
	}
}

func TestGetFinancialReport_StaffScopedAndNoExport(t *testing.T) {
	store := &fakeFinancialReportStore{
		report: &models.FinancialReport{
			CompanyID:   "comp-1",
			PeriodFound: true,
			HasData:     true,
			Currency:    "IDR",
			Period:      &models.ReportPeriodInfo{ID: "p-1", Name: "Q1 2026", Status: "open"},
			Summary: models.FinancialReportSummary{
				Revenue:        utils.Money(5000000),
				NetIncome:      utils.Money(2000000),
				PostedJournals: 3,
			},
			ReviewQueue: models.ReportReviewQueue{
				ApprovedPosted: 3,
				Draft:          1,
			},
		},
	}
	ctrl := NewFinancialReportController(store)
	req := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial?period_id=p-1&mode=enterprise", nil), models.AuthContext{
		CompanyID: "comp-1",
		UserCode:  "STAFF01",
		Role:      models.RoleStaff,
		Status:    models.MemberStatusActive,
	})
	rec := httptest.NewRecorder()

	ctrl.GetFinancialReport(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Success bool                   `json:"success"`
		Data    models.FinancialReport `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Data.CanExport {
		t.Fatalf("expected staff can_export=false")
	}
	if resp.Data.ReviewQueue.Scope != "own" {
		t.Fatalf("expected staff review queue scope=own, got %q", resp.Data.ReviewQueue.Scope)
	}
	if resp.Data.Mode != models.ModeEnterprise {
		t.Fatalf("expected mode=enterprise, got %q", resp.Data.Mode)
	}
}

func TestExportFinancialReport_RBAC(t *testing.T) {
	store := &fakeFinancialReportStore{
		report: &models.FinancialReport{
			CompanyID:   "comp-1",
			PeriodFound: true,
			HasData:     true,
			Currency:    "IDR",
			Period:      &models.ReportPeriodInfo{ID: "p-1", Name: "Q1 2026", Status: "open"},
			Summary: models.FinancialReportSummary{
				Revenue:        utils.Money(10000000),
				TotalExpense:   utils.Money(4000000),
				NetIncome:      utils.Money(6000000),
				TotalAssets:    utils.Money(25000000),
				TotalEquity:    utils.Money(25000000),
				EndingCash:     utils.Money(8000000),
				PostedJournals: 5,
			},
			BalanceSheet: models.ReportBalanceSheet{Balanced: true},
		},
	}
	ctrl := NewFinancialReportController(store)

	// Staff must be forbidden from export.
	staffReq := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial/export?period_id=p-1&format=csv", nil), models.AuthContext{
		CompanyID: "comp-1",
		Role:      models.RoleStaff,
		Status:    models.MemberStatusActive,
	})
	staffRec := httptest.NewRecorder()
	ctrl.ExportFinancialReport(staffRec, staffReq)
	if staffRec.Code != http.StatusForbidden {
		t.Fatalf("expected staff export 403, got %d", staffRec.Code)
	}

	// Admin, Supervisor, Executive can export CSV.
	for _, role := range []models.Role{models.RoleAdmin, models.RoleSupervisor, models.RoleExecutive} {
		req := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial/export?period_id=p-1&mode=enterprise&format=csv", nil), models.AuthContext{
			CompanyID: "comp-1",
			Role:      role,
			Status:    models.MemberStatusActive,
		})
		rec := httptest.NewRecorder()
		ctrl.ExportFinancialReport(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected %s export 200, got %d: %s", role, rec.Code, rec.Body.String())
		}
		ct := rec.Header().Get("Content-Type")
		if !strings.Contains(ct, "text/csv") {
			t.Fatalf("expected text/csv content type, got %q", ct)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Q1 2026") || !strings.Contains(body, "100000.00") {
			t.Fatalf("expected CSV to include period and formatted revenue, got:\n%s", body)
		}
	}
}

func TestGetFinancialReport_StoreError(t *testing.T) {
	store := &fakeFinancialReportStore{err: errors.New("boom")}
	ctrl := NewFinancialReportController(store)
	req := withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/reports/financial", nil), models.AuthContext{
		CompanyID: "comp-1",
		Role:      models.RoleAdmin,
		Status:    models.MemberStatusActive,
	})
	rec := httptest.NewRecorder()

	ctrl.GetFinancialReport(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
}
