package models

import "time"

// CompanyMember mirrors the Firestore company_members/{company_id}_{firebase_uid} document.
type CompanyMember struct {
	CompanyID        string       `json:"company_id" firestore:"company_id"`
	FirebaseUID      string       `json:"firebase_uid" firestore:"firebase_uid"`
	UserCode         string       `json:"user_code" firestore:"user_code"`
	Email            string       `json:"email" firestore:"email"`
	Role             Role         `json:"role" firestore:"role"`
	Scopes           []Scope      `json:"scopes" firestore:"scopes"`
	Status           MemberStatus `json:"status" firestore:"status"`
	BroadcastOptedIn bool         `json:"broadcast_opted_in" firestore:"broadcast_opted_in"`
	JoinedAt         *time.Time   `json:"joined_at,omitempty" firestore:"joined_at,omitempty"`
	RevokedAt        *time.Time   `json:"revoked_at,omitempty" firestore:"revoked_at,omitempty"`
}

// CompanyProfile mirrors the Firestore companies/{company_id} document.
type CompanyProfile struct {
	ID              string     `json:"id" firestore:"id"`
	Name            string     `json:"name" firestore:"name"`
	ActiveCodeHash  string     `json:"-" firestore:"active_code_hash"`
	CodeCycleID     string     `json:"code_cycle_id" firestore:"code_cycle_id"`
	CodeExpiresAt   *time.Time `json:"code_expires_at,omitempty" firestore:"code_expires_at,omitempty"`
	CreatedByUID    string     `json:"created_by_uid" firestore:"created_by_uid"`
	CreatedAt       time.Time  `json:"created_at" firestore:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at" firestore:"updated_at"`
}

// CodeRotationType distinguishes scheduled 7-day rotation vs manual anti-leak rotation.
type CodeRotationType string

const (
	RotationRoutine7d     CodeRotationType = "routine_7d"
	RotationManualAntiLeak CodeRotationType = "manual_anti_leak"
)

// CodeRotationLog mirrors Firestore code_rotation_logs/{log_id}.
type CodeRotationLog struct {
	ID              string           `json:"id" firestore:"id"`
	CompanyID       string           `json:"company_id" firestore:"company_id"`
	RotationType    CodeRotationType `json:"rotation_type" firestore:"rotation_type"`
	CycleID         string           `json:"cycle_id" firestore:"cycle_id"`
	TriggeredByCode string           `json:"triggered_by_code" firestore:"triggered_by_code"`
	RecipientCount  int              `json:"recipient_count" firestore:"recipient_count"`
	CreatedAt       time.Time        `json:"created_at" firestore:"created_at"`
}
