package controllers

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"backend/internal/ai"
	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
)

// AISettingsStore abstracts Firestore persistence for company_ai_settings/{company_id}.
type AISettingsStore interface {
	GetCompanyAISettings(ctx context.Context, companyID string) (*models.CompanyAISettings, error)
	SaveCompanyAISettings(ctx context.Context, s models.CompanyAISettings) error
}

// CompanyAIResolver resolves the effective AI client (BYOK multi-provider or default server)
// and effective rules (custom or default) for a given tenant.
type CompanyAIResolver func(ctx context.Context, companyID string, baseClient *ai.GeminiClient, baseRules *ai.RuleBundle) (*ai.GeminiClient, *ai.RuleBundle)

// AISettingsController exposes GET/PUT /api/v1/ai/settings, POST /api/v1/ai/settings/test,
// and DELETE /api/v1/ai/settings/rules.
type AISettingsController struct {
	store               AISettingsStore
	serverDefaultAPIKey bool
	serverProvider      string
	serverModel         string
	encKey              []byte
	allowLocalURLs      bool
	modeLookup          func(companyID string) models.OperatingMode
	auditLog            AuditLogger
}

// NewAISettingsController constructs an AISettingsController.
func NewAISettingsController(store AISettingsStore, serverDefaultAPIKey bool) *AISettingsController {
	return &AISettingsController{
		store:               store,
		serverDefaultAPIKey: serverDefaultAPIKey,
	}
}

func (c *AISettingsController) SetProvider(provider, model string) {
	c.serverProvider = ai.NormalizeProvider(provider)
	c.serverModel = model
}

// SetEncryptionKey configures the 32-byte AES-256-GCM key used to encrypt BYOK secrets at rest.
func (c *AISettingsController) SetEncryptionKey(key []byte) {
	c.encKey = key
}

// SetAllowLocalURLs controls whether localhost/LAN/http base URLs are permitted (self-hosted/dev only).
func (c *AISettingsController) SetAllowLocalURLs(allow bool) {
	c.allowLocalURLs = allow
}

// SetModeLookup attaches a tenant operating_mode resolver to enforce Lean-mode restrictions server-side.
func (c *AISettingsController) SetModeLookup(fn func(companyID string) models.OperatingMode) {
	c.modeLookup = fn
}

// SetAuditLogger attaches an optional append-only audit_logs writer.
func (c *AISettingsController) SetAuditLogger(logger AuditLogger) {
	c.auditLog = logger
}

func (c *AISettingsController) isLeanMode(companyID string) bool {
	if c.modeLookup == nil || companyID == "" {
		return false
	}
	return c.modeLookup(companyID) == models.ModeLean
}

// ResolveCompanyAI decrypts any saved BYOK key strictly in memory and returns the effective
// AI client + rule bundle for the tenant. Safe to share across Audit, Forecast, and Agent flows.
func (c *AISettingsController) ResolveCompanyAI(
	ctx context.Context,
	companyID string,
	baseClient *ai.GeminiClient,
	baseRules *ai.RuleBundle,
) (*ai.GeminiClient, *ai.RuleBundle) {
	client := baseClient
	rules := baseRules
	if c == nil || c.store == nil || companyID == "" {
		return client, rules
	}
	// On Lean mode, always enforce platform-managed client and default rules.
	if c.isLeanMode(companyID) {
		return client, rules
	}

	settings, err := c.store.GetCompanyAISettings(ctx, companyID)
	if err != nil {
		log.Printf("ai_settings: failed to load settings for company=%s: %v", companyID, err)
		return client, rules
	}
	if settings == nil {
		return client, rules
	}

	prov := ai.NormalizeProvider(settings.Provider)
	encVal := c.storedKeyForProvider(settings, prov)
	if encVal != "" {
		plainKey, decErr := ai.DecryptSecret(c.encKey, encVal)
		if decErr != nil {
			log.Printf("ai_settings: failed to decrypt BYOK key for company=%s provider=%s: %v", companyID, prov, decErr)
		} else if plainKey != "" {
			timeout := 45 * time.Second
			retries := 1
			if baseClient != nil && baseClient.Timeout > 0 {
				timeout = baseClient.Timeout
				retries = baseClient.MaxRetries
			}
			model := strings.TrimSpace(settings.Model)
			if model == "" && prov == ai.NormalizeProvider(c.serverProvider) && baseClient != nil {
				model = baseClient.Model
			}
			byokClient, buildErr := ai.NewBYOKClient(prov, plainKey, model, settings.BaseURL, timeout, retries, c.allowLocalURLs)
			if buildErr != nil {
				log.Printf("ai_settings: invalid BYOK config for company=%s provider=%s: %s", companyID, prov, strings.ReplaceAll(buildErr.Error(), plainKey, "[REDACTED]"))
			} else {
				client = byokClient
			}
		}
	}

	if settings.UseCustomRules && rules != nil {
		cloned := *rules
		cloned.SystemRules = models.BuildCustomSystemRules(rules.SystemRules, settings)
		rules = &cloned
	}
	return client, rules
}

func (c *AISettingsController) storedKeyForProvider(s *models.CompanyAISettings, provider string) string {
	if s == nil {
		return ""
	}
	prov := ai.NormalizeProvider(provider)
	if s.APIKeysEncrypted != nil {
		if v := strings.TrimSpace(s.APIKeysEncrypted[prov]); v != "" {
			return v
		}
	}
	if prov == "gemini" {
		return strings.TrimSpace(s.GeminiAPIKey)
	}
	return ""
}

// GetSettings handles GET /api/v1/ai/settings (admin, supervisor).
func (c *AISettingsController) GetSettings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "ai settings store not configured"})
		return
	}

	settings, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID)
	if err != nil {
		log.Printf("ai_settings: get failed for company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat pengaturan AI"})
		return
	}

	view := c.toView(ac.CompanyID, settings)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: view})
}

type updateAISettingsRequest struct {
	Provider          *string        `json:"provider"`
	Model             *string        `json:"model"`
	BaseURL           *string        `json:"base_url"`
	APIKey            *string        `json:"api_key"`
	GeminiAPIKey      *string        `json:"gemini_api_key"`
	UseCustomRules    *bool          `json:"use_custom_rules"`
	Questionnaire     map[string]int `json:"questionnaire"`
	CustomDescription *string        `json:"custom_description"`
}

// UpdateSettings handles PUT /api/v1/ai/settings (admin only).
func (c *AISettingsController) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "ai settings store not configured"})
		return
	}
	if c.isLeanMode(ac.CompanyID) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Code:    "LEAN_MODE_RESTRICTED",
			Error:   "Mode Lean tidak mengizinkan BYOK atau aturan AI kustom. Ubah ke mode Growth atau Enterprise terlebih dahulu.",
		})
		return
	}

	var req updateAISettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	existing, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID)
	if err != nil {
		log.Printf("ai_settings: get existing failed for company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat pengaturan AI"})
		return
	}

	next := models.CompanyAISettings{
		CompanyID:        ac.CompanyID,
		Provider:         "gemini",
		APIKeysEncrypted: make(map[string]string),
		UpdatedByUID:     ac.FirebaseUID,
		UpdatedAt:        time.Now().UTC(),
	}
	if existing != nil {
		if existing.Provider != "" {
			next.Provider = ai.NormalizeProvider(existing.Provider)
		}
		next.Model = existing.Model
		next.BaseURL = existing.BaseURL
		next.GeminiAPIKey = existing.GeminiAPIKey
		next.UseCustomRules = existing.UseCustomRules
		next.Questionnaire = existing.Questionnaire
		next.CustomDescription = existing.CustomDescription
		for k, v := range existing.APIKeysEncrypted {
			next.APIKeysEncrypted[ai.NormalizeProvider(k)] = v
		}
	}

	if req.Provider != nil {
		prov := ai.NormalizeProvider(*req.Provider)
		if !ai.IsSupportedProvider(prov) {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Provider AI tidak didukung"})
			return
		}
		next.Provider = prov
	}
	if req.Model != nil {
		next.Model = strings.TrimSpace(*req.Model)
	}
	if req.BaseURL != nil {
		validatedURL, err := ai.ValidateCustomBaseURL(*req.BaseURL, c.allowLocalURLs)
		if err != nil {
			models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		next.BaseURL = validatedURL
	}
	if next.Provider == "openai_compatible" && strings.TrimSpace(next.BaseURL) == "" {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "Base URL wajib diisi untuk provider openai_compatible"})
		return
	}

	// Accept either api_key (multi-provider) or legacy gemini_api_key.
	rawKeyPtr := req.APIKey
	keyTargetProvider := next.Provider
	if rawKeyPtr == nil && req.GeminiAPIKey != nil {
		rawKeyPtr = req.GeminiAPIKey
		keyTargetProvider = "gemini"
	}

	if rawKeyPtr != nil {
		trimmedKey := strings.TrimSpace(*rawKeyPtr)
		if trimmedKey == "" {
			delete(next.APIKeysEncrypted, keyTargetProvider)
			if keyTargetProvider == "gemini" {
				next.GeminiAPIKey = ""
			}
		} else {
			if len(trimmedKey) < 16 {
				models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "API Key AI tidak valid (minimal 16 karakter)"})
				return
			}
			encVal, encErr := ai.EncryptSecret(c.encKey, trimmedKey)
			if encErr != nil {
				log.Printf("ai_settings: encrypt failed for company=%s: %v", ac.CompanyID, encErr)
				models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{
					Success: false,
					Error:   "enkripsi API key belum siap (periksa konfigurasi AI_KEY_ENCRYPTION_KEY di server)",
				})
				return
			}
			next.APIKeysEncrypted[keyTargetProvider] = encVal
			if keyTargetProvider == "gemini" {
				next.GeminiAPIKey = encVal
			}
		}
	}

	if req.UseCustomRules != nil {
		if *req.UseCustomRules {
			if len(req.Questionnaire) < len(models.AIQuestionnaireSpecs) {
				models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{
					Success: false,
					Error:   "Seluruh 10 pertanyaan kuisioner wajib diisi dengan skala 1 sampai 5.",
				})
				return
			}
			cleanQ := make(map[string]int, len(models.AIQuestionnaireSpecs))
			for _, spec := range models.AIQuestionnaireSpecs {
				score, exists := req.Questionnaire[spec.Key]
				if !exists || score < 1 || score > 5 {
					models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{
						Success: false,
						Error:   "Seluruh 10 pertanyaan kuisioner wajib diisi dengan skala 1 sampai 5.",
					})
					return
				}
				cleanQ[spec.Key] = score
			}
			desc := ""
			if req.CustomDescription != nil {
				desc = strings.TrimSpace(*req.CustomDescription)
			}
			if len(desc) < 20 {
				models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{
					Success: false,
					Error:   "Deskripsi rinci aturan AI wajib diisi minimal 20 karakter setelah mengisi kuisioner.",
				})
				return
			}
			next.UseCustomRules = true
			next.Questionnaire = cleanQ
			next.CustomDescription = desc
		} else {
			next.UseCustomRules = false
			next.Questionnaire = nil
			next.CustomDescription = ""
		}
	}

	if err := c.store.SaveCompanyAISettings(r.Context(), next); err != nil {
		log.Printf("ai_settings: save failed for company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal menyimpan pengaturan AI"})
		return
	}

	if c.auditLog != nil {
		_ = c.auditLog.Record(r.Context(), repositories.AuditLogEntry{
			CompanyID:  ac.CompanyID,
			ActorCode:  ac.UserCode,
			Action:     "ai.settings_update",
			EntityType: "company_ai_settings",
			EntityID:   ac.CompanyID,
			Metadata: map[string]any{
				"provider":           next.Provider,
				"has_custom_api_key": c.storedKeyForProvider(&next, next.Provider) != "",
				"has_custom_base_url": next.BaseURL != "",
				"use_custom_rules":   next.UseCustomRules,
			},
		})
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    c.toView(ac.CompanyID, &next),
	})
}

type testAISettingsRequest struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"api_key"`
}

// TestSettings handles POST /api/v1/ai/settings/test (admin only).
// Tests either the supplied draft credentials or the saved tenant credentials without persisting anything.
func (c *AISettingsController) TestSettings(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.isLeanMode(ac.CompanyID) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Code:    "LEAN_MODE_RESTRICTED",
			Error:   "Uji koneksi BYOK tidak tersedia pada mode Lean.",
		})
		return
	}

	var req testAISettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	var saved *models.CompanyAISettings
	if c.store != nil {
		if s, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID); err == nil {
			saved = s
		}
	}

	prov := ai.NormalizeProvider(req.Provider)
	if strings.TrimSpace(req.Provider) == "" && saved != nil && saved.Provider != "" {
		prov = ai.NormalizeProvider(saved.Provider)
	}
	model := strings.TrimSpace(req.Model)
	if model == "" && saved != nil && ai.NormalizeProvider(saved.Provider) == prov {
		model = saved.Model
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL == "" && saved != nil && ai.NormalizeProvider(saved.Provider) == prov {
		baseURL = saved.BaseURL
	}
	plainKey := strings.TrimSpace(req.APIKey)
	if plainKey == "" && saved != nil {
		encVal := c.storedKeyForProvider(saved, prov)
		if encVal != "" {
			dec, err := ai.DecryptSecret(c.encKey, encVal)
			if err != nil {
				log.Printf("ai_settings: test decrypt failed for company=%s: %v", ac.CompanyID, err)
				models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal mendekripsi API key tersimpan"})
				return
			}
			plainKey = dec
		}
	}

	client, err := ai.NewBYOKClient(prov, plainKey, model, baseURL, 15*time.Second, 0, c.allowLocalURLs)
	if err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if err := client.TestConnection(r.Context()); err != nil {
		log.Printf("ai_settings: connection test failed company=%s provider=%s: %v", ac.CompanyID, prov, err)
		models.WriteJSON(w, http.StatusBadGateway, models.APIResponse{
			Success: false,
			Error:   "Koneksi ke provider AI gagal. Periksa API key, model, atau Base URL.",
		})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"ok":       true,
			"provider": prov,
			"model":    client.Model,
		},
	})
}

// ResetCustomRules handles DELETE /api/v1/ai/settings/rules (admin only).
func (c *AISettingsController) ResetCustomRules(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if c.store == nil {
		models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{Success: false, Error: "ai settings store not configured"})
		return
	}
	if c.isLeanMode(ac.CompanyID) {
		models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
			Success: false,
			Code:    "LEAN_MODE_RESTRICTED",
			Error:   "Mode Lean tidak mengizinkan perubahan aturan AI kustom.",
		})
		return
	}

	existing, err := c.store.GetCompanyAISettings(r.Context(), ac.CompanyID)
	if err != nil {
		log.Printf("ai_settings: get existing for reset failed company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal memuat pengaturan AI"})
		return
	}

	next := models.CompanyAISettings{
		CompanyID:        ac.CompanyID,
		Provider:         "gemini",
		UseCustomRules:   false,
		APIKeysEncrypted: make(map[string]string),
		UpdatedByUID:     ac.FirebaseUID,
		UpdatedAt:        time.Now().UTC(),
	}
	if existing != nil {
		if existing.Provider != "" {
			next.Provider = ai.NormalizeProvider(existing.Provider)
		}
		next.Model = existing.Model
		next.BaseURL = existing.BaseURL
		next.GeminiAPIKey = existing.GeminiAPIKey
		for k, v := range existing.APIKeysEncrypted {
			next.APIKeysEncrypted[ai.NormalizeProvider(k)] = v
		}
	}

	if err := c.store.SaveCompanyAISettings(r.Context(), next); err != nil {
		log.Printf("ai_settings: reset save failed company=%s: %v", ac.CompanyID, err)
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: "gagal mereset aturan AI"})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data:    c.toView(ac.CompanyID, &next),
	})
}

func (c *AISettingsController) maskStoredKey(companyID, provider, encVal string) string {
	if strings.TrimSpace(encVal) == "" {
		return ""
	}
	if !ai.IsEncryptedSecret(encVal) {
		return models.MaskAPIKey(encVal)
	}
	plain, err := ai.DecryptSecret(c.encKey, encVal)
	if err != nil {
		log.Printf("ai_settings: unable to decrypt key for masking company=%s provider=%s: %v", companyID, provider, err)
		return "••••"
	}
	return models.MaskAPIKey(plain)
}

func (c *AISettingsController) toView(companyID string, s *models.CompanyAISettings) models.CompanyAISettingsView {
	view := models.CompanyAISettingsView{
		CompanyID:             companyID,
		ServerProvider:        c.serverProvider,
		ServerModel:           c.serverModel,
		ServerDefaultKeyReady: c.serverDefaultAPIKey,
		Provider:              "gemini",
		SupportedProviders:    ai.SupportedProviders(),
		ProviderKeys:          make(map[string]models.ProviderKeyStatus),
	}
	if s == nil {
		return view
	}
	if strings.TrimSpace(s.Provider) != "" {
		view.Provider = ai.NormalizeProvider(s.Provider)
	}
	view.Model = s.Model
	view.BaseURL = s.BaseURL
	for _, prov := range ai.SupportedProviders() {
		encVal := c.storedKeyForProvider(s, prov)
		if encVal != "" {
			view.ProviderKeys[prov] = models.ProviderKeyStatus{
				Configured: true,
				MaskedKey:  c.maskStoredKey(companyID, prov, encVal),
			}
		}
	}
	activeEnc := c.storedKeyForProvider(s, view.Provider)
	if activeEnc != "" {
		view.HasCustomAPIKey = true
		view.MaskedAPIKey = c.maskStoredKey(companyID, view.Provider, activeEnc)
	}
	view.UseCustomRules = s.UseCustomRules
	view.Questionnaire = s.Questionnaire
	view.CustomDescription = s.CustomDescription
	if !s.UpdatedAt.IsZero() {
		t := s.UpdatedAt
		view.UpdatedAt = &t
	}
	return view
}
