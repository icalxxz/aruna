package models

import "time"

// PasswordResetToken stores a short-lived SHA-256 hash of a single-use reset token
// issued after a user successfully verifies a password_reset OTP.
// Plaintext reset tokens are NEVER persisted or logged.
type PasswordResetToken struct {
	TokenHash   string     `json:"-" firestore:"token_hash"`
	FirebaseUID string     `json:"firebase_uid" firestore:"firebase_uid"`
	Email       string     `json:"email" firestore:"email"`
	ExpiresAt   time.Time  `json:"expires_at" firestore:"expires_at"`
	UsedAt      *time.Time `json:"used_at,omitempty" firestore:"used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at" firestore:"created_at"`
}
