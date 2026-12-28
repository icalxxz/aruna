package models

import "time"

// Role defines the authorization role of a company member.
type Role string

const (
	RoleAdmin      Role = "admin"
	RoleSupervisor Role = "supervisor"
	RoleStaff      Role = "staff"
	RoleExecutive  Role = "executive"
)

// Scope defines operational scopes assigned to staff members.
type Scope string

const (
	ScopeSales       Scope = "sales"
	ScopeProcurement Scope = "procurement"
	ScopeTreasury    Scope = "treasury"
	ScopeAssets      Scope = "assets"
)

// MemberStatus defines the lifecycle state of a member in Firestore.
type MemberStatus string

const (
	MemberStatusPending MemberStatus = "pending"
	MemberStatusActive  MemberStatus = "active"
	MemberStatusRevoked MemberStatus = "revoked"
)

// AuthContext is resolved per request from Firebase ID Token + Firestore membership.
type AuthContext struct {
	FirebaseUID   string       `json:"firebase_uid"`
	Email         string       `json:"email"`
	CompanyID     string       `json:"company_id"`
	UserCode      string       `json:"user_code"`
	Role          Role         `json:"role"`
	Scopes        []Scope      `json:"scopes"`
	Status        MemberStatus `json:"status"`
	Group         string       `json:"group,omitempty"`
	Division      string       `json:"division,omitempty"`
	RoleScope     string       `json:"role_scope,omitempty"`
	RoleID        string       `json:"role_id,omitempty"`
	Permissions   []string     `json:"permissions,omitempty"`
	MemberVersion int          `json:"member_version,omitempty"`
}

// HasScope returns true if the user has the requested scope or is an admin.
func (a AuthContext) HasScope(target Scope) bool {
	if a.Role == RoleAdmin {
		return true
	}
	for _, s := range a.Scopes {
		if s == target {
			return true
		}
	}
	return false
}

// HasPermission checks module:action authorization flags strictly.
// Dotted display aliases (e.g. "admin.audit") are NEVER used as authorization truth.
func (a AuthContext) HasPermission(permission string) bool {
	if a.Status != MemberStatusActive {
		return false
	}
	// Executive is strictly read-only for locked executive snapshots.
	if a.Role == RoleExecutive || a.RoleScope == RoleScopeExecutive {
		return permission == "executive:view" || permission == "executive_snapshots:view"
	}
	if a.Role == RoleAdmin && (a.RoleScope == "" || a.RoleScope == RoleScopeOwner || a.RoleScope == RoleScopeMainAdmin) {
		return true
	}
	for _, p := range a.Permissions {
		if p == permission {
			return true
		}
	}
	return false
}

// VerifiedSession represents an HMAC-signed, HttpOnly session cookie payload issued only
// after a user successfully completes email OTP verification.
type VerifiedSession struct {
	FirebaseUID   string    `json:"uid"`
	Email         string    `json:"email"`
	CompanyID     string    `json:"company_id"`
	AccessType    string    `json:"access_type"`
	OTPVerifiedAt time.Time `json:"otp_verified_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}
