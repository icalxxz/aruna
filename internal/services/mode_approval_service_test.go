package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"backend/internal/models"
)

type fakeMemberLister struct {
	members []models.CompanyMember
}

func (f *fakeMemberLister) ListMembersByCompany(_ context.Context, _ string, _ string) ([]models.CompanyMember, error) {
	return f.members, nil
}

type fakeModeOTPSender struct {
	lastReq ModeChangeOTPEmailRequest
	count   int
}

func (f *fakeModeOTPSender) SendModeChangeOTPEmail(_ context.Context, req ModeChangeOTPEmailRequest) (string, error) {
	f.lastReq = req
	f.count++
	return "msg-1", nil
}

func TestModeApprovalSingleAdminOTP(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryModeApprovalStore()
	members := &fakeMemberLister{
		members: []models.CompanyMember{
			{FirebaseUID: "u-1", Email: "Owner@Aruna.org", Role: models.RoleAdmin, RoleScope: models.RoleScopeOwner, Status: models.MemberStatusActive},
		},
	}
	ent := NewEnterpriseService(nil, nil, nil)
	otpSender := &fakeModeOTPSender{}
	svc := NewModeApprovalService(store, members, ent, otpSender, "test-secret")
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	svc.nowFn = func() time.Time { return now }

	actor := models.AuthContext{
		FirebaseUID: "u-1",
		Email:       "owner@aruna.org",
		CompanyID:   "co-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}

	// Terms must be accepted
	if _, _, err := svc.CreateRequest(ctx, actor, "co-1", models.ModeGrowth, "v1.0.0", false, "upgrade", RequestMeta{}); !errors.Is(err, ErrModeTermsRequired) {
		t.Fatalf("expected ErrModeTermsRequired, got %v", err)
	}

	req, count, err := svc.CreateRequest(ctx, actor, "co-1", models.ModeGrowth, "v1.0.0", true, "upgrade ke growth", RequestMeta{IPAddress: "127.0.0.1"})
	if err != nil {
		t.Fatalf("CreateRequest failed: %v", err)
	}
	if count != 1 || req.ApprovalMode != models.ApprovalModeSingleAdminOTP || req.Status != models.ModeReqAwaitingOTP {
		t.Fatalf("unexpected request: count=%d mode=%s status=%s", count, req.ApprovalMode, req.Status)
	}
	if otpSender.count != 1 || len(otpSender.lastReq.OTPCode) != 5 {
		t.Fatalf("expected 5-digit OTP email sent, got count=%d code=%q", otpSender.count, otpSender.lastReq.OTPCode)
	}

	// Resend immediately blocked by cooldown
	if _, _, err := svc.ResendOTP(ctx, actor, "co-1", req.ID); !errors.Is(err, ErrModeOTPResendCooldown) {
		t.Fatalf("expected ErrModeOTPResendCooldown, got %v", err)
	}

	// Wrong OTP increments attempts
	if _, err := svc.VerifyOTP(ctx, actor, "co-1", req.ID, "00000", RequestMeta{}); err == nil {
		t.Fatal("expected error for invalid OTP")
	}

	// Advance past cooldown and resend
	now = now.Add(61 * time.Second)
	if _, _, err := svc.ResendOTP(ctx, actor, "co-1", req.ID); err != nil {
		t.Fatalf("ResendOTP failed after cooldown: %v", err)
	}
	freshCode := otpSender.lastReq.OTPCode

	// Verify with fresh OTP applies mode
	approved, err := svc.VerifyOTP(ctx, actor, "co-1", req.ID, freshCode, RequestMeta{IPAddress: "127.0.0.1"})
	if err != nil {
		t.Fatalf("VerifyOTP failed: %v", err)
	}
	if approved.Status != models.ModeReqApproved {
		t.Fatalf("expected approved status, got %s", approved.Status)
	}
	if ent.GetOperatingMode("co-1") != models.ModeGrowth {
		t.Fatalf("expected company mode growth, got %s", ent.GetOperatingMode("co-1"))
	}

	logs, _ := store.ListConsentLogsByCompany(ctx, "co-1")
	if len(logs) != 3 {
		t.Fatalf("expected 3 consent logs (requested, otp_verified, mode_applied), got %d", len(logs))
	}
}

func TestModeApprovalDualApprovalSoD(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryModeApprovalStore()
	members := &fakeMemberLister{
		members: []models.CompanyMember{
			{FirebaseUID: "u-1", Email: "owner1@aruna.org", Role: models.RoleAdmin, RoleScope: models.RoleScopeOwner, Status: models.MemberStatusActive},
			{FirebaseUID: "u-2", Email: "admin2@aruna.org", Role: models.RoleAdmin, RoleScope: models.RoleScopeMainAdmin, Status: models.MemberStatusActive},
			// Duplicate entry with uppercase email should NOT inflate count past 2
			{FirebaseUID: "u-1", Email: "OWNER1@ARUNA.ORG", Role: models.RoleAdmin, Status: models.MemberStatusActive},
		},
	}
	ent := NewEnterpriseService(nil, nil, nil)
	otpSender := &fakeModeOTPSender{}
	svc := NewModeApprovalService(store, members, ent, otpSender, "test-secret")

	admin1 := models.AuthContext{FirebaseUID: "u-1", Email: "owner1@aruna.org", CompanyID: "co-2", Role: models.RoleAdmin, Status: models.MemberStatusActive}
	admin1Alt := models.AuthContext{FirebaseUID: "u-99", Email: "OWNER1@ARUNA.ORG", CompanyID: "co-2", Role: models.RoleAdmin, Status: models.MemberStatusActive}
	admin2 := models.AuthContext{FirebaseUID: "u-2", Email: "admin2@aruna.org", CompanyID: "co-2", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	req, count, err := svc.CreateRequest(ctx, admin1, "co-2", models.ModeEnterprise, "v1.0.0", true, "ekspansi", RequestMeta{})
	if err != nil {
		t.Fatalf("CreateRequest failed: %v", err)
	}
	if count != 2 || req.ApprovalMode != models.ApprovalModeDualApproval || req.Status != models.ModeReqPendingApproval {
		t.Fatalf("unexpected request: count=%d mode=%s status=%s", count, req.ApprovalMode, req.Status)
	}
	if otpSender.count != 0 {
		t.Fatalf("did not expect OTP email in dual_approval mode")
	}

	// Same UID blocked
	if _, err := svc.Approve(ctx, admin1, "co-2", req.ID, "self", RequestMeta{}); !errors.Is(err, ErrModeSoDForbidden) {
		t.Fatalf("expected SoD block for same UID, got %v", err)
	}
	// Same lowercase email with different UID blocked
	if _, err := svc.Approve(ctx, admin1Alt, "co-2", req.ID, "alias", RequestMeta{}); !errors.Is(err, ErrModeSoDForbidden) {
		t.Fatalf("expected SoD block for same email, got %v", err)
	}
	// Non-requester cannot cancel
	if _, err := svc.Cancel(ctx, admin2, "co-2", req.ID, "cancel", RequestMeta{}); !errors.Is(err, ErrModeOnlyRequester) {
		t.Fatalf("expected ErrModeOnlyRequester, got %v", err)
	}

	// Second admin approves successfully
	approved, err := svc.Approve(ctx, admin2, "co-2", req.ID, "disetujui", RequestMeta{IPAddress: "10.0.0.2"})
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if approved.Status != models.ModeReqApproved || approved.ApprovedByUID != "u-2" {
		t.Fatalf("unexpected approved state: %+v", approved)
	}
	if ent.GetOperatingMode("co-2") != models.ModeEnterprise {
		t.Fatalf("expected enterprise mode, got %s", ent.GetOperatingMode("co-2"))
	}
}
