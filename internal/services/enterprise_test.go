package services_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/services"
)

func TestFinancialEngineBalanceCashFlowDuPont(t *testing.T) {
	in := services.FinancialInput{
		Revenue:              1_000_000_00, // 1,000,000.00
		COGS:                 600_000_00,
		OPEX:                 200_000_00,
		InterestAndTax:       50_000_00,
		NonCashAdjustments:   30_000_00,
		DeltaOperatingAssets: 40_000_00,
		DeltaOperatingLiabs:  20_000_00,
		OpeningCash:          100_000_00,
		CurrentAssets:        400_000_00,
		CurrentLiabilities:   200_000_00,
		TotalAssets:          1_000_000_00,
		TotalLiabilities:     400_000_00,
		TotalEquity:          600_000_00,
		AverageTotalAssets:   1_000_000_00,
		AverageTotalEquity:   600_000_00,
		PreviousRevenue:      800_000_00,
		PreviousNetIncome:    120_000_00,
	}
	m := services.ComputeFinancialMetrics(in)

	if !m.BalanceCheck.Balanced || m.BalanceCheck.Delta != 0 {
		t.Fatalf("expected balanced sheet, got delta=%d", m.BalanceCheck.Delta)
	}
	if m.NetIncome != 150_000_00 {
		t.Fatalf("expected net income 150000.00, got %s", m.NetIncome.String())
	}
	// Indirect OCF = 150,000 + 30,000 - 40,000 + 20,000 = 160,000
	if m.OperatingCashFlow != 160_000_00 {
		t.Fatalf("expected OCF 160000.00, got %s", m.OperatingCashFlow.String())
	}
	if m.EndingCash != 260_000_00 {
		t.Fatalf("expected ending cash 260000.00, got %s", m.EndingCash.String())
	}
	if m.ROEBPS == nil || m.DuPontCheckROEBPS == nil {
		t.Fatalf("expected non-nil ROE and DuPont check")
	}
	// ROE = 150k / 600k = 25.00% = 2500 bps
	if *m.ROEBPS != 2500 {
		t.Fatalf("expected ROE 2500 bps, got %d", *m.ROEBPS)
	}
	diff := *m.ROEBPS - *m.DuPontCheckROEBPS
	if diff < -2 || diff > 2 {
		t.Fatalf("DuPont mismatch: ROE=%d vs DuPont=%d", *m.ROEBPS, *m.DuPontCheckROEBPS)
	}
	// Zero-denominator safety
	zero := services.ComputeFinancialMetrics(services.FinancialInput{})
	if zero.ROEBPS != nil || zero.RevenueQoQBPS != nil {
		t.Fatalf("expected nil ratios when denominators are zero")
	}
}

func TestAITraceDepthRulesGatingAndStaleInvalidation(t *testing.T) {
	ctx := context.Background()
	svc := services.NewEnterpriseService(nil, nil, nil)
	admin := models.AuthContext{
		FirebaseUID: "uid-admin",
		CompanyID:   "comp-1",
		UserCode:    "ADM-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}

	// Default mode is lean -> custom AI rules must fail with FEATURE_NOT_AVAILABLE_IN_MODE
	if _, err := svc.UpdateAITraceRules("comp-1", models.DivisionARBilling, map[string]any{"x": 1}, admin.FirebaseUID); !errors.Is(err, services.ErrFeatureNotAvailableInMode) {
		t.Fatalf("expected ErrFeatureNotAvailableInMode in lean mode, got %v", err)
	}
	h1 := services.ComputeStateHash("comp-1", "p-q1", []string{"j1:100"})
	trLean, _ := svc.RunAITrace("comp-1", "p-q1", admin.FirebaseUID, h1, "lean run", nil)
	if trLean.TraceDepth != models.TraceDepthBasic {
		t.Fatalf("expected basic trace_depth in lean mode, got %s", trLean.TraceDepth)
	}

	// Lock a historical period before upgrading mode
	svc.SetPeriodStatus("comp-1", "p-locked", "locked")
	snap, err := svc.PublishExecutiveSnapshot("comp-1", "p-locked", h1, admin.FirebaseUID, map[string]any{"ok": true})
	if err != nil || snap.Version != 1 {
		t.Fatalf("expected locked snapshot published, got err=%v", err)
	}

	// Switch lean -> enterprise: auto-seeds default rules and preserves locked period
	_, divs, seeded, err := svc.SwitchOperatingMode(ctx, admin, "comp-1", models.ModeEnterprise, "scale up")
	if err != nil || !seeded || len(divs) != 12 {
		t.Fatalf("expected enterprise switch with 12 divisions & auto-seeded rules, got seeded=%v divs=%d err=%v", seeded, len(divs), err)
	}
	if svc.GetPeriodStatus("comp-1", "p-locked") != "locked" {
		t.Fatalf("expected locked period to stay immutable after mode switch")
	}

	// Custom rules now allowed in enterprise
	if _, err := svc.UpdateAITraceRules("comp-1", models.DivisionARBilling, map[string]any{"cutoff_days": 3}, admin.FirebaseUID); err != nil {
		t.Fatalf("expected custom rules update to succeed in enterprise, got %v", err)
	}

	// Run enterprise trace with finding, then mutate state_hash -> STALE blocks lock
	trEnt, findings := svc.RunAITrace("comp-1", "p-open", admin.FirebaseUID, h1, "ent run", []models.AIFinding{
		{Division: models.DivisionARBilling, Category: "cutoff", Severity: "high", Description: "Potential cutoff issue"},
	})
	if trEnt.TraceDepth != models.TraceDepthFull || len(findings) != 1 {
		t.Fatalf("expected full trace_depth with 1 finding")
	}
	// SoD: creator cannot self-approve their own trace finding
	if _, err := svc.ReviewFinding(admin, findings[0].ID, models.AIFindingApproved, "self"); !errors.Is(err, services.ErrSelfApprovalForbidden) {
		t.Fatalf("expected self-approval forbidden on AI finding, got %v", err)
	}

	h2 := services.ComputeStateHash("comp-1", "p-open", []string{"j1:100", "j2:50"})
	staleCount := svc.InvalidateStaleTraces(ctx, "comp-1", "p-open", h2, "")
	if staleCount != 1 {
		t.Fatalf("expected 1 stale trace, got %d", staleCount)
	}
	if err := svc.CanLockPeriod("comp-1", "p-open"); !errors.Is(err, services.ErrStaleTraceBlockingLock) {
		t.Fatalf("expected STALE_AI_TRACE_BLOCKING_LOCK in enterprise mode, got %v", err)
	}
}

func TestRBACDelegationCeilingAndExecutiveReadOnly(t *testing.T) {
	execUser := models.AuthContext{
		Role:      models.RoleExecutive,
		RoleScope: models.RoleScopeExecutive,
		Status:    models.MemberStatusActive,
	}
	if execUser.HasPermission("journals:create") {
		t.Fatalf("executive must not be able to create journals")
	}
	if !execUser.HasPermission("executive:view") {
		t.Fatalf("executive must be able to view locked executive dashboard")
	}

	arStaff := models.AuthContext{
		Role:        models.RoleStaff,
		Division:    models.DivisionARBilling,
		RoleScope:   models.RoleScopeMaker,
		Permissions: []string{"ar_billing:view", "ar_billing:create"},
		Status:      models.MemberStatusActive,
	}
	if arStaff.HasPermission("periods:lock") {
		t.Fatalf("ar_billing staff must not lock period")
	}

	divAdmin := models.AuthContext{
		FirebaseUID: "uid-div-ar",
		CompanyID:   "comp-1",
		Role:        models.RoleSupervisor,
		Division:    models.DivisionARBilling,
		RoleScope:   models.RoleScopeDivisionAdmin,
		Status:      models.MemberStatusActive,
	}
	// Cross-division denied
	if err := middleware.ValidateDelegatedRoleProposal(divAdmin, models.DivisionAPProcurement, models.RoleScopeMaker, []string{"ap_procurement:view"}); err == nil {
		t.Fatalf("expected cross-division proposal to be denied")
	}
	// periods:lock denied
	if err := middleware.ValidateDelegatedRoleProposal(divAdmin, models.DivisionARBilling, models.RoleScopeMaker, []string{"periods:lock"}); err == nil {
		t.Fatalf("expected periods:lock proposal to be denied")
	}
	// Valid own-division proposal allowed
	if err := middleware.ValidateDelegatedRoleProposal(divAdmin, models.DivisionARBilling, models.RoleScopeMaker, []string{"ar_billing:view"}); err != nil {
		t.Fatalf("expected valid own-division proposal to succeed, got %v", err)
	}

	// Self-approval blocked & member_version increments on owner approval
	svc := services.NewEnterpriseService(nil, nil, nil)
	req, err := svc.SubmitRoleChangeRequest(context.Background(), divAdmin, models.RoleChangeRequest{
		Division:       models.DivisionARBilling,
		TargetUID:      "uid-staff-1",
		NewRoleScope:   models.RoleScopeChecker,
		NewPermissions: []string{"ar_billing:view", "ar_billing:approve"},
	})
	if err != nil {
		t.Fatalf("submit role request failed: %v", err)
	}
	if _, _, err := svc.ReviewRoleChangeRequest(context.Background(), divAdmin, req.ID, true, "self"); !errors.Is(err, services.ErrSelfApprovalForbidden) {
		t.Fatalf("expected self-approval blocked, got %v", err)
	}
	owner := models.AuthContext{FirebaseUID: "uid-owner", Email: "owner@aruna.org", CompanyID: "comp-1", Role: models.RoleAdmin, RoleScope: models.RoleScopeOwner, Status: models.MemberStatusActive}
	_, ver, err := svc.ReviewRoleChangeRequest(context.Background(), owner, req.ID, true, "ok")
	if err != nil || ver != 1 {
		t.Fatalf("expected approved with member_version=1, got ver=%d err=%v", ver, err)
	}
}

func TestRBACSoDEmailNormalizationAndUIDChecks(t *testing.T) {
	ctx := context.Background()
	svc := services.NewEnterpriseService(nil, nil, nil)

	requester := models.AuthContext{
		FirebaseUID: "uid-requester",
		Email:       "Requester@Aruna.org",
		CompanyID:   "comp-1",
		Role:        models.RoleSupervisor,
		Division:    models.DivisionARBilling,
		RoleScope:   models.RoleScopeDivisionAdmin,
		Status:      models.MemberStatusActive,
	}

	req, err := svc.SubmitRoleChangeRequest(ctx, requester, models.RoleChangeRequest{
		Division:       models.DivisionARBilling,
		TargetUID:      "uid-target",
		TargetEmail:    "  Target@Aruna.org ",
		NewRoleScope:   models.RoleScopeChecker,
		NewPermissions: []string{"ar_billing:view", "ar_billing:approve"},
	})
	if err != nil {
		t.Fatalf("submit role request failed: %v", err)
	}

	// (b) Different UID, but SAME email with different casing/whitespace -> rejected by SoD
	sameEmailApprover := models.AuthContext{
		FirebaseUID: "uid-other-admin",
		Email:       "  requester@aruna.org  ",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	if _, _, err := svc.ReviewRoleChangeRequest(ctx, sameEmailApprover, req.ID, true, "same email"); !errors.Is(err, services.ErrSelfApprovalForbidden) {
		t.Fatalf("expected ErrSelfApprovalForbidden for same normalized email, got %v", err)
	}

	// Target self-approval (different UID, same target email) -> rejected by SoD
	targetEmailApprover := models.AuthContext{
		FirebaseUID: "uid-target-alt",
		Email:       "target@aruna.org",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	if _, _, err := svc.ReviewRoleChangeRequest(ctx, targetEmailApprover, req.ID, true, "same target email"); !errors.Is(err, services.ErrSelfApprovalForbidden) {
		t.Fatalf("expected ErrSelfApprovalForbidden for same target email, got %v", err)
	}

	// (c) Different email, but SAME UID -> rejected by SoD
	sameUIDApprover := models.AuthContext{
		FirebaseUID: "uid-requester",
		Email:       "different-admin@aruna.org",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	if _, _, err := svc.ReviewRoleChangeRequest(ctx, sameUIDApprover, req.ID, true, "same uid"); !errors.Is(err, services.ErrSelfApprovalForbidden) {
		t.Fatalf("expected ErrSelfApprovalForbidden for same UID, got %v", err)
	}

	// (a) Different email AND different UID -> approved successfully
	validApprover := models.AuthContext{
		FirebaseUID: "uid-owner-2",
		Email:       "owner2@aruna.org",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	updated, ver, err := svc.ReviewRoleChangeRequest(ctx, validApprover, req.ID, true, "approved")
	if err != nil {
		t.Fatalf("expected approve success, got %v", err)
	}
	if updated.Status != models.RoleReqApproved || ver != 1 || updated.ReviewedByEmail != "owner2@aruna.org" {
		t.Fatalf("unexpected approved result: status=%s ver=%d reviewed_by_email=%q", updated.Status, ver, updated.ReviewedByEmail)
	}
}

func TestRBACSoDLegacyEmptyFields(t *testing.T) {
	ctx := context.Background()
	svc := services.NewEnterpriseService(nil, nil, nil)

	// Legacy record 1: requester/target have no emails stored (only UIDs).
	requesterNoEmail := models.AuthContext{
		FirebaseUID: "uid-legacy-req",
		Email:       "",
		CompanyID:   "comp-1",
		Role:        models.RoleSupervisor,
		Division:    models.DivisionARBilling,
		RoleScope:   models.RoleScopeDivisionAdmin,
		Status:      models.MemberStatusActive,
	}
	reqNoEmail, err := svc.SubmitRoleChangeRequest(ctx, requesterNoEmail, models.RoleChangeRequest{
		Division:       models.DivisionARBilling,
		TargetUID:      "uid-legacy-target",
		TargetEmail:    "",
		NewRoleScope:   models.RoleScopeChecker,
		NewPermissions: []string{"ar_billing:view", "ar_billing:approve"},
	})
	if err != nil {
		t.Fatalf("submit legacy request failed: %v", err)
	}

	// Empty email on BOTH requester and approver must NOT trigger a false positive when UIDs differ.
	otherApproverNoEmail := models.AuthContext{
		FirebaseUID: "uid-other-admin",
		Email:       "",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	updated, ver, err := svc.ReviewRoleChangeRequest(ctx, otherApproverNoEmail, reqNoEmail.ID, true, "ok")
	if err != nil {
		t.Fatalf("expected legacy approve with distinct UIDs and empty emails to succeed, got %v", err)
	}
	if updated.Status != models.RoleReqApproved || ver != 1 {
		t.Fatalf("unexpected legacy approved result: status=%s ver=%d", updated.Status, ver)
	}

	// Legacy record 2: TargetUID is empty, only TargetEmail is set.
	reqEmptyTargetUID, err := svc.SubmitRoleChangeRequest(ctx, requesterNoEmail, models.RoleChangeRequest{
		Division:       models.DivisionARBilling,
		TargetUID:      "",
		TargetEmail:    "  Legacy.Target@Aruna.org ",
		NewRoleScope:   models.RoleScopeChecker,
		NewPermissions: []string{"ar_billing:view", "ar_billing:approve"},
	})
	if err != nil {
		t.Fatalf("submit legacy empty target UID request failed: %v", err)
	}

	// Same normalized email as target -> still blocked even with empty TargetUID.
	sameTargetEmail := models.AuthContext{
		FirebaseUID: "uid-alt-admin",
		Email:       "legacy.target@aruna.org",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	if _, _, err := svc.ReviewRoleChangeRequest(ctx, sameTargetEmail, reqEmptyTargetUID.ID, true, "self target"); !errors.Is(err, services.ErrSelfApprovalForbidden) {
		t.Fatalf("expected ErrSelfApprovalForbidden for legacy empty TargetUID matching TargetEmail, got %v", err)
	}

	// Different approver succeeds and does not bump member_version for an empty TargetUID key.
	validApprover := models.AuthContext{
		FirebaseUID: "uid-owner-legacy",
		Email:       "owner-legacy@aruna.org",
		CompanyID:   "comp-1",
		Role:        models.RoleAdmin,
		RoleScope:   models.RoleScopeOwner,
		Status:      models.MemberStatusActive,
	}
	updated2, ver2, err := svc.ReviewRoleChangeRequest(ctx, validApprover, reqEmptyTargetUID.ID, true, "ok legacy")
	if err != nil {
		t.Fatalf("expected legacy empty TargetUID approve to succeed for distinct approver, got %v", err)
	}
	if updated2.Status != models.RoleReqApproved || ver2 != 0 {
		t.Fatalf("expected APPROVED with member_version=0 for empty TargetUID, got status=%s ver=%d", updated2.Status, ver2)
	}
	if got := svc.GetMemberVersion("comp-1", ""); got != 0 {
		t.Fatalf("expected empty TargetUID member_version to remain 0, got %d", got)
	}
}

type staticVerifier struct {
	ac *models.AuthContext
}

func (s staticVerifier) VerifyAndResolve(_ context.Context, _ string) (*models.AuthContext, error) {
	return s.ac, nil
}

func TestMemberVersionMismatchReturnsMembershipUpdated(t *testing.T) {
	v := staticVerifier{ac: &models.AuthContext{
		FirebaseUID:   "uid-1",
		CompanyID:     "comp-1",
		Role:          models.RoleStaff,
		Status:        models.MemberStatusActive,
		MemberVersion: 2,
	}}
	h := middleware.FirebaseAuth(v)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/journals", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	req.Header.Set("X-Member-Version", "1") // outdated version
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict, got %d", rr.Code)
	}
	var resp models.APIResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Code != "MEMBERSHIP_UPDATED" {
		t.Fatalf("expected code MEMBERSHIP_UPDATED, got %q", resp.Code)
	}
}
