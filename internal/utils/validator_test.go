package utils

import "testing"

func TestNormalizeDateYYYYMMDD(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"2026-12-26", "2026-12-26", false},
		{"26/12/2026", "2026-12-26", false},
		{"26-12-2026", "2026-12-26", false},
		{"", "", true},
		{"not-a-date", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeDateYYYYMMDD(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("NormalizeDateYYYYMMDD(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Fatalf("NormalizeDateYYYYMMDD(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeOptionalUUID(t *testing.T) {
	empty := "   "
	got, err := NormalizeOptionalUUID(&empty, "journal_id")
	if err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for empty string, got (%v, %v)", got, err)
	}

	valid := "550E8400-E29B-41D4-A716-446655440000"
	got, err = NormalizeOptionalUUID(&valid, "journal_id")
	if err != nil || got == nil || *got != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("expected lowercase UUID, got (%v, %v)", got, err)
	}

	bad := "26/12/2026"
	if _, err := NormalizeOptionalUUID(&bad, "journal_id"); err == nil {
		t.Fatalf("expected error for non-UUID %q", bad)
	}
}
