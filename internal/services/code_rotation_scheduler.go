package services

import (
	"context"
	"log"
	"time"

	"backend/internal/models"
)

// CompanyRotationStore provides company records and active broadcast recipients
// for the background routine code-rotation scheduler.
type CompanyRotationStore interface {
	ListCompanies(ctx context.Context) ([]models.CompanyProfile, error)
	ListBroadcastRecipients(ctx context.Context, companyID string) ([]string, error)
	SaveCompany(ctx context.Context, company models.CompanyProfile) error
}

// CodeRotationScheduler periodically checks companies whose routine access code has expired
// and triggers RotateRoutine (ROUTINE_CODE_ROTATION_DAYS).
type CodeRotationScheduler struct {
	rotationSvc   *CodeRotationService
	store         CompanyRotationStore
	checkInterval time.Duration
	nowFn         func() time.Time
}

// NewCodeRotationScheduler constructs a scheduler with the given check interval.
func NewCodeRotationScheduler(
	rotationSvc *CodeRotationService,
	store CompanyRotationStore,
	checkInterval time.Duration,
) *CodeRotationScheduler {
	if checkInterval <= 0 {
		checkInterval = 1 * time.Hour
	}
	return &CodeRotationScheduler{
		rotationSvc:   rotationSvc,
		store:         store,
		checkInterval: checkInterval,
		nowFn:         func() time.Time { return time.Now().UTC() },
	}
}

// Start runs the scheduler loop until ctx is cancelled.
func (s *CodeRotationScheduler) Start(ctx context.Context) {
	if s == nil || s.rotationSvc == nil || s.store == nil {
		return
	}
	ticker := time.NewTicker(s.checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if rotated, err := s.RunDueRotations(ctx); err != nil {
				log.Printf("code rotation scheduler error: %v", err)
			} else if rotated > 0 {
				log.Printf("code rotation scheduler rotated %d company code(s)", rotated)
			}
		}
	}
}

// RunDueRotations rotates codes for every company whose CodeExpiresAt is nil or <= now.
func (s *CodeRotationScheduler) RunDueRotations(ctx context.Context) (int, error) {
	companies, err := s.store.ListCompanies(ctx)
	if err != nil {
		return 0, err
	}

	now := s.nowFn()
	rotated := 0
	for _, company := range companies {
		if company.CodeExpiresAt != nil && now.Before(*company.CodeExpiresAt) {
			continue
		}

		recipients, err := s.store.ListBroadcastRecipients(ctx, company.ID)
		if err != nil {
			log.Printf("scheduler: list recipients failed for %s: %v", company.ID, err)
			continue
		}

		res, err := s.rotationSvc.RotateRoutine(ctx, company.ID, company.Name, recipients)
		if err != nil {
			log.Printf("scheduler: routine rotation failed for %s: %v", company.ID, err)
			continue
		}

		company.ActiveCodeHash = res.CodeHash
		company.CodeCycleID = res.CycleID
		company.CodeExpiresAt = res.ExpiresAt
		company.UpdatedAt = now
		if err := s.store.SaveCompany(ctx, company); err != nil {
			log.Printf("scheduler: failed to persist rotated code for %s: %v", company.ID, err)
			continue
		}
		rotated++
	}
	return rotated, nil
}
