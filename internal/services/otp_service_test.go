package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"backend/internal/models"
)

type stubOTPEmailSender struct {
	sent []OTPEmailRequest
	err  error
}

func (s *stubOTPEmailSender) SendOTPEmail(_ context.Context, req OTPEmailRequest) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	s.sent = append(s.sent, req)
	return "email_" + req.ChallengeID, nil
}

func TestOTPServiceIssueVerifyAndSingleUse(t *testing.T) {
	store := NewMemoryOTPStore()
	sender := &stubOTPEmailSender{}
	svc := NewOTPService(store, sender, "otp-secret", 5*time.Minute, 30*time.Second)

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	svc.nowFunc = func() time.Time { return now }

	res, err := svc.IssueOTP(context.Background(), "uid-1", "User@Aruna.org", "Budi", "PT Aruna", models.OTPPurposeLogin)
	if err != nil {
		t.Fatalf("IssueOTP error: %v", err)
	}
	if res.ChallengeID == "" {
		t.Fatal("expected non-empty ChallengeID")
	}
	if res.EmailMasked != "u**r@aruna.org" {
		t.Errorf("unexpected masked email: %q", res.EmailMasked)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(sender.sent))
	}
	otp := sender.sent[0].OTPCode
	if !IsValidNumericOTP5(otp) {
		t.Fatalf("expected 5-digit numeric OTP, got %q", otp)
	}

	// Resend within cooldown must fail with structured OTPCooldownError
	_, err = svc.IssueOTP(context.Background(), "uid-1", "User@Aruna.org", "Budi", "PT Aruna", models.OTPPurposeLogin)
	var cooldownErr *OTPCooldownError
	if !errors.Is(err, ErrOTPResendCooldown) || !errors.As(err, &cooldownErr) {
		t.Fatalf("expected OTPCooldownError, got %v", err)
	}
	if cooldownErr.ChallengeID != res.ChallengeID || cooldownErr.ResendAvailableIn <= 0 {
		t.Fatalf("unexpected cooldown metadata: %+v", cooldownErr)
	}

	// GetActiveChallengeStatus returns remaining cooldown WITHOUT sending new email
	status, err := svc.GetActiveChallengeStatus(context.Background(), "uid-1", "User@Aruna.org", models.OTPPurposeLogin)
	if err != nil || status == nil {
		t.Fatalf("expected active challenge status, got status=%v err=%v", status, err)
	}
	if status.ChallengeID != res.ChallengeID || status.ResendAvailableIn <= 0 {
		t.Fatalf("unexpected active challenge status: %+v", status)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("GetActiveChallengeStatus must not send email, got %d sent", len(sender.sent))
	}

	// Wrong OTP increments attempts
	if _, err := svc.VerifyOTP(context.Background(), res.ChallengeID, "uid-1", "user@aruna.org", models.OTPPurposeLogin, "99999"); !errors.Is(err, ErrOTPInvalid) {
		if otp != "99999" {
			t.Fatalf("expected ErrOTPInvalid, got %v", err)
		}
	}

	// Correct OTP succeeds
	if _, err := svc.VerifyOTP(context.Background(), res.ChallengeID, "uid-1", "user@aruna.org", models.OTPPurposeLogin, otp); err != nil {
		t.Fatalf("VerifyOTP valid failed: %v", err)
	}

	// Reusing same OTP after verification must fail (single-use invalidation)
	if _, err := svc.VerifyOTP(context.Background(), res.ChallengeID, "uid-1", "user@aruna.org", models.OTPPurposeLogin, otp); !errors.Is(err, ErrOTPAlreadyUsed) {
		t.Fatalf("expected ErrOTPAlreadyUsed on replay, got %v", err)
	}
}

func TestOTPServiceExpiryAndMaxAttempts(t *testing.T) {
	store := NewMemoryOTPStore()
	sender := &stubOTPEmailSender{}
	svc := NewOTPService(store, sender, "otp-secret", 5*time.Minute, 0)

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	svc.nowFunc = func() time.Time { return now }

	res, err := svc.IssueOTP(context.Background(), "uid-1", "user@aruna.org", "Budi", "PT Aruna", models.OTPPurposeLogin)
	if err != nil {
		t.Fatalf("IssueOTP error: %v", err)
	}
	otp := sender.sent[0].OTPCode

	// Advance past TTL -> ErrOTPExpired
	now = now.Add(6 * time.Minute)
	if _, err := svc.VerifyOTP(context.Background(), res.ChallengeID, "uid-1", "user@aruna.org", models.OTPPurposeLogin, otp); !errors.Is(err, ErrOTPExpired) {
		t.Fatalf("expected ErrOTPExpired, got %v", err)
	}

	// Issue fresh OTP and exhaust max attempts
	res2, err := svc.IssueOTP(context.Background(), "uid-1", "user@aruna.org", "Budi", "PT Aruna", models.OTPPurposeLogin)
	if err != nil {
		t.Fatalf("IssueOTP 2 error: %v", err)
	}
	wrongOTP := "00000"
	if sender.sent[1].OTPCode == "00000" {
		wrongOTP = "11111"
	}
	for i := 0; i < 4; i++ {
		if _, err := svc.VerifyOTP(context.Background(), res2.ChallengeID, "uid-1", "user@aruna.org", models.OTPPurposeLogin, wrongOTP); !errors.Is(err, ErrOTPInvalid) {
			t.Fatalf("attempt %d: expected ErrOTPInvalid, got %v", i+1, err)
		}
	}
	if _, err := svc.VerifyOTP(context.Background(), res2.ChallengeID, "uid-1", "user@aruna.org", models.OTPPurposeLogin, wrongOTP); !errors.Is(err, ErrOTPMaxAttempts) {
		t.Fatalf("5th attempt: expected ErrOTPMaxAttempts, got %v", err)
	}
}
