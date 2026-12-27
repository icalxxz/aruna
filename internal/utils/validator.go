package utils

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)
	shaRegex   = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// IsValidEmail validates basic email format.
func IsValidEmail(email string) bool {
	return emailRegex.MatchString(strings.TrimSpace(email))
}

// IsValidSHA256 checks whether s is a 64-character hex string.
func IsValidSHA256(s string) bool {
	return shaRegex.MatchString(strings.TrimSpace(s))
}

// IsNonEmpty checks that s contains non-whitespace characters.
func IsNonEmpty(s string) bool {
	return strings.TrimSpace(s) != ""
}

// NormalizeDateYYYYMMDD parses YYYY-MM-DD, DD/MM/YYYY, or DD-MM-YYYY and returns canonical YYYY-MM-DD.
func NormalizeDateYYYYMMDD(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("date is required")
	}
	for _, layout := range []string{"2006-01-02", "02/01/2006", "02-01-2006"} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("invalid date format %q (expected YYYY-MM-DD or DD/MM/YYYY)", trimmed)
}

// NormalizeOptionalUUID converts empty/whitespace string pointers to nil and validates non-empty UUIDs.
func NormalizeOptionalUUID(ptr *string, field string) (*string, error) {
	if ptr == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*ptr)
	if trimmed == "" {
		return nil, nil
	}
	if !IsUUID(trimmed) {
		return nil, fmt.Errorf("%s must be a valid UUID (got %q)", field, trimmed)
	}
	lower := strings.ToLower(trimmed)
	return &lower, nil
}
