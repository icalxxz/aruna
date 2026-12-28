package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

// SubledgerAssetStore abstracts persistence for fixed assets and depreciation entries.
type SubledgerAssetStore interface {
	ListFixedAssets(ctx context.Context, companyID string) ([]models.FixedAsset, error)
	GetFixedAssetByID(ctx context.Context, companyID, assetID string) (*models.FixedAsset, error)
	CreateFixedAsset(ctx context.Context, fa *models.FixedAsset) error

	ListDepreciationEntries(ctx context.Context, companyID, fixedAssetID string) ([]models.DepreciationEntry, error)
	CreateDepreciationEntry(ctx context.Context, de *models.DepreciationEntry) error
}

// SubledgerAssetController handles fixed asset and depreciation endpoints.
type SubledgerAssetController struct {
	store    SubledgerAssetStore
	auditLog AuditLogger
}

// NewSubledgerAssetController constructs a SubledgerAssetController.
func NewSubledgerAssetController(store SubledgerAssetStore) *SubledgerAssetController {
	return &SubledgerAssetController{store: store}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *SubledgerAssetController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

// ComputeStraightLineMonthly calculates monthly straight-line depreciation using integer minor units (no float64).
func ComputeStraightLineMonthly(cost, salvage utils.Money, usefulLifeMonths int) utils.Money {
	if usefulLifeMonths <= 0 || cost <= salvage {
		return 0
	}
	return (cost - salvage) / utils.Money(usefulLifeMonths)
}

func (c *SubledgerAssetController) recordAudit(ctx context.Context, ac *models.AuthContext, action, entityType, entityID string, meta map[string]any) {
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

// ListFixedAssets handles GET /api/v1/fixed-assets.
func (c *SubledgerAssetController) ListFixedAssets(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "asset store not configured"})
		return
	}
	items, err := c.store.ListFixedAssets(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateFixedAsset handles POST /api/v1/fixed-assets.
func (c *SubledgerAssetController) CreateFixedAsset(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "asset store not configured"})
		return
	}
	var fa models.FixedAsset
	if err := json.NewDecoder(r.Body).Decode(&fa); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	fa.AssetCode = strings.TrimSpace(fa.AssetCode)
	fa.Name = strings.TrimSpace(fa.Name)
	fa.AssetAccountID = strings.TrimSpace(fa.AssetAccountID)
	fa.ExpenseAccountID = strings.TrimSpace(fa.ExpenseAccountID)
	fa.AccumDeprAccountID = strings.TrimSpace(fa.AccumDeprAccountID)
	normAcqDate, err := utils.NormalizeDateYYYYMMDD(fa.AcquisitionDate)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "acquisition_date: " + err.Error()})
		return
	}
	fa.AcquisitionDate = normAcqDate
	if fa.AssetCode == "" || fa.Name == "" || fa.AcquisitionDate == "" || fa.AcquisitionCost <= 0 || fa.SalvageValue < 0 || fa.SalvageValue > fa.AcquisitionCost || fa.UsefulLifeMonths <= 0 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid asset_code, name, acquisition_date, acquisition_cost, salvage_value, and useful_life_months are required"})
		return
	}
	if fa.AssetAccountID == "" || fa.ExpenseAccountID == "" || fa.AccumDeprAccountID == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "asset_account_id, expense_account_id, and accum_depr_account_id are required"})
		return
	}
	fa.CompanyID = ac.CompanyID
	fa.Method = "straight_line"
	fa.Status = "active"
	fa.CreatedByCode = ac.UserCode
	fa.WorkflowStatus = models.WorkflowDraft
	fa.Version = 1
	if err := c.store.CreateFixedAsset(r.Context(), &fa); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "fixed_asset.create", "fixed_asset", fa.ID, map[string]any{
		"asset_code":       fa.AssetCode,
		"acquisition_cost": fa.AcquisitionCost.String(),
		"life_months":      fa.UsefulLifeMonths,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: fa})
}

// ListDepreciationEntries handles GET /api/v1/fixed-assets/{id}/depreciations.
func (c *SubledgerAssetController) ListDepreciationEntries(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "asset store not configured"})
		return
	}
	assetID := strings.TrimSpace(r.PathValue("id"))
	items, err := c.store.ListDepreciationEntries(r.Context(), ac.CompanyID, assetID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateDepreciationEntry handles POST /api/v1/fixed-assets/{id}/depreciations.
// If amount is omitted (0), calculates straight-line monthly depreciation deterministically.
func (c *SubledgerAssetController) CreateDepreciationEntry(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "asset store not configured"})
		return
	}
	assetID := strings.TrimSpace(r.PathValue("id"))
	var de models.DepreciationEntry
	if err := json.NewDecoder(r.Body).Decode(&de); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	de.PeriodID = strings.TrimSpace(de.PeriodID)
	if assetID == "" || de.PeriodID == "" || strings.TrimSpace(de.DepreciationDate) == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "asset id, period_id, and depreciation_date are required"})
		return
	}
	normDeprDate, err := utils.NormalizeDateYYYYMMDD(de.DepreciationDate)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "depreciation_date: " + err.Error()})
		return
	}
	de.DepreciationDate = normDeprDate
	if de.JournalID, err = utils.NormalizeOptionalUUID(de.JournalID, "journal_id"); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if de.Amount <= 0 {
		fa, err := c.store.GetFixedAssetByID(r.Context(), ac.CompanyID, assetID)
		if err != nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "fixed asset not found"})
			return
		}
		de.Amount = ComputeStraightLineMonthly(fa.AcquisitionCost, fa.SalvageValue, fa.UsefulLifeMonths)
		if de.Amount <= 0 {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "computed depreciation amount is zero"})
			return
		}
	}
	de.CompanyID = ac.CompanyID
	de.FixedAssetID = assetID
	if err := c.store.CreateDepreciationEntry(r.Context(), &de); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "depreciation.record", "depreciation_entry", de.ID, map[string]any{
		"fixed_asset_id": de.FixedAssetID,
		"period_id":      de.PeriodID,
		"amount":         de.Amount.String(),
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: de})
}
