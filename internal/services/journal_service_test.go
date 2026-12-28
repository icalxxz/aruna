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
		CreatedByCode: "STF-1",
		Lines: []models.JournalLine{
			{AccountID: "acc-cash", Debit: 100000},
			{AccountID: "acc-rev", Credit: 100000},
		},
	}

	if err := svc.CreateDraft(ctx, draft); err != nil {
		t.Fatalf("CreateDraft failed: %v", err)
	}
	sub, err := svc.SubmitWithActor(ctx, "comp-1", "j-1", models.RoleStaff, "STF-1")
	if err != nil || sub.Status != models.JournalPendingSupervisorApproval {
		t.Fatalf("Submit expected pending_supervisor_approval, got %q err=%v", sub.Status, err)
	}

	// Admin CANNOT bypass Supervisor gatekeeper
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleAdmin, "ADM-1", models.DecisionApproved, ""); err == nil {
		t.Fatal("expected gatekeeper error when admin tries to approve before supervisor")
	}

	// Supervisor self-approval blocked (SoD)
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "STF-1", models.DecisionApproved, ""); err == nil {
		t.Fatal("expected SoD error when creator acts as supervisor approver")
	}

	// Supervisor request revision must require reason -> needs_revision
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionRejected, ""); err == nil {
		t.Fatal("expected error when rejecting without reason")
	}
	status, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionRejected, "Nominal belum sesuai faktur")
	if err != nil || status != models.JournalNeedsRevision {
		t.Fatalf("expected needs_revision after supervisor reject, got %q err=%v", status, err)
	}

	// Staff resubmits -> pending_supervisor_approval
	if _, err := svc.SubmitWithActor(ctx, "comp-1", "j-1", models.RoleStaff, "STF-1"); err != nil {
		t.Fatalf("resubmit failed: %v", err)
	}

	// Supervisor ACC -> pending_admin_approval
	status, err = svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionApproved, "")
	if err != nil || status != models.JournalPendingAdminApproval {
		t.Fatalf("expected pending_admin_approval after supervisor ACC, got %q err=%v", status, err)
	}

	// Supervisor CANNOT perform final Admin posting
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleSupervisor, "SUP-1", models.DecisionApproved, ""); err == nil {
		t.Fatal("expected error when supervisor tries final ACC/post")
	}

	// Admin self-approval blocked if same code as Supervisor
	if _, err := svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleAdmin, "SUP-1", models.DecisionApproved, ""); err == nil {
		t.Fatal("expected SoD error when supervisor also attempts final admin ACC")
	}

	// Distinct Admin final ACC -> approved_posted
	status, err = svc.DecideApproval(ctx, "comp-1", "j-1", models.RoleAdmin, "ADM-1", models.DecisionApproved, "")
	if err != nil || status != models.JournalApprovedPosted {
		t.Fatalf("expected approved_posted after admin ACC, got %q err=%v", status, err)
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
