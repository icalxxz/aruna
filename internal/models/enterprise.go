package models

import "time"

// OperatingMode scales UI complexity and workflow strictness without schema refactoring.
type OperatingMode string

const (
	ModeLean       OperatingMode = "lean"
	ModeGrowth     OperatingMode = "growth"
	ModeEnterprise OperatingMode = "enterprise"
)

// IsValidOperatingMode checks whether mode is one of lean, growth, or enterprise.
func IsValidOperatingMode(m OperatingMode) bool {
	return m == ModeLean || m == ModeGrowth || m == ModeEnterprise
}

// TraceDepth maps operating_mode to AI Financial Tracer depth.
type TraceDepth string

const (
	TraceDepthBasic    TraceDepth = "basic"
	TraceDepthStandard TraceDepth = "standard"
	TraceDepthFull     TraceDepth = "full"
)

// ResolveTraceDepth maps tenant operating_mode to deterministic AI trace_depth.
func ResolveTraceDepth(mode OperatingMode) TraceDepth {
	switch mode {
	case ModeEnterprise:
		return TraceDepthFull
	case ModeGrowth:
		return TraceDepthStandard
	default:
		return TraceDepthBasic
	}
}

// Role scope constants separating authority level from division and role_id.
const (
	RoleScopeOwner         = "owner"
	RoleScopeMainAdmin     = "main_admin"
	RoleScopeDivisionAdmin = "division_admin"
	RoleScopeMaker         = "maker"
	RoleScopeChecker       = "checker"
	RoleScopeViewer        = "viewer"
	RoleScopeExecutive     = "executive"
)

// Operational group constants.
const (
	GroupOpeningBalance = "opening_balance"
	GroupPeriodAudit    = "period_audit"
	GroupFinalAudit     = "final_audit"
	GroupExecutive      = "executive"
)

// 12 SaaS enterprise division identifiers.
const (
	DivisionCorpSecLegal       = "corpsec_legal"
	DivisionFPAStrategy        = "fpa_strategy"
	DivisionTreasury           = "treasury"
	DivisionARBilling          = "ar_billing"
	DivisionAPProcurement      = "ap_procurement"
	DivisionWarehouseInventory = "warehouse_inventory"
	DivisionOperationsAssets   = "operations_assets"
	DivisionHRPayroll          = "hr_payroll"
	DivisionTax                = "tax"
	DivisionAccountingGL       = "accounting_gl"
	DivisionInternalControl    = "internal_control"
	DivisionInternalAudit      = "internal_audit"
)

// AllEnterpriseDivisions returns all 12 active enterprise divisions in canonical order.
func AllEnterpriseDivisions() []string {
	return []string{
		DivisionCorpSecLegal,
		DivisionFPAStrategy,
		DivisionTreasury,
		DivisionARBilling,
		DivisionAPProcurement,
		DivisionWarehouseInventory,
		DivisionOperationsAssets,
		DivisionHRPayroll,
		DivisionTax,
		DivisionAccountingGL,
		DivisionInternalControl,
		DivisionInternalAudit,
	}
}

// ActiveDivisionsForMode returns the default active divisions for a given operating_mode.
func ActiveDivisionsForMode(mode OperatingMode) []string {
	switch mode {
	case ModeEnterprise:
		return AllEnterpriseDivisions()
	case ModeGrowth:
		return []string{
			DivisionTreasury,
			DivisionARBilling,
			DivisionAPProcurement,
			DivisionWarehouseInventory,
			DivisionOperationsAssets,
			DivisionAccountingGL,
			DivisionInternalControl,
		}
	default:
		return []string{
			DivisionTreasury,
			DivisionARBilling,
			DivisionAPProcurement,
			DivisionAccountingGL,
		}
	}
}

// IsValidDivision validates a division identifier against the 12 SaaS divisions.
func IsValidDivision(div string) bool {
	for _, d := range AllEnterpriseDivisions() {
		if d == div {
			return true
		}
	}
	return false
}

// RolePreset represents a pre-seeded UMKM/lean role template.
type RolePreset struct {
	PresetKey   string   `json:"preset_key"`
	RoleID      string   `json:"role_id"`
	DisplayName string   `json:"display_name"`
	Group       string   `json:"group"`
	Division    string   `json:"division"`
	RoleScope   string   `json:"role_scope"`
	Permissions []string `json:"permissions"`
}

// DefaultLeanRolePresets returns ready-to-use presets for lean (UMKM) tenants.
func DefaultLeanRolePresets() []RolePreset {
	return []RolePreset{
		{
			PresetKey:   "cashier_ar",
			RoleID:      "preset_cashier_ar",
			DisplayName: "Kasir / AR",
			Group:       GroupPeriodAudit,
			Division:    DivisionARBilling,
			RoleScope:   RoleScopeMaker,
			Permissions: []string{"ar_billing:view", "ar_billing:create", "ar_billing:submit", "treasury:view"},
		},
		{
			PresetKey:   "purchasing_ap",
			RoleID:      "preset_purchasing_ap",
			DisplayName: "Pembelian / AP",
			Group:       GroupPeriodAudit,
			Division:    DivisionAPProcurement,
			RoleScope:   RoleScopeMaker,
			Permissions: []string{"ap_procurement:view", "ap_procurement:create", "ap_procurement:submit"},
		},
		{
			PresetKey:   "bookkeeper",
			RoleID:      "preset_bookkeeper",
			DisplayName: "Bookkeeper",
			Group:       GroupFinalAudit,
			Division:    DivisionAccountingGL,
			RoleScope:   RoleScopeChecker,
			Permissions: []string{"accounting_gl:view", "accounting_gl:create", "accounting_gl:submit", "treasury:view", "ar_billing:view", "ap_procurement:view"},
		},
		{
			PresetKey:   "viewer",
			RoleID:      "preset_viewer",
			DisplayName: "Viewer",
			Group:       GroupFinalAudit,
			Division:    DivisionAccountingGL,
			RoleScope:   RoleScopeViewer,
			Permissions: []string{"accounting_gl:view", "executive:view"},
		},
	}
}

// RoleChangeRequest status constants.
const (
	RoleReqPending  = "PENDING_APPROVAL"
	RoleReqApproved = "APPROVED"
	RoleReqRejected = "REJECTED"
	RoleReqExpired  = "EXPIRED"
)

// RoleChangeRequest stores a delegated division role/permission change request with diff view & TTL.
type RoleChangeRequest struct {
	ID               string     `json:"id"`
	CompanyID        string     `json:"company_id"`
	Division         string     `json:"division"`
	RequestedByUID   string     `json:"requested_by_uid"`
	RequestedByEmail string     `json:"requested_by_email,omitempty"`
	TargetUID        string     `json:"target_uid"`
	TargetEmail      string     `json:"target_email,omitempty"`
	OldRoleScope     string     `json:"old_role_scope"`
	NewRoleScope     string     `json:"new_role_scope"`
	OldPermissions   []string   `json:"old_permissions"`
	NewPermissions   []string   `json:"new_permissions"`
	Reason           string     `json:"reason"`
	Status           string     `json:"status"`
	ExpiresAt        time.Time  `json:"expires_at"`
	ReviewedByUID    string     `json:"reviewed_by_uid,omitempty"`
	ReviewedByEmail  string     `json:"reviewed_by_email,omitempty"`
	ReviewNote       string     `json:"review_note,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	ReviewedAt       *time.Time `json:"reviewed_at,omitempty"`
}

// PeriodCloseChecklist tracks per-division close readiness for a fiscal period.
type PeriodCloseChecklist struct {
	ID            string    `json:"id"`
	CompanyID     string    `json:"company_id"`
	PeriodID      string    `json:"period_id"`
	Division      string    `json:"division"`
	ModuleKey     string    `json:"module_key"`
	Status        string    `json:"status"`
	CheckedByUID  string    `json:"checked_by_uid,omitempty"`
	VerifiedByUID string    `json:"verified_by_uid,omitempty"`
	Notes         string    `json:"notes,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// AITraceRule configures per-division AI trace thresholds (writable only in growth/enterprise).
type AITraceRule struct {
	ID        string         `json:"id"`
	CompanyID string         `json:"company_id"`
	Division  string         `json:"division"`
	RulesJSON map[string]any `json:"rules_json"`
	UpdatedBy string         `json:"updated_by"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// AITrace status constants.
const (
	AITraceRunning   = "RUNNING"
	AITraceCompleted = "COMPLETED"
	AITraceStale     = "STALE"
	AITraceFailed    = "FAILED"
)

// AIFinding status constants.
const (
	AIFindingSuggested     = "AI_SUGGESTED"
	AIFindingApproved      = "APPROVED"
	AIFindingRejected      = "REJECTED"
	AIFindingNeedsRevision = "NEEDS_REVISION"
	AIFindingStale         = "STALE"
)

// AITrace mirrors ai_traces.
type AITrace struct {
	ID         string     `json:"id"`
	CompanyID  string     `json:"company_id"`
	PeriodID   string     `json:"period_id"`
	TraceDepth TraceDepth `json:"trace_depth"`
	StateHash  string     `json:"state_hash"`
	Status     string     `json:"status"`
	Summary    string     `json:"summary"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
}

// AIFinding mirrors ai_findings.
type AIFinding struct {
	ID                  string         `json:"id"`
	TraceID             string         `json:"trace_id"`
	CompanyID           string         `json:"company_id"`
	PeriodID            string         `json:"period_id"`
	Division            string         `json:"division"`
	Category            string         `json:"category"`
	Severity            string         `json:"severity"`
	Description         string         `json:"description"`
	SuggestedAdjustment map[string]any `json:"suggested_adjustment"`
	Status              string         `json:"status"`
	ReviewedBy          string         `json:"reviewed_by,omitempty"`
	ReviewNote          string         `json:"review_note,omitempty"`
	ReviewedAt          *time.Time     `json:"reviewed_at,omitempty"`
}

// ExecutiveSnapshot mirrors executive_snapshots (immutable once locked).
type ExecutiveSnapshot struct {
	ID          string         `json:"id"`
	CompanyID   string         `json:"company_id"`
	PeriodID    string         `json:"period_id"`
	StateHash   string         `json:"state_hash"`
	Version     int            `json:"version"`
	MetricsJSON map[string]any `json:"metrics_json"`
	ApprovedBy  string         `json:"approved_by"`
	LockedAt    time.Time      `json:"locked_at"`
}
