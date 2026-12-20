package utils

import (
	"fmt"
	"strings"
)

// Money represents an exact monetary amount stored in integer minor units (NUMERIC(18, 2)).
// For example, 1234.56 is stored as 123456. Float64 is strictly forbidden.
type Money int64

// ParseMoney parses a decimal string (e.g. "1500", "1500.5", "1500.50", "-250.75")
// into exact minor units without using floating-point arithmetic.
func ParseMoney(raw string) (Money, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("amount cannot be empty")
	}

	negative := false
	if strings.HasPrefix(s, "-") {
		negative = true
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}

	if s == "" {
		return 0, fmt.Errorf("invalid amount: %q", raw)
	}

	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("invalid amount format: %q", raw)
	}

	wholeStr := parts[0]
	if wholeStr == "" {
		wholeStr = "0"
	}
	var whole int64
	for _, ch := range wholeStr {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("invalid digit in amount: %q", raw)
		}
		whole = whole*10 + int64(ch-'0')
	}

	var frac int64
	if len(parts) == 2 {
		fracStr := parts[1]
		if len(fracStr) > 2 {
			return 0, fmt.Errorf("amount supports at most 2 decimal places: %q", raw)
		}
		for _, ch := range fracStr {
			if ch < '0' || ch > '9' {
				return 0, fmt.Errorf("invalid fractional digit in amount: %q", raw)
			}
		}
		if len(fracStr) == 1 {
			fracStr += "0"
		}
		for _, ch := range fracStr {
			frac = frac*10 + int64(ch-'0')
		}
	}

	total := whole*100 + frac
	if negative {
		total = -total
	}
	return Money(total), nil
}

// String formats Money as an exact 2-decimal string (e.g. "1234.56" or "-25.00").
func (m Money) String() string {
	val := int64(m)
	sign := ""
	if val < 0 {
		sign = "-"
		val = -val
	}
	return fmt.Sprintf("%s%d.%02d", sign, val/100, val%100)
}

// IsBalanced returns true when total debit equals total credit and both are positive.
func IsBalanced(totalDebit, totalCredit Money) bool {
	return totalDebit == totalCredit && totalDebit > 0
}
