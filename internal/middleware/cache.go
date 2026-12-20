package middleware

import (
	"sync"
	"time"

	"backend/internal/models"
)

type cachedMember struct {
	auth      *models.AuthContext
	expiresAt time.Time
}

// MemberCache stores resolved AuthContext entries in memory for MEMBER_CACHE_TTL_SECONDS
// and supports explicit Invalidate calls when an admin revokes/deletes a member.
type MemberCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]cachedMember
}

// NewMemberCache creates a new MemberCache with the given TTL.
func NewMemberCache(ttl time.Duration) *MemberCache {
	return &MemberCache{
		ttl:     ttl,
		entries: make(map[string]cachedMember),
	}
}

// Get returns a cached AuthContext if present and not expired.
func (c *MemberCache) Get(firebaseUID string) (*models.AuthContext, bool) {
	if c == nil || c.ttl <= 0 {
		return nil, false
	}
	c.mu.RLock()
	entry, ok := c.entries[firebaseUID]
	c.mu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	copied := *entry.auth
	if entry.auth.Scopes != nil {
		copied.Scopes = append([]models.Scope(nil), entry.auth.Scopes...)
	}
	return &copied, true
}

// Set caches an AuthContext for the configured TTL.
func (c *MemberCache) Set(firebaseUID string, ac *models.AuthContext) {
	if c == nil || c.ttl <= 0 || ac == nil {
		return
	}
	copied := *ac
	if ac.Scopes != nil {
		copied.Scopes = append([]models.Scope(nil), ac.Scopes...)
	}
	c.mu.Lock()
	c.entries[firebaseUID] = cachedMember{
		auth:      &copied,
		expiresAt: time.Now().Add(c.ttl),
	}
	c.mu.Unlock()
}

// Invalidate immediately removes a user's cached membership entry (e.g. on revoke/delete).
func (c *MemberCache) Invalidate(firebaseUID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, firebaseUID)
	c.mu.Unlock()
}
