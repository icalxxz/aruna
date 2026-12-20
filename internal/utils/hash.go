package utils

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// SHA256Hex computes the lowercase hex-encoded SHA-256 hash of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HashCompanyCode computes HMAC-SHA256 of a plaintext company access code using CODE_PEPPER.
func HashCompanyCode(code, pepper string) string {
	mac := hmac.New(sha256.New, []byte(pepper))
	mac.Write([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyCompanyCode performs a constant-time comparison between a plaintext code and stored HMAC hash.
func VerifyCompanyCode(code, pepper, expectedHex string) bool {
	actual := HashCompanyCode(code, pepper)
	return hmac.Equal([]byte(actual), []byte(strings.ToLower(strings.TrimSpace(expectedHex))))
}

// BuildIdempotencyKey creates the standard Resend Idempotency-Key per TRD v1.1:
// aruna-code/<company_id>/<cycle_id>/<recipient_email>
func BuildIdempotencyKey(companyID, cycleID, recipientEmail string) (string, error) {
	c := strings.TrimSpace(companyID)
	cy := strings.TrimSpace(cycleID)
	e := strings.ToLower(strings.TrimSpace(recipientEmail))
	if c == "" || cy == "" || e == "" {
		return "", fmt.Errorf("companyID, cycleID, and recipientEmail are required for Idempotency-Key")
	}
	return fmt.Sprintf("aruna-code/%s/%s/%s", c, cy, e), nil
}
