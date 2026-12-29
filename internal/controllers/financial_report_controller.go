package controllers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
)

// FinancialReportStore defines the repository contract for tenant-scoped financial reports.
type FinancialReportStore interface {
	GetFinancialReport(ctx context.Context, ac models.AuthContext, periodID string, mode models.OperatingMode) (*models.FinancialReport, error)
}

// FinancialReportController exposes financial report and export endpoints.
type FinancialReportController struct {
	store FinancialReportStore
}

// NewFinancialReportController constructs a FinancialReportController.
func NewFinancialReportController(store FinancialReportStore) *FinancialReportController {
	return &FinancialReportController{store: store}
}

// GetFinancialReport handles GET /api/v1/reports/financial?period_id=...&mode=...
func (c *FinancialReportController) GetFinancialReport(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "financial report store not configured"})
		return
	}

	periodID := strings.TrimSpace(r.URL.Query().Get("period_id"))
	mode := parseReportMode(r.URL.Query().Get("mode"))
	if mode == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "mode tidak valid (gunakan lean, growth, atau enterprise)"})
		return
	}

	report, err := c.store.GetFinancialReport(r.Context(), *ac, periodID, mode)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			models.WriteJSON(w, http.StatusOK, models.APIResponse{
				Success: true,
				Data: &models.FinancialReport{
					CompanyID:   ac.CompanyID,
					Mode:        mode,
					PeriodFound: false,
					HasData:     false,
					Message:     "Belum ada data laporan untuk periode terpilih.",
					RoleScope:   string(ac.Role),
					CanExport:   ac.Role != models.RoleStaff,
					Currency:    "IDR",
				},
			})
			return
		}
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat laporan keuangan"})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: report})
}

// ExportFinancialReport handles GET /api/v1/reports/financial/export?period_id=...&mode=...&format=csv
func (c *FinancialReportController) ExportFinancialReport(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if ac.Role == models.RoleStaff {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "akses export laporan dibatasi untuk Supervisor, Admin/Owner, dan Executive"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "financial report store not configured"})
		return
	}

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "format export belum didukung (gunakan csv)"})
		return
	}

	periodID := strings.TrimSpace(r.URL.Query().Get("period_id"))
	mode := parseReportMode(r.URL.Query().Get("mode"))
	if mode == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "mode tidak valid (gunakan lean, growth, atau enterprise)"})
		return
	}

	report, err := c.store.GetFinancialReport(r.Context(), *ac, periodID, mode)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal mengekspor laporan keuangan"})
		return
	}

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)

	periodName := "Semua Periode"
	if report.Period != nil && strings.TrimSpace(report.Period.Name) != "" {
		periodName = report.Period.Name
	}

	_ = cw.Write([]string{"Bagian", "Kode", "Keterangan", "Nilai (IDR)"})
	_ = cw.Write([]string{"Info", "-", "Periode", periodName})
	_ = cw.Write([]string{"Info", "-", "Mode Operasi", string(report.Mode)})
	_ = cw.Write([]string{"Ringkasan", "-", "Pendapatan", report.Summary.Revenue.String()})
	_ = cw.Write([]string{"Ringkasan", "-", "Total Beban", report.Summary.TotalExpense.String()})
	_ = cw.Write([]string{"Ringkasan", "-", "Laba Bersih", report.Summary.NetIncome.String()})
	_ = cw.Write([]string{"Ringkasan", "-", "Total Aset", report.Summary.TotalAssets.String()})
	_ = cw.Write([]string{"Ringkasan", "-", "Total Liabilitas", report.Summary.TotalLiabilities.String()})
	_ = cw.Write([]string{"Ringkasan", "-", "Total Ekuitas", report.Summary.TotalEquity.String()})
	_ = cw.Write([]string{"Ringkasan", "-", "Kas Akhir", report.Summary.EndingCash.String()})

	for _, line := range report.IncomeStatement.Lines {
		_ = cw.Write([]string{"Laba Rugi - " + line.Section, line.Code, line.Label, line.Amount.String()})
	}
	_ = cw.Write([]string{"Laba Rugi", "-", "Laba Kotor", report.IncomeStatement.GrossProfit.String()})
	_ = cw.Write([]string{"Laba Rugi", "-", "Laba Usaha (EBIT)", report.IncomeStatement.EBIT.String()})
	_ = cw.Write([]string{"Laba Rugi", "-", "Laba Bersih", report.IncomeStatement.NetIncome.String()})

	for _, line := range report.BalanceSheet.Lines {
		_ = cw.Write([]string{"Neraca - " + line.Section, line.Code, line.Label, line.Amount.String()})
	}
	balLabel := "Seimbang"
	if !report.BalanceSheet.Balanced {
		balLabel = "Selisih " + report.BalanceSheet.Delta.String()
	}
	_ = cw.Write([]string{"Neraca", "-", "Status Keseimbangan", balLabel})

	_ = cw.Write([]string{"Arus Kas", "-", "Kas Awal", report.CashFlow.OpeningCash.String()})
	_ = cw.Write([]string{"Arus Kas", "-", "Kas Masuk", report.CashFlow.CashInflow.String()})
	_ = cw.Write([]string{"Arus Kas", "-", "Kas Keluar", report.CashFlow.CashOutflow.String()})
	_ = cw.Write([]string{"Arus Kas", "-", "Arus Kas Bersih", report.CashFlow.NetCashflow.String()})
	_ = cw.Write([]string{"Arus Kas", "-", "Kas Akhir", report.CashFlow.EndingCash.String()})

	_ = cw.Write([]string{"Antrean Review", "-", "Draft", fmt.Sprintf("%d", report.ReviewQueue.Draft)})
	_ = cw.Write([]string{"Antrean Review", "-", "Menunggu ACC Supervisor", fmt.Sprintf("%d", report.ReviewQueue.PendingSupervisorApproval)})
	_ = cw.Write([]string{"Antrean Review", "-", "Menunggu ACC Admin", fmt.Sprintf("%d", report.ReviewQueue.PendingAdminApproval)})
	_ = cw.Write([]string{"Antrean Review", "-", "Perlu Revisi", fmt.Sprintf("%d", report.ReviewQueue.NeedsRevision)})
	_ = cw.Write([]string{"Antrean Review", "-", "Approved & Posted", fmt.Sprintf("%d", report.ReviewQueue.ApprovedPosted)})
	_ = cw.Write([]string{"Antrean Review", "-", "Ditolak", fmt.Sprintf("%d", report.ReviewQueue.Rejected)})

	cw.Flush()
	if err := cw.Error(); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal menulis file CSV"})
		return
	}

	safeName := strings.ReplaceAll(strings.ToLower(periodName), " ", "-")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="laporan-keuangan-%s.csv"`, safeName))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func parseReportMode(raw string) models.OperatingMode {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return models.ModeLean
	}
	m := models.OperatingMode(trimmed)
	if !models.IsValidOperatingMode(m) {
		return ""
	}
	return m
}
