package middleware

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"backend/internal/models"
)

type contextKey string

const authContextKey contextKey = "aruna_auth_context"

// Sentinel errors returned by TokenVerifier implementations so middleware can
// emit structured HTTP codes and non-sensitive diagnostic logs.
var (
	ErrTokenExpired   = errors.New("firebase id token expired")
	ErrTokenRevoked   = errors.New("firebase id token revoked")
	ErrTokenInvalid   = errors.New("firebase id token invalid")
	ErrMemberNotFound = errors.New("member record not found")
	ErrMemberLookup   = errors.New("member lookup failed")
)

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

// ExtractBearerToken parses the Authorization header consistently across middleware
// and controllers, returning a structured error code when missing or malformed.
func ExtractBearerToken(r *http.Request) (token string, code string, errMsg string, ok bool) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return "", "MISSING_TOKEN", "missing Authorization Bearer header", false
	}

	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", "MALFORMED_AUTH_HEADER", "invalid Authorization header format; expected Bearer <token>", false
	}

	token = strings.TrimSpace(parts[1])
	if token == "" {
		return "", "EMPTY_TOKEN", "empty Firebase ID token", false
	}
	return token, "", "", true
}

// ClassifyAuthError maps verifier errors to structured HTTP responses and a
// short reason tag suitable for non-sensitive backend logging.
func ClassifyAuthError(err error) (httpStatus int, code string, publicMsg string, reason string) {
	switch {
	case errors.Is(err, ErrTokenExpired):
		return http.StatusUnauthorized, "TOKEN_EXPIRED", "Firebase ID token has expired; please refresh token and retry", "token_expired"
	case errors.Is(err, ErrTokenRevoked):
		return http.StatusUnauthorized, "TOKEN_REVOKED", "Firebase ID token has been revoked; please sign in again", "token_revoked"
	case errors.Is(err, ErrMemberNotFound):
		return http.StatusForbidden, "MEMBER_NOT_FOUND", "member account not found for authenticated user", "member_not_found"
	case errors.Is(err, ErrMemberLookup):
		return http.StatusServiceUnavailable, "AUTH_BACKEND_ERROR", "unable to verify membership status; please retry", "member_lookup_error"
	default:
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "expired") {
			return http.StatusUnauthorized, "TOKEN_EXPIRED", "Firebase ID token has expired; please refresh token and retry", "token_expired"
		}
		if strings.Contains(msg, "revoked") {
			return http.StatusUnauthorized, "TOKEN_REVOKED", "Firebase ID token has been revoked; please sign in again", "token_revoked"
		}
		if strings.Contains(msg, "audience") || strings.Contains(msg, "aud") || strings.Contains(msg, "project id") {
			return http.StatusUnauthorized, "UNAUTHORIZED", "invalid authentication token audience", "aud_mismatch"
		}
		return http.StatusUnauthorized, "UNAUTHORIZED", "invalid or expired token", "token_invalid"
	}
}

// SanitizeAuthError removes any accidental occurrence of the raw token from log strings.
func SanitizeAuthError(err error, rawToken string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if rawToken != "" {
		msg = strings.ReplaceAll(msg, rawToken, "[REDACTED]")
	}
	return msg
}

// FirebaseAuth enforces Authorization: Bearer <idToken> and rejects inactive/revoked members.
func FirebaseAuth(verifier TokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, code, errMsg, ok := ExtractBearerToken(r)
			if !ok {
				log.Printf("auth: %s %s rejected status=%d code=%s", r.Method, r.URL.Path, http.StatusUnauthorized, code)
				models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{
					Success: false,
					Code:    code,
					Error:   errMsg,
				})
				return
			}

			if verifier == nil {
				log.Printf("auth: %s %s rejected status=%d code=AUTH_NOT_CONFIGURED", r.Method, r.URL.Path, http.StatusServiceUnavailable)
				models.WriteJSON(w, http.StatusServiceUnavailable, models.APIResponse{
					Success: false,
					Code:    "AUTH_NOT_CONFIGURED",
					Error:   "auth verifier not configured",
				})
				return
			}

			ac, err := verifier.VerifyAndResolve(r.Context(), token)
			if err != nil {
				status, errCode, publicMsg, reason := ClassifyAuthError(err)
				log.Printf("auth: %s %s rejected status=%d code=%s reason=%s detail=%q", r.Method, r.URL.Path, status, errCode, reason, SanitizeAuthError(err, token))
				models.WriteJSON(w, status, models.APIResponse{
					Success: false,
					Code:    errCode,
					Error:   publicMsg,
				})
				return
			}

			if ac.Status != models.MemberStatusActive {
				models.WriteJSON(w, http.StatusForbidden, models.APIResponse{
					Success: false,
					Code:    "MEMBER_INACTIVE",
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
