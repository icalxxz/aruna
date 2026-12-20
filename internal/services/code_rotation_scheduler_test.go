package services

import (
	"context"
	"testing"
	"time"

	"backend/internal/models"
)

type stubCompanyRotationStore struct {
	companies  []models.CompanyProfile
	recipients map[string][]string
	saved      map[string]models.CompanyProfile
}

func (s *stubCompanyRotationStore) ListCompanies(_ context.Context) ([]models.CompanyProfile, error) {
	return s.companies, nil
}

func (s *stubCompanyRotationStore) ListBroadcastRecipients(_ context.Context, companyID string) ([]string, error) {
	return s.recipients[companyID], nil
}

func (s *stubCompanyRotationStore) SaveCompany(_ context.Context, company models.CompanyProfile) error {
	s.saved[company.ID] = company
	return nil
}

func TestCodeRotationSchedulerRunsOnlyDueCompanies(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	past := now.Add(-1 * time.Hour)
	future := now.Add(48 * time.Hour)

	store := &stubCompanyRotationStore{
		companies: []models.CompanyProfile{
			{ID: "due-comp", Name: "Due Co", CodeExpiresAt: &past},
			{ID: "fresh-comp", Name: "Fresh Co", CodeExpiresAt: &future},
		},
		recipients: map[string][]string{
			"due-comp":   {"admin@due.co", "staff@due.co"},
			"fresh-comp": {"admin@fresh.co"},
		},
		saved: make(map[string]models.CompanyProfile),
	}

	mailer := &stubMailer{}
	logStore := &stubLogStore{}
	rotSvc := NewCodeRotationService("pepper", 7, mailer, logStore)
	sched := NewCodeRotationScheduler(rotSvc, store, time.Hour)
	sched.nowFn = func() time.Time { return now }

	count, err := sched.RunDueRotations(context.Background())
	if err != nil {
		t.Fatalf("RunDueRotations failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("rotated = %d, want 1", count)
	}
	if _, ok := store.saved["due-comp"]; !ok {
		t.Error("expected due-comp to be rotated and saved")
	}
	if _, ok := store.saved["fresh-comp"]; ok {
		t.Error("fresh-comp should not have been rotated")
	}
	if len(mailer.sent) != 2 {
		t.Errorf("expected 2 emails sent for due-comp, got %d", len(mailer.sent))
	}
	if len(logStore.logs) != 1 {
		t.Errorf("expected 1 rotation log, got %d", len(logStore.logs))
	}
}
