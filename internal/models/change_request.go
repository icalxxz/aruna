package models

import "time"

// ChangeRequestAction defines the type of mutation proposed by a supervisor.
type ChangeRequestAction string

const (
	ChangeActionUpdate ChangeRequestAction = "UPDATE"
	ChangeActionDelete ChangeRequestAction = "DELETE"
)

// ChangeRequestStatus defines the approval lifecycle for supervisor edit/delete requests.
type ChangeRequestStatus string

const (
	ChangeStatusPendingAdminApproval ChangeRequestStatus = "PENDING_ADMIN_APPROVAL"
	ChangeStatusApproved             ChangeRequestStatus = "APPROVED"
	ChangeStatusRejected             ChangeRequestStatus = "REJECTED"
)

// ChangeRequestEntityType identifies the target record type.
type ChangeRequestEntityType string

const (
	ChangeEntityJournal    ChangeRequestEntityType = "journal"
	ChangeEntityDocument   ChangeRequestEntityType = "document"
	ChangeEntityPayment    ChangeRequestEntityType = "payment"
	ChangeEntityParty      ChangeRequestEntityType = "party"
	ChangeEntityFixedAsset ChangeRequestEntityType = "fixed_asset"
)

// DataChangeRequest stores a supervisor's proposed UPDATE or DELETE pending admin approval.
// Mirrors Firestore collection data_change_requests/{id}.
type DataChangeRequest struct {
	ID               string                  `json:"id" firestore:"id"`
	CompanyID        string                  `json:"company_id" firestore:"company_id"`
	EntityType       ChangeRequestEntityType `json:"entity_type" firestore:"entity_type"`
	EntityID         string                  `json:"entity_id" firestore:"entity_id"`
	EntityLabel      string                  `json:"entity_label,omitempty" firestore:"entity_label,omitempty"`
	Action           ChangeRequestAction     `json:"action" firestore:"action"`
	Status           ChangeRequestStatus     `json:"status" firestore:"status"`
	Reason           string                  `json:"reason" firestore:"reason"`
	BeforeSnapshot   map[string]any          `json:"before_snapshot,omitempty" firestore:"before_snapshot,omitempty"`
	ProposedPayload  map[string]any          `json:"proposed_payload,omitempty" firestore:"proposed_payload,omitempty"`
	RequestedByUID   string                  `json:"requested_by_uid" firestore:"requested_by_uid"`
	RequestedByCode  string                  `json:"requested_by_code" firestore:"requested_by_code"`
	RequestedByEmail string                  `json:"requested_by_email,omitempty" firestore:"requested_by_email,omitempty"`
	RequestedByRole  Role                    `json:"requested_by_role" firestore:"requested_by_role"`
	ReviewedByUID    string                  `json:"reviewed_by_uid,omitempty" firestore:"reviewed_by_uid,omitempty"`
	ReviewedByCode   string                  `json:"reviewed_by_code,omitempty" firestore:"reviewed_by_code,omitempty"`
	RejectionReason  string                  `json:"rejection_reason,omitempty" firestore:"rejection_reason,omitempty"`
	CreatedAt        time.Time               `json:"created_at" firestore:"created_at"`
	UpdatedAt        time.Time               `json:"updated_at" firestore:"updated_at"`
	DecidedAt        *time.Time              `json:"decided_at,omitempty" firestore:"decided_at,omitempty"`
}
