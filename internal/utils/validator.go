package utils

import (
	"regexp"
	"strings"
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
