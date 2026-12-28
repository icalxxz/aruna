package repositories

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"backend/internal/models"
)

const colDataChangeRequests = "data_change_requests"

// SaveDataChangeRequest creates or updates a supervisor change request in Firestore.
func (r *FirestoreMemberRepo) SaveDataChangeRequest(ctx context.Context, req models.DataChangeRequest) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colDataChangeRequests).Doc(req.ID).Set(ctx, req)
	if err != nil {
		return fmt.Errorf("save data change request: %w", err)
	}
	return nil
}

// GetDataChangeRequest retrieves a single change request by ID.
func (r *FirestoreMemberRepo) GetDataChangeRequest(ctx context.Context, id string) (*models.DataChangeRequest, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colDataChangeRequests).Doc(strings.TrimSpace(id)).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, fmt.Errorf("pengajuan perubahan tidak ditemukan")
		}
		return nil, fmt.Errorf("get data change request: %w", err)
	}
	var out models.DataChangeRequest
	if err := doc.DataTo(&out); err != nil {
		return nil, fmt.Errorf("decode data change request: %w", err)
	}
	return &out, nil
}

// ListDataChangeRequests returns change requests for a company filtered optionally by entity_type and status.
func (r *FirestoreMemberRepo) ListDataChangeRequests(
	ctx context.Context,
	companyID string,
	entityType models.ChangeRequestEntityType,
	statusFilter models.ChangeRequestStatus,
) ([]models.DataChangeRequest, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colDataChangeRequests).Where("company_id", "==", companyID).Documents(ctx)
	defer iter.Stop()

	items := make([]models.DataChangeRequest, 0)
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list data change requests: %w", err)
		}
		var item models.DataChangeRequest
		if err := doc.DataTo(&item); err != nil {
			return nil, fmt.Errorf("decode data change request: %w", err)
		}
		if entityType != "" && item.EntityType != entityType {
			continue
		}
		if statusFilter != "" && item.Status != statusFilter {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	return items, nil
}
