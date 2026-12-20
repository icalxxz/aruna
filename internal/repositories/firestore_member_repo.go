package repositories

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"

	"backend/internal/models"
)

const (
	colUsers            = "users"
	colCompanies        = "companies"
	colCompanyMembers   = "company_members"
	colCodeRotationLogs = "code_rotation_logs"
)

// FirestoreMemberRepo manages identity profiles, company memberships, and code rotation logs in Firestore.
type FirestoreMemberRepo struct {
	client *firestore.Client
}

// NewFirestoreMemberRepo constructs a FirestoreMemberRepo.
func NewFirestoreMemberRepo(client *firestore.Client) *FirestoreMemberRepo {
	return &FirestoreMemberRepo{client: client}
}

// GetActiveMemberByUID finds the member document for a given Firebase UID.
func (r *FirestoreMemberRepo) GetMemberByUID(ctx context.Context, firebaseUID string) (*models.CompanyMember, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}

	iter := r.client.Collection(colCompanyMembers).
		Where("firebase_uid", "==", firebaseUID).
		Limit(1).
		Documents(ctx)
	defer iter.Stop()

	doc, err := iter.Next()
	if err == iterator.Done {
		return nil, fmt.Errorf("member not found for uid %s", firebaseUID)
	}
	if err != nil {
		return nil, fmt.Errorf("query company_members: %w", err)
	}

	var member models.CompanyMember
	if err := doc.DataTo(&member); err != nil {
		return nil, fmt.Errorf("decode company_member: %w", err)
	}
	return &member, nil
}

// UpsertMember writes a company_members/{company_id}_{firebase_uid} document.
func (r *FirestoreMemberRepo) UpsertMember(ctx context.Context, m models.CompanyMember) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	docID := fmt.Sprintf("%s_%s", m.CompanyID, m.FirebaseUID)
	_, err := r.client.Collection(colCompanyMembers).Doc(docID).Set(ctx, m)
	if err != nil {
		return fmt.Errorf("upsert company_member %s: %w", docID, err)
	}
	return nil
}

// RevokeMember marks a member as revoked and removes them from broadcast opt-in.
func (r *FirestoreMemberRepo) RevokeMember(ctx context.Context, companyID, firebaseUID string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	docID := fmt.Sprintf("%s_%s", companyID, firebaseUID)
	now := time.Now().UTC()
	_, err := r.client.Collection(colCompanyMembers).Doc(docID).Update(ctx, []firestore.Update{
		{Path: "status", Value: models.MemberStatusRevoked},
		{Path: "broadcast_opted_in", Value: false},
		{Path: "revoked_at", Value: now},
	})
	if err != nil {
		return fmt.Errorf("revoke company_member %s: %w", docID, err)
	}
	return nil
}

// RecordCodeRotationLog appends an audit entry to code_rotation_logs.
func (r *FirestoreMemberRepo) RecordCodeRotationLog(ctx context.Context, logEntry models.CodeRotationLog) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	if logEntry.CreatedAt.IsZero() {
		logEntry.CreatedAt = time.Now().UTC()
	}
	ref := r.client.Collection(colCodeRotationLogs).NewDoc()
	logEntry.ID = ref.ID
	_, err := ref.Set(ctx, logEntry)
	if err != nil {
		return fmt.Errorf("record code_rotation_log: %w", err)
	}
	return nil
}

// SaveCompany writes a companies/{company_id} document.
func (r *FirestoreMemberRepo) SaveCompany(ctx context.Context, company models.CompanyProfile) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colCompanies).Doc(company.ID).Set(ctx, company)
	if err != nil {
		return fmt.Errorf("save company %s: %w", company.ID, err)
	}
	return nil
}

// GetCompany retrieves a companies/{company_id} document.
func (r *FirestoreMemberRepo) GetCompany(ctx context.Context, companyID string) (*models.CompanyProfile, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colCompanies).Doc(companyID).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get company %s: %w", companyID, err)
	}
	var profile models.CompanyProfile
	if err := doc.DataTo(&profile); err != nil {
		return nil, fmt.Errorf("decode company %s: %w", companyID, err)
	}
	return &profile, nil
}

// ListCompanies returns all company profiles (used by the routine code-rotation scheduler).
func (r *FirestoreMemberRepo) ListCompanies(ctx context.Context) ([]models.CompanyProfile, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colCompanies).Documents(ctx)
	defer iter.Stop()

	var companies []models.CompanyProfile
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list companies: %w", err)
		}
		var profile models.CompanyProfile
		if err := doc.DataTo(&profile); err != nil {
			return nil, fmt.Errorf("decode company: %w", err)
		}
		companies = append(companies, profile)
	}
	return companies, nil
}

// ListBroadcastRecipients returns emails of active, broadcast-opted-in members for a company.
func (r *FirestoreMemberRepo) ListBroadcastRecipients(ctx context.Context, companyID string) ([]string, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colCompanyMembers).
		Where("company_id", "==", companyID).
		Where("status", "==", string(models.MemberStatusActive)).
		Where("broadcast_opted_in", "==", true).
		Documents(ctx)
	defer iter.Stop()

	var emails []string
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list broadcast recipients: %w", err)
		}
		var m models.CompanyMember
		if err := doc.DataTo(&m); err != nil {
			return nil, fmt.Errorf("decode member: %w", err)
		}
		if m.Email != "" {
			emails = append(emails, m.Email)
		}
	}
	return emails, nil
}
