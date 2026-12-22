package utils

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
)

// Fixed namespace UUID for deterministically mapping legacy non-UUID company IDs
// (such as "comp-82f0d2cee69e") into stable RFC 4122 UUIDv5 values for PostgreSQL.
var arunaCompanyNamespace = [16]byte{
	0x6f, 0x3a, 0x9c, 0x1e, 0x4b, 0x2d, 0x5f, 0x80,
	0x9a, 0x14, 0x7c, 0x52, 0xde, 0x08, 0x31, 0x47,
}

// IsUUID reports whether s is a valid canonical 36-character UUID string.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// NewUUIDv4 generates a random RFC 4122 version 4 UUID string.
func NewUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate uuid v4: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return formatUUID(b), nil
}

// CompanyUUID normalizes a company ID for PostgreSQL UUID columns.
// Valid UUIDs are returned lowercase as-is; legacy non-UUID IDs (e.g. "comp-82f0d2cee69e")
// are deterministically mapped to a stable RFC 4122 UUIDv5.
func CompanyUUID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if IsUUID(trimmed) {
		return strings.ToLower(trimmed)
	}

	h := sha1.New()
	h.Write(arunaCompanyNamespace[:])
	h.Write([]byte(trimmed))
	sum := h.Sum(nil)

	var b [16]byte
	copy(b[:], sum[:16])
	b[6] = (b[6] & 0x0f) | 0x50 // version 5
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	var buf [36]byte
	hex.Encode(buf[0:8], b[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], b[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], b[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], b[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], b[10:16])
	return string(buf[:])
}
