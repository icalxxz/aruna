package services

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"backend/internal/models"
	"backend/internal/utils"
)

const (
	defaultOTPTTL            = 5 * time.Minute
	defaultOTPResendCooldown = 60 * time.Second
	defaultOTPMaxAttempts    = 5
)

var (
	ErrOTPNotFound        = errors.New("kode OTP tidak ditemukan atau sudah tidak berlaku")
	ErrOTPExpired         = errors.New("kode OTP sudah kedaluwarsa, silakan kirim ulang OTP")
	ErrOTPAlreadyUsed     = errors.New("kode OTP sudah pernah digunakan")
	ErrOTPInvalid         = errors.New("kode OTP tidak valid")
	ErrOTPMaxAttempts     = errors.New("terlalu banyak percobaan OTP salah, silakan minta kode OTP baru")
	ErrOTPResendCooldown  = errors.New("tunggu beberapa saat sebelum mengirim ulang kode OTP")
	ErrOTPEmailSendFailed = errors.New("gagal mengirim email OTP")
)

// OTPCooldownError wraps ErrOTPResendCooldown with structured active challenge metadata
// so the frontend can restore the OTP screen & countdown timer without sending a new email.
type OTPCooldownError struct {
	ChallengeID       string
	EmailMasked       string
	ExpiresAt         time.Time
	ResendAvailableIn int
}

func (e *OTPCooldownError) Error() string {
	return fmt.Sprintf("%s (coba lagi dalam %d detik)", ErrOTPResendCooldown.Error(), e.ResendAvailableIn)
}

func (e *OTPCooldownError) Unwrap() error {
	return ErrOTPResendCooldown
}

// OTPStore abstracts persistence of OTP challenges (Firestore in production, memory in tests/fallback).
type OTPStore interface {
	SaveOTPChallenge(ctx context.Context, challenge models.OTPChallenge) error
	GetOTPChallenge(ctx context.Context, challengeID string) (*models.OTPChallenge, error)
	UpdateOTPChallenge(ctx context.Context, challenge models.OTPChallenge) error
	InvalidateActiveOTPChallenges(ctx context.Context, firebaseUID, email string, purpose models.OTPPurpose) error
	GetLatestOTPChallenge(ctx context.Context, firebaseUID, email string, purpose models.OTPPurpose) (*models.OTPChallenge, error)
}

// OTPEmailSender sends 5-digit OTP emails (implemented by EmailService).
type OTPEmailSender interface {
	SendOTPEmail(ctx context.Context, req OTPEmailRequest) (string, error)
}

// OTPIssueResult represents safe metadata returned to clients after issuing an OTP.
// Never includes the plaintext OTP.
type OTPIssueResult struct {
	ChallengeID       string    `json:"challenge_id"`
	EmailMasked       string    `json:"email_masked"`
	ExpiresAt         time.Time `json:"expires_at"`
	TTLSeconds        int       `json:"ttl_seconds"`
	ResendAvailableIn int       `json:"resend_available_in"`
}

// OTPService manages cryptographically random 5-digit email OTP generation, delivery, and verification.
type OTPService struct {
	store          OTPStore
	emailSender    OTPEmailSender
	secret         string
	ttl            time.Duration
	resendCooldown time.Duration
	maxAttempts    int
	nowFunc        func() time.Time
}

// NewOTPService constructs an OTPService with sensible defaults.
func NewOTPService(
	store OTPStore,
	emailSender OTPEmailSender,
	secret string,
	ttl time.Duration,
	resendCooldown time.Duration,
) *OTPService {
	if store == nil {
		store = NewMemoryOTPStore()
	}
	if ttl <= 0 {
		ttl = defaultOTPTTL
	}
	if resendCooldown < 0 {
		resendCooldown = defaultOTPResendCooldown
	}
	trimmedSecret := strings.TrimSpace(secret)
	if trimmedSecret == "" {
		// Ephemeral per-process fallback when OTP_SECRET/CODE_PEPPER is omitted in local dev.
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			trimmedSecret = hex.EncodeToString(buf)
		} else {
			trimmedSecret = "aruna-dev-otp-secret"
		}
	}
	return &OTPService{
		store:          store,
		emailSender:    emailSender,
		secret:         trimmedSecret,
		ttl:            ttl,
		resendCooldown: resendCooldown,
		maxAttempts:    defaultOTPMaxAttempts,
		nowFunc:        func() time.Time { return time.Now().UTC() },
	}
}

// IssueOTP generates a cryptographically random 5-digit numeric OTP, stores its HMAC hash,
// invalidates previous active challenges for the same user & purpose, and sends it via Resend.
func (s *OTPService) IssueOTP(
	ctx context.Context,
	firebaseUID string,
	email string,
	recipientName string,
	companyName string,
	purpose models.OTPPurpose,
) (*OTPIssueResult, error) {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if !utils.IsValidEmail(normalizedEmail) {
		return nil, fmt.Errorf("alamat email tidak valid untuk pengiriman OTP")
	}
	if s.emailSender == nil {
		return nil, fmt.Errorf("%w: layanan email Resend belum dikonfigurasi", ErrOTPEmailSendFailed)
	}

	now := s.nowFunc()
	if s.resendCooldown > 0 {
		latest, err := s.store.GetLatestOTPChallenge(ctx, firebaseUID, normalizedEmail, purpose)
		if err == nil && latest != nil && !latest.Invalidated && latest.UsedAt == nil {
			lastSent := latest.LastSentAt
			if lastSent.IsZero() {
				lastSent = latest.CreatedAt
			}
			elapsed := now.Sub(lastSent)
			if elapsed >= 0 && elapsed < s.resendCooldown {
				waitSec := int((s.resendCooldown - elapsed).Seconds())
				if waitSec < 1 {
					waitSec = 1
				}
				return nil, &OTPCooldownError{
					ChallengeID:       latest.ID,
					EmailMasked:       MaskEmail(latest.Email),
					ExpiresAt:         latest.ExpiresAt,
					ResendAvailableIn: waitSec,
				}
			}
		}
	}

	if err := s.store.InvalidateActiveOTPChallenges(ctx, firebaseUID, normalizedEmail, purpose); err != nil {
		return nil, fmt.Errorf("invalidate previous otp: %w", err)
	}

	otpCode, err := GenerateNumericOTP5()
	if err != nil {
		return nil, fmt.Errorf("generate otp: %w", err)
	}
	challengeID, err := utils.NewUUIDv4()
	if err != nil {
		return nil, fmt.Errorf("generate challenge id: %w", err)
	}

	expiresAt := now.Add(s.ttl)
	challenge := models.OTPChallenge{
		ID:          challengeID,
		FirebaseUID: strings.TrimSpace(firebaseUID),
		Email:       normalizedEmail,
		Purpose:     purpose,
		OTPHash:     s.hashOTP(challengeID, otpCode),
		Attempts:    0,
		MaxAttempts: s.maxAttempts,
		ExpiresAt:   expiresAt,
		Invalidated: false,
		LastSentAt:  now,
		CreatedAt:   now,
	}

	if err := s.store.SaveOTPChallenge(ctx, challenge); err != nil {
		return nil, fmt.Errorf("save otp challenge: %w", err)
	}

	ttlMinutes := int(s.ttl.Minutes())
	if ttlMinutes < 1 {
		ttlMinutes = 1
	}
	if _, err := s.emailSender.SendOTPEmail(ctx, OTPEmailRequest{
		ChallengeID:    challengeID,
		RecipientEmail: normalizedEmail,
		RecipientName:  recipientName,
		CompanyName:    companyName,
		OTPCode:        otpCode,
		Purpose:        purpose,
		TTLMinutes:     ttlMinutes,
	}); err != nil {
		// Invalidate challenge if email delivery failed so user can immediately retry without cooldown block.
		challenge.Invalidated = true
		_ = s.store.UpdateOTPChallenge(ctx, challenge)
		return nil, fmt.Errorf("%w: %v", ErrOTPEmailSendFailed, err)
	}

	return &OTPIssueResult{
		ChallengeID:       challengeID,
		EmailMasked:       MaskEmail(normalizedEmail),
		ExpiresAt:         expiresAt,
		TTLSeconds:        int(s.ttl.Seconds()),
		ResendAvailableIn: int(s.resendCooldown.Seconds()),
	}, nil
}

// GetActiveChallengeStatus returns read-only metadata for the latest active OTP challenge
// (including remaining TTL and resend cooldown) without triggering a new email via Resend.
func (s *OTPService) GetActiveChallengeStatus(
	ctx context.Context,
	firebaseUID string,
	email string,
	purpose models.OTPPurpose,
) (*OTPIssueResult, error) {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	latest, err := s.store.GetLatestOTPChallenge(ctx, firebaseUID, normalizedEmail, purpose)
	if err != nil || latest == nil {
		return nil, nil
	}
	if latest.Invalidated || latest.UsedAt != nil {
		return nil, nil
	}
	now := s.nowFunc()
	if now.After(latest.ExpiresAt) {
		return nil, nil
	}
	ttlLeft := int(latest.ExpiresAt.Sub(now).Seconds())
	if ttlLeft < 0 {
		ttlLeft = 0
	}
	resendLeft := 0
	if s.resendCooldown > 0 {
		lastSent := latest.LastSentAt
		if lastSent.IsZero() {
			lastSent = latest.CreatedAt
		}
		elapsed := now.Sub(lastSent)
		if elapsed >= 0 && elapsed < s.resendCooldown {
			resendLeft = int((s.resendCooldown - elapsed).Seconds())
			if resendLeft < 1 {
				resendLeft = 1
			}
		}
	}
	return &OTPIssueResult{
		ChallengeID:       latest.ID,
		EmailMasked:       MaskEmail(latest.Email),
		ExpiresAt:         latest.ExpiresAt,
		TTLSeconds:        ttlLeft,
		ResendAvailableIn: resendLeft,
	}, nil
}

// VerifyOTP validates a 5-digit numeric OTP against a stored challenge, enforces TTL and max attempts,
// and invalidates the challenge immediately upon successful verification.
func (s *OTPService) VerifyOTP(
	ctx context.Context,
	challengeID string,
	firebaseUID string,
	email string,
	purpose models.OTPPurpose,
	otpInput string,
) (*models.OTPChallenge, error) {
	cleanID := strings.TrimSpace(challengeID)
	cleanOTP := strings.TrimSpace(otpInput)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))

	if cleanID == "" || !IsValidNumericOTP5(cleanOTP) {
		return nil, ErrOTPInvalid
	}

	challenge, err := s.store.GetOTPChallenge(ctx, cleanID)
	if err != nil || challenge == nil {
		return nil, ErrOTPNotFound
	}
	if challenge.Purpose != purpose {
		return nil, ErrOTPNotFound
	}
	if strings.TrimSpace(firebaseUID) != "" && challenge.FirebaseUID != strings.TrimSpace(firebaseUID) {
		return nil, ErrOTPNotFound
	}
	if normalizedEmail != "" && !strings.EqualFold(challenge.Email, normalizedEmail) {
		return nil, ErrOTPNotFound
	}
	if challenge.UsedAt != nil {
		return nil, ErrOTPAlreadyUsed
	}
	if challenge.Invalidated {
		return nil, ErrOTPNotFound
	}

	now := s.nowFunc()
	if now.After(challenge.ExpiresAt) {
		challenge.Invalidated = true
		_ = s.store.UpdateOTPChallenge(ctx, *challenge)
		return nil, ErrOTPExpired
	}
	if challenge.MaxAttempts > 0 && challenge.Attempts >= challenge.MaxAttempts {
		challenge.Invalidated = true
		_ = s.store.UpdateOTPChallenge(ctx, *challenge)
		return nil, ErrOTPMaxAttempts
	}

	expectedHash := s.hashOTP(challenge.ID, cleanOTP)
	if !hmac.Equal([]byte(expectedHash), []byte(challenge.OTPHash)) {
		challenge.Attempts++
		if challenge.MaxAttempts > 0 && challenge.Attempts >= challenge.MaxAttempts {
			challenge.Invalidated = true
			_ = s.store.UpdateOTPChallenge(ctx, *challenge)
			return nil, ErrOTPMaxAttempts
		}
		_ = s.store.UpdateOTPChallenge(ctx, *challenge)
		remaining := challenge.MaxAttempts - challenge.Attempts
		return nil, fmt.Errorf("%w (sisa percobaan: %d)", ErrOTPInvalid, remaining)
	}

	// Single-use invalidation
	challenge.UsedAt = &now
	challenge.Invalidated = true
	if err := s.store.UpdateOTPChallenge(ctx, *challenge); err != nil {
		return nil, fmt.Errorf("invalidate used otp: %w", err)
	}
	return challenge, nil
}

// VerifyOTPByEmail validates a 5-digit OTP using the latest active challenge for (email, purpose).
// Strictly enforces purpose separation, expiry, max attempts, and single-use invalidation.
func (s *OTPService) VerifyOTPByEmail(
	ctx context.Context,
	email string,
	purpose models.OTPPurpose,
	otpInput string,
) (*models.OTPChallenge, error) {
	cleanOTP := strings.TrimSpace(otpInput)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if !utils.IsValidEmail(normalizedEmail) || !IsValidNumericOTP5(cleanOTP) {
		return nil, ErrOTPInvalid
	}

	latest, err := s.store.GetLatestOTPChallenge(ctx, "", normalizedEmail, purpose)
	if err != nil || latest == nil {
		return nil, ErrOTPNotFound
	}
	if latest.Purpose != purpose {
		return nil, ErrOTPNotFound
	}
	return s.VerifyOTP(ctx, latest.ID, latest.FirebaseUID, normalizedEmail, purpose, cleanOTP)
}

func (s *OTPService) hashOTP(challengeID, otpCode string) string {
	mac := hmac.New(sha256.New, []byte(s.secret))
	mac.Write([]byte(challengeID))
	mac.Write([]byte(":"))
	mac.Write([]byte(otpCode))
	return hex.EncodeToString(mac.Sum(nil))
}

// GenerateNumericOTP5 generates a cryptographically random 5-digit numeric string (00000-99999).
func GenerateNumericOTP5() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(100000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%05d", n.Int64()), nil
}

// IsValidNumericOTP5 checks that s is exactly 5 ASCII digits.
func IsValidNumericOTP5(s string) bool {
	if len(s) != 5 {
		return false
	}
	for i := 0; i < 5; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// MaskEmail masks the local part of an email for safe UI display (e.g. a***n@aruna.org).
func MaskEmail(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 {
		return email
	}
	local, domain := parts[0], parts[1]
	if len(local) <= 1 {
		return local + "***@" + domain
	}
	if len(local) == 2 {
		return local[:1] + "*@" + domain
	}
	return local[:1] + strings.Repeat("*", len(local)-2) + local[len(local)-1:] + "@" + domain
}

// MemoryOTPStore is a thread-safe in-memory OTPStore for tests and non-Firestore fallback.
type MemoryOTPStore struct {
	mu         sync.RWMutex
	challenges map[string]models.OTPChallenge
}

// NewMemoryOTPStore constructs an in-memory OTPStore.
func NewMemoryOTPStore() *MemoryOTPStore {
	return &MemoryOTPStore{
		challenges: make(map[string]models.OTPChallenge),
	}
}

func (m *MemoryOTPStore) SaveOTPChallenge(_ context.Context, challenge models.OTPChallenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[challenge.ID] = challenge
	return nil
}

func (m *MemoryOTPStore) GetOTPChallenge(_ context.Context, challengeID string) (*models.OTPChallenge, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.challenges[challengeID]
	if !ok {
		return nil, fmt.Errorf("otp challenge not found")
	}
	cp := c
	return &cp, nil
}

func (m *MemoryOTPStore) UpdateOTPChallenge(_ context.Context, challenge models.OTPChallenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[challenge.ID] = challenge
	return nil
}

func (m *MemoryOTPStore) InvalidateActiveOTPChallenges(_ context.Context, firebaseUID, email string, purpose models.OTPPurpose) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	targetEmail := strings.ToLower(strings.TrimSpace(email))
	for id, c := range m.challenges {
		if c.Purpose != purpose || c.Invalidated || c.UsedAt != nil {
			continue
		}
		if firebaseUID != "" && c.FirebaseUID == firebaseUID {
			c.Invalidated = true
			m.challenges[id] = c
			continue
		}
		if targetEmail != "" && strings.EqualFold(c.Email, targetEmail) {
			c.Invalidated = true
			m.challenges[id] = c
		}
	}
	return nil
}

func (m *MemoryOTPStore) GetLatestOTPChallenge(_ context.Context, firebaseUID, email string, purpose models.OTPPurpose) (*models.OTPChallenge, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	targetEmail := strings.ToLower(strings.TrimSpace(email))
	var latest *models.OTPChallenge
	for _, c := range m.challenges {
		if c.Purpose != purpose {
			continue
		}
		match := (firebaseUID != "" && c.FirebaseUID == firebaseUID) ||
			(targetEmail != "" && strings.EqualFold(c.Email, targetEmail))
		if !match {
			continue
		}
		if latest == nil || c.CreatedAt.After(latest.CreatedAt) {
			cp := c
			latest = &cp
		}
	}
	return latest, nil
}
