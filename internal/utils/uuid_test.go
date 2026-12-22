package utils

import "testing"

func TestUUIDHelpers(t *testing.T) {
	v4, err := NewUUIDv4()
	if err != nil {
		t.Fatalf("NewUUIDv4 failed: %v", err)
	}
	if !IsUUID(v4) {
		t.Fatalf("NewUUIDv4 produced invalid UUID: %q", v4)
	}
	if v4[14] != '4' {
		t.Fatalf("expected UUID version 4, got %q", v4)
	}

	// Valid UUID stays unchanged (lowercased).
	upper := "550E8400-E29B-41D4-A716-446655440000"
	if got := CompanyUUID(upper); got != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("expected valid UUID preserved, got %q", got)
	}

	// Legacy prefixed company ID maps deterministically to a valid UUIDv5.
	legacy := "comp-82f0d2cee69e"
	mapped1 := CompanyUUID(legacy)
	mapped2 := CompanyUUID(legacy)
	if !IsUUID(mapped1) {
		t.Fatalf("CompanyUUID(%q) produced invalid UUID: %q", legacy, mapped1)
	}
	if mapped1[14] != '5' {
		t.Fatalf("expected UUID version 5, got %q", mapped1)
	}
	if mapped1 != mapped2 {
		t.Fatalf("CompanyUUID is not deterministic: %q vs %q", mapped1, mapped2)
	}
	if mapped1 == CompanyUUID("comp-other") {
		t.Fatalf("distinct legacy IDs collided")
	}
}
