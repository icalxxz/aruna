package utils

import "testing"

func TestParseMoneyAndString(t *testing.T) {
	tests := []struct {
		input   string
		want    Money
		wantStr string
		wantErr bool
	}{
		{"0", 0, "0.00", false},
		{"1500", 150000, "1500.00", false},
		{"1500.5", 150050, "1500.50", false},
		{"1500.55", 150055, "1500.55", false},
		{"-250.05", -25005, "-250.05", false},
		{"+99.90", 9990, "99.90", false},
		{".75", 75, "0.75", false},
		{"", 0, "", true},
		{"12.345", 0, "", true},
		{"12.3.4", 0, "", true},
		{"abc", 0, "", true},
	}

	for _, tc := range tests {
		got, err := ParseMoney(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseMoney(%q) expected error, got %d", tc.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseMoney(%q) unexpected error: %v", tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseMoney(%q) = %d, want %d", tc.input, got, tc.want)
		}
		if got.String() != tc.wantStr {
			t.Errorf("Money(%d).String() = %q, want %q", got, got.String(), tc.wantStr)
		}
	}
}

func TestIsBalanced(t *testing.T) {
	if !IsBalanced(10000, 10000) {
		t.Error("expected equal positive debit/credit to be balanced")
	}
	if IsBalanced(0, 0) {
		t.Error("expected zero debit/credit not to be considered balanced for posting")
	}
	if IsBalanced(10000, 9999) {
		t.Error("expected unequal debit/credit not to be balanced")
	}
}

func TestHashAndIdempotencyKey(t *testing.T) {
	hash := HashCompanyCode("ARUNA-1234", "secret-pepper")
	if !IsValidSHA256(hash) {
		t.Fatalf("expected valid sha256 hex, got %q", hash)
	}
	if !VerifyCompanyCode("ARUNA-1234", "secret-pepper", hash) {
		t.Error("expected code verification to succeed")
	}
	if VerifyCompanyCode("WRONG-CODE", "secret-pepper", hash) {
		t.Error("expected wrong code verification to fail")
	}

	key, err := BuildIdempotencyKey("comp-1", "cycle-2026w51", "User@Aruna.org")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "aruna-code/comp-1/cycle-2026w51/user@aruna.org"
	if key != want {
		t.Errorf("BuildIdempotencyKey = %q, want %q", key, want)
	}
}
