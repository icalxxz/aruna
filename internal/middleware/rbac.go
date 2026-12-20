package middleware

import (
	"net/http"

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
