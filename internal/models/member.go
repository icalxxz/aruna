package models

import "time"

// UserProfile mirrors the Firestore users/{firebase_uid} document.
// Role is strictly managed by backend: "admin" for company creators, "user" for regular users.
type UserProfile struct {
	UID              string    `json:"uid" firestore:"uid"`
	Email            string    `json:"email" firestore:"email"`
	DisplayName      string    `json:"display_name" firestore:"display_name"`
	DisplayNameLower string    `json:"-" firestore:"display_name_lower"`
	Role             string    `json:"role" firestore:"role"` // "admin" | "user"
	CompanyID        string    `json:"company_id,omitempty" firestore:"company_id,omitempty"`
	PhotoURL         string    `json:"photo_url,omitempty" firestore:"photo_url,omitempty"`
	CreatedAt        time.Time `json:"created_at" firestore:"created_at"`
	UpdatedAt        time.Time `json:"updated_at" firestore:"updated_at"`
}

// CompanyMember mirrors the Firestore company_members/{company_id}_{firebase_uid} document.
type CompanyMember struct {
	CompanyID        string       `json:"company_id" firestore:"company_id"`
	FirebaseUID      string       `json:"firebase_uid" firestore:"firebase_uid"`
	UserCode         string       `json:"user_code" firestore:"user_code"`
	DisplayName      string       `json:"display_name,omitempty" firestore:"display_name,omitempty"`
	Email            string       `json:"email" firestore:"email"`
	Role             Role         `json:"role" firestore:"role"`
	Scopes           []Scope      `json:"scopes" firestore:"scopes"`
	Status           MemberStatus `json:"status" firestore:"status"`
	Group            string       `json:"group,omitempty" firestore:"group,omitempty"`
	Division         string       `json:"division,omitempty" firestore:"division,omitempty"`
	RoleScope        string       `json:"role_scope,omitempty" firestore:"role_scope,omitempty"`
	RoleID           string       `json:"role_id,omitempty" firestore:"role_id,omitempty"`
	Permissions      []string     `json:"permissions,omitempty" firestore:"permissions,omitempty"`
	MemberVersion    int          `json:"member_version,omitempty" firestore:"member_version,omitempty"`
	BroadcastOptedIn bool         `json:"broadcast_opted_in" firestore:"broadcast_opted_in"`
	JoinedAt         *time.Time   `json:"joined_at,omitempty" firestore:"joined_at,omitempty"`
	RevokedAt        *time.Time   `json:"revoked_at,omitempty" firestore:"revoked_at,omitempty"`
}

// CompanyProfile mirrors the Firestore companies/{company_id} document.
type CompanyProfile struct {
	ID             string     `json:"id" firestore:"id"`
	Name           string     `json:"name" firestore:"name"`
	NameLower      string     `json:"-" firestore:"name_lower"`
	ActiveCodeHash string     `json:"-" firestore:"active_code_hash"`
	CodeCycleID    string     `json:"code_cycle_id" firestore:"code_cycle_id"`
	CodeExpiresAt   *time.Time `json:"code_expires_at,omitempty" firestore:"code_expires_at,omitempty"`
	OperatingMode   string     `json:"operating_mode,omitempty" firestore:"operating_mode,omitempty"`
	ActiveDivisions []string   `json:"active_divisions,omitempty" firestore:"active_divisions,omitempty"`
	CreatedByUID    string     `json:"created_by_uid" firestore:"created_by_uid"`
	CreatedAt      time.Time  `json:"created_at" firestore:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at" firestore:"updated_at"`
}

// CodeRotationType distinguishes scheduled 7-day rotation vs manual anti-leak rotation.
type CodeRotationType string

const (
	RotationRoutine7d      CodeRotationType = "routine_7d"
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
