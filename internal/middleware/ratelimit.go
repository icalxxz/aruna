package middleware

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"backend/internal/models"
)

// OTPRateLimiter enforces thread-safe sliding-window limits per IP and per email
// to protect Resend email quota and prevent OTP spamming.
type OTPRateLimiter struct {
	mu           sync.Mutex
	maxPerWindow int
	window       time.Duration
	buckets      map[string][]time.Time
	nowFunc      func() time.Time
	lastCleanup  time.Time
}

// NewOTPRateLimiter constructs a sliding-window rate limiter.
func NewOTPRateLimiter(maxPerWindow int, window time.Duration) *OTPRateLimiter {
	if maxPerWindow <= 0 {
		maxPerWindow = 5
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	now := time.Now().UTC()
	return &OTPRateLimiter{
		maxPerWindow: maxPerWindow,
		window:       window,
		buckets:      make(map[string][]time.Time),
		nowFunc:      func() time.Time { return time.Now().UTC() },
		lastCleanup:  now,
	}
}

// Allow checks and records a hit for the given key. Returns (allowed, retryAfterSeconds).
func (l *OTPRateLimiter) Allow(key string) (bool, int) {
	if l == nil {
		return true, 0
	}
	cleanKey := strings.ToLower(strings.TrimSpace(key))
	if cleanKey == "" {
		return true, 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.nowFunc()
	cutoff := now.Add(-l.window)

	// Opportunistic cleanup so memory stays bounded.
	if now.Sub(l.lastCleanup) > l.window {
		for k, times := range l.buckets {
			kept := pruneTimes(times, cutoff)
			if len(kept) == 0 {
				delete(l.buckets, k)
			} else {
				l.buckets[k] = kept
			}
		}
		l.lastCleanup = now
	}

	recent := pruneTimes(l.buckets[cleanKey], cutoff)
	if len(recent) >= l.maxPerWindow {
		retryAfter := int(recent[0].Add(l.window).Sub(now).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		l.buckets[cleanKey] = recent
		return false, retryAfter
	}

	l.buckets[cleanKey] = append(recent, now)
	return true, 0
}

func pruneTimes(times []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(times) && !times[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return times
	}
	if idx >= len(times) {
		return nil
	}
	out := make([]time.Time, len(times)-idx)
	copy(out, times[idx:])
	return out
}

// ExtractClientIP returns the client's IP address respecting X-Forwarded-For / X-Real-IP headers.
func ExtractClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		if len(parts) > 0 {
			ip := strings.TrimSpace(parts[0])
			if ip != "" {
				return ip
			}
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		return xrip
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// RateLimitMiddleware applies a per-IP sliding-window limit to sensitive routes.
func RateLimitMiddleware(limiter *OTPRateLimiter, keyPrefix string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			ip := ExtractClientIP(r)
			key := keyPrefix + ":" + ip
			if allowed, retryAfter := limiter.Allow(key); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				models.WriteJSON(w, http.StatusTooManyRequests, models.APIResponse{
					Success: false,
					Code:    "RATE_LIMITED",
					Error:   "terlalu banyak permintaan, silakan coba beberapa saat lagi",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
