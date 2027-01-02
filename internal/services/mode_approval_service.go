package services

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"backend/internal/models"
)

const (
	defaultModeOTPTTL            = 5 * time.Minute
	defaultModeOTPResendCooldown = 60 * time.Second
	defaultModeOTPMaxAttempts    = 5
	defaultModeOTPMaxResends     = 5
	defaultModeDualApprovalTTL   = 7 * 24 * time.Hour
)

var (
	ErrModeTermsRequired       = errors.New("persetujuan ketentuan (terms_version) wajib dicentang")
	ErrModeSameAsCurrent       = errors.New("mode tujuan harus berbeda dengan mode operasi saat ini")
	ErrModeRequestNotPending   = errors.New("permintaan tidak lagi dalam status menunggu")
	ErrModeWrongApprovalFlow   = errors.New("aksi ini tidak sesuai dengan alur persetujuan permintaan")
	ErrModeOnlyRequester       = errors.New("hanya pengaju permintaan yang dapat melakukan aksi ini")
	ErrModeSoDForbidden        = errors.New("persetujuan sendiri dilarang oleh kebijakan Segregation of Duties (SoD)")
	ErrModeOTPExpired          = errors.New("kode OTP perubahan mode sudah kedaluwarsa, silakan kirim ulang OTP")
	ErrModeOTPInvalid          = errors.New("kode OTP perubahan mode tidak valid")
	ErrModeOTPMaxAttempts      = errors.New("batas percobaan OTP tercapai, silakan kirim ulang OTP")
	ErrModeOTPResendCooldown   = errors.New("tunggu beberapa saat sebelum mengirim ulang OTP")
	ErrModeOTPMaxResends       = errors.New("batas pengiriman ulang OTP telah tercapai")
	ErrModeOTPEmailSendFailed  = errors.New("gagal mengirim email OTP perubahan mode")
	ErrModeAdminOnly           = errors.New("hanya admin/owner aktif yang dapat mengelola perubahan mode")
)

// ModeApprovalStore persists mode change requests and append-only consent logs.
type ModeApprovalStore interface {
	CreateRequest(ctx context.Context, req models.ModeChangeRequest) error
	GetRequestByID(ctx context.Context, companyID, reqID string) (*models.ModeChangeRequest, error)
	ListRequestsByCompany(ctx context.Context, companyID string) ([]models.ModeChangeRequest, error)
	UpdateRequest(ctx context.Context, req models.ModeChangeRequest) error
	AppendConsentLog(ctx context.Context, entry models.ModeConsentLog) error
	ListConsentLogsByCompany(ctx context.Context, companyID string) ([]models.ModeConsentLog, error)
}

// CompanyMemberLister reads company memberships (implemented by FirestoreMemberRepo).
type CompanyMemberLister interface {
	ListMembersByCompany(ctx context.Context, companyID, statusFilter string) ([]models.CompanyMember, error)
}

// ModeChangeOTPSender delivers 5-digit OTP emails for single_admin_otp mode changes.
type ModeChangeOTPSender interface {
	SendModeChangeOTPEmail(ctx context.Context, req ModeChangeOTPEmailRequest) (string, error)
}

// RequestMeta captures HTTP request provenance for append-only mode_consent_logs.
type RequestMeta struct {
	IPAddress string
	UserAgent string
}

// ModeApprovalListResult bundles requests, consent logs, and active admin metadata.
type ModeApprovalListResult struct {
	Requests           []models.ModeChangeRequest `json:"requests"`
	Logs               []models.ModeConsentLog    `json:"logs"`
	ActiveAdminCount   int                        `json:"active_admin_count"`
	CurrentMode        models.OperatingMode       `json:"current_mode"`
	TermsVersion       string                     `json:"terms_version"`
	PendingActionCount int                        `json:"pending_action_count"`
}

// ModeApprovalService orchestrates single_admin_otp and dual_approval (SoD) operating mode changes.
type ModeApprovalService struct {
	store          ModeApprovalStore
	memberLister   CompanyMemberLister
	enterpriseSvc  *EnterpriseService
	otpSender      ModeChangeOTPSender
	secret         string
	otpTTL         time.Duration
	resendCooldown time.Duration
	maxAttempts    int
	maxResends     int
	dualTTL        time.Duration
	nowFn          func() time.Time
}

// NewModeApprovalService constructs a ModeApprovalService.
func NewModeApprovalService(
	store ModeApprovalStore,
	memberLister CompanyMemberLister,
	enterpriseSvc *EnterpriseService,
	otpSender ModeChangeOTPSender,
	secret string,
) *ModeApprovalService {
	if store == nil {
		store = NewMemoryModeApprovalStore()
	}
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			trimmed = hex.EncodeToString(buf)
		} else {
			trimmed = "aruna-dev-mode-otp-secret"
		}
	}
	return &ModeApprovalService{
		store:          store,
		memberLister:   memberLister,
		enterpriseSvc:  enterpriseSvc,
		otpSender:      otpSender,
		secret:         trimmed,
		otpTTL:         defaultModeOTPTTL,
		resendCooldown: defaultModeOTPResendCooldown,
		maxAttempts:    defaultModeOTPMaxAttempts,
		maxResends:     defaultModeOTPMaxResends,
		dualTTL:        defaultModeDualApprovalTTL,
		nowFn:          func() time.Time { return time.Now().UTC() },
	}
}

func isAdminOrOwnerMember(m models.CompanyMember) bool {
	if !strings.EqualFold(strings.TrimSpace(string(m.Status)), string(models.MemberStatusActive)) {
		return false
	}
	if m.Role == models.RoleAdmin {
		return true
	}
	scope := strings.ToLower(strings.TrimSpace(m.RoleScope))
	return scope == models.RoleScopeOwner || scope == models.RoleScopeMainAdmin
}

func isAdminOrOwnerActor(actor models.AuthContext) bool {
	if actor.Status != models.MemberStatusActive {
		return false
	}
	if actor.Role == models.RoleAdmin {
		return true
	}
	scope := strings.ToLower(strings.TrimSpace(actor.RoleScope))
	return scope == models.RoleScopeOwner || scope == models.RoleScopeMainAdmin
}

// CountActiveAdmins counts distinct active admin/owner accounts for a company.
// Deduplicates by UID and lowercase email so duplicate membership entries never bypass OTP.
func (s *ModeApprovalService) CountActiveAdmins(ctx context.Context, companyID string) (int, error) {
	if s.memberLister == nil {
		return 1, nil
	}
	members, err := s.memberLister.ListMembersByCompany(ctx, companyID, string(models.MemberStatusActive))
	if err != nil {
		return 0, err
	}
	seenUIDs := make(map[string]struct{})
	seenEmails := make(map[string]struct{})
	count := 0
	for _, m := range members {
		if !isAdminOrOwnerMember(m) {
			continue
		}
		uid := strings.TrimSpace(m.FirebaseUID)
		email := normalizeIdentityEmail(m.Email)
		if uid != "" {
			if _, ok := seenUIDs[uid]; ok {
				continue
			}
		}
		if email != "" {
			if _, ok := seenEmails[email]; ok {
				continue
			}
		}
		if uid != "" {
			seenUIDs[uid] = struct{}{}
		}
		if email != "" {
			seenEmails[email] = struct{}{}
		}
		count++
	}
	if count < 1 {
		return 1, nil
	}
	return count, nil
}

func (s *ModeApprovalService) hashOTP(reqID, code string) string {
	mac := hmac.New(sha256.New, []byte(s.secret))
	mac.Write([]byte("mode-change:"))
	mac.Write([]byte(reqID))
	mac.Write([]byte(":"))
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *ModeApprovalService) appendLog(
	ctx context.Context,
	req models.ModeChangeRequest,
	actor models.AuthContext,
	action string,
	meta RequestMeta,
) {
	entry := models.ModeConsentLog{
		ID:           newUUID(),
		RequestID:    req.ID,
		CompanyID:    req.CompanyID,
		FromMode:     req.FromMode,
		ToMode:       req.ToMode,
		ActorUID:     strings.TrimSpace(actor.FirebaseUID),
		ActorEmail:   normalizeIdentityEmail(actor.Email),
		Role:         string(actor.Role),
		Action:       action,
		TermsVersion: req.TermsVersion,
		IPAddress:    strings.TrimSpace(meta.IPAddress),
		UserAgent:    strings.TrimSpace(meta.UserAgent),
		CreatedAt:    s.nowFn().UTC(),
	}
	_ = s.store.AppendConsentLog(ctx, entry)
}

func isSameActor(uidA, emailA, uidB, emailB string) bool {
	uA := strings.TrimSpace(uidA)
	uB := strings.TrimSpace(uidB)
	eA := normalizeIdentityEmail(emailA)
	eB := normalizeIdentityEmail(emailB)
	sameUID := uA != "" && uB != "" && uA == uB
	sameEmail := eA != "" && eB != "" && eA == eB
	return sameUID || sameEmail
}

// CreateRequest submits a new operating mode change request and chooses single_admin_otp vs dual_approval.
func (s *ModeApprovalService) CreateRequest(
	ctx context.Context,
	actor models.AuthContext,
	companyID string,
	toMode models.OperatingMode,
	termsVersion string,
	termsAccepted bool,
	note string,
	meta RequestMeta,
) (*models.ModeChangeRequest, int, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, 0, ErrModeAdminOnly
	}
	if !models.IsValidOperatingMode(toMode) {
		return nil, 0, fmt.Errorf("invalid operating_mode: %s", toMode)
	}
	if !termsAccepted {
		return nil, 0, ErrModeTermsRequired
	}
	cleanTerms := strings.TrimSpace(termsVersion)
	if cleanTerms == "" {
		cleanTerms = models.CurrentModeTermsVersion
	}

	fromMode := models.ModeLean
	if s.enterpriseSvc != nil {
		fromMode = s.enterpriseSvc.GetOperatingModeContext(ctx, companyID)
	}
	if fromMode == toMode {
		return nil, 0, ErrModeSameAsCurrent
	}

	adminCount, err := s.CountActiveAdmins(ctx, companyID)
	if err != nil {
		return nil, 0, fmt.Errorf("count active admins: %w", err)
	}

	now := s.nowFn().UTC()
	req := models.ModeChangeRequest{
		ID:               newUUID(),
		CompanyID:        companyID,
		FromMode:         string(fromMode),
		ToMode:           string(toMode),
		RequestedByUID:   strings.TrimSpace(actor.FirebaseUID),
		RequestedByEmail: normalizeIdentityEmail(actor.Email),
		TermsVersion:     cleanTerms,
		AcceptedAt:       now,
		DecisionNote:     strings.TrimSpace(note),
		OTPMaxAttempts:   s.maxAttempts,
		CreatedAt:        now,
	}

	if adminCount == 1 {
		req.ApprovalMode = models.ApprovalModeSingleAdminOTP
		req.Status = models.ModeReqAwaitingOTP
		req.ExpiresAt = now.Add(s.dualTTL)

		otpCode, err := GenerateNumericOTP5()
		if err != nil {
			return nil, adminCount, fmt.Errorf("generate otp: %w", err)
		}
		otpExp := now.Add(s.otpTTL)
		req.OTPHash = s.hashOTP(req.ID, otpCode)
		req.OTPExpiresAt = &otpExp
		req.OTPLastSentAt = &now
		req.OTPAttempts = 0
		req.OTPResendCount = 0

		if err := s.store.CreateRequest(ctx, req); err != nil {
			return nil, adminCount, err
		}
		if s.otpSender != nil && req.RequestedByEmail != "" {
			ttlMin := int(s.otpTTL.Minutes())
			if ttlMin < 1 {
				ttlMin = 1
			}
			if _, sendErr := s.otpSender.SendModeChangeOTPEmail(ctx, ModeChangeOTPEmailRequest{
				RequestID:      req.ID,
				ResendCount:    0,
				RecipientEmail: req.RequestedByEmail,
				FromMode:       req.FromMode,
				ToMode:         req.ToMode,
				OTPCode:        otpCode,
				TTLMinutes:     ttlMin,
			}); sendErr != nil {
				req.Status = models.ModeReqCancelled
				req.DecisionNote = "pengiriman email OTP gagal"
				_ = s.store.UpdateRequest(ctx, req)
				return nil, adminCount, fmt.Errorf("%w: %v", ErrModeOTPEmailSendFailed, sendErr)
			}
		}
		s.appendLog(ctx, req, actor, models.ModeConsentRequested, meta)
		return &req, adminCount, nil
	}

	// Dual approval (SoD) when active admin/owner >= 2
	req.ApprovalMode = models.ApprovalModeDualApproval
	req.Status = models.ModeReqPendingApproval
	req.ExpiresAt = now.Add(s.dualTTL)

	if err := s.store.CreateRequest(ctx, req); err != nil {
		return nil, adminCount, err
	}
	s.appendLog(ctx, req, actor, models.ModeConsentRequested, meta)
	return &req, adminCount, nil
}

// ListRequests lists requests and append-only consent logs for a company, auto-expiring overdue entries.
func (s *ModeApprovalService) ListRequests(ctx context.Context, actor models.AuthContext, companyID string) (*ModeApprovalListResult, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, ErrModeAdminOnly
	}
	reqs, err := s.store.ListRequestsByCompany(ctx, companyID)
	if err != nil {
		return nil, err
	}
	logs, err := s.store.ListConsentLogsByCompany(ctx, companyID)
	if err != nil {
		return nil, err
	}
	adminCount, err := s.CountActiveAdmins(ctx, companyID)
	if err != nil {
		adminCount = 1
	}
	currentMode := models.ModeLean
	if s.enterpriseSvc != nil {
		currentMode = s.enterpriseSvc.GetOperatingModeContext(ctx, companyID)
	}

	now := s.nowFn().UTC()
	pendingActionCount := 0
	for i := range reqs {
		r := &reqs[i]
		if (r.Status == models.ModeReqAwaitingOTP || r.Status == models.ModeReqPendingApproval) && now.After(r.ExpiresAt) {
			r.Status = models.ModeReqExpired
			_ = s.store.UpdateRequest(ctx, *r)
			continue
		}
		sameActor := isSameActor(actor.FirebaseUID, actor.Email, r.RequestedByUID, r.RequestedByEmail)
		if r.Status == models.ModeReqAwaitingOTP && sameActor {
			pendingActionCount++
		} else if r.Status == models.ModeReqPendingApproval && !sameActor {
			pendingActionCount++
		}
	}

	if reqs == nil {
		reqs = []models.ModeChangeRequest{}
	}
	if logs == nil {
		logs = []models.ModeConsentLog{}
	}
	return &ModeApprovalListResult{
		Requests:           reqs,
		Logs:               logs,
		ActiveAdminCount:   adminCount,
		CurrentMode:        currentMode,
		TermsVersion:       models.CurrentModeTermsVersion,
		PendingActionCount: pendingActionCount,
	}, nil
}

// VerifyOTP validates the 5-digit OTP for single_admin_otp and applies the operating mode.
func (s *ModeApprovalService) VerifyOTP(
	ctx context.Context,
	actor models.AuthContext,
	companyID, reqID, otpCode string,
	meta RequestMeta,
) (*models.ModeChangeRequest, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, ErrModeAdminOnly
	}
	req, err := s.store.GetRequestByID(ctx, companyID, reqID)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, ErrNotFound
	}
	if req.ApprovalMode != models.ApprovalModeSingleAdminOTP {
		return nil, ErrModeWrongApprovalFlow
	}
	if !isSameActor(actor.FirebaseUID, actor.Email, req.RequestedByUID, req.RequestedByEmail) {
		return nil, ErrModeOnlyRequester
	}
	if req.Status != models.ModeReqAwaitingOTP {
		return nil, ErrModeRequestNotPending
	}
	now := s.nowFn().UTC()
	if now.After(req.ExpiresAt) {
		req.Status = models.ModeReqExpired
		_ = s.store.UpdateRequest(ctx, *req)
		return nil, ErrRequestExpired
	}
	if req.OTPExpiresAt == nil || now.After(*req.OTPExpiresAt) {
		return nil, ErrModeOTPExpired
	}
	maxAttempts := req.OTPMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = s.maxAttempts
	}
	if req.OTPAttempts >= maxAttempts {
		return nil, ErrModeOTPMaxAttempts
	}
	cleanOTP := strings.TrimSpace(otpCode)
	if !IsValidNumericOTP5(cleanOTP) {
		return nil, ErrModeOTPInvalid
	}
	expected := s.hashOTP(req.ID, cleanOTP)
	if !hmac.Equal([]byte(expected), []byte(req.OTPHash)) {
		req.OTPAttempts++
		_ = s.store.UpdateRequest(ctx, *req)
		if req.OTPAttempts >= maxAttempts {
			return nil, ErrModeOTPMaxAttempts
		}
		return nil, fmt.Errorf("%w (sisa percobaan: %d)", ErrModeOTPInvalid, maxAttempts-req.OTPAttempts)
	}

	req.Status = models.ModeReqApproved
	req.ApprovedByUID = strings.TrimSpace(actor.FirebaseUID)
	req.ApprovedByEmail = normalizeIdentityEmail(actor.Email)
	req.DecidedAt = &now
	req.OTPHash = ""
	if err := s.store.UpdateRequest(ctx, *req); err != nil {
		return nil, err
	}
	s.appendLog(ctx, *req, actor, models.ModeConsentOTPVerified, meta)

	if s.enterpriseSvc != nil {
		if _, _, _, swErr := s.enterpriseSvc.SwitchOperatingMode(
			ctx, actor, companyID, models.OperatingMode(req.ToMode),
			fmt.Sprintf("single_admin_otp request=%s terms=%s", req.ID, req.TermsVersion),
		); swErr != nil {
			return nil, swErr
		}
	}
	s.appendLog(ctx, *req, actor, models.ModeConsentModeApplied, meta)
	return req, nil
}

// ResendOTP issues a fresh 5-digit OTP for an awaiting_otp request subject to cooldown & resend cap.
func (s *ModeApprovalService) ResendOTP(
	ctx context.Context,
	actor models.AuthContext,
	companyID, reqID string,
) (*models.ModeChangeRequest, int, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, 0, ErrModeAdminOnly
	}
	req, err := s.store.GetRequestByID(ctx, companyID, reqID)
	if err != nil {
		return nil, 0, err
	}
	if req == nil {
		return nil, 0, ErrNotFound
	}
	if req.ApprovalMode != models.ApprovalModeSingleAdminOTP {
		return nil, 0, ErrModeWrongApprovalFlow
	}
	if !isSameActor(actor.FirebaseUID, actor.Email, req.RequestedByUID, req.RequestedByEmail) {
		return nil, 0, ErrModeOnlyRequester
	}
	if req.Status != models.ModeReqAwaitingOTP {
		return nil, 0, ErrModeRequestNotPending
	}
	now := s.nowFn().UTC()
	if now.After(req.ExpiresAt) {
		req.Status = models.ModeReqExpired
		_ = s.store.UpdateRequest(ctx, *req)
		return nil, 0, ErrRequestExpired
	}
	if req.OTPResendCount >= s.maxResends {
		return nil, 0, ErrModeOTPMaxResends
	}
	if req.OTPLastSentAt != nil && s.resendCooldown > 0 {
		elapsed := now.Sub(*req.OTPLastSentAt)
		if elapsed >= 0 && elapsed < s.resendCooldown {
			wait := int((s.resendCooldown - elapsed).Seconds())
			if wait < 1 {
				wait = 1
			}
			return nil, wait, fmt.Errorf("%w (coba lagi dalam %d detik)", ErrModeOTPResendCooldown, wait)
		}
	}

	otpCode, err := GenerateNumericOTP5()
	if err != nil {
		return nil, 0, err
	}
	nextResend := req.OTPResendCount + 1
	otpExp := now.Add(s.otpTTL)

	if s.otpSender != nil && req.RequestedByEmail != "" {
		ttlMin := int(s.otpTTL.Minutes())
		if ttlMin < 1 {
			ttlMin = 1
		}
		if _, sendErr := s.otpSender.SendModeChangeOTPEmail(ctx, ModeChangeOTPEmailRequest{
			RequestID:      req.ID,
			ResendCount:    nextResend,
			RecipientEmail: req.RequestedByEmail,
			FromMode:       req.FromMode,
			ToMode:         req.ToMode,
			OTPCode:        otpCode,
			TTLMinutes:     ttlMin,
		}); sendErr != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrModeOTPEmailSendFailed, sendErr)
		}
	}

	req.OTPHash = s.hashOTP(req.ID, otpCode)
	req.OTPExpiresAt = &otpExp
	req.OTPLastSentAt = &now
	req.OTPAttempts = 0
	req.OTPResendCount = nextResend
	if err := s.store.UpdateRequest(ctx, *req); err != nil {
		return nil, 0, err
	}
	return req, int(s.resendCooldown.Seconds()), nil
}

// Approve validates SoD (approver != requester by UID & lowercase email) and applies the new mode.
func (s *ModeApprovalService) Approve(
	ctx context.Context,
	actor models.AuthContext,
	companyID, reqID, note string,
	meta RequestMeta,
) (*models.ModeChangeRequest, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, ErrModeAdminOnly
	}
	req, err := s.store.GetRequestByID(ctx, companyID, reqID)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, ErrNotFound
	}
	if req.ApprovalMode != models.ApprovalModeDualApproval {
		return nil, ErrModeWrongApprovalFlow
	}
	if req.Status != models.ModeReqPendingApproval {
		return nil, ErrModeRequestNotPending
	}
	if isSameActor(actor.FirebaseUID, actor.Email, req.RequestedByUID, req.RequestedByEmail) {
		return nil, ErrModeSoDForbidden
	}
	now := s.nowFn().UTC()
	if now.After(req.ExpiresAt) {
		req.Status = models.ModeReqExpired
		_ = s.store.UpdateRequest(ctx, *req)
		return nil, ErrRequestExpired
	}

	req.Status = models.ModeReqApproved
	req.ApprovedByUID = strings.TrimSpace(actor.FirebaseUID)
	req.ApprovedByEmail = normalizeIdentityEmail(actor.Email)
	req.DecidedAt = &now
	if strings.TrimSpace(note) != "" {
		req.DecisionNote = strings.TrimSpace(note)
	}
	if err := s.store.UpdateRequest(ctx, *req); err != nil {
		return nil, err
	}
	s.appendLog(ctx, *req, actor, models.ModeConsentApproved, meta)

	if s.enterpriseSvc != nil {
		if _, _, _, swErr := s.enterpriseSvc.SwitchOperatingMode(
			ctx, actor, companyID, models.OperatingMode(req.ToMode),
			fmt.Sprintf("dual_approval request=%s approver=%s terms=%s", req.ID, req.ApprovedByEmail, req.TermsVersion),
		); swErr != nil {
			return nil, swErr
		}
	}
	s.appendLog(ctx, *req, actor, models.ModeConsentModeApplied, meta)
	return req, nil
}

// Reject validates SoD and marks a pending dual_approval request as rejected.
func (s *ModeApprovalService) Reject(
	ctx context.Context,
	actor models.AuthContext,
	companyID, reqID, note string,
	meta RequestMeta,
) (*models.ModeChangeRequest, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, ErrModeAdminOnly
	}
	req, err := s.store.GetRequestByID(ctx, companyID, reqID)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, ErrNotFound
	}
	if req.ApprovalMode != models.ApprovalModeDualApproval {
		return nil, ErrModeWrongApprovalFlow
	}
	if req.Status != models.ModeReqPendingApproval {
		return nil, ErrModeRequestNotPending
	}
	if isSameActor(actor.FirebaseUID, actor.Email, req.RequestedByUID, req.RequestedByEmail) {
		return nil, ErrModeSoDForbidden
	}
	now := s.nowFn().UTC()
	req.Status = models.ModeReqRejected
	req.ApprovedByUID = strings.TrimSpace(actor.FirebaseUID)
	req.ApprovedByEmail = normalizeIdentityEmail(actor.Email)
	req.DecidedAt = &now
	if strings.TrimSpace(note) != "" {
		req.DecisionNote = strings.TrimSpace(note)
	}
	if err := s.store.UpdateRequest(ctx, *req); err != nil {
		return nil, err
	}
	s.appendLog(ctx, *req, actor, models.ModeConsentRejected, meta)
	return req, nil
}

// Cancel lets the original requester cancel an awaiting_otp or pending_approval request.
func (s *ModeApprovalService) Cancel(
	ctx context.Context,
	actor models.AuthContext,
	companyID, reqID, note string,
	meta RequestMeta,
) (*models.ModeChangeRequest, error) {
	if !isAdminOrOwnerActor(actor) {
		return nil, ErrModeAdminOnly
	}
	req, err := s.store.GetRequestByID(ctx, companyID, reqID)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, ErrNotFound
	}
	if !isSameActor(actor.FirebaseUID, actor.Email, req.RequestedByUID, req.RequestedByEmail) {
		return nil, ErrModeOnlyRequester
	}
	if req.Status != models.ModeReqAwaitingOTP && req.Status != models.ModeReqPendingApproval {
		return nil, ErrModeRequestNotPending
	}
	now := s.nowFn().UTC()
	req.Status = models.ModeReqCancelled
	req.DecidedAt = &now
	req.OTPHash = ""
	if strings.TrimSpace(note) != "" {
		req.DecisionNote = strings.TrimSpace(note)
	}
	if err := s.store.UpdateRequest(ctx, *req); err != nil {
		return nil, err
	}
	s.appendLog(ctx, *req, actor, models.ModeConsentCancelled, meta)
	return req, nil
}

// MemoryModeApprovalStore is a thread-safe in-memory store for tests and non-DB fallback.
type MemoryModeApprovalStore struct {
	mu       sync.RWMutex
	requests map[string]models.ModeChangeRequest
	logs     []models.ModeConsentLog
}

// NewMemoryModeApprovalStore creates a MemoryModeApprovalStore.
func NewMemoryModeApprovalStore() *MemoryModeApprovalStore {
	return &MemoryModeApprovalStore{
		requests: make(map[string]models.ModeChangeRequest),
	}
}

func (m *MemoryModeApprovalStore) CreateRequest(_ context.Context, req models.ModeChangeRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[req.ID] = req
	return nil
}

func (m *MemoryModeApprovalStore) GetRequestByID(_ context.Context, companyID, reqID string) (*models.ModeChangeRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.requests[reqID]
	if !ok || r.CompanyID != companyID {
		return nil, nil
	}
	cp := r
	return &cp, nil
}

func (m *MemoryModeApprovalStore) ListRequestsByCompany(_ context.Context, companyID string) ([]models.ModeChangeRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []models.ModeChangeRequest
	for _, r := range m.requests {
		if r.CompanyID == companyID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *MemoryModeApprovalStore) UpdateRequest(_ context.Context, req models.ModeChangeRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[req.ID] = req
	return nil
}

func (m *MemoryModeApprovalStore) AppendConsentLog(_ context.Context, entry models.ModeConsentLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, entry)
	return nil
}

func (m *MemoryModeApprovalStore) ListConsentLogsByCompany(_ context.Context, companyID string) ([]models.ModeConsentLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []models.ModeConsentLog
	for _, l := range m.logs {
		if l.CompanyID == companyID {
			out = append(out, l)
		}
	}
	return out, nil
}
