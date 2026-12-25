package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"backend/internal/models"
)

type contextKey string

const authContextKey contextKey = "aruna_auth_context"

// TokenVerifier abstracts Firebase ID Token verification + Firestore member resolution
// so middleware can be unit-tested and swapped cleanly.
type TokenVerifier interface {
	VerifyAndResolve(ctx context.Context, idToken string) (*models.AuthContext, error)
}

// GetAuthContext retrieves the resolved AuthContext from request context.
func GetAuthContext(ctx context.Context) (*models.AuthContext, bool) {
	ac, ok := ctx.Value(authContextKey).(*models.AuthContext)
	return ac, ok && ac != nil
}

// WithAuthContext injects an AuthContext into the context (useful for tests).
func WithAuthContext(ctx context.Context, ac *models.AuthContext) context.Context {
	return context.WithValue(ctx, authContextKey, ac)
}

// FirebaseAuth enforces Authorization: Bearer <idToken> and rejects inactive/revoked members.
func FirebaseAuth(verifier TokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := strings.TrimSpace(r.Header.Get("Authorization"))
			if !strings.HasPrefix(header, "Bearer ") {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Error:   "missing or invalid Authorization Bearer header",
				})
				return
			}

			token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
			if token == "" {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Error:   "empty Firebase ID token",
				})
				return
			}

			if verifier == nil {
				models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{
					Success: false,
					Error:   "auth verifier not configured",
				})
				return
			}

			ac, err := verifier.VerifyAndResolve(r.Context(), token)
			if err != nil {
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Error:   "invalid or expired token",
				})
				return
			}

			if ac.Status != models.MemberStatusActive {
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
					Success: false,
					Error:   "member account is not active",
				})
				return
			}

			// Enforce session epoch invalidation when client supplies X-Member-Version.
			if rawVer := strings.TrimSpace(r.Header.Get("X-Member-Version")); rawVer != "" && ac.MemberVersion > 0 {
				clientVer, err := strconv.Atoi(rawVer)
				if err != nil || clientVer != ac.MemberVersion {
					models.WriteJSON(w, http.StatusConflict, models.APIResponse{
						Success: false,
						Code:    "MEMBERSHIP_UPDATED",
						Error:   "membership role or division has changed; please reset workspace and re-enter",
					})
					return
				}
			}

			next.ServeHTTP(w, r.WithContext(WithAuthContext(r.Context(), ac)))
		})
	}
}
