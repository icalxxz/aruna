package models

import "time"

// OTPPurpose identifies the authentication flow that owns an OTP challenge.
type OTPPurpose string

const (
	OTPPurposeLogin         OTPPurpose = "login"
	OTPPurposePasswordReset OTPPurpose = "password_reset"
)

// OTPChallenge stores a hashed 5-digit email OTP challenge with TTL and single-use invalidation.
// Plaintext OTP is never persisted or returned in API responses.
type OTPChallenge struct {
	ID          string     `json:"id" firestore:"id"`
	FirebaseUID string     `json:"firebase_uid" firestore:"firebase_uid"`
	Email       string     `json:"email" firestore:"email"`
	Purpose     OTPPurpose `json:"purpose" firestore:"purpose"`
	OTPHash     string     `json:"-" firestore:"otp_hash"`
	Attempts    int        `json:"attempts" firestore:"attempts"`
	MaxAttempts int        `json:"max_attempts" firestore:"max_attempts"`
	ExpiresAt   time.Time  `json:"expires_at" firestore:"expires_at"`
	UsedAt      *time.Time `json:"used_at,omitempty" firestore:"used_at,omitempty"`
	Invalidated bool       `json:"invalidated" firestore:"invalidated"`
	LastSentAt  time.Time  `json:"last_sent_at" firestore:"last_sent_at"`
	CreatedAt   time.Time  `json:"created_at" firestore:"created_at"`
}
