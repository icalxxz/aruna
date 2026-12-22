package repositories

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"backend/internal/models"
)

const (
	colNameChangeRequests = "name_change_requests"
	colCompanyTasks       = "company_tasks"
	colAppNotifications   = "app_notifications"
)

// CreateNameChangeRequest saves a new name change request.
func (r *FirestoreMemberRepo) CreateNameChangeRequest(ctx context.Context, req models.NameChangeRequest) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colNameChangeRequests).Doc(req.ID).Set(ctx, req)
	if err != nil {
		return fmt.Errorf("create name change request: %w", err)
	}
	return nil
}

// GetNameChangeRequest retrieves one name change request by ID.
func (r *FirestoreMemberRepo) GetNameChangeRequest(ctx context.Context, id string) (*models.NameChangeRequest, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colNameChangeRequests).Doc(id).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, fmt.Errorf("permintaan ubah nama tidak ditemukan")
		}
		return nil, fmt.Errorf("get name change request: %w", err)
	}
	var out models.NameChangeRequest
	if err := doc.DataTo(&out); err != nil {
		return nil, fmt.Errorf("decode name change request: %w", err)
	}
	return &out, nil
}

// ListNameChangeRequests returns name change requests for a company, optionally filtered by status.
func (r *FirestoreMemberRepo) ListNameChangeRequests(ctx context.Context, companyID, statusFilter string) ([]models.NameChangeRequest, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colNameChangeRequests).Where("company_id", "==", companyID).Documents(ctx)
	defer iter.Stop()

	var items []models.NameChangeRequest
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list name change requests: %w", err)
		}
		var item models.NameChangeRequest
		if err := doc.DataTo(&item); err != nil {
			return nil, fmt.Errorf("decode name change request: %w", err)
		}
		if statusFilter != "" && string(item.Status) != statusFilter {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	return items, nil
}

// GetLatestUserNameChangeRequest returns the newest name change request for a user.
func (r *FirestoreMemberRepo) GetLatestUserNameChangeRequest(ctx context.Context, companyID, uid string) (*models.NameChangeRequest, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colNameChangeRequests).
		Where("company_id", "==", companyID).
		Where("firebase_uid", "==", uid).
		Documents(ctx)
	defer iter.Stop()

	var latest *models.NameChangeRequest
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("get latest name change request: %w", err)
		}
		var item models.NameChangeRequest
		if err := doc.DataTo(&item); err != nil {
			return nil, fmt.Errorf("decode name change request: %w", err)
		}
		if latest == nil || item.CreatedAt.After(latest.CreatedAt) {
			cp := item
			latest = &cp
		}
	}
	return latest, nil
}

// SaveTask upserts a company task.
func (r *FirestoreMemberRepo) SaveTask(ctx context.Context, t models.TaskItem) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colCompanyTasks).Doc(t.ID).Set(ctx, t)
	if err != nil {
		return fmt.Errorf("save task: %w", err)
	}
	return nil
}

// GetTask retrieves a company task by ID.
func (r *FirestoreMemberRepo) GetTask(ctx context.Context, id string) (*models.TaskItem, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colCompanyTasks).Doc(id).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, fmt.Errorf("tugas tidak ditemukan")
		}
		return nil, fmt.Errorf("get task: %w", err)
	}
	var out models.TaskItem
	if err := doc.DataTo(&out); err != nil {
		return nil, fmt.Errorf("decode task: %w", err)
	}
	return &out, nil
}

// ListTasks returns all tasks for a company, sorted newest first.
func (r *FirestoreMemberRepo) ListTasks(ctx context.Context, companyID string) ([]models.TaskItem, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colCompanyTasks).Where("company_id", "==", companyID).Documents(ctx)
	defer iter.Stop()

	var items []models.TaskItem
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list tasks: %w", err)
		}
		var item models.TaskItem
		if err := doc.DataTo(&item); err != nil {
			return nil, fmt.Errorf("decode task: %w", err)
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	return items, nil
}

// CreateNotification persists an app notification.
func (r *FirestoreMemberRepo) CreateNotification(ctx context.Context, n models.AppNotification) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colAppNotifications).Doc(n.ID).Set(ctx, n)
	if err != nil {
		return fmt.Errorf("create notification: %w", err)
	}
	return nil
}

// ListNotificationsForUser returns notifications targeted to the user's UID or role within a company.
func (r *FirestoreMemberRepo) ListNotificationsForUser(ctx context.Context, companyID, uid string, role models.Role) ([]models.AppNotification, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colAppNotifications).Where("company_id", "==", companyID).Documents(ctx)
	defer iter.Stop()

	var items []models.AppNotification
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list notifications: %w", err)
		}
		var item models.AppNotification
		if err := doc.DataTo(&item); err != nil {
			return nil, fmt.Errorf("decode notification: %w", err)
		}
		matchUID := item.RecipientUID != "" && item.RecipientUID == uid
		matchRole := item.RecipientUID == "" && item.RecipientRole != "" && item.RecipientRole == role
		if matchUID || matchRole {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	if len(items) > 40 {
		items = items[:40]
	}
	return items, nil
}

// MarkNotificationRead marks a single notification as read.
func (r *FirestoreMemberRepo) MarkNotificationRead(ctx context.Context, companyID, id string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	docRef := r.client.Collection(colAppNotifications).Doc(strings.TrimSpace(id))
	snap, err := docRef.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return fmt.Errorf("notifikasi tidak ditemukan")
		}
		return err
	}
	var item models.AppNotification
	if err := snap.DataTo(&item); err != nil {
		return err
	}
	if item.CompanyID != companyID {
		return fmt.Errorf("notifikasi tidak ditemukan")
	}
	_, err = docRef.Set(ctx, map[string]any{"is_read": true}, firestore.MergeAll)
	return err
}

// MarkAllNotificationsRead marks all matching notifications as read for a user.
func (r *FirestoreMemberRepo) MarkAllNotificationsRead(ctx context.Context, companyID, uid string, role models.Role) error {
	items, err := r.ListNotificationsForUser(ctx, companyID, uid, role)
	if err != nil {
		return err
	}
	for _, item := range items {
		if !item.IsRead {
			_, _ = r.client.Collection(colAppNotifications).Doc(item.ID).Set(ctx, map[string]any{
				"is_read":   true,
				"read_at":   time.Now().UTC(),
			}, firestore.MergeAll)
		}
	}
	return nil
}
