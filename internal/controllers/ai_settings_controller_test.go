package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"backend/internal/middleware"
	"backend/internal/models"
)

type stubAISettingsStore struct {
	data map[string]models.CompanyAISettings
}

func (s *stubAISettingsStore) GetCompanyAISettings(_ context.Context, companyID string) (*models.CompanyAISettings, error) {
	v, ok := s.data[companyID]
	if !ok {
		return nil, nil
	}
	cp := v
	return &cp, nil
}

func (s *stubAISettingsStore) SaveCompanyAISettings(_ context.Context, item models.CompanyAISettings) error {
	if s.data == nil {
		s.data = make(map[string]models.CompanyAISettings)
	}
	s.data[item.CompanyID] = item
	return nil
}

func fullQuestionnairePayload(score int) map[string]int {
	q := make(map[string]int, len(models.AIQuestionnaireSpecs))
	for _, spec := range models.AIQuestionnaireSpecs {
		q[spec.Key] = score
	}
	return q
}

func TestAISettingsValidationAndDefaultFallback(t *testing.T) {
	store := &stubAISettingsStore{}
	ctrl := NewAISettingsController(store, true)
	ctrl.SetEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	admin := &models.AuthContext{
		FirebaseUID: "adm-1",
		CompanyID:   "comp-1",
		UserCode:    "ADM-001",
		Role:        models.RoleAdmin,
		Status:      models.MemberStatusActive,
	}

	// 1. Default state before any custom settings
	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/ai/settings", nil)
	reqGet = reqGet.WithContext(middleware.WithAuthContext(reqGet.Context(), admin))
	recGet := httptest.NewRecorder()
	ctrl.GetSettings(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recGet.Code)
	}
	if out := models.BuildCustomSystemRules("BASE_RULES", nil); out != "BASE_RULES" {
		t.Fatalf("expected default base rules, got %q", out)
	}

	// 2. Reject custom rules when questionnaire is incomplete
	badQBody, _ := json.Marshal(map[string]any{
		"use_custom_rules":   true,
		"questionnaire":      map[string]int{"high_value_anomaly": 5},
		"custom_description": "Aturan audit perusahaan harus ketat pada transaksi besar.",
	})
	reqBadQ := httptest.NewRequest(http.MethodPut, "/api/v1/ai/settings", bytes.NewReader(badQBody))
	reqBadQ = reqBadQ.WithContext(middleware.WithAuthContext(reqBadQ.Context(), admin))
	recBadQ := httptest.NewRecorder()
	ctrl.UpdateSettings(recBadQ, reqBadQ)
	if recBadQ.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for incomplete questionnaire, got %d", recBadQ.Code)
	}

	// 3. Reject custom rules when description is missing/too short
	badDescBody, _ := json.Marshal(map[string]any{
		"use_custom_rules":   true,
		"questionnaire":      fullQuestionnairePayload(4),
		"custom_description": "terlalu singkat",
	})
	reqBadDesc := httptest.NewRequest(http.MethodPut, "/api/v1/ai/settings", bytes.NewReader(badDescBody))
	reqBadDesc = reqBadDesc.WithContext(middleware.WithAuthContext(reqBadDesc.Context(), admin))
	recBadDesc := httptest.NewRecorder()
	ctrl.UpdateSettings(recBadDesc, reqBadDesc)
	if recBadDesc.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short description, got %d", recBadDesc.Code)
	}

	// 4. Valid custom API key + 10 questionnaire + detailed description
	validBody, _ := json.Marshal(map[string]any{
		"gemini_api_key":     "AIzaSyCustomTestKey1234567890",
		"use_custom_rules":   true,
		"questionnaire":      fullQuestionnairePayload(5),
		"custom_description": "Prioritaskan deteksi transaksi di atas 50 juta dan cek duplikasi pembayaran vendor.",
	})
	reqValid := httptest.NewRequest(http.MethodPut, "/api/v1/ai/settings", bytes.NewReader(validBody))
	reqValid = reqValid.WithContext(middleware.WithAuthContext(reqValid.Context(), admin))
	recValid := httptest.NewRecorder()
	ctrl.UpdateSettings(recValid, reqValid)
	if recValid.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recValid.Code, recValid.Body.String())
	}
	if strings.Contains(recValid.Body.String(), "AIzaSyCustomTestKey1234567890") {
		t.Fatalf("raw API key must never be returned in response")
	}

	saved, _ := store.GetCompanyAISettings(context.Background(), "comp-1")
	if !strings.HasPrefix(saved.GeminiAPIKey, "enc:v1:") || strings.Contains(saved.GeminiAPIKey, "AIzaSyCustomTestKey1234567890") {
		t.Fatalf("expected API key to be encrypted at rest with enc:v1:, got %q", saved.GeminiAPIKey)
	}
	built := models.BuildCustomSystemRules("BASE_RULES", saved)
	if !strings.Contains(built, "Prioritaskan deteksi transaksi") || !strings.Contains(built, "Sangat Penting") {
		t.Fatalf("expected custom rules to include description and scale labels, got %q", built)
	}

	// 5. Reset to default rules
	reqReset := httptest.NewRequest(http.MethodDelete, "/api/v1/ai/settings/rules", nil)
	reqReset = reqReset.WithContext(middleware.WithAuthContext(reqReset.Context(), admin))
	recReset := httptest.NewRecorder()
	ctrl.ResetCustomRules(recReset, reqReset)
	if recReset.Code != http.StatusOK {
		t.Fatalf("expected 200 on reset, got %d", recReset.Code)
	}
	afterReset, _ := store.GetCompanyAISettings(context.Background(), "comp-1")
	if models.BuildCustomSystemRules("BASE_RULES", afterReset) != "BASE_RULES" {
		t.Fatalf("expected fallback to BASE_RULES after reset")
	}

	// 6. Enforce Lean mode restrictions server-side
	ctrl.SetModeLookup(func(string) models.OperatingMode { return models.ModeLean })
	leanBody, _ := json.Marshal(map[string]any{"provider": "openai", "api_key": "sk-12345678901234567890"})
	reqLean := httptest.NewRequest(http.MethodPut, "/api/v1/ai/settings", bytes.NewReader(leanBody))
	reqLean = reqLean.WithContext(middleware.WithAuthContext(reqLean.Context(), admin))
	recLean := httptest.NewRecorder()
	ctrl.UpdateSettings(recLean, reqLean)
	if recLean.Code != http.StatusForbidden {
		t.Fatalf("expected 403 in Lean mode on UpdateSettings, got %d", recLean.Code)
	}
	reqLeanReset := httptest.NewRequest(http.MethodDelete, "/api/v1/ai/settings/rules", nil)
	reqLeanReset = reqLeanReset.WithContext(middleware.WithAuthContext(reqLeanReset.Context(), admin))
	recLeanReset := httptest.NewRecorder()
	ctrl.ResetCustomRules(recLeanReset, reqLeanReset)
	if recLeanReset.Code != http.StatusForbidden {
		t.Fatalf("expected 403 in Lean mode on ResetCustomRules, got %d", recLeanReset.Code)
	}
}
