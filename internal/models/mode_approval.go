package models

import "time"

// CurrentModeTermsVersion is the active consent terms version required for operating mode changes.
const CurrentModeTermsVersion = "v1.0.0"

// ModeApprovalMode defines how an operating mode change request must be authorized.
const (
	ApprovalModeSingleAdminOTP = "single_admin_otp"
	ApprovalModeDualApproval   = "dual_approval"
)

// ModeRequestStatus defines the lifecycle status of a mode_change_requests record.
const (
	ModeReqAwaitingOTP     = "awaiting_otp"
	ModeReqPendingApproval = "pending_approval"
	ModeReqApproved        = "approved"
	ModeReqRejected        = "rejected"
	ModeReqCancelled       = "cancelled"
	ModeReqExpired         = "expired"
)

// ModeConsentAction defines append-only audit actions stored in mode_consent_logs.
const (
	ModeConsentRequested   = "requested"
	ModeConsentOTPVerified = "otp_verified"
	ModeConsentApproved    = "approved"
	ModeConsentRejected    = "rejected"
	ModeConsentCancelled   = "cancelled"
	ModeConsentModeApplied = "mode_applied"
)

// ModeChangeRequest mirrors PostgreSQL mode_change_requests.
// OTP hash is never serialized to JSON responses.
type ModeChangeRequest struct {
	ID               string     `json:"id"`
	CompanyID        string     `json:"company_id"`
	FromMode         string     `json:"from_mode"`
	ToMode           string     `json:"to_mode"`
	RequestedByUID   string     `json:"requested_by_uid"`
	RequestedByEmail string     `json:"requested_by_email"`
	ApprovalMode     string     `json:"approval_mode"`
	Status           string     `json:"status"`
	TermsVersion     string     `json:"terms_version"`
	AcceptedAt       time.Time  `json:"accepted_at"`
	ApprovedByUID    string     `json:"approved_by_uid,omitempty"`
	ApprovedByEmail  string     `json:"approved_by_email,omitempty"`
	DecidedAt        *time.Time `json:"decided_at,omitempty"`
	DecisionNote     string     `json:"decision_note,omitempty"`

	// OTP metadata (safe fields exposed to requester; hash strictly hidden)
	OTPHash        string     `json:"-"`
	OTPExpiresAt   *time.Time `json:"otp_expires_at,omitempty"`
	OTPAttempts    int        `json:"otp_attempts"`
	OTPMaxAttempts int        `json:"otp_max_attempts"`
	OTPLastSentAt  *time.Time `json:"otp_last_sent_at,omitempty"`
	OTPResendCount int        `json:"otp_resend_count"`

	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// ModeConsentLog mirrors PostgreSQL mode_consent_logs (append-only).
type ModeConsentLog struct {
	ID           string    `json:"id"`
	RequestID    string    `json:"request_id"`
	CompanyID    string    `json:"company_id"`
	FromMode     string    `json:"from_mode"`
	ToMode       string    `json:"to_mode"`
	ActorUID     string    `json:"actor_uid"`
	ActorEmail   string    `json:"actor_email"`
	Role         string    `json:"role"`
	Action       string    `json:"action"`
	TermsVersion string    `json:"terms_version"`
	IPAddress    string    `json:"ip_address,omitempty"`
	UserAgent    string    `json:"user_agent,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}
