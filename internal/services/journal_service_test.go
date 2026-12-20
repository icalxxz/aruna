package services

import (
	"context"
	"fmt"
	"testing"

	"backend/internal/models"
)

type memJournalRepo struct {
	journals  map[string]*models.JournalEntry
	approvals map[string][]models.JournalApproval
}

func newMemJournalRepo() *memJournalRepo {
	return &memJournalRepo{
		journals:  make(map[string]*models.JournalEntry),
		approvals: make(map[string][]models.JournalApproval),
	}
}

func (m *memJournalRepo) GetJournalByID(_ context.Context, _, id string) (*models.JournalEntry, error) {
	j, ok := m.journals[id]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	cp := *j
	return &cp, nil
}

func (m *memJournalRepo) ListJournals(_ context.Context, _ string) ([]models.JournalEntry, error) {
	out := make([]models.JournalEntry, 0, len(m.journals))
	for _, j := range m.journals {
		out = append(out, *j)
	}
	return out, nil
}

func (m *memJournalRepo) CreateJournal(_ context.Context, e *models.JournalEntry) error {
	if e.ID == "" {
		e.ID = fmt.Sprintf("j-%d", len(m.journals)+1)
	}
	cp := *e
	m.journals[e.ID] = &cp
	return nil
}

func (m *memJournalRepo) UpdateJournalStatus(_ context.Context, _, id string, status models.JournalStatus, reason string) error {
	m.journals[id].Status = status
	m.journals[id].RejectionReason = reason
	return nil
}

func (m *memJournalRepo) UpsertApproval(_ context.Context, a models.JournalApproval) error {
	list := m.approvals[a.JournalID]
	for i, existing := range list {
		if existing.ApproverRole == a.ApproverRole {
			list[i] = a
			m.approvals[a.JournalID] = list
			return nil
		}
	}
	m.approvals[a.JournalID] = append(list, a)
	return nil
}

func (m *memJournalRepo) ListApprovals(_ context.Context, _, id string) ([]models.JournalApproval, error) {
	return m.approvals[id], nil
}

func TestDualApprovalAndReversalLifecycle(t *testing.T) {
	repo := newMemJournalRepo()
	svc := NewJournalService(repo)
	ctx := context.Background()

	draft := &models.JournalEntry{
		ID:            "j-1",
		CompanyID:     "comp-1",
		PeriodID:      "p-1",
		JournalNumber: "JRN-001",
		Description:   "Penjualan tunai",
		Lines: []models.JournalLine{
			{AccountID: "acc-cash", Debit: 100000},
			{AccountID: "acc-rev", Credit: 100000},
		},
	}

	if err := svc.CreateDraft(ctx, draft); err != nil {
		t.Fatalf("CreateDraft failed: %v", err)
	}
	if _, err := svc.Submit(ctx, "comp-1", "j-1"); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	// Admin approval alone must stay pending_review
	status, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleAdmin, "ADM-1", models.DecisionApproved, "")
	if err != nil || status != models.JournalPendingReview {
		t.Fatalf("expected pending_review after admin only, got %q err=%v", status, err)
	}

	// Supervisor veto must reject (and require reason)
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionRejected, ""); err == nil {
		t.Fatal("expected error when rejecting without reason")
	}
	status, err = svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionRejected, "Nominal belum sesuai faktur")
	if err != nil || status != models.JournalRejected {
		t.Fatalf("expected rejected after supervisor veto, got %q err=%v", status, err)
	}

	// Resubmit & both approve -> posted
	if _, err := svc.Submit(ctx, "comp-1", "j-1"); err != nil {
		t.Fatalf("resubmit failed: %v", err)
	}
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleAdmin, "ADM-1", models.DecisionApproved, ""); err != nil {
		t.Fatalf("admin approve failed: %v", err)
	}
	status, err = svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionApproved, "")
	if err != nil || status != models.JournalPosted {
		t.Fatalf("expected posted after dual approval, got %q err=%v", status, err)
	}

	// Reversal swaps debit/credit
	rev, err := svc.BuildReversal(ctx, "comp-1", "j-1", "ADM-1", "JRN-001-REV")
	if err != nil {
		t.Fatalf("BuildReversal failed: %v", err)
	}
	if rev.Lines[0].Credit != 100000 || rev.Lines[1].Debit != 100000 {
		t.Errorf("reversal lines not swapped correctly: %+v", rev.Lines)
	}
}
