package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"backend/internal/models"
	"backend/internal/utils"
)

// CodeEmailSender abstracts transactional code-rotation email delivery (implemented by *EmailService).
type CodeEmailSender interface {
	SendCompanyCodeEmail(ctx context.Context, req CodeEmailRequest) (string, error)
}

// RotationLogStore abstracts persistence of code rotation logs (implemented by *repositories.FirestoreMemberRepo).
type RotationLogStore interface {
	RecordCodeRotationLog(ctx context.Context, logEntry models.CodeRotationLog) error
}

// CodeRotationResult summarizes a completed routine or manual code rotation cycle.
type CodeRotationResult struct {
	CompanyID            string                  `json:"company_id"`
	RotationType         models.CodeRotationType `json:"rotation_type"`
	CycleID              string                  `json:"cycle_id"`
	CodeHash             string                  `json:"-"`
	RecipientCount       int                     `json:"recipient_count"`
	SentCount            int                     `json:"sent_count"`
	FailedRecipients     []string                `json:"failed_recipients,omitempty"`
	RequiresAdminRelogin bool                    `json:"requires_admin_relogin"`
	RequiresStaffRelogin bool                    `json:"requires_staff_relogin"`
	ExpiresAt            *time.Time              `json:"expires_at,omitempty"`
}

// CodeRotationService handles both routine (7-day) and manual anti-leak company code rotations.
type CodeRotationService struct {
	pepper       string
	rotationDays int
	mailer       CodeEmailSender
	logStore     RotationLogStore
}

// NewCodeRotationService constructs a CodeRotationService.
func NewCodeRotationService(pepper string, rotationDays int, mailer CodeEmailSender, logStore RotationLogStore) *CodeRotationService {
	if rotationDays <= 0 {
		rotationDays = 7
	}
	return &CodeRotationService{
		pepper:       pepper,
		rotationDays: rotationDays,
		mailer:       mailer,
		logStore:     logStore,
	}
}

// RotateRoutine creates a new 7-day routine code, broadcasts to admin + all active staff,
// and marks BOTH admin and staff as requiring re-login/verification.
func (s *CodeRotationService) RotateRoutine(
	ctx context.Context,
	companyID, companyName string,
	recipients []string,
) (*CodeRotationResult, error) {
	return s.rotate(ctx, models.RotationRoutine7d, companyID, companyName, "scheduler", recipients)
}

// RotateManual creates a new emergency anti-leak code triggered by an admin,
// broadcasts to active recipients, and requires ONLY staff to re-login (admin stays logged in).
func (s *CodeRotationService) RotateManual(
	ctx context.Context,
	companyID, companyName, triggeredByCode string,
	recipients []string,
) (*CodeRotationResult, error) {
	return s.rotate(ctx, models.RotationManualAntiLeak, companyID, companyName, triggeredByCode, recipients)
}

func (s *CodeRotationService) rotate(
	ctx context.Context,
	rotType models.CodeRotationType,
	companyID, companyName, triggeredByCode string,
	recipients []string,
) (*CodeRotationResult, error) {
	if strings.TrimSpace(companyID) == "" {
		return nil, fmt.Errorf("company_id is required")
	}
	if strings.TrimSpace(s.pepper) == "" {
		return nil, fmt.Errorf("CODE_PEPPER is required for code rotation")
	}

	plaintextCode, err := generateAccessCode()
	if err != nil {
		return nil, fmt.Errorf("generate access code: %w", err)
	}
	cycleID, err := generateCycleID(rotType)
	if err != nil {
		return nil, fmt.Errorf("generate cycle_id: %w", err)
	}

	codeHash := utils.HashCompanyCode(plaintextCode, s.pepper)

	result := &CodeRotationResult{
		CompanyID:            companyID,
		RotationType:         rotType,
		CycleID:              cycleID,
		CodeHash:             codeHash,
		RecipientCount:       len(recipients),
		RequiresAdminRelogin: rotType == models.RotationRoutine7d,
		RequiresStaffRelogin: true,
	}
	if rotType == models.RotationRoutine7d {
		exp := time.Now().UTC().Add(time.Duration(s.rotationDays) * 24 * time.Hour)
		result.ExpiresAt = &exp
	}

	if s.mailer != nil {
		for _, email := range recipients {
			_, sendErr := s.mailer.SendCompanyCodeEmail(ctx, CodeEmailRequest{
				CompanyID:      companyID,
				CompanyName:    companyName,
				CycleID:        cycleID,
				RecipientEmail: email,
				RotationType:   rotType,
				PlaintextCode:  plaintextCode,
			})
			if sendErr != nil {
				result.FailedRecipients = append(result.FailedRecipients, email)
				continue
			}
			result.SentCount++
		}
	}

	if s.logStore != nil {
		if err := s.logStore.RecordCodeRotationLog(ctx, models.CodeRotationLog{
			CompanyID:       companyID,
			RotationType:    rotType,
			CycleID:         cycleID,
			TriggeredByCode: triggeredByCode,
			RecipientCount:  result.SentCount,
			CreatedAt:       time.Now().UTC(),
		}); err != nil {
			return result, fmt.Errorf("record rotation log: %w", err)
		}
	}

	return result, nil
}

func generateAccessCode() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ARUNA-" + strings.ToUpper(hex.EncodeToString(b)), nil
}

func generateCycleID(rotType models.CodeRotationType) (string, error) {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	prefix := "routine"
	if rotType == models.RotationManualAntiLeak {
		prefix = "manual"
	}
	return fmt.Sprintf("%s-%s-%s", prefix, time.Now().UTC().Format("20060102"), hex.EncodeToString(b)), nil
}
