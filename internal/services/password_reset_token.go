package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"backend/internal/models"
)

const defaultPasswordResetTokenTTL = 10 * time.Minute

var (
	ErrResetTokenInvalid = errors.New("token reset tidak valid atau sudah tidak berlaku")
	ErrResetTokenExpired = errors.New("sesi reset kata sandi telah kedaluwarsa, silakan ulangi dari awal")
	ErrResetTokenUsed    = errors.New("token reset sudah pernah digunakan")
)

// PasswordResetTokenStore abstracts persistence of hashed password reset tokens.
type PasswordResetTokenStore interface {
	SavePasswordResetToken(ctx context.Context, token models.PasswordResetToken) error
	GetPasswordResetToken(ctx context.Context, tokenHash string) (*models.PasswordResetToken, error)
	DeletePasswordResetToken(ctx context.Context, tokenHash string) error
}

// PasswordResetTokenService issues and consumes short-lived single-use reset tokens.
// Only the SHA-256 hash of each token is persisted.
type PasswordResetTokenService struct {
	store   PasswordResetTokenStore
	ttl     time.Duration
	nowFunc func() time.Time
}

// NewPasswordResetTokenService constructs a PasswordResetTokenService.
func NewPasswordResetTokenService(store PasswordResetTokenStore, ttl time.Duration) *PasswordResetTokenService {
	if store == nil {
		store = NewMemoryPasswordResetTokenStore()
	}
	if ttl <= 0 {
		ttl = defaultPasswordResetTokenTTL
	}
	return &PasswordResetTokenService{
		store:   store,
		ttl:     ttl,
		nowFunc: func() time.Time { return time.Now().UTC() },
	}
}

// Issue generates a cryptographically random 32-byte reset token, stores only its SHA-256 hash,
// and returns the raw token + expiry timestamp for the one-time response to the client.
func (s *PasswordResetTokenService) Issue(ctx context.Context, firebaseUID, email string) (string, time.Time, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, fmt.Errorf("generate reset token: %w", err)
	}
	rawToken := base64.RawURLEncoding.EncodeToString(buf)
	now := s.nowFunc()
	expiresAt := now.Add(s.ttl)

	rec := models.PasswordResetToken{
		TokenHash:   hashResetToken(rawToken),
		FirebaseUID: strings.TrimSpace(firebaseUID),
		Email:       strings.ToLower(strings.TrimSpace(email)),
		ExpiresAt:   expiresAt,
		CreatedAt:   now,
	}
	if err := s.store.SavePasswordResetToken(ctx, rec); err != nil {
		return "", time.Time{}, fmt.Errorf("save reset token: %w", err)
	}
	return rawToken, expiresAt, nil
}

// Validate checks that the token exists, matches the email, is unused, and has not expired.
// It does NOT delete the token yet so password validation errors can be retried cleanly.
func (s *PasswordResetTokenService) Validate(ctx context.Context, email, rawToken string) (*models.PasswordResetToken, error) {
	cleanToken := strings.TrimSpace(rawToken)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanToken == "" || normalizedEmail == "" {
		return nil, ErrResetTokenInvalid
	}

	tokenHash := hashResetToken(cleanToken)
	rec, err := s.store.GetPasswordResetToken(ctx, tokenHash)
	if err != nil || rec == nil {
		return nil, ErrResetTokenInvalid
	}
	if !strings.EqualFold(rec.Email, normalizedEmail) {
		return nil, ErrResetTokenInvalid
	}
	if rec.UsedAt != nil {
		return nil, ErrResetTokenUsed
	}
	if s.nowFunc().After(rec.ExpiresAt) {
		_ = s.store.DeletePasswordResetToken(ctx, tokenHash)
		return nil, ErrResetTokenExpired
	}
	return rec, nil
}

// Consume immediately deletes the reset token so it cannot be reused.
func (s *PasswordResetTokenService) Consume(ctx context.Context, rawToken string) error {
	cleanToken := strings.TrimSpace(rawToken)
	if cleanToken == "" {
		return nil
	}
	return s.store.DeletePasswordResetToken(ctx, hashResetToken(cleanToken))
}

func hashResetToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// MemoryPasswordResetTokenStore is a thread-safe in-memory PasswordResetTokenStore for tests and fallback.
type MemoryPasswordResetTokenStore struct {
	mu     sync.RWMutex
	tokens map[string]models.PasswordResetToken
}

// NewMemoryPasswordResetTokenStore constructs an in-memory PasswordResetTokenStore.
func NewMemoryPasswordResetTokenStore() *MemoryPasswordResetTokenStore {
	return &MemoryPasswordResetTokenStore{
		tokens: make(map[string]models.PasswordResetToken),
	}
}

func (m *MemoryPasswordResetTokenStore) SavePasswordResetToken(_ context.Context, token models.PasswordResetToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[token.TokenHash] = token
	return nil
}

func (m *MemoryPasswordResetTokenStore) GetPasswordResetToken(_ context.Context, tokenHash string) (*models.PasswordResetToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.tokens[tokenHash]
	if !ok {
		return nil, fmt.Errorf("reset token not found")
	}
	cp := rec
	return &cp, nil
}

func (m *MemoryPasswordResetTokenStore) DeletePasswordResetToken(_ context.Context, tokenHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tokens, tokenHash)
	return nil
}
