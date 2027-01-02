package middleware

import (
	"net/http"
	"strings"
)

var defaultAllowedOrigins = []string{
	"http://localhost:5173",
	"http://127.0.0.1:5173",
	"http://localhost:3000",
	"http://127.0.0.1:3000",
}

// CORS adds Cross-Origin Resource Sharing headers with explicit origin allowlist
// and credentials support for HttpOnly session cookies.
func CORS(next http.Handler) http.Handler {
	return CORSWithOrigins(defaultAllowedOrigins)(next)
}

// CORSWithOrigins builds a CORS middleware restricted to the provided origin list.
// When the Origin header matches the allowlist (or localhost in dev), it echoes
// the exact Origin and enables Access-Control-Allow-Credentials: true.
func CORSWithOrigins(allowedOrigins []string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		norm := strings.TrimRight(strings.TrimSpace(o), "/")
		// Never allow wildcard "*" when credentials (HttpOnly cookies) are enabled.
		if norm != "" && norm != "*" {
			allowed[norm] = struct{}{}
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
			if origin != "" {
				w.Header().Add("Vary", "Origin")
				if _, ok := allowed[origin]; ok {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Credentials", "true")
				}
			}
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Member-Version")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
