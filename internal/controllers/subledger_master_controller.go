package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
)

// SubledgerMasterStore abstracts persistence for parties, dimensions, tax_codes, and fx_rates.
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
	if err := c.store.CreateFXRate(r.Context(), &fx); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	c.recordAudit(r.Context(), ac, "fx_rate.create", "fx_rate", fx.ID, map[string]any{
		"pair": fx.BaseCurrency + "/" + fx.QuoteCurrency, "effective_date": fx.EffectiveDate, "rate_numeric": fx.RateNumeric,
	})
	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: fx})
}
