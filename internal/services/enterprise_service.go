package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

// Sentinel errors mapped to HTTP status/code by EnterpriseController.
var (
	ErrFeatureNotAvailableInMode = errors.New("FEATURE_NOT_AVAILABLE_IN_MODE")
	ErrStaleTraceBlockingLock    = errors.New("STALE_AI_TRACE_BLOCKING_LOCK")
	ErrSelfApprovalForbidden     = errors.New("self-approval is forbidden by SoD policy")
	ErrRequestExpired            = errors.New("role change request has expired")
	ErrNotFound                  = errors.New("record not found")
	ErrPeriodNotLocked           = errors.New("executive dashboard only serves LOCKED snapshots")
)

// CompanyModeStore optionally persists company operating_mode in PostgreSQL.
type CompanyModeStore interface {
	LoadOperatingMode(ctx context.Context, companyID string) (models.OperatingMode, bool, error)
	SaveOperatingMode(ctx context.Context, companyID string, mode models.OperatingMode) error
}

// AuditLogger records append-only events into audit_logs.
type AuditLogger interface {
	Record(ctx context.Context, entry repositories.AuditLogEntry) error
}

// EnterpriseService encapsulates Phase 4 enterprise capabilities:
// operating_mode switching, delegated RBAC requests, close checklists,
// mode-aware AI Tracer & rules gating, STALE invalidation, and executive snapshots.
type EnterpriseService struct {
	mu           sync.RWMutex
	emailService *EmailService
	memberCache  *middleware.MemberCache
	auditLogger  AuditLogger
	modeStore    CompanyModeStore
	nowFn        func() time.Time

	companyModes     map[string]models.OperatingMode
	companyDivisions map[string][]string
	periodStatuses   map[string]string // key: companyID|periodID -> "open"|"locked"

	roleRequests   map[string]*models.RoleChangeRequest
	memberVersions map[string]int // key: companyID|uid

	checklists         map[string]*models.PeriodCloseChecklist // key: companyID|periodID|division|moduleKey
	aiTraceRules       map[string]map[string]*models.AITraceRule // companyID -> division -> rule
	aiTraces           map[string]*models.AITrace
	aiFindings         map[string]*models.AIFinding
	executiveSnapshots map[string]*models.ExecutiveSnapshot // key: companyID|periodID
}

// NewEnterpriseService constructs an EnterpriseService ready for HTTP wiring and unit testing.
func NewEnterpriseService(emailSvc *EmailService, cache *middleware.MemberCache, auditLogger AuditLogger) *EnterpriseService {
	return &EnterpriseService{
		emailService:       emailSvc,
		memberCache:        cache,
		auditLogger:        auditLogger,
		nowFn:              time.Now,
		companyModes:       make(map[string]models.OperatingMode),
		companyDivisions:   make(map[string][]string),
		periodStatuses:     make(map[string]string),
		roleRequests:       make(map[string]*models.RoleChangeRequest),
		memberVersions:     make(map[string]int),
		checklists:         make(map[string]*models.PeriodCloseChecklist),
		aiTraceRules:       make(map[string]map[string]*models.AITraceRule),
		aiTraces:           make(map[string]*models.AITrace),
		aiFindings:         make(map[string]*models.AIFinding),
		executiveSnapshots: make(map[string]*models.ExecutiveSnapshot),
	}
}

func (s *EnterpriseService) key2(a, b string) string { return a + "|" + b }

func newUUID() string {
	id, err := utils.NewUUIDv4()
	if err != nil {
		return fmt.Sprintf("id-%d", time.Now().UnixNano())
	}
	return id
}

// SetModeStore attaches an optional PostgreSQL-backed operating_mode store.
func (s *EnterpriseService) SetModeStore(ms CompanyModeStore) {
	s.modeStore = ms
}

// GetOperatingMode returns the tenant's current operating_mode (defaults to lean).
func (s *EnterpriseService) GetOperatingMode(companyID string) models.OperatingMode {
	return s.GetOperatingModeContext(context.Background(), companyID)
}

// GetOperatingModeContext checks PostgreSQL modeStore (when wired) so all sessions
// and instances immediately reflect the latest committed operating_mode.
func (s *EnterpriseService) GetOperatingModeContext(ctx context.Context, companyID string) models.OperatingMode {
	if s.modeStore != nil && ctx != nil {
		if dbMode, ok, err := s.modeStore.LoadOperatingMode(ctx, companyID); err == nil && ok && models.IsValidOperatingMode(dbMode) {
			s.mu.Lock()
			s.companyModes[companyID] = dbMode
			s.companyDivisions[companyID] = models.ActiveDivisionsForMode(dbMode)
			s.mu.Unlock()
			return dbMode
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if mode, ok := s.companyModes[companyID]; ok && models.IsValidOperatingMode(mode) {
		return mode
	}
	return models.ModeLean
}

// GetActiveDivisions returns active divisions for the tenant.
func (s *EnterpriseService) GetActiveDivisions(companyID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if divs, ok := s.companyDivisions[companyID]; ok && len(divs) > 0 {
		out := make([]string, len(divs))
		copy(out, divs)
		return out
	}
	return models.ActiveDivisionsForMode(models.ModeLean)
}

// SetPeriodStatus records open/locked period state (used for soft-switch and snapshot gating).
func (s *EnterpriseService) SetPeriodStatus(companyID, periodID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.periodStatuses[s.key2(companyID, periodID)] = status
}

// GetPeriodStatus returns the period status (defaults to "open").
func (s *EnterpriseService) GetPeriodStatus(companyID, periodID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.periodStatuses[s.key2(companyID, periodID)]; ok {
		return st
	}
	return "open"
}

// SwitchOperatingMode updates a tenant's operating_mode (forward-looking only: LOCKED periods stay untouched).
// When upgrading from lean to growth/enterprise, automatically seeds safe default ai_trace_rules.
func (s *EnterpriseService) SwitchOperatingMode(ctx context.Context, actor models.AuthContext, companyID string, newMode models.OperatingMode, reason string) (models.OperatingMode, []string, bool, error) {
	if !models.IsValidOperatingMode(newMode) {
		return "", nil, false, fmt.Errorf("invalid operating_mode: %s", newMode)
	}

	s.mu.Lock()
	oldMode := s.companyModes[companyID]
	if oldMode == "" {
		oldMode = models.ModeLean
	}
	s.companyModes[companyID] = newMode
	divs := models.ActiveDivisionsForMode(newMode)
	s.companyDivisions[companyID] = divs

	seeded := false
	if oldMode == models.ModeLean && (newMode == models.ModeGrowth || newMode == models.ModeEnterprise) {
		if s.aiTraceRules[companyID] == nil {
			s.aiTraceRules[companyID] = make(map[string]*models.AITraceRule)
		}
		if len(s.aiTraceRules[companyID]) == 0 {
			for _, d := range divs {
				s.aiTraceRules[companyID][d] = &models.AITraceRule{
					ID:        newUUID(),
					CompanyID: companyID,
					Division:  d,
					RulesJSON: defaultRulesForMode(newMode, d),
					UpdatedBy: actor.FirebaseUID,
					UpdatedAt: s.nowFn().UTC(),
				}
			}
			seeded = true
		}
	}
	s.mu.Unlock()

	if s.modeStore != nil {
		if err := s.modeStore.SaveOperatingMode(ctx, companyID, newMode); err != nil {
			log.Printf("warning: failed to persist operating_mode=%s for company=%s: %v", newMode, companyID, err)
		}
	}

	if s.auditLogger != nil {
		_ = s.auditLogger.Record(ctx, repositories.AuditLogEntry{
			CompanyID:  companyID,
			ActorCode:  actor.UserCode,
			Action:     "company.operating_mode.switch",
			EntityType: "company",
			EntityID:   companyID,
			Metadata: map[string]any{
				"actor_uid":         actor.FirebaseUID,
				"old_value":         map[string]any{"operating_mode": oldMode},
				"new_value":         map[string]any{"operating_mode": newMode, "active_divisions": divs},
				"rules_auto_seeded": seeded,
				"reason":            reason,
			},
		})
	}
	return newMode, divs, seeded, nil
}

func defaultRulesForMode(mode models.OperatingMode, division string) map[string]any {
	base := map[string]any{
		"division":                   division,
		"reconciliation_tolerance":   "0.00",
		"cutoff_day_threshold":       2,
		"duplicate_invoice_checking": true,
	}
	if mode == models.ModeEnterprise {
		base["anomaly_variance_bps_threshold"] = 1500 // 15%
		base["sod_risk_weight"] = 100
		base["stale_blocks_lock"] = true
	}
	return base
}

func normalizeIdentityEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// SubmitRoleChangeRequest creates a delegated PENDING_APPROVAL request with 7-day TTL.
// RequestedByUID and RequestedByEmail are always derived from the verified server-side AuthContext.
func (s *EnterpriseService) SubmitRoleChangeRequest(ctx context.Context, actor models.AuthContext, req models.RoleChangeRequest) (*models.RoleChangeRequest, error) {
	if err := middleware.ValidateDelegatedRoleProposal(actor, req.Division, req.NewRoleScope, req.NewPermissions); err != nil {
		return nil, err
	}
	now := s.nowFn().UTC()
	out := &models.RoleChangeRequest{
		ID:               newUUID(),
		CompanyID:        actor.CompanyID,
		Division:         req.Division,
		RequestedByUID:   strings.TrimSpace(actor.FirebaseUID),
		RequestedByEmail: normalizeIdentityEmail(actor.Email),
		TargetUID:        strings.TrimSpace(req.TargetUID),
		TargetEmail:      normalizeIdentityEmail(req.TargetEmail),
		OldRoleScope:     req.OldRoleScope,
		NewRoleScope:     req.NewRoleScope,
		OldPermissions:   req.OldPermissions,
		NewPermissions:   req.NewPermissions,
		Reason:           req.Reason,
		Status:           models.RoleReqPending,
		ExpiresAt:        now.Add(7 * 24 * time.Hour),
		CreatedAt:        now,
	}

	s.mu.Lock()
	s.roleRequests[out.ID] = out
	s.mu.Unlock()

	if s.emailService != nil && s.emailService.APIKey != "" && actor.Email != "" {
		_, _ = s.emailService.SendEventEmail(ctx, EventEmailRequest{
			IdempotencyKey: fmt.Sprintf("aruna-rbac-req/%s/%s/created", actor.CompanyID, out.ID),
			RecipientEmail: actor.Email,
			Subject:        fmt.Sprintf("[aruna.org] Pengajuan Perubahan Role Baru (%s)", out.Division),
			HTMLBody:       fmt.Sprintf("<p>Permintaan perubahan role <code>%s</code> menunggu persetujuan Owner/Admin.</p>", out.ID),
		})
	}
	return out, nil
}

// ListRoleChangeRequests returns requests for a company, auto-expiring entries past ExpiresAt.
func (s *EnterpriseService) ListRoleChangeRequests(companyID, divisionFilter string) []*models.RoleChangeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowFn().UTC()
	var list []*models.RoleChangeRequest
	for _, r := range s.roleRequests {
		if r.CompanyID != companyID {
			continue
		}
		if divisionFilter != "" && r.Division != divisionFilter {
			continue
		}
		if r.Status == models.RoleReqPending && now.After(r.ExpiresAt) {
			r.Status = models.RoleReqExpired
		}
		cp := *r
		list = append(list, &cp)
	}
	return list
}

// ReviewRoleChangeRequest approves or rejects a pending request, increments member_version on approval, and invalidates RBAC cache.
func (s *EnterpriseService) ReviewRoleChangeRequest(ctx context.Context, actor models.AuthContext, requestID string, approve bool, note string) (*models.RoleChangeRequest, int, error) {
	s.mu.Lock()
	r, ok := s.roleRequests[requestID]
	if !ok || r.CompanyID != actor.CompanyID {
		s.mu.Unlock()
		return nil, 0, ErrNotFound
	}
	actorUID := strings.TrimSpace(actor.FirebaseUID)
	actorEmail := normalizeIdentityEmail(actor.Email)
	requesterUID := strings.TrimSpace(r.RequestedByUID)
	requesterEmail := normalizeIdentityEmail(r.RequestedByEmail)
	targetUID := strings.TrimSpace(r.TargetUID)
	targetEmail := normalizeIdentityEmail(r.TargetEmail)

	sameRequesterID := actorUID != "" && requesterUID != "" && actorUID == requesterUID
	sameRequesterEmail := actorEmail != "" && requesterEmail != "" && actorEmail == requesterEmail
	sameTargetID := actorUID != "" && targetUID != "" && actorUID == targetUID
	sameTargetEmail := actorEmail != "" && targetEmail != "" && actorEmail == targetEmail

	if sameRequesterID || sameRequesterEmail || sameTargetID || sameTargetEmail {
		log.Printf(
			"SoD self-approval blocked: request_id=%s company_id=%s approve=%t same_requester_id=%t same_requester_email=%t same_target_id=%t same_target_email=%t has_requester_email=%t has_target_email=%t",
			r.ID, r.CompanyID, approve,
			sameRequesterID, sameRequesterEmail, sameTargetID, sameTargetEmail,
			requesterEmail != "", targetEmail != "",
		)
		s.mu.Unlock()
		return nil, 0, ErrSelfApprovalForbidden
	}
	if s.nowFn().UTC().After(r.ExpiresAt) {
		r.Status = models.RoleReqExpired
		s.mu.Unlock()
		return nil, 0, ErrRequestExpired
	}
	now := s.nowFn().UTC()
	r.ReviewedByUID = actorUID
	r.ReviewedByEmail = actorEmail
	r.ReviewNote = note
	r.ReviewedAt = &now

	newVersion := 0
	if approve {
		r.Status = models.RoleReqApproved
		if targetUID != "" {
			vKey := s.key2(r.CompanyID, targetUID)
			s.memberVersions[vKey]++
			newVersion = s.memberVersions[vKey]
		}
	} else {
		r.Status = models.RoleReqRejected
	}
	cp := *r
	s.mu.Unlock()

	if approve && s.memberCache != nil && targetUID != "" {
		s.memberCache.Invalidate(targetUID)
	}
	if s.auditLogger != nil {
		_ = s.auditLogger.Record(ctx, repositories.AuditLogEntry{
			CompanyID:  r.CompanyID,
			ActorCode:  actor.UserCode,
			Action:     "rbac.role_change_request." + cp.Status,
			EntityType: "role_change_request",
			EntityID:   r.ID,
			Metadata: map[string]any{
				"actor_uid":          actorUID,
				"actor_email":        actorEmail,
				"requester_uid":      requesterUID,
				"requester_email":    requesterEmail,
				"target_uid":         targetUID,
				"target_email":       targetEmail,
				"division":           r.Division,
				"old_value":          map[string]any{"role_scope": r.OldRoleScope, "permissions": r.OldPermissions},
				"new_value":          map[string]any{"role_scope": r.NewRoleScope, "permissions": r.NewPermissions, "member_version": newVersion},
				"reason":             note,
			},
		})
	}
	return &cp, newVersion, nil
}

// GetMemberVersion returns the current session epoch for a member.
func (s *EnterpriseService) GetMemberVersion(companyID, uid string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.memberVersions[s.key2(companyID, uid)]
}

// UpsertChecklist creates or updates a division close checklist entry for an open period.
func (s *EnterpriseService) UpsertChecklist(companyID, periodID, division, moduleKey, status, actorUID, notes string) (*models.PeriodCloseChecklist, error) {
	if !models.IsValidDivision(division) {
		return nil, fmt.Errorf("invalid division: %s", division)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := companyID + "|" + periodID + "|" + division + "|" + moduleKey
	item, ok := s.checklists[k]
	if !ok {
		item = &models.PeriodCloseChecklist{
			ID:        newUUID(),
			CompanyID: companyID,
			PeriodID:  periodID,
			Division:  division,
			ModuleKey: moduleKey,
		}
		s.checklists[k] = item
	}
	item.Status = status
	item.Notes = notes
	if status == "VERIFIED" {
		item.VerifiedByUID = actorUID
	} else {
		item.CheckedByUID = actorUID
	}
	item.UpdatedAt = s.nowFn().UTC()
	cp := *item
	return &cp, nil
}

// ListChecklists returns close checklists for a company period.
func (s *EnterpriseService) ListChecklists(companyID, periodID string) []*models.PeriodCloseChecklist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.PeriodCloseChecklist
	for _, c := range s.checklists {
		if c.CompanyID == companyID && c.PeriodID == periodID {
			cp := *c
			out = append(out, &cp)
		}
	}
	return out
}

// GetAITraceRules returns active AI trace rules (read-only defaults in lean mode).
func (s *EnterpriseService) GetAITraceRules(companyID string) ([]*models.AITraceRule, models.OperatingMode) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	mode := s.companyModes[companyID]
	if mode == "" {
		mode = models.ModeLean
	}
	if mode == models.ModeLean {
		return []*models.AITraceRule{
			{
				CompanyID: companyID,
				Division:  models.DivisionAccountingGL,
				RulesJSON: map[string]any{"mode": "lean_default_read_only", "custom_rules_enabled": false},
				UpdatedBy: "system",
			},
		}, mode
	}
	var out []*models.AITraceRule
	for _, r := range s.aiTraceRules[companyID] {
		cp := *r
		out = append(out, &cp)
	}
	return out, mode
}

// UpdateAITraceRules updates custom rules for a division. Rejected in lean mode with ErrFeatureNotAvailableInMode.
func (s *EnterpriseService) UpdateAITraceRules(companyID, division string, rules map[string]any, actorUID string) (*models.AITraceRule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := s.companyModes[companyID]
	if mode == "" {
		mode = models.ModeLean
	}
	if mode == models.ModeLean {
		return nil, ErrFeatureNotAvailableInMode
	}
	if !models.IsValidDivision(division) {
		return nil, fmt.Errorf("invalid division: %s", division)
	}
	if s.aiTraceRules[companyID] == nil {
		s.aiTraceRules[companyID] = make(map[string]*models.AITraceRule)
	}
	rule := &models.AITraceRule{
		ID:        newUUID(),
		CompanyID: companyID,
		Division:  division,
		RulesJSON: rules,
		UpdatedBy: actorUID,
		UpdatedAt: s.nowFn().UTC(),
	}
	s.aiTraceRules[companyID][division] = rule
	cp := *rule
	return &cp, nil
}

// RunAITrace creates a mode-aware trace bound to a deterministic state_hash.
func (s *EnterpriseService) RunAITrace(companyID, periodID, actorUID, stateHash, summary string, initialFindings []models.AIFinding) (*models.AITrace, []*models.AIFinding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := s.companyModes[companyID]
	if mode == "" {
		mode = models.ModeLean
	}
	depth := models.ResolveTraceDepth(mode)
	trace := &models.AITrace{
		ID:         newUUID(),
		CompanyID:  companyID,
		PeriodID:   periodID,
		TraceDepth: depth,
		StateHash:  stateHash,
		Status:     models.AITraceCompleted,
		Summary:    summary,
		CreatedBy:  actorUID,
		CreatedAt:  s.nowFn().UTC(),
	}
	s.aiTraces[trace.ID] = trace

	var savedFindings []*models.AIFinding
	for _, f := range initialFindings {
		f.ID = newUUID()
		f.TraceID = trace.ID
		f.CompanyID = companyID
		f.PeriodID = periodID
		f.Status = models.AIFindingSuggested
		cp := f
		s.aiFindings[f.ID] = &cp
		out := cp
		savedFindings = append(savedFindings, &out)
	}
	traceOut := *trace
	return &traceOut, savedFindings
}

// InvalidateStaleTraces marks active traces and findings as STALE when period state_hash changes.
func (s *EnterpriseService) InvalidateStaleTraces(ctx context.Context, companyID, periodID, newStateHash, notifyEmail string) int {
	s.mu.Lock()
	var staleTraceIDs []string
	for _, t := range s.aiTraces {
		if t.CompanyID == companyID && t.PeriodID == periodID && t.Status == models.AITraceCompleted && t.StateHash != newStateHash {
			t.Status = models.AITraceStale
			staleTraceIDs = append(staleTraceIDs, t.ID)
		}
	}
	staleSet := make(map[string]struct{}, len(staleTraceIDs))
	for _, id := range staleTraceIDs {
		staleSet[id] = struct{}{}
	}
	for _, f := range s.aiFindings {
		if _, ok := staleSet[f.TraceID]; ok && f.Status != models.AIFindingRejected {
			f.Status = models.AIFindingStale
		}
	}
	mode := s.companyModes[companyID]
	s.mu.Unlock()

	if len(staleTraceIDs) > 0 && mode == models.ModeEnterprise && s.emailService != nil && s.emailService.APIKey != "" && notifyEmail != "" {
		_, _ = s.emailService.SendEventEmail(ctx, EventEmailRequest{
			IdempotencyKey: fmt.Sprintf("aruna-ai-stale/%s/%s/%s", companyID, staleTraceIDs[0], newStateHash[:min(8, len(newStateHash))]),
			RecipientEmail: notifyEmail,
			Subject:        "[aruna.org] Peringatan: AI Trace Menjadi STALE",
			HTMLBody:       fmt.Sprintf("<p>Terdapat %d AI trace di periode <code>%s</code> yang menjadi STALE dan wajib dijalankan ulang sebelum period lock.</p>", len(staleTraceIDs), periodID),
		})
	}
	return len(staleTraceIDs)
}

// CanLockPeriod verifies enterprise STALE lock-blocking policy.
func (s *EnterpriseService) CanLockPeriod(companyID, periodID string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.companyModes[companyID] != models.ModeEnterprise {
		return nil
	}
	for _, t := range s.aiTraces {
		if t.CompanyID == companyID && t.PeriodID == periodID && t.Status == models.AITraceStale {
			return ErrStaleTraceBlockingLock
		}
	}
	return nil
}

// ListFindings returns findings for a trace.
func (s *EnterpriseService) ListFindings(companyID, traceID string) []*models.AIFinding {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*models.AIFinding
	for _, f := range s.aiFindings {
		if f.CompanyID == companyID && f.TraceID == traceID {
			cp := *f
			out = append(out, &cp)
		}
	}
	return out
}

// ReviewFinding records human review (SoD: trace creator cannot self-approve their own finding).
func (s *EnterpriseService) ReviewFinding(actor models.AuthContext, findingID, decision, note string) (*models.AIFinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.aiFindings[findingID]
	if !ok || f.CompanyID != actor.CompanyID {
		return nil, ErrNotFound
	}
	if t, ok := s.aiTraces[f.TraceID]; ok && t.CreatedBy == actor.FirebaseUID {
		return nil, ErrSelfApprovalForbidden
	}
	if decision != models.AIFindingApproved && decision != models.AIFindingRejected && decision != models.AIFindingNeedsRevision {
		return nil, fmt.Errorf("invalid finding review decision: %s", decision)
	}
	now := s.nowFn().UTC()
	f.Status = decision
	f.ReviewedBy = actor.FirebaseUID
	f.ReviewNote = note
	f.ReviewedAt = &now
	cp := *f
	return &cp, nil
}

// PublishExecutiveSnapshot stores an immutable snapshot for a LOCKED period.
func (s *EnterpriseService) PublishExecutiveSnapshot(companyID, periodID, stateHash, approvedBy string, metrics map[string]any) (*models.ExecutiveSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.periodStatuses[s.key2(companyID, periodID)] != "locked" {
		return nil, ErrPeriodNotLocked
	}
	k := s.key2(companyID, periodID)
	ver := 1
	if existing, ok := s.executiveSnapshots[k]; ok {
		ver = existing.Version + 1
	}
	snap := &models.ExecutiveSnapshot{
		ID:          newUUID(),
		CompanyID:   companyID,
		PeriodID:    periodID,
		StateHash:   stateHash,
		Version:     ver,
		MetricsJSON: metrics,
		ApprovedBy:  approvedBy,
		LockedAt:    s.nowFn().UTC(),
	}
	s.executiveSnapshots[k] = snap
	cp := *snap
	return &cp, nil
}

// GetExecutiveDashboard returns the locked executive snapshot for a period.
func (s *EnterpriseService) GetExecutiveDashboard(companyID, periodID string) (*models.ExecutiveSnapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.periodStatuses[s.key2(companyID, periodID)] != "locked" {
		return nil, ErrPeriodNotLocked
	}
	snap, ok := s.executiveSnapshots[s.key2(companyID, periodID)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *snap
	return &cp, nil
}
