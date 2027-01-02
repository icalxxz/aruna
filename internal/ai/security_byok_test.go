package ai

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func TestEncryptDecryptSecretAndLegacyCompatibility(t *testing.T) {
	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	hexKey, err := ParseEncryptionKey(hex.EncodeToString(rawKey))
	if err != nil {
		t.Fatalf("parse hex key: %v", err)
	}
	b64Key, err := ParseEncryptionKey(base64.StdEncoding.EncodeToString(rawKey))
	if err != nil {
		t.Fatalf("parse base64 key: %v", err)
	}

	plain := "AIzaSyTestSecretKey1234567890"
	enc, err := EncryptSecret(hexKey, plain)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(enc, "enc:v1:") || strings.Contains(enc, plain) {
		t.Fatalf("unexpected encrypted envelope: %q", enc)
	}

	dec, err := DecryptSecret(b64Key, enc)
	if err != nil {
		t.Fatalf("decrypt with equivalent base64 key: %v", err)
	}
	if dec != plain {
		t.Fatalf("got %q, want %q", dec, plain)
	}

	// Legacy plaintext compatibility
	legacy := "legacy-plaintext-key-12345"
	decLegacy, err := DecryptSecret(hexKey, legacy)
	if err != nil || decLegacy != legacy {
		t.Fatalf("legacy decrypt mismatch: val=%q err=%v", decLegacy, err)
	}

	if _, err := ParseEncryptionKey("too-short"); err == nil {
		t.Fatal("expected error for invalid encryption key")
	}
}

func TestValidateCustomBaseURLAntiSSRF(t *testing.T) {
	cases := []struct {
		url        string
		allowLocal bool
		wantErr    bool
	}{
		{"", false, false},
		{"http://api.openai.com/v1", false, true},
		{"https://127.0.0.1/v1", false, true},
		{"https://localhost:8080/v1", false, true},
		{"http://169.254.169.254/latest/meta-data", true, true},
		{"https://169.254.169.254/latest/meta-data", false, true},
		{"https://metadata.google.internal/computeMetadata/v1", true, true},
		{"https://10.0.0.5/v1", false, true},
		{"https://192.168.1.10/v1", false, true},
		{"https://user:pass@example.com/v1", false, true},
		{"https://example.com/v1?foo=bar", false, true},
		{"http://localhost:11434/v1", true, false},
		{"http://192.168.1.10:11434/v1", true, false},
		{"https://8.8.8.8/v1", false, false},
	}

	for _, tc := range cases {
		_, err := ValidateCustomBaseURL(tc.url, tc.allowLocal)
		if tc.wantErr && err == nil {
			t.Errorf("ValidateCustomBaseURL(%q, allowLocal=%v) expected error, got nil", tc.url, tc.allowLocal)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("ValidateCustomBaseURL(%q, allowLocal=%v) unexpected error: %v", tc.url, tc.allowLocal, err)
		}
	}
}

func TestNewBYOKClientValidation(t *testing.T) {
	if _, err := NewBYOKClient("openai_compatible", "sk-test-1234567890", "my-model", "", 10*time.Second, 1, false); err == nil {
		t.Fatal("expected error when base URL missing for openai_compatible")
	}
	c, err := NewBYOKClient("openai_compatible", "sk-test-1234567890", "my-model", "http://localhost:11434/v1", 10*time.Second, 1, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !c.External() || c.Provider != "openai_compatible" || c.BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("unexpected client config: %+v", c)
	}
}
