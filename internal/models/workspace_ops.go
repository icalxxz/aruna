package models

import "time"

// NameChangeStatus represents the review state of a member's name change request.
type NameChangeStatus string

const (
	NameChangePending  NameChangeStatus = "pending"
	NameChangeApproved NameChangeStatus = "approved"
	NameChangeRejected NameChangeStatus = "rejected"
)

// NameChangeRequest mirrors Firestore name_change_requests/{id}.
type NameChangeRequest struct {
	ID            string           `json:"id" firestore:"id"`
	CompanyID     string           `json:"company_id" firestore:"company_id"`
	FirebaseUID   string           `json:"firebase_uid" firestore:"firebase_uid"`
	Email         string           `json:"email" firestore:"email"`
	CurrentName   string           `json:"current_name" firestore:"current_name"`
	RequestedName string           `json:"requested_name" firestore:"requested_name"`
	Status        NameChangeStatus `json:"status" firestore:"status"`
	ReviewerNote  string           `json:"reviewer_note,omitempty" firestore:"reviewer_note,omitempty"`
	ReviewedByUID string           `json:"reviewed_by_uid,omitempty" firestore:"reviewed_by_uid,omitempty"`
	CreatedAt     time.Time        `json:"created_at" firestore:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at" firestore:"updated_at"`
}

// TaskStatus represents the lifecycle state of a company task.
type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskSubmitted TaskStatus = "submitted"
	TaskApproved  TaskStatus = "approved"
	TaskRevision  TaskStatus = "revision"
	TaskRejected  TaskStatus = "rejected"
)

// TaskItem mirrors Firestore company_tasks/{id}.
type TaskItem struct {
	ID             string     `json:"id" firestore:"id"`
	CompanyID      string     `json:"company_id" firestore:"company_id"`
	Title          string     `json:"title" firestore:"title"`
	Description    string     `json:"description,omitempty" firestore:"description,omitempty"`
	AssignedRole   Role       `json:"assigned_role" firestore:"assigned_role"`
	AssignedEmail  string     `json:"assigned_email,omitempty" firestore:"assigned_email,omitempty"`
	AssignedUID    string     `json:"assigned_uid,omitempty" firestore:"assigned_uid,omitempty"`
	Status         TaskStatus `json:"status" firestore:"status"`
	SubmissionNote string     `json:"submission_note,omitempty" firestore:"submission_note,omitempty"`
	ReviewNote     string     `json:"review_note,omitempty" firestore:"review_note,omitempty"`
	DueDate        string     `json:"due_date,omitempty" firestore:"due_date,omitempty"`
	WarnCount      int        `json:"warn_count" firestore:"warn_count"`
	LastWarnedAt   *time.Time `json:"last_warned_at,omitempty" firestore:"last_warned_at,omitempty"`
	CreatedByUID   string     `json:"created_by_uid" firestore:"created_by_uid"`
	CreatedByName  string     `json:"created_by_name,omitempty" firestore:"created_by_name,omitempty"`
	SubmittedByUID string     `json:"submitted_by_uid,omitempty" firestore:"submitted_by_uid,omitempty"`
	ReviewedByUID  string     `json:"reviewed_by_uid,omitempty" firestore:"reviewed_by_uid,omitempty"`
	CreatedAt      time.Time  `json:"created_at" firestore:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at" firestore:"updated_at"`
}

// AppNotification mirrors Firestore app_notifications/{id}.
type AppNotification struct {
	ID            string    `json:"id" firestore:"id"`
	CompanyID     string    `json:"company_id" firestore:"company_id"`
	RecipientUID  string    `json:"recipient_uid,omitempty" firestore:"recipient_uid,omitempty"`
	RecipientRole Role      `json:"recipient_role,omitempty" firestore:"recipient_role,omitempty"`
	Type          string    `json:"type" firestore:"type"`
	Title         string    `json:"title" firestore:"title"`
	Message       string    `json:"message" firestore:"message"`
	TargetTab     string    `json:"target_tab,omitempty" firestore:"target_tab,omitempty"`
	RefID         string    `json:"ref_id,omitempty" firestore:"ref_id,omitempty"`
	IsRead        bool      `json:"is_read" firestore:"is_read"`
	CreatedAt     time.Time `json:"created_at" firestore:"created_at"`
}
