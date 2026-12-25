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
	owner := models.AuthContext{FirebaseUID: "uid-owner", CompanyID: "comp-1", Role: models.RoleAdmin, RoleScope: models.RoleScopeOwner, Status: models.MemberStatusActive}
	_, ver, err := svc.ReviewRoleChangeRequest(context.Background(), owner, req.ID, true, "ok")
	if err != nil || ver != 1 {
		t.Fatalf("expected approved with member_version=1, got ver=%d err=%v", ver, err)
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
