package middleware

import (
	"fmt"
	"net/http"
	"strings"

	"backend/internal/models"
)

// RequireRoles restricts access to requests whose AuthContext.Role matches one of allowed.
func RequireRoles(allowed ...models.Role) func(http.Handler) http.Handler {
	roleSet := make(map[models.Role]struct{}, len(allowed))
	for _, r := range allowed {
		roleSet[r] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ac, ok := GetAuthContext(r.Context())
			if !ok {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Error:   "unauthorized",
				})
				return
			}
			if _, ok := roleSet[ac.Role]; !ok {
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
					Success: false,
					Error:   "insufficient role permissions",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireScope restricts staff access to a specific operational scope (admins always pass).
func RequireScope(scope models.Scope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ac, ok := GetAuthContext(r.Context())
			if !ok {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Error:   "unauthorized",
				})
				return
			}
			if !ac.HasScope(scope) {
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
					Success: false,
					Error:   "insufficient scope permissions",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequirePermission enforces granular module:action permissions (never relying solely on dotted role aliases).
func RequirePermission(permission string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ac, ok := GetAuthContext(r.Context())
			if !ok {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Error:   "unauthorized",
				})
				return
			}
			if !ac.HasPermission(permission) {
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
					Success: false,
					Error:   fmt.Sprintf("missing required permission: %s", permission),
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ValidateDelegatedRoleProposal enforces SoD & permission ceiling rules for role_change_requests.
func ValidateDelegatedRoleProposal(actor models.AuthContext, targetDivision, newRoleScope string, newPermissions []string) error {
	if actor.Status != models.MemberStatusActive {
		return fmt.Errorf("actor membership is not active")
	}
	if !models.IsValidDivision(targetDivision) {
		return fmt.Errorf("invalid division: %s", targetDivision)
	}

	isOwnerOrMainAdmin := actor.Role == models.RoleAdmin && (actor.RoleScope == "" || actor.RoleScope == models.RoleScopeOwner || actor.RoleScope == models.RoleScopeMainAdmin)
	if isOwnerOrMainAdmin {
		return nil
	}

	if actor.RoleScope != models.RoleScopeDivisionAdmin {
		return fmt.Errorf("only division_admin or owner/admin can submit role change requests")
	}
	if actor.Division != targetDivision {
		return fmt.Errorf("division_admin cannot propose cross-division access")
	}
	if newRoleScope == models.RoleScopeOwner || newRoleScope == models.RoleScopeMainAdmin || newRoleScope == models.RoleScopeDivisionAdmin {
		return fmt.Errorf("division_admin cannot escalate role_scope to %s", newRoleScope)
	}
	if targetDivision == models.DivisionInternalAudit {
		return fmt.Errorf("division_admin cannot modify internal_audit permissions")
	}
	for _, perm := range newPermissions {
		p := strings.TrimSpace(perm)
		if p == "periods:lock" || strings.HasPrefix(p, "internal_audit:") {
			return fmt.Errorf("permission %s exceeds division_admin ceiling", p)
		}
		if !strings.HasPrefix(p, targetDivision+":") {
			return fmt.Errorf("cross-division permission %s is forbidden for division %s", p, targetDivision)
		}
	}
	return nil
}
