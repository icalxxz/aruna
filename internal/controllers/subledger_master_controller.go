package controllers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

// writeMappedError writes an APIResponse with HTTP status and field-aware message for Postgres/validation errors.
func writeMappedError(w http.ResponseWriter, err error, defaultStatus int) {
	status, msg := repositories.MapPGError(err, defaultStatus)
	models.WriteJSON(w, status, models.APIResponse{Success: false, Error: msg})
}

// SubledgerMasterStore abstracts persistence for parties, dimensions, tax_codes, fx_rates, periods, and accounts.
type SubledgerMasterStore interface {
	ListParties(ctx context.Context, companyID, partyType string) ([]models.Party, error)
	GetPartyByID(ctx context.Context, companyID, partyID string) (*models.Party, error)
	CreateParty(ctx context.Context, p *models.Party) error
	UpdateParty(ctx context.Context, p *models.Party) error

	ListDimensions(ctx context.Context, companyID, dimType string) ([]models.Dimension, error)
	CreateDimension(ctx context.Context, d *models.Dimension) error

	ListTaxCodes(ctx context.Context, companyID string) ([]models.TaxCode, error)
	CreateTaxCode(ctx context.Context, tc *models.TaxCode) error

	ListFXRates(ctx context.Context, companyID, baseCurrency, quoteCurrency string) ([]models.FXRate, error)
	CreateFXRate(ctx context.Context, fx *models.FXRate) error

	ListPeriods(ctx context.Context, companyID, status string) ([]models.FiscalPeriod, error)
	GetPeriodByID(ctx context.Context, companyID, periodID string) (*models.FiscalPeriod, error)
	CountPeriodUsage(ctx context.Context, companyID, periodID string) (int, error)
	CreatePeriod(ctx context.Context, p *models.FiscalPeriod) error
	UpdatePeriod(ctx context.Context, p *models.FiscalPeriod) error
	DeletePeriod(ctx context.Context, companyID, periodID string) error

	ListAccounts(ctx context.Context, companyID, accountType string, activeOnly bool) ([]models.Account, error)
	CreateAccount(ctx context.Context, a *models.Account) error
}

// SubledgerMasterController handles master data endpoints for sub-ledgers.
type SubledgerMasterController struct {
	store    SubledgerMasterStore
	auditLog AuditLogger
}

// NewSubledgerMasterController constructs a SubledgerMasterController.
func NewSubledgerMasterController(store SubledgerMasterStore) *SubledgerMasterController {
	return &SubledgerMasterController{store: store}
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *SubledgerMasterController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

func (c *SubledgerMasterController) recordAudit(ctx context.Context, ac *models.AuthContext, action, entityType, entityID string, meta map[string]any) {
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

func isValidPartyType(t string) bool {
	return t == "customer" || t == "vendor" || t == "both" || t == "employee"
}

func isPositiveDecimalString(s string) bool {
	if s == "" {
		return false
	}
	dotSeen := false
	hasNonZero := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '.' {
			if dotSeen {
				return false
			}
			dotSeen = true
			continue
		}
		if ch < '0' || ch > '9' {
			return false
		}
		if ch != '0' {
			hasNonZero = true
		}
	}
	return hasNonZero && s != "." && !strings.HasPrefix(s, ".") && !strings.HasSuffix(s, ".")
}

func isValidDimensionType(t string) bool {
	return t == "department" || t == "cost_center" || t == "project" || t == "branch"
}

// ListParties handles GET /api/v1/parties.
func (c *SubledgerMasterController) ListParties(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	partyType := strings.TrimSpace(r.URL.Query().Get("party_type"))
	items, err := c.store.ListParties(r.Context(), ac.CompanyID, partyType)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateParty handles POST /api/v1/parties.
func (c *SubledgerMasterController) CreateParty(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var p models.Party
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	p.PartyType = strings.TrimSpace(p.PartyType)
	p.Code = strings.TrimSpace(p.Code)
	p.Name = strings.TrimSpace(p.Name)
	if !isValidPartyType(p.PartyType) || p.Code == "" || p.Name == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid party_type, code, and name are required"})
		return
	}
	p.CompanyID = ac.CompanyID
	p.IsActive = true
	p.CreatedByCode = ac.UserCode
	p.WorkflowStatus = models.WorkflowDraft
	p.Version = 1
	if err := c.store.CreateParty(r.Context(), &p); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "party.create", "party", p.ID, map[string]any{"code": p.Code, "party_type": p.PartyType})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: p})
}

// UpdateParty handles PATCH /api/v1/parties/{id}.
func (c *SubledgerMasterController) UpdateParty(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var req struct {
		PartyType string `json:"party_type"`
		Name      string `json:"name"`
		Email     string `json:"email"`
		TaxID     string `json:"tax_id"`
		IsActive  *bool  `json:"is_active"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	partyID := strings.TrimSpace(r.PathValue("id"))
	partyType := strings.TrimSpace(req.PartyType)
	name := strings.TrimSpace(req.Name)
	if partyID == "" || !isValidPartyType(partyType) || name == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "id, valid party_type, and name are required"})
		return
	}
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	} else {
		existing, err := c.store.GetPartyByID(r.Context(), ac.CompanyID, partyID)
		if err != nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		isActive = existing.IsActive
	}
	p := models.Party{
		ID:        partyID,
		CompanyID: ac.CompanyID,
		PartyType: partyType,
		Name:      name,
		Email:     strings.TrimSpace(req.Email),
		TaxID:     strings.TrimSpace(req.TaxID),
		IsActive:  isActive,
	}
	if err := c.store.UpdateParty(r.Context(), &p); err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "party.update", "party", p.ID, map[string]any{"party_type": p.PartyType, "is_active": p.IsActive})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: p})
}

// ListDimensions handles GET /api/v1/dimensions.
func (c *SubledgerMasterController) ListDimensions(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	items, err := c.store.ListDimensions(r.Context(), ac.CompanyID, strings.TrimSpace(r.URL.Query().Get("dimension_type")))
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateDimension handles POST /api/v1/dimensions.
func (c *SubledgerMasterController) CreateDimension(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var d models.Dimension
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	d.DimensionType = strings.TrimSpace(d.DimensionType)
	d.Code = strings.TrimSpace(d.Code)
	d.Name = strings.TrimSpace(d.Name)
	if !isValidDimensionType(d.DimensionType) || d.Code == "" || d.Name == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "valid dimension_type, code, and name are required"})
		return
	}
	d.CompanyID = ac.CompanyID
	d.IsActive = true
	if err := c.store.CreateDimension(r.Context(), &d); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "dimension.create", "dimension", d.ID, map[string]any{"code": d.Code, "dimension_type": d.DimensionType})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: d})
}

// ListTaxCodes handles GET /api/v1/tax-codes.
func (c *SubledgerMasterController) ListTaxCodes(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	items, err := c.store.ListTaxCodes(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateTaxCode handles POST /api/v1/tax-codes.
func (c *SubledgerMasterController) CreateTaxCode(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var tc models.TaxCode
	if err := json.NewDecoder(r.Body).Decode(&tc); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	tc.Code = strings.TrimSpace(tc.Code)
	tc.Name = strings.TrimSpace(tc.Name)
	if tc.Code == "" || tc.Name == "" || tc.RateBPS < 0 || tc.RateBPS > 10000 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "code, name, and rate_bps (0..10000) are required"})
		return
	}
	tc.CompanyID = ac.CompanyID
	tc.IsActive = true
	if err := c.store.CreateTaxCode(r.Context(), &tc); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "tax_code.create", "tax_code", tc.ID, map[string]any{"code": tc.Code, "rate_bps": tc.RateBPS})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: tc})
}

// ListFXRates handles GET /api/v1/fx-rates.
func (c *SubledgerMasterController) ListFXRates(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	q := r.URL.Query()
	items, err := c.store.ListFXRates(r.Context(), ac.CompanyID, strings.TrimSpace(q.Get("base_currency")), strings.TrimSpace(q.Get("quote_currency")))
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateFXRate handles POST /api/v1/fx-rates.
func (c *SubledgerMasterController) CreateFXRate(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var fx models.FXRate
	if err := json.NewDecoder(r.Body).Decode(&fx); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	fx.BaseCurrency = strings.ToUpper(strings.TrimSpace(fx.BaseCurrency))
	fx.QuoteCurrency = strings.ToUpper(strings.TrimSpace(fx.QuoteCurrency))
	fx.RateNumeric = strings.TrimSpace(fx.RateNumeric)
	fx.EffectiveDate = strings.TrimSpace(fx.EffectiveDate)
	if len(fx.BaseCurrency) != 3 || len(fx.QuoteCurrency) != 3 || !isPositiveDecimalString(fx.RateNumeric) || fx.EffectiveDate == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "3-char currencies, positive decimal rate_numeric, and effective_date are required"})
		return
	}
	if strings.TrimSpace(fx.Source) == "" {
		fx.Source = "manual"
	}
	fx.CompanyID = ac.CompanyID
	normDate, err := utils.NormalizeDateYYYYMMDD(fx.EffectiveDate)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "effective_date: " + err.Error()})
		return
	}
	fx.EffectiveDate = normDate
	if err := c.store.CreateFXRate(r.Context(), &fx); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "fx_rate.create", "fx_rate", fx.ID, map[string]any{
		"pair": fx.BaseCurrency + "/" + fx.QuoteCurrency, "effective_date": fx.EffectiveDate, "rate_numeric": fx.RateNumeric,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: fx})
}

// ListPeriods handles GET /api/v1/periods.
func (c *SubledgerMasterController) ListPeriods(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if status != "" && !models.IsValidPeriodStatus(status) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "status must be open, soft_close, locked, or archived"})
		return
	}
	items, err := c.store.ListPeriods(r.Context(), ac.CompanyID, status)
	if err != nil {
		writeMappedError(w, err, http.StatusInternalServerError)
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreatePeriod handles POST /api/v1/periods.
func (c *SubledgerMasterController) CreatePeriod(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var p models.FiscalPeriod
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	p.PeriodType = strings.ToUpper(strings.TrimSpace(p.PeriodType))
	if p.PeriodType == "" {
		p.PeriodType = models.PeriodTypeMonthly
	}
	if !models.IsValidPeriodType(p.PeriodType) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_type harus ANNUAL, MONTHLY, atau SUB_PERIOD"})
		return
	}
	startDate, errStart := utils.NormalizeDateYYYYMMDD(p.StartDate)
	endDate, errEnd := utils.NormalizeDateYYYYMMDD(p.EndDate)
	if p.Name == "" || errStart != nil || errEnd != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "name, valid start_date, and valid end_date are required"})
		return
	}
	if endDate < startDate {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "end_date must be on or after start_date"})
		return
	}
	p.StartDate = startDate
	p.EndDate = endDate
	p.CompanyID = ac.CompanyID
	if strings.TrimSpace(p.Status) == "" {
		p.Status = models.PeriodStatusOpen
	}
	if !models.IsValidPeriodStatus(p.Status) {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "status must be open, soft_close, locked, or archived"})
		return
	}

	// Anti-overlap check against non-archived periods of the SAME period_type.
	if existingPeriods, err := c.store.ListPeriods(r.Context(), ac.CompanyID, ""); err == nil {
		for _, ep := range existingPeriods {
			if ep.Status == models.PeriodStatusArchived {
				continue
			}
			epType := ep.PeriodType
			if epType == "" {
				epType = models.PeriodTypeMonthly
			}
			if epType == p.PeriodType && models.PeriodsOverlap(p.StartDate, p.EndDate, ep.StartDate, ep.EndDate) {
				models.WriteJSON(w, http.StatusConflict, models.APIResponse{
					Success: false,
					Error:   fmt.Sprintf("rentang tanggal (%s – %s) bertabrakan dengan periode %s [%s] (%s – %s)", p.StartDate, p.EndDate, ep.Name, epType, ep.StartDate, ep.EndDate),
				})
				return
			}
		}
	}

	if err := c.store.CreatePeriod(r.Context(), &p); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "period.create", "fiscal_period", p.ID, map[string]any{
		"name": p.Name, "period_type": p.PeriodType, "start_date": p.StartDate, "end_date": p.EndDate, "status": p.Status,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: p})
}

// UpdatePeriod handles PATCH /api/v1/periods/{id} (Admin only controlled lifecycle).
func (c *SubledgerMasterController) UpdatePeriod(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	periodID := strings.TrimSpace(r.PathValue("id"))
	existing, err := c.store.GetPeriodByID(r.Context(), ac.CompanyID, periodID)
	if err != nil {
		writeMappedError(w, err, http.StatusNotFound)
		return
	}
	if existing.PeriodType == "" {
		existing.PeriodType = models.PeriodTypeMonthly
	}
	var req struct {
		Name       *string `json:"name"`
		PeriodType *string `json:"period_type"`
		StartDate  *string `json:"start_date"`
		EndDate    *string `json:"end_date"`
		Status     *string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	updated := *existing
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		updated.Name = strings.TrimSpace(*req.Name)
	}
	if req.PeriodType != nil {
		pt := strings.ToUpper(strings.TrimSpace(*req.PeriodType))
		if !models.IsValidPeriodType(pt) {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "period_type harus ANNUAL, MONTHLY, atau SUB_PERIOD"})
			return
		}
		updated.PeriodType = pt
	}
	datesChanged := false
	if req.StartDate != nil && strings.TrimSpace(*req.StartDate) != "" {
		nd, err := utils.NormalizeDateYYYYMMDD(*req.StartDate)
		if err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "start_date: " + err.Error()})
			return
		}
		if nd != existing.StartDate {
			datesChanged = true
		}
		updated.StartDate = nd
	}
	if req.EndDate != nil && strings.TrimSpace(*req.EndDate) != "" {
		nd, err := utils.NormalizeDateYYYYMMDD(*req.EndDate)
		if err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "end_date: " + err.Error()})
			return
		}
		if nd != existing.EndDate {
			datesChanged = true
		}
		updated.EndDate = nd
	}
	if updated.EndDate < updated.StartDate {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "end_date must be on or after start_date"})
		return
	}
	if datesChanged {
		if existing.Status == models.PeriodStatusLocked {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "tanggal periode berstatus LOCKED tidak dapat diubah"})
			return
		}
		usage, _ := c.store.CountPeriodUsage(r.Context(), ac.CompanyID, periodID)
		if usage > 0 {
			models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: fmt.Sprintf("tanggal periode tidak dapat diubah karena sudah digunakan oleh %d jurnal/dokumen", usage)})
			return
		}
	}

	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		ns := strings.ToLower(strings.TrimSpace(*req.Status))
		if !models.IsValidPeriodStatus(ns) {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "status must be open, soft_close, locked, or archived"})
			return
		}
		updated.Status = ns
	}

	// Anti-overlap if dates or period_type changed and not archived.
	if updated.Status != models.PeriodStatusArchived && (datesChanged || updated.PeriodType != existing.PeriodType) {
		if existingPeriods, err := c.store.ListPeriods(r.Context(), ac.CompanyID, ""); err == nil {
			for _, ep := range existingPeriods {
				if ep.ID == periodID || ep.Status == models.PeriodStatusArchived {
					continue
				}
				epType := ep.PeriodType
				if epType == "" {
					epType = models.PeriodTypeMonthly
				}
				if epType == updated.PeriodType && models.PeriodsOverlap(updated.StartDate, updated.EndDate, ep.StartDate, ep.EndDate) {
					models.WriteJSON(w, http.StatusConflict, models.APIResponse{
						Success: false,
						Error:   fmt.Sprintf("rentang tanggal bertabrakan dengan periode %s [%s] (%s – %s)", ep.Name, epType, ep.StartDate, ep.EndDate),
					})
					return
				}
			}
		}
	}

	if err := c.store.UpdatePeriod(r.Context(), &updated); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}

	action := "period.update"
	if updated.Status != existing.Status {
		switch updated.Status {
		case models.PeriodStatusSoftClose:
			action = "period.soft_close"
		case models.PeriodStatusLocked:
			action = "period.lock"
		case models.PeriodStatusOpen:
			action = "period.reopen"
		case models.PeriodStatusArchived:
			action = "period.archive"
		}
	}
	c.recordAudit(r.Context(), ac, action, "fiscal_period", periodID, map[string]any{
		"old_status": existing.Status,
		"new_status": updated.Status,
		"name":       updated.Name,
		"start_date": updated.StartDate,
		"end_date":   updated.EndDate,
	})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: updated})
}

// DeletePeriod handles DELETE /api/v1/periods/{id} (Admin only; blocks LOCKED or used periods).
func (c *SubledgerMasterController) DeletePeriod(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	periodID := strings.TrimSpace(r.PathValue("id"))
	existing, err := c.store.GetPeriodByID(r.Context(), ac.CompanyID, periodID)
	if err != nil {
		writeMappedError(w, err, http.StatusNotFound)
		return
	}
	if existing.Status == models.PeriodStatusLocked {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "periode berstatus LOCKED tidak dapat dihapus; gunakan Arsipkan jika diperlukan"})
		return
	}
	usage, err := c.store.CountPeriodUsage(r.Context(), ac.CompanyID, periodID)
	if err == nil && usage > 0 {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: fmt.Sprintf("periode tidak dapat dihapus karena sudah dipakai oleh %d jurnal/dokumen; gunakan status archived", usage)})
		return
	}
	if err := c.store.DeletePeriod(r.Context(), ac.CompanyID, periodID); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "period.delete", "fiscal_period", periodID, map[string]any{
		"name": existing.Name, "period_type": existing.PeriodType,
	})
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: map[string]any{"id": periodID, "deleted": true}})
}

// ListAccounts handles GET /api/v1/accounts.
func (c *SubledgerMasterController) ListAccounts(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	q := r.URL.Query()
	accountType := strings.TrimSpace(q.Get("account_type"))
	activeOnly := strings.TrimSpace(q.Get("is_active")) == "true"
	items, err := c.store.ListAccounts(r.Context(), ac.CompanyID, accountType, activeOnly)
	if err != nil {
		writeMappedError(w, err, http.StatusInternalServerError)
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

// CreateAccount handles POST /api/v1/accounts.
func (c *SubledgerMasterController) CreateAccount(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "master store not configured"})
		return
	}
	var a models.Account
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	a.Code = strings.TrimSpace(a.Code)
	a.Name = strings.TrimSpace(a.Name)
	a.AccountType = strings.TrimSpace(a.AccountType)
	switch a.AccountType {
	case "asset", "liability", "equity", "revenue", "expense":
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "account_type must be asset, liability, equity, revenue, or expense"})
		return
	}
	if a.Code == "" || a.Name == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "code and name are required"})
		return
	}
	a.CompanyID = ac.CompanyID
	a.IsActive = true
	if err := c.store.CreateAccount(r.Context(), &a); err != nil {
		writeMappedError(w, err, http.StatusBadRequest)
		return
	}
	c.recordAudit(r.Context(), ac, "account.create", "account", a.ID, map[string]any{
		"code": a.Code, "name": a.Name, "account_type": a.AccountType,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: a})
}
