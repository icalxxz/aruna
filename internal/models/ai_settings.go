package models

import (
	"fmt"
	"strings"
	"time"
)

// AIQuestionSpec defines one questionnaire item for custom AI rule configuration.
type AIQuestionSpec struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// AIQuestionnaireSpecs lists the 10 mandatory questionnaire items when custom AI rules are enabled.
var AIQuestionnaireSpecs = []AIQuestionSpec{
	{Key: "high_value_anomaly", Label: "Deteksi transaksi bernilai besar / tidak wajar"},
	{Key: "cashflow_reconciliation", Label: "Pemeriksaan kecocokan arus kas & saldo"},
	{Key: "journal_compliance", Label: "Pengawasan kepatuhan jurnal & dual-approval"},
	{Key: "ar_aging_risk", Label: "Evaluasi risiko piutang macet (AR)"},
	{Key: "ap_due_risk", Label: "Evaluasi kewajiban utang jatuh tempo (AP)"},
	{Key: "opex_consistency", Label: "Konsistensi pengeluaran operasional (Opex)"},
	{Key: "duplicate_detection", Label: "Deteksi duplikasi atau transaksi berulang mencurigakan"},
	{Key: "forecast_conservatism", Label: "Kehati-hatian proyeksi arus kas 1Q (konservatif)"},
	{Key: "finding_sensitivity", Label: "Ketatnya pelaporan temuan berisiko sedang/rendah"},
	{Key: "internal_control_advice", Label: "Penekanan rekomendasi kontrol internal & korektif"},
}

// AIScaleLabels maps 1..5 questionnaire scores to Indonesian labels.
var AIScaleLabels = map[int]string{
	1: "Sangat Tidak Penting",
	2: "Tidak Penting",
	3: "Cukup Penting",
	4: "Penting",
	5: "Sangat Penting",
}

// CompanyAISettings mirrors Firestore company_ai_settings/{company_id}.
// All API key fields are never serialized to JSON responses and are stored encrypted (enc:v1:).
type CompanyAISettings struct {
	CompanyID         string            `json:"-" firestore:"company_id"`
	Provider          string            `json:"provider,omitempty" firestore:"provider,omitempty"`
	Model             string            `json:"model,omitempty" firestore:"model,omitempty"`
	BaseURL           string            `json:"base_url,omitempty" firestore:"base_url,omitempty"`
	APIKeysEncrypted  map[string]string `json:"-" firestore:"api_keys_encrypted,omitempty"`
	GeminiAPIKey      string            `json:"-" firestore:"gemini_api_key,omitempty"`
	UseCustomRules    bool              `json:"use_custom_rules" firestore:"use_custom_rules"`
	Questionnaire     map[string]int    `json:"questionnaire,omitempty" firestore:"questionnaire,omitempty"`
	CustomDescription string            `json:"custom_description,omitempty" firestore:"custom_description,omitempty"`
	UpdatedByUID      string            `json:"updated_by_uid,omitempty" firestore:"updated_by_uid,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at,omitempty" firestore:"updated_at,omitempty"`
}

// ProviderKeyStatus exposes safe, masked key status per provider.
type ProviderKeyStatus struct {
	Configured bool   `json:"configured"`
	MaskedKey  string `json:"masked_key,omitempty"`
}

// CompanyAISettingsView is the safe API response DTO for company AI settings.
type CompanyAISettingsView struct {
	ServerProvider        string                       `json:"server_provider"`
	ServerModel           string                       `json:"server_model"`
	CompanyID             string                       `json:"company_id"`
	Provider              string                       `json:"provider,omitempty"`
	Model                 string                       `json:"model,omitempty"`
	BaseURL               string                       `json:"base_url,omitempty"`
	SupportedProviders    []string                     `json:"supported_providers,omitempty"`
	ProviderKeys          map[string]ProviderKeyStatus `json:"provider_keys,omitempty"`
	HasCustomAPIKey       bool                         `json:"has_custom_api_key"`
	MaskedAPIKey          string                       `json:"masked_api_key,omitempty"`
	ServerDefaultKeyReady bool                         `json:"server_default_key_ready"`
	UseCustomRules        bool                         `json:"use_custom_rules"`
	Questionnaire         map[string]int               `json:"questionnaire,omitempty"`
	CustomDescription     string                       `json:"custom_description,omitempty"`
	UpdatedAt             *time.Time                   `json:"updated_at,omitempty"`
}

// MaskAPIKey returns a masked representation of an API key for display.
func MaskAPIKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "••••"
	}
	return k[:4] + "••••" + k[len(k)-4:]
}

// BuildCustomSystemRules appends validated custom questionnaire weights and admin description
// to the base system rules while preserving core grounding & JSON schema rules.
func BuildCustomSystemRules(baseRules string, settings *CompanyAISettings) string {
	if settings == nil || !settings.UseCustomRules {
		return baseRules
	}
	desc := strings.TrimSpace(settings.CustomDescription)
	if desc == "" || len(settings.Questionnaire) < len(AIQuestionnaireSpecs) {
		return baseRules
	}

	var b strings.Builder
	b.WriteString(baseRules)
	b.WriteString("\n\n## Aturan Kustom Perusahaan (Prioritas Admin)\n")
	b.WriteString("Berikut bobot prioritas dari 10 kuisioner aturan AI perusahaan (skala 1-5):\n")
	for i, spec := range AIQuestionnaireSpecs {
		score := settings.Questionnaire[spec.Key]
		label := AIScaleLabels[score]
		if label == "" {
			label = "Cukup Penting"
		}
		fmt.Fprintf(&b, "%d. %s: %d/5 (%s)\n", i+1, spec.Label, score, label)
	}
	b.WriteString("\n### Deskripsi Rinci Aturan AI dari Admin\n")
	b.WriteString(desc)
	b.WriteString("\n")
	return b.String()
}
