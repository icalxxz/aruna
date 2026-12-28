package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	"backend/internal/models"
	"backend/internal/utils"
)

// JournalRepository abstracts PostgreSQL ledger persistence so dual-approval
// and reversal rules remain testable without a live database.
type JournalRepository interface {
	GetJournalByID(ctx context.Context, companyID, journalID string) (*models.JournalEntry, error)
	ListJournals(ctx context.Context, companyID string) ([]models.JournalEntry, error)
	CreateJournal(ctx context.Context, entry *models.JournalEntry) error
	UpdateJournalStatus(ctx context.Context, companyID, journalID string, status models.JournalStatus, reason string) error
	UpsertApproval(ctx context.Context, approval models.JournalApproval) error
	ListApprovals(ctx context.Context, companyID, journalID string) ([]models.JournalApproval, error)
}

// JournalService enforces double-entry balance, dual-approval (admin + supervisor),
// supervisor veto, and reversal-based corrections for posted journals.
type JournalService struct {
	repo JournalRepository
}

// NewJournalService constructs a JournalService.
func NewJournalService(repo JournalRepository) *JournalService {
	return &JournalService{repo: repo}
}

// ValidateBalancedLines verifies >= 2 lines, single-sided debit/credit, and total debit == total credit > 0.
func ValidateBalancedLines(lines []models.JournalLine) (utils.Money, utils.Money, error) {
	if len(lines) < 2 {
		return 0, 0, fmt.Errorf("journal must have at least 2 lines")
	}
	var totalDebit, totalCredit utils.Money
	for i, l := range lines {
		if l.Debit < 0 || l.Credit < 0 {
			return 0, 0, fmt.Errorf("line[%d] debit/credit cannot be negative", i)
		}
		if (l.Debit > 0 && l.Credit > 0) || (l.Debit == 0 && l.Credit == 0) {
			return 0, 0, fmt.Errorf("line[%d] must have either positive debit or positive credit", i)
		}
		totalDebit += l.Debit
		totalCredit += l.Credit
	}
	if !utils.IsBalanced(totalDebit, totalCredit) {
		return totalDebit, totalCredit, fmt.Errorf("journal is unbalanced: debit=%s credit=%s",
			totalDebit.String(), totalCredit.String())
	}
	return totalDebit, totalCredit, nil
}

// List returns journals scoped to companyID.
func (s *JournalService) List(ctx context.Context, companyID string) ([]models.JournalEntry, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("journal repository not configured")
	}
	return s.repo.ListJournals(ctx, companyID)
}

// GetByID returns a single journal header with its lines scoped to companyID.
func (s *JournalService) GetByID(ctx context.Context, companyID, journalID string) (*models.JournalEntry, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("journal repository not configured")
	}
	return s.repo.GetJournalByID(ctx, companyID, journalID)
}

type journalUpdater interface {
	UpdateJournal(ctx context.Context, entry *models.JournalEntry) error
}

type journalDeleter interface {
	DeleteJournal(ctx context.Context, companyID, journalID string) error
}

// DeleteDraft enforces role-based deletion rules:
// - Staff: only own draft journals (blocked on pending_review, rejected, posted, reversed).
// - Supervisor / Admin: non-posted journals (draft, rejected, pending_review); posted requires reversal.
func (s *JournalService) DeleteDraft(
	ctx context.Context,
	companyID, journalID string,
	actorRole models.Role,
	actorCode string,
) error {
	if s == nil || s.repo == nil {
		return fmt.Errorf("journal repository not configured")
	}
	deleter, ok := s.repo.(journalDeleter)
	if !ok {
		return fmt.Errorf("journal repository does not support deleting journals")
	}
	existing, err := s.repo.GetJournalByID(ctx, companyID, journalID)
	if err != nil {
		return err
	}
	if existing.Status == models.JournalPosted || existing.Status == models.JournalApprovedPosted || existing.Status == models.JournalReversed {
		return fmt.Errorf("cannot delete %s journal; use reversal instead", existing.Status)
	}
	if actorRole == models.RoleStaff {
		if existing.Status != models.JournalDraft && existing.Status != models.JournalNeedsRevision {
			return fmt.Errorf("forbidden: staff can only delete draft journals")
		}
		if existing.CreatedByCode != "" && !strings.EqualFold(existing.CreatedByCode, actorCode) {
			return fmt.Errorf("forbidden: staff can only delete their own draft journals")
		}
	}
	if actorRole == models.RoleSupervisor {
		return fmt.Errorf("forbidden: supervisor delete requires admin approval via /api/v1/change-requests")
	}
	return deleter.DeleteJournal(ctx, companyID, journalID)
}

// UpdateDraft updates a draft or rejected journal so staff can revise and resubmit it.
func (s *JournalService) UpdateDraft(
	ctx context.Context,
	entry *models.JournalEntry,
	actorRole models.Role,
	actorCode string,
) (*models.JournalEntry, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("journal repository not configured")
	}
	updater, ok := s.repo.(journalUpdater)
	if !ok {
		return nil, fmt.Errorf("journal repository does not support draft updates")
	}
	if entry == nil || strings.TrimSpace(entry.ID) == "" || strings.TrimSpace(entry.CompanyID) == "" || strings.TrimSpace(entry.PeriodID) == "" {
		return nil, fmt.Errorf("company_id, journal_id, and period_id are required")
	}
	existing, err := s.repo.GetJournalByID(ctx, entry.CompanyID, entry.ID)
	if err != nil {
		return nil, err
	}
	if existing.Status != models.JournalDraft && existing.Status != models.JournalRejected && existing.Status != models.JournalNeedsRevision && existing.Status != models.JournalPendingSupervisorApproval {
		return nil, fmt.Errorf("cannot edit journal with status %q", existing.Status)
	}
	if actorRole == models.RoleStaff {
		if existing.Status != models.JournalDraft && existing.Status != models.JournalRejected && existing.Status != models.JournalNeedsRevision {
			return nil, fmt.Errorf("forbidden: staff can only edit draft or needs_revision journals")
		}
		if existing.CreatedByCode != "" && !strings.EqualFold(existing.CreatedByCode, actorCode) {
			return nil, fmt.Errorf("forbidden: %s can only edit their own journal entries", actorRole)
		}
	}
	if _, _, err := ValidateBalancedLines(entry.Lines); err != nil {
		return nil, err
	}
	entry.Status = existing.Status
	entry.RejectionReason = existing.RejectionReason
	entry.CreatedByCode = existing.CreatedByCode
	entry.CreatedAt = existing.CreatedAt
	entry.UpdatedAt = time.Now().UTC()
	if err := updater.UpdateJournal(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

// CreateDraft validates basic fields and stores a journal in draft status.
func (s *JournalService) CreateDraft(ctx context.Context, entry *models.JournalEntry) error {
	if s == nil || s.repo == nil {
		return fmt.Errorf("journal repository not configured")
	}
	if entry == nil || strings.TrimSpace(entry.CompanyID) == "" || strings.TrimSpace(entry.PeriodID) == "" {
		return fmt.Errorf("company_id and period_id are required")
	}
	if _, _, err := ValidateBalancedLines(entry.Lines); err != nil {
		return err
	}
	now := time.Now().UTC()
	entry.Status = models.JournalDraft
	entry.CreatedAt = now
	entry.UpdatedAt = now
	return s.repo.CreateJournal(ctx, entry)
}

// Submit moves a draft or rejected journal into pending_review after re-checking balance.
func (s *JournalService) Submit(ctx context.Context, companyID, journalID string) (*models.JournalEntry, error) {
	return s.SubmitWithActor(ctx, companyID, journalID, models.RoleAdmin, "")
}

// SubmitWithActor enforces ownership so staff/supervisor can only submit their own draft/rejected entries.
func (s *JournalService) SubmitWithActor(
	ctx context.Context,
	companyID, journalID string,
	actorRole models.Role,
	actorCode string,
) (*models.JournalEntry, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("journal repository not configured")
	}
	entry, err := s.repo.GetJournalByID(ctx, companyID, journalID)
	if err != nil {
		return nil, err
	}
	if entry.Status != models.JournalDraft && entry.Status != models.JournalRejected && entry.Status != models.JournalNeedsRevision {
		return nil, fmt.Errorf("cannot submit journal with status %q", entry.Status)
	}
	if actorRole == models.RoleStaff &&
		entry.CreatedByCode != "" &&
		!strings.EqualFold(entry.CreatedByCode, actorCode) {
		return nil, fmt.Errorf("forbidden: %s can only submit their own journal entries", actorRole)
	}
	if _, _, err := ValidateBalancedLines(entry.Lines); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateJournalStatus(ctx, companyID, journalID, models.JournalPendingSupervisorApproval, ""); err != nil {
		return nil, err
	}
	entry.Status = models.JournalPendingSupervisorApproval
	entry.RejectionReason = ""
	return entry, nil
}

// DecideApproval enforces Supervisor-as-gatekeeper flow with Segregation of Duties:
//   - Stage 1 (pending_supervisor_approval / legacy pending_review):
//     * Only Supervisor may ACC -> pending_admin_approval, or reject -> needs_revision (reason required).
//     * Admin CANNOT bypass Stage 1.
//     * Self-approval blocked when Supervisor is also the creator.
//   - Stage 2 (pending_admin_approval):
//     * Only Admin may ACC -> approved_posted, or reject -> rejected (reason required).
//     * Self-approval blocked when Admin is creator or Supervisor approver.
func (s *JournalService) DecideApproval(
	ctx context.Context,
	companyID, journalID string,
	approverRole models.Role,
	approverCode string,
	decision models.ApprovalDecision,
	reason string,
) (models.JournalStatus, error) {
	if s == nil || s.repo == nil {
		return "", fmt.Errorf("journal repository not configured")
	}
	if approverRole != models.RoleAdmin && approverRole != models.RoleSupervisor {
		return "", fmt.Errorf("forbidden: only admin or supervisor may approve/reject journals")
	}
	if decision != models.DecisionApproved && decision != models.DecisionRejected {
		return "", fmt.Errorf("invalid decision: %q", decision)
	}
	if decision == models.DecisionRejected && strings.TrimSpace(reason) == "" {
		return "", fmt.Errorf("rejection reason is required when rejecting a journal")
	}

	entry, err := s.repo.GetJournalByID(ctx, companyID, journalID)
	if err != nil {
		return "", err
	}

	// Stage 1: Supervisor gatekeeper queue
	if entry.Status == models.JournalPendingSupervisorApproval || entry.Status == models.JournalPendingReview {
		if approverRole != models.RoleSupervisor {
			return "", fmt.Errorf("gatekeeper: jurnal harus di-ACC oleh Supervisor terlebih dahulu sebelum masuk antrean Admin")
		}
		if decision == models.DecisionApproved && entry.CreatedByCode != "" && approverCode != "" && strings.EqualFold(entry.CreatedByCode, approverCode) {
			return "", fmt.Errorf("forbidden: segregation of duties mencegah self-approval oleh pembuat jurnal")
		}
		approval := models.JournalApproval{
			CompanyID:    companyID,
			JournalID:    journalID,
			ApproverRole: approverRole,
			ApproverCode: approverCode,
			Decision:     decision,
			Reason:       strings.TrimSpace(reason),
			DecidedAt:    time.Now().UTC(),
		}
		if err := s.repo.UpsertApproval(ctx, approval); err != nil {
			return "", err
		}
		if decision == models.DecisionRejected {
			if err := s.repo.UpdateJournalStatus(ctx, companyID, journalID, models.JournalNeedsRevision, approval.Reason); err != nil {
				return "", err
			}
			return models.JournalNeedsRevision, nil
		}
		if _, _, err := ValidateBalancedLines(entry.Lines); err != nil {
			return "", err
		}
		if err := s.repo.UpdateJournalStatus(ctx, companyID, journalID, models.JournalPendingAdminApproval, ""); err != nil {
			return "", err
		}
		return models.JournalPendingAdminApproval, nil
	}

	// Stage 2: Admin final approval queue (only after Supervisor ACC)
	if entry.Status == models.JournalPendingAdminApproval {
		if approverRole != models.RoleAdmin {
			return "", fmt.Errorf("forbidden: hanya Admin yang berwenang melakukan ACC final & posting")
		}
		if decision == models.DecisionApproved {
			if entry.CreatedByCode != "" && approverCode != "" && strings.EqualFold(entry.CreatedByCode, approverCode) {
				return "", fmt.Errorf("forbidden: segregation of duties mencegah self-approval oleh pembuat jurnal")
			}
			existingApprovals, _ := s.repo.ListApprovals(ctx, companyID, journalID)
			for _, a := range existingApprovals {
				if a.ApproverRole == models.RoleSupervisor && a.ApproverCode != "" && approverCode != "" && strings.EqualFold(a.ApproverCode, approverCode) {
					return "", fmt.Errorf("forbidden: segregation of duties mencegah Supervisor sekaligus melakukan ACC final Admin")
				}
			}
		}
		approval := models.JournalApproval{
			CompanyID:    companyID,
			JournalID:    journalID,
			ApproverRole: approverRole,
			ApproverCode: approverCode,
			Decision:     decision,
			Reason:       strings.TrimSpace(reason),
			DecidedAt:    time.Now().UTC(),
		}
		if err := s.repo.UpsertApproval(ctx, approval); err != nil {
			return "", err
		}
		if decision == models.DecisionRejected {
			if err := s.repo.UpdateJournalStatus(ctx, companyID, journalID, models.JournalRejected, approval.Reason); err != nil {
				return "", err
			}
			return models.JournalRejected, nil
		}
		if _, _, err := ValidateBalancedLines(entry.Lines); err != nil {
			return "", err
		}
		if err := s.repo.UpdateJournalStatus(ctx, companyID, journalID, models.JournalApprovedPosted, ""); err != nil {
			return "", err
		}
		return models.JournalApprovedPosted, nil
	}

	return "", fmt.Errorf("journal must be in pending_supervisor_approval or pending_admin_approval to record decision (current: %q)", entry.Status)
}

// BuildReversal creates a reversal draft by swapping debit/credit on every line of a posted journal.
func (s *JournalService) BuildReversal(
	ctx context.Context,
	companyID, journalID, createdByCode, reversalNumber string,
) (*models.JournalEntry, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("journal repository not configured")
	}
	orig, err := s.repo.GetJournalByID(ctx, companyID, journalID)
	if err != nil {
		return nil, err
	}
	if orig.Status != models.JournalPosted && orig.Status != models.JournalApprovedPosted {
		return nil, fmt.Errorf("only posted journals can be reversed (current: %q)", orig.Status)
	}

	reversedLines := make([]models.JournalLine, len(orig.Lines))
	for i, l := range orig.Lines {
		reversedLines[i] = models.JournalLine{
			CompanyID:   companyID,
			AccountID:   l.AccountID,
			Description: "Reversal: " + l.Description,
			Debit:       l.Credit,
			Credit:      l.Debit,
		}
	}

	origID := orig.ID
	now := time.Now().UTC()
	reversal := &models.JournalEntry{
		CompanyID:     companyID,
		PeriodID:      orig.PeriodID,
		JournalNumber: reversalNumber,
		EntryDate:     now,
		Description:   "Reversal of " + orig.JournalNumber,
		Status:        models.JournalDraft,
		ReversalOfID:  &origID,
		CreatedByCode: createdByCode,
		Lines:         reversedLines,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := s.repo.CreateJournal(ctx, reversal); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateJournalStatus(ctx, companyID, journalID, models.JournalReversed, ""); err != nil {
		return nil, err
	}
	return reversal, nil
}
