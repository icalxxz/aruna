package models

// Role defines the authorization role of a company member.
type Role string

const (
	RoleAdmin      Role = "admin"
	RoleSupervisor Role = "supervisor"
	RoleStaff      Role = "staff"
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
	FirebaseUID string       `json:"firebase_uid"`
	Email       string       `json:"email"`
	CompanyID   string       `json:"company_id"`
	UserCode    string       `json:"user_code"`
	Role        Role         `json:"role"`
	Scopes      []Scope      `json:"scopes"`
	Status      MemberStatus `json:"status"`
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
