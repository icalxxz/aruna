package services

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/models"
)

func TestSendCompanyCodeEmail(t *testing.T) {
	var gotAuth, gotIdem string
	var gotBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "email_123"})
	}))
	defer server.Close()

	svc := NewEmailService("re_test_key", "no-reply@aruna.org", "production")
	svc.BaseURL = server.URL

	id, err := svc.SendCompanyCodeEmail(context.Background(), CodeEmailRequest{
		CompanyID:      "comp-1",
		CompanyName:    "PT Aruna",
		CycleID:        "2026w51",
		RecipientEmail: "Staff@Aruna.org",
		RotationType:   models.RotationRoutine7d,
		PlaintextCode:  "ARUNA-7788",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "email_123" {
		t.Errorf("got id %q, want email_123", id)
	}
	if gotAuth != "Bearer re_test_key" {
		t.Errorf("got auth %q", gotAuth)
	}
	wantIdem := "aruna-code/comp-1/2026w51/staff@aruna.org"
	if gotIdem != wantIdem {
		t.Errorf("got Idempotency-Key %q, want %q", gotIdem, wantIdem)
	}
	if gotBody["from"] != "no-reply@aruna.org" {
		t.Errorf("unexpected from: %v", gotBody["from"])
	}
}

func TestSendCompanyCodeEmailRejectsOnboardingInProd(t *testing.T) {
	svc := NewEmailService("re_test_key", "onboarding@resend.dev", "production")
	_, err := svc.SendCompanyCodeEmail(context.Background(), CodeEmailRequest{
		CompanyID:      "comp-1",
		CycleID:        "2026w51",
		RecipientEmail: "user@aruna.org",
		RotationType:   models.RotationManualAntiLeak,
		PlaintextCode:  "CODE-1234",
	})
	if err == nil {
		t.Fatal("expected onboarding@resend.dev to be rejected in production")
	}
}

func TestSendOTPEmail(t *testing.T) {
	var gotAuth, gotIdem string
	var gotBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "otp_email_123"})
	}))
	defer server.Close()

	svc := NewEmailService("re_test_key", "no-reply@aruna.org", "production")
	svc.BaseURL = server.URL

	id, err := svc.SendOTPEmail(context.Background(), OTPEmailRequest{
		ChallengeID:    "chal-1",
		RecipientEmail: "User@Aruna.org",
		RecipientName:  "Budi",
		CompanyName:    "PT Aruna",
		OTPCode:        "04829",
		Purpose:        models.OTPPurposeLogin,
		TTLMinutes:     5,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != "otp_email_123" {
		t.Errorf("got id %q, want otp_email_123", id)
	}
	if gotAuth != "Bearer re_test_key" {
		t.Errorf("got auth %q", gotAuth)
	}
	if gotIdem != "aruna-otp/login/chal-1" {
		t.Errorf("got Idempotency-Key %q", gotIdem)
	}
	if gotBody["subject"] != "[PT Aruna] Kode OTP Verifikasi Masuk" {
		t.Errorf("unexpected subject: %v", gotBody["subject"])
	}
}
