package services

import (
	"context"
	"errors"
	"testing"

	"backend/internal/models"
	"backend/internal/utils"
)

type stubMailer struct {
	sent      []CodeEmailRequest
	failEmail string
}

func (m *stubMailer) SendCompanyCodeEmail(_ context.Context, req CodeEmailRequest) (string, error) {
	if req.RecipientEmail == m.failEmail {
		return "", errors.New("smtp error")
	}
	m.sent = append(m.sent, req)
	return "email_ok", nil
}

type stubLogStore struct {
	logs []models.CodeRotationLog
}

func (s *stubLogStore) RecordCodeRotationLog(_ context.Context, entry models.CodeRotationLog) error {
	s.logs = append(s.logs, entry)
	return nil
}

func TestCodeRotationRoutineAndManual(t *testing.T) {
	mailer := &stubMailer{failEmail: "bad@aruna.org"}
	store := &stubLogStore{}
	svc := NewCodeRotationService("test-pepper", 7, mailer, store)

	// Routine rotation: both admin and staff must re-login
	res, err := svc.RotateRoutine(context.Background(), "comp-1", "PT Aruna", []string{
		"admin@aruna.org",
		"staff@aruna.org",
		"bad@aruna.org",
	})
	if err != nil {
		t.Fatalf("RotateRoutine failed: %v", err)
	}
	if !res.RequiresAdminRelogin || !res.RequiresStaffRelogin {
		t.Error("routine rotation must require both admin and staff re-login")
	}
	if res.ExpiresAt == nil {
		t.Error("routine rotation must set ExpiresAt")
	}
	if res.SentCount != 2 || len(res.FailedRecipients) != 1 {
		t.Errorf("unexpected counts: sent=%d failed=%v", res.SentCount, res.FailedRecipients)
	}
	if !utils.IsValidSHA256(res.CodeHash) {
		t.Errorf("expected valid HMAC SHA256 hash, got %q", res.CodeHash)
	}

	// Manual anti-leak rotation: admin stays logged in, staff must re-login
	resManual, err := svc.RotateManual(context.Background(), "comp-1", "PT Aruna", "ADM-01", []string{
		"staff@aruna.org",
	})
	if err != nil {
		t.Fatalf("RotateManual failed: %v", err)
	}
	if resManual.RequiresAdminRelogin {
		t.Error("manual anti-leak rotation must NOT require admin re-login")
	}
	if !resManual.RequiresStaffRelogin {
		t.Error("manual anti-leak rotation must require staff re-login")
	}
	if len(store.logs) != 2 {
		t.Errorf("expected 2 rotation logs, got %d", len(store.logs))
	}
}
