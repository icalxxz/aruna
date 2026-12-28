package models

import (
	"fmt"
	"strings"
	"time"
)

// Workflow statuses for the 4 sub-ledger tabs (documents, payments, parties, fixed_assets).
const (
	WorkflowDraft                     = "draft"
	WorkflowPendingSupervisor         = "pending_supervisor_review"
	WorkflowPendingSupervisorApproval = "pending_supervisor_approval"
	WorkflowNeedsRevision             = "needs_revision"
	WorkflowPendingAdmin              = "pending_admin_approval"
	WorkflowApprovedPosted            = "approved_posted"
	WorkflowRejected                  = "rejected"
)

// Sub-ledger entity types supported by the approval workflow & revision history.
const (
	SubledgerEntityDocument   = "document"
	SubledgerEntityPayment    = "payment"
	SubledgerEntityParty      = "party"
	SubledgerEntityFixedAsset = "fixed_asset"
)

// Subledger workflow revision actions.
const (
	RevActionCreate             = "create"
	RevActionEdit               = "edit"
	RevActionSubmitToSupervisor = "submit_to_supervisor"
	RevActionRequestRevision    = "request_revision"
	RevActionSubmitToAdmin      = "submit_to_admin"
	RevActionApprovePost        = "approve_post"
	RevActionReject             = "reject"
	RevActionDelete             = "delete"
)

// NormalizeSubledgerEntityType validates and normalizes entity_type path params (accepts singular or plural).
func NormalizeSubledgerEntityType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "document", "documents":
		return SubledgerEntityDocument, true
	case "payment", "payments":
		return SubledgerEntityPayment, true
	case "party", "parties":
		return SubledgerEntityParty, true
	case "fixed_asset", "fixed-assets", "fixed_assets", "asset", "assets":
		return SubledgerEntityFixedAsset, true
	default:
		return "", false
	}
}

func isPendingSupervisorStatus(s string) bool {
	return s == WorkflowPendingSupervisor || s == WorkflowPendingSupervisorApproval
}

// IsValidWorkflowStatus reports whether s is a valid sub-ledger workflow status.
func IsValidWorkflowStatus(s string) bool {
	switch s {
	case WorkflowDraft,
		WorkflowPendingSupervisor,
		WorkflowPendingSupervisorApproval,
		WorkflowNeedsRevision,
		WorkflowPendingAdmin,
		WorkflowApprovedPosted,
		WorkflowRejected:
		return true
	default:
		return false
	}
}

// CanTransitionWorkflow enforces the strict state machine:
//   - draft -> pending_supervisor_review | pending_supervisor_approval
//   - needs_revision -> pending_supervisor_review | pending_supervisor_approval
//   - pending_supervisor_review | pending_supervisor_approval -> needs_revision | pending_admin_approval
//   - pending_admin_approval -> approved_posted | needs_revision | rejected
// Direct jumps to approved_posted from any other state are blocked.
func CanTransitionWorkflow(from, to string) bool {
	if from == "" {
		from = WorkflowDraft
	}
	switch from {
	case WorkflowDraft, WorkflowNeedsRevision:
		return isPendingSupervisorStatus(to)
	case WorkflowPendingSupervisor, WorkflowPendingSupervisorApproval:
		return to == WorkflowNeedsRevision || to == WorkflowPendingAdmin
	case WorkflowPendingAdmin:
		return to == WorkflowApprovedPosted || to == WorkflowNeedsRevision || to == WorkflowRejected
	default:
		return false
	}
}

// ValidateWorkflowActor enforces RBAC & segregation of duties for workflow transitions.
func ValidateWorkflowActor(ac *AuthContext, action, fromStatus, createdByCode, submittedByCode, supervisorByCode string) error {
	if ac == nil || ac.Status != MemberStatusActive {
		return fmt.Errorf("unauthorized actor")
	}
	actor := strings.TrimSpace(ac.UserCode)
	switch action {
	case RevActionSubmitToSupervisor:
		if ac.Role != RoleStaff && ac.Role != RoleSupervisor && ac.Role != RoleAdmin {
			return fmt.Errorf("peran tidak diizinkan mengajukan ke Supervisor")
		}
		if fromStatus != "" && fromStatus != WorkflowDraft && fromStatus != WorkflowNeedsRevision {
			return fmt.Errorf("hanya record berstatus draft atau needs_revision yang dapat diajukan ke Supervisor")
		}
		if ac.Role == RoleStaff && createdByCode != "" && actor != "" && createdByCode != actor {
			return fmt.Errorf("staff hanya dapat mengajukan draft miliknya sendiri")
		}
		return nil

	case RevActionRequestRevision:
		if ac.Role != RoleSupervisor && ac.Role != RoleAdmin {
			return fmt.Errorf("hanya Supervisor atau Admin yang dapat meminta revisi")
		}
		if !isPendingSupervisorStatus(fromStatus) && fromStatus != WorkflowPendingAdmin {
			return fmt.Errorf("revisi hanya dapat diminta saat status pending_supervisor_approval atau pending_admin_approval")
		}
		if ac.Role == RoleSupervisor && !isPendingSupervisorStatus(fromStatus) {
			return fmt.Errorf("supervisor hanya dapat meminta revisi pada antrean pending_supervisor_approval")
		}
		return nil

	case RevActionSubmitToAdmin:
		if ac.Role != RoleSupervisor && ac.Role != RoleAdmin {
			return fmt.Errorf("hanya Supervisor yang dapat mengajukan data ke Admin")
		}
		if !isPendingSupervisorStatus(fromStatus) {
			return fmt.Errorf("data harus berada pada status pending_supervisor_approval sebelum diajukan ke Admin")
		}
		return nil

	case RevActionApprovePost:
		if ac.Role != RoleAdmin {
			return fmt.Errorf("hanya Admin / Owner yang berwenang melakukan ACC final & posting")
		}
		if fromStatus != WorkflowPendingAdmin {
			return fmt.Errorf("loncatan langsung ke approved_posted diblokir: status harus pending_admin_approval")
		}
		if actor != "" && ((createdByCode != "" && actor == createdByCode) ||
			(submittedByCode != "" && actor == submittedByCode) ||
			(supervisorByCode != "" && actor == supervisorByCode)) {
			return fmt.Errorf("segregation of duties: pembuat, pengaju, atau supervisor tidak boleh menyetujui (self-approval) data sendiri")
		}
		return nil

	case RevActionReject:
		if ac.Role != RoleAdmin {
			return fmt.Errorf("hanya Admin / Owner yang berwenang menolak (reject) pengajuan akhir")
		}
		if fromStatus != WorkflowPendingAdmin {
			return fmt.Errorf("penolakan hanya valid saat status pending_admin_approval")
		}
		return nil

	default:
		return fmt.Errorf("aksi workflow tidak dikenal: %s", action)
	}
}

// CanEditSubledgerRecord enforces edit RBAC & status guards.
func CanEditSubledgerRecord(ac *AuthContext, workflowStatus, createdByCode string) error {
	if ac == nil || ac.Status != MemberStatusActive {
		return fmt.Errorf("unauthorized actor")
	}
	if workflowStatus == "" {
		workflowStatus = WorkflowDraft
	}
	if workflowStatus == WorkflowApprovedPosted || workflowStatus == WorkflowRejected {
		return fmt.Errorf("record berstatus %s tidak dapat diedit", workflowStatus)
	}
	if ac.Role == RoleStaff {
		if workflowStatus != WorkflowDraft && workflowStatus != WorkflowNeedsRevision {
			return fmt.Errorf("staff tidak dapat mengedit record yang sudah diajukan atau diproses")
		}
		if createdByCode != "" && ac.UserCode != "" && createdByCode != ac.UserCode {
			return fmt.Errorf("staff hanya dapat mengedit draft miliknya sendiri")
		}
		return nil
	}
	if ac.Role == RoleSupervisor {
		if workflowStatus != WorkflowDraft && workflowStatus != WorkflowPendingSupervisor && workflowStatus != WorkflowNeedsRevision {
			return fmt.Errorf("supervisor tidak dapat mengedit record pada status %s", workflowStatus)
		}
		return nil
	}
	if ac.Role == RoleAdmin {
		return nil
	}
	return fmt.Errorf("peran tidak memiliki akses edit")
}

// CanDeleteSubledgerRecord enforces hard-delete protection: Staff cannot delete submitted/processed records.
func CanDeleteSubledgerRecord(ac *AuthContext, workflowStatus, createdByCode string) error {
	if ac == nil || ac.Status != MemberStatusActive {
		return fmt.Errorf("unauthorized actor")
	}
	if workflowStatus == "" {
		workflowStatus = WorkflowDraft
	}
	if ac.Role == RoleStaff {
		if workflowStatus != WorkflowDraft && workflowStatus != WorkflowNeedsRevision {
			return fmt.Errorf("staff tidak boleh menghapus record yang sudah diajukan atau diproses")
		}
		if createdByCode != "" && ac.UserCode != "" && createdByCode != ac.UserCode {
			return fmt.Errorf("staff hanya dapat menghapus draft miliknya sendiri")
		}
		return nil
	}
	if ac.Role == RoleSupervisor {
		return fmt.Errorf("supervisor tidak diizinkan melakukan hard-delete; gunakan Minta Revisi atau ajukan ke Admin")
	}
	if ac.Role == RoleAdmin {
		if workflowStatus == WorkflowApprovedPosted {
			return fmt.Errorf("record yang sudah approved_posted tidak dapat di-hard-delete")
		}
		return nil
	}
	return fmt.Errorf("peran tidak memiliki akses hapus")
}

// SubledgerRevision represents one immutable audit trail row in subledger_revisions.
type SubledgerRevision struct {
	ID         string         `json:"id"`
	CompanyID  string         `json:"company_id"`
	EntityType string         `json:"entity_type"`
	EntityID   string         `json:"entity_id"`
	Version    int            `json:"version"`
	Action     string         `json:"action"`
	FromStatus string         `json:"from_status,omitempty"`
	ToStatus   string         `json:"to_status,omitempty"`
	ActorCode  string         `json:"actor_code"`
	ActorRole  string         `json:"actor_role"`
	Note       string         `json:"note,omitempty"`
	Changes    map[string]any `json:"changes,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// WorkflowMetadata holds approval state & optimistic lock version attached to each sub-ledger record.
type WorkflowMetadata struct {
	WorkflowStatus   string     `json:"workflow_status"`
	Version          int        `json:"version"`
	SubmittedByCode  string     `json:"submitted_by_code,omitempty"`
	SubmittedAt      *time.Time `json:"submitted_at,omitempty"`
	SupervisorByCode string     `json:"supervisor_by_code,omitempty"`
	SupervisorAt     *time.Time `json:"supervisor_at,omitempty"`
	ApprovedByCode   string     `json:"approved_by_code,omitempty"`
	ApprovedAt       *time.Time `json:"approved_at,omitempty"`
	RejectedByCode   string     `json:"rejected_by_code,omitempty"`
	RejectedAt       *time.Time `json:"rejected_at,omitempty"`
	ReviewNote       string     `json:"review_note,omitempty"`
}

// BuildFieldDiff returns a map of changed fields {field: {"before": oldVal, "after": newVal}}.
func BuildFieldDiff(before, after map[string]any) map[string]any {
	diff := map[string]any{}
	for k, afterVal := range after {
		beforeVal, exists := before[k]
		if !exists || fmt.Sprintf("%v", beforeVal) != fmt.Sprintf("%v", afterVal) {
			diff[k] = map[string]any{
				"before": beforeVal,
				"after":  afterVal,
			}
		}
	}
	return diff
}
