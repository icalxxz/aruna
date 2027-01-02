package ai

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const encryptedSecretPrefix = "enc:v1:"

// ErrEncryptionKeyMissing is returned when AES-256-GCM encryption/decryption is required
// but AI_KEY_ENCRYPTION_KEY is not configured.
var ErrEncryptionKeyMissing = errors.New("AI_KEY_ENCRYPTION_KEY belum dikonfigurasi")

// ParseEncryptionKey parses a 32-byte AES-256 key encoded as either 64-character hex
// or standard/raw base64.
func ParseEncryptionKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrEncryptionKeyMissing
	}
	if len(trimmed) == 64 {
		if key, err := hex.DecodeString(trimmed); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	if key, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(key) == 32 {
		return key, nil
	}
	if key, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(key) == 32 {
		return key, nil
	}
	return nil, fmt.Errorf("AI_KEY_ENCRYPTION_KEY harus berupa 32-byte hex (64 karakter) atau base64")
}

// EncryptSecret encrypts a secret string with AES-256-GCM and prefixes it with "enc:v1:".
// Empty input is returned as empty string.
func EncryptSecret(key []byte, plaintext string) (string, error) {
	trimmed := strings.TrimSpace(plaintext)
	if trimmed == "" {
		return "", nil
	}
	if len(key) != 32 {
		return "", ErrEncryptionKeyMissing
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(trimmed), nil)
	return encryptedSecretPrefix + base64.StdEncoding.EncodeToString(ciphertext), nil
}

// DecryptSecret decrypts an "enc:v1:" AES-256-GCM value in memory.
// Values without the prefix are returned as-is for backward compatibility with legacy plaintext records.
func DecryptSecret(key []byte, stored string) (string, error) {
	trimmed := strings.TrimSpace(stored)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, encryptedSecretPrefix) {
		return trimmed, nil
	}
	if len(key) != 32 {
		return "", ErrEncryptionKeyMissing
	}
	encoded := strings.TrimPrefix(trimmed, encryptedSecretPrefix)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("invalid encrypted secret encoding")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize {
		return "", fmt.Errorf("invalid encrypted secret payload")
	}
	nonce, ciphertext := raw[:nonceSize], raw[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt secret (check AI_KEY_ENCRYPTION_KEY)")
	}
	return string(plaintext), nil
}

// IsEncryptedSecret reports whether stored already uses the AES-256-GCM envelope prefix.
func IsEncryptedSecret(stored string) bool {
	return strings.HasPrefix(strings.TrimSpace(stored), encryptedSecretPrefix)
}
