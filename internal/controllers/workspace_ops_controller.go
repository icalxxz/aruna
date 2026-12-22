package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/utils"
)

// WorkspaceOpsStore abstracts Firestore persistence for name requests, tasks, and notifications.
type WorkspaceOpsStore interface {
	GetUserByUID(ctx context.Context, uid string) (*models.UserProfile, error)
	GetMemberByCompanyEmail(ctx context.Context, companyID, email string) (*models.CompanyMember, error)
	UpdateUserDisplayName(ctx context.Context, uid, companyID, displayName string) error
	UserDisplayNameExistsExcludingUID(ctx context.Context, displayName, excludeUID string) (bool, error)

	CreateNameChangeRequest(ctx context.Context, req models.NameChangeRequest) error
	GetNameChangeRequest(ctx context.Context, id string) (*models.NameChangeRequest, error)
	ListNameChangeRequests(ctx context.Context, companyID, statusFilter string) ([]models.NameChangeRequest, error)
	GetLatestUserNameChangeRequest(ctx context.Context, companyID, uid string) (*models.NameChangeRequest, error)

	SaveTask(ctx context.Context, t models.TaskItem) error
	GetTask(ctx context.Context, id string) (*models.TaskItem, error)
	ListTasks(ctx context.Context, companyID string) ([]models.TaskItem, error)

	CreateNotification(ctx context.Context, n models.AppNotification) error
	ListNotificationsForUser(ctx context.Context, companyID, uid string, role models.Role) ([]models.AppNotification, error)
	MarkNotificationRead(ctx context.Context, companyID, id string) error
	MarkAllNotificationsRead(ctx context.Context, companyID, uid string, role models.Role) error
}

// WorkspaceOpsController handles name change requests, task management, and notifications.
type WorkspaceOpsController struct {
	store WorkspaceOpsStore
}

// NewWorkspaceOpsController constructs a WorkspaceOpsController.
func NewWorkspaceOpsController(store WorkspaceOpsStore) *WorkspaceOpsController {
	return &WorkspaceOpsController{store: store}
}

func (c *WorkspaceOpsController) notify(
	ctx context.Context,
	companyID, recipientUID string,
	recipientRole models.Role,
	notifType, title, message, targetTab, refID string,
) {
	if c.store == nil {
		return
	}
	id, err := utils.NewUUIDv4()
	if err != nil {
		id = time.Now().UTC().Format("20060102150405.000000000")
	}
	_ = c.store.CreateNotification(ctx, models.AppNotification{
		ID:            id,
		CompanyID:     companyID,
		RecipientUID:  recipientUID,
		RecipientRole: recipientRole,
		Type:          notifType,
		Title:         title,
		Message:       message,
		TargetTab:     targetTab,
		RefID:         refID,
		IsRead:        false,
		CreatedAt:     time.Now().UTC(),
	})
}

/* =========================
 * Name Change Requests
 * ========================= */

// GetMyNameRequest handles GET /api/v1/profile/name-request.
func (c *WorkspaceOpsController) GetMyNameRequest(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	item, err := c.store.GetLatestUserNameChangeRequest(r.Context(), ac.CompanyID, ac.FirebaseUID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: item})
}

type createNameChangeRequestBody struct {
	RequestedName string `json:"requested_name"`
}

// RequestNameChange handles POST /api/v1/profile/name-request.
func (c *WorkspaceOpsController) RequestNameChange(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var body createNameChangeRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	requestedName := strings.TrimSpace(body.RequestedName)
	if len(requestedName) < 2 || len(requestedName) > 120 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "nama lengkap harus 2 sampai 120 karakter"})
		return
	}
	exists, err := c.store.UserDisplayNameExistsExcludingUID(r.Context(), requestedName, ac.FirebaseUID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if exists {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "nama lengkap sudah digunakan oleh akun lain"})
		return
	}

	currentName := ac.Email
	if u, uErr := c.store.GetUserByUID(r.Context(), ac.FirebaseUID); uErr == nil && u != nil && u.DisplayName != "" {
		currentName = u.DisplayName
	}

	id, _ := utils.NewUUIDv4()
	now := time.Now().UTC()
	item := models.NameChangeRequest{
		ID:            id,
		CompanyID:     ac.CompanyID,
		FirebaseUID:   ac.FirebaseUID,
		Email:         ac.Email,
		CurrentName:   currentName,
		RequestedName: requestedName,
		Status:        models.NameChangePending,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := c.store.CreateNameChangeRequest(r.Context(), item); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	c.notify(
		r.Context(),
		ac.CompanyID,
		"",
		models.RoleAdmin,
		"name_change_request",
		"Permintaan Ubah Nama",
		currentName+" ("+ac.Email+") mengajukan perubahan nama menjadi \""+requestedName+"\".",
		"members",
		item.ID,
	)

	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: item})
}

// ListNameChangeRequests handles GET /api/v1/members/name-requests (admin only).
func (c *WorkspaceOpsController) ListNameChangeRequests(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	items, err := c.store.ListNameChangeRequests(r.Context(), ac.CompanyID, statusFilter)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: items})
}

type reviewNameChangeBody struct {
	Action string `json:"action"` // "approve" | "reject"
	Note   string `json:"note"`
}

// ReviewNameChangeRequest handles POST /api/v1/members/name-requests/{id}/review (admin only).
func (c *WorkspaceOpsController) ReviewNameChangeRequest(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var body reviewNameChangeBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}

	reqItem, err := c.store.GetNameChangeRequest(r.Context(), id)
	if err != nil || reqItem.CompanyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "permintaan ubah nama tidak ditemukan"})
		return
	}
	if reqItem.Status != models.NameChangePending {
		models.WriteJSON(w, http.StatusConflict, models.APIResponse{Success: false, Error: "permintaan sudah diproses sebelumnya"})
		return
	}

	now := time.Now().UTC()
	reqItem.ReviewedByUID = ac.FirebaseUID
	reqItem.ReviewerNote = strings.TrimSpace(body.Note)
	reqItem.UpdatedAt = now

	switch body.Action {
	case "approve":
		if err := c.store.UpdateUserDisplayName(r.Context(), reqItem.FirebaseUID, ac.CompanyID, reqItem.RequestedName); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		reqItem.Status = models.NameChangeApproved
		if err := c.store.CreateNameChangeRequest(r.Context(), *reqItem); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		c.notify(
			r.Context(),
			ac.CompanyID,
			reqItem.FirebaseUID,
			"",
			"name_change_approved",
			"Perubahan Nama Disetujui",
			"Nama akun Anda telah diperbarui menjadi \""+reqItem.RequestedName+"\".",
			"profile",
			reqItem.ID,
		)
	case "reject":
		reqItem.Status = models.NameChangeRejected
		if err := c.store.CreateNameChangeRequest(r.Context(), *reqItem); err != nil {
			models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
			return
		}
		c.notify(
			r.Context(),
			ac.CompanyID,
			reqItem.FirebaseUID,
			"",
			"name_change_rejected",
			"Perubahan Nama Ditolak",
			"Nama tidak dapat diubah menjadi \""+reqItem.RequestedName+"\".",
			"profile",
			reqItem.ID,
		)
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "action harus approve atau reject"})
		return
	}

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: reqItem})
}

/* =========================
 * Task Management
 * ========================= */

// ListTasks handles GET /api/v1/tasks.
func (c *WorkspaceOpsController) ListTasks(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	all, err := c.store.ListTasks(r.Context(), ac.CompanyID)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	if ac.Role == models.RoleAdmin {
		models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: all})
		return
	}
	filtered := make([]models.TaskItem, 0, len(all))
	for _, t := range all {
		if t.AssignedUID == ac.FirebaseUID || (t.AssignedUID == "" && t.AssignedRole == ac.Role) {
			filtered = append(filtered, t)
		}
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: filtered})
}

type createTaskBody struct {
	Title         string      `json:"title"`
	Description   string      `json:"description"`
	AssignedRole  models.Role `json:"assigned_role"`
	AssignedEmail string      `json:"assigned_email"`
	DueDate       string      `json:"due_date"`
}

// CreateTask handles POST /api/v1/tasks (admin only).
func (c *WorkspaceOpsController) CreateTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	var body createTaskBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	title := strings.TrimSpace(body.Title)
	if len(title) < 3 {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "judul tugas minimal 3 karakter"})
		return
	}
	if body.AssignedRole != models.RoleStaff && body.AssignedRole != models.RoleSupervisor {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "assigned_role harus staff atau supervisor"})
		return
	}

	var assignedUID, assignedEmail string
	if email := strings.ToLower(strings.TrimSpace(body.AssignedEmail)); email != "" {
		m, err := c.store.GetMemberByCompanyEmail(r.Context(), ac.CompanyID, email)
		if err != nil || m == nil {
			models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "karyawan dengan email tersebut tidak ditemukan"})
			return
		}
		assignedUID = m.FirebaseUID
		assignedEmail = m.Email
	}

	creatorName := ac.Email
	if u, err := c.store.GetUserByUID(r.Context(), ac.FirebaseUID); err == nil && u != nil && u.DisplayName != "" {
		creatorName = u.DisplayName
	}

	id, _ := utils.NewUUIDv4()
	now := time.Now().UTC()
	task := models.TaskItem{
		ID:            id,
		CompanyID:     ac.CompanyID,
		Title:         title,
		Description:   strings.TrimSpace(body.Description),
		AssignedRole:  body.AssignedRole,
		AssignedEmail: assignedEmail,
		AssignedUID:   assignedUID,
		Status:        models.TaskPending,
		DueDate:       strings.TrimSpace(body.DueDate),
		CreatedByUID:  ac.FirebaseUID,
		CreatedByName: creatorName,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := c.store.SaveTask(r.Context(), task); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	notifRole := body.AssignedRole
	if assignedUID != "" {
		notifRole = ""
	}
	c.notify(
		r.Context(),
		ac.CompanyID,
		assignedUID,
		notifRole,
		"task_assigned",
		"Tugas Baru: "+task.Title,
		"Admin memberikan tugas baru untuk Anda"+func() string {
			if task.DueDate != "" {
				return " (batas: " + task.DueDate + ")"
			}
			return ""
		}()+".",
		"tasks",
		task.ID,
	)

	models.WriteJSON(w, http.StatusCreated, models.APIResponse{Success: true, Data: task})
}

type warnTaskBody struct {
	Message string `json:"message"`
}

// WarnTask handles POST /api/v1/tasks/{id}/warn (admin only).
func (c *WorkspaceOpsController) WarnTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	task, err := c.store.GetTask(r.Context(), id)
	if err != nil || task.CompanyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "tugas tidak ditemukan"})
		return
	}

	var body warnTaskBody
	_ = json.NewDecoder(r.Body).Decode(&body)
	now := time.Now().UTC()
	task.WarnCount++
	task.LastWarnedAt = &now
	task.UpdatedAt = now
	if err := c.store.SaveTask(r.Context(), *task); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	msg := strings.TrimSpace(body.Message)
	if msg == "" {
		msg = "Harap segera selesaikan tugas \"" + task.Title + "\"."
	}
	notifRole := task.AssignedRole
	if task.AssignedUID != "" {
		notifRole = ""
	}
	c.notify(
		r.Context(),
		ac.CompanyID,
		task.AssignedUID,
		notifRole,
		"task_warning",
		"Peringatan Tugas: "+task.Title,
		msg,
		"tasks",
		task.ID,
	)

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: task})
}

type submitTaskBody struct {
	Note string `json:"note"`
}

// SubmitTask handles POST /api/v1/tasks/{id}/submit.
func (c *WorkspaceOpsController) SubmitTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	task, err := c.store.GetTask(r.Context(), id)
	if err != nil || task.CompanyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "tugas tidak ditemukan"})
		return
	}
	if ac.Role != models.RoleAdmin {
		allowed := task.AssignedUID == ac.FirebaseUID || (task.AssignedUID == "" && task.AssignedRole == ac.Role)
		if !allowed {
			models.WriteJSON(w, http.StatusForbidden, models.APIResponse{Success: false, Error: "tugas ini bukan untuk akun Anda"})
			return
		}
	}

	var body submitTaskBody
	_ = json.NewDecoder(r.Body).Decode(&body)
	task.Status = models.TaskSubmitted
	task.SubmissionNote = strings.TrimSpace(body.Note)
	task.SubmittedByUID = ac.FirebaseUID
	task.UpdatedAt = time.Now().UTC()

	if err := c.store.SaveTask(r.Context(), *task); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	c.notify(
		r.Context(),
		ac.CompanyID,
		"",
		models.RoleAdmin,
		"task_submitted",
		"Tugas Selesai Dikerjakan: "+task.Title,
		ac.Email+" mengajukan penyelesaian tugas \""+task.Title+"\" untuk ditinjau.",
		"tasks",
		task.ID,
	)

	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: task})
}

type reviewTaskBody struct {
	Status models.TaskStatus `json:"status"` // approved | revision | rejected
	Note   string            `json:"note"`
}

// ReviewTask handles POST /api/v1/tasks/{id}/review (admin only).
func (c *WorkspaceOpsController) ReviewTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var body reviewTaskBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "invalid JSON body"})
		return
	}
	switch body.Status {
	case models.TaskApproved, models.TaskRevision, models.TaskRejected:
	default:
		models.WriteJSON(w, http.StatusBadRequest, models.APIResponse{Success: false, Error: "status review harus approved, revision, atau rejected"})
		return
	}

	task, err := c.store.GetTask(r.Context(), id)
	if err != nil || task.CompanyID != ac.CompanyID {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: "tugas tidak ditemukan"})
		return
	}

	task.Status = body.Status
	task.ReviewNote = strings.TrimSpace(body.Note)
	task.ReviewedByUID = ac.FirebaseUID
	task.UpdatedAt = time.Now().UTC()

	if err := c.store.SaveTask(r.Context(), *task); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}

	targetUID := task.AssignedUID
	if targetUID == "" {
		targetUID = task.SubmittedByUID
	}
	notifRole := task.AssignedRole
	if targetUID != "" {
		notifRole = ""
	}

	title := "Tugas Disetujui: " + task.Title
	msg := "Tugas \"" + task.Title + "\" telah disetujui Admin."
	if body.Status == models.TaskRevision {
		title = "Tugas Perlu Revisi: " + task.Title
		msg = "Admin meminta revisi pada tugas \"" + task.Title + "\"."
	} else if body.Status == models.TaskRejected {
		title = "Tugas Tidak Disetujui: " + task.Title
		msg = "Tugas \"" + task.Title + "\" tidak disetujui Admin."
	}
	if task.ReviewNote != "" {
		msg += " Catatan: " + task.ReviewNote
	}

	c.notify(r.Context(), ac.CompanyID, targetUID, notifRole, "task_reviewed", title, msg, "tasks", task.ID)
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true, Data: task})
}

/* =========================
 * Notifications
 * ========================= */

// ListNotifications handles GET /api/v1/notifications.
func (c *WorkspaceOpsController) ListNotifications(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	items, err := c.store.ListNotificationsForUser(r.Context(), ac.CompanyID, ac.FirebaseUID, ac.Role)
	if err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	unread := 0
	for _, it := range items {
		if !it.IsRead {
			unread++
		}
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{
		Success: true,
		Data: map[string]any{
			"items":        items,
			"unread_count": unread,
		},
	})
}

// MarkNotificationRead handles PATCH /api/v1/notifications/{id}/read.
func (c *WorkspaceOpsController) MarkNotificationRead(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := c.store.MarkNotificationRead(r.Context(), ac.CompanyID, id); err != nil {
		models.WriteJSON(w, http.StatusNotFound, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true})
}

// MarkAllNotificationsRead handles POST /api/v1/notifications/read-all.
func (c *WorkspaceOpsController) MarkAllNotificationsRead(w http.ResponseWriter, r *http.Request) {
	ac, ok := middleware.GetAuthContext(r.Context())
	if !ok {
		models.WriteJSON(w, http.StatusUnauthorized, models.APIResponse{Success: false, Error: "unauthorized"})
		return
	}
	if err := c.store.MarkAllNotificationsRead(r.Context(), ac.CompanyID, ac.FirebaseUID, ac.Role); err != nil {
		models.WriteJSON(w, http.StatusInternalServerError, models.APIResponse{Success: false, Error: err.Error()})
		return
	}
	models.WriteJSON(w, http.StatusOK, models.APIResponse{Success: true})
}
