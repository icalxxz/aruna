package repositories

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"backend/internal/models"
)

const (
	colUsers               = "users"
	colCompanies           = "companies"
	colCompanyMembers      = "company_members"
	colCodeRotationLogs    = "code_rotation_logs"
	colCompanyAISettings   = "company_ai_settings"
	colOTPChallenges       = "otp_challenges"
	colPasswordResetTokens = "password_reset_tokens"
)

// FirestoreMemberRepo manages identity profiles, company memberships, and code rotation logs in Firestore.
type FirestoreMemberRepo struct {
	client *firestore.Client
}

// NewFirestoreMemberRepo constructs a FirestoreMemberRepo.
func NewFirestoreMemberRepo(client *firestore.Client) *FirestoreMemberRepo {
	return &FirestoreMemberRepo{client: client}
}

// SaveUser writes a users/{uid} document with normalized email and display_name_lower.
func (r *FirestoreMemberRepo) SaveUser(ctx context.Context, u models.UserProfile) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	u.DisplayName = strings.TrimSpace(u.DisplayName)
	u.DisplayNameLower = strings.ToLower(u.DisplayName)
	now := time.Now().UTC()
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	_, err := r.client.Collection(colUsers).Doc(u.UID).Set(ctx, u)
	if err != nil {
		return fmt.Errorf("save user %s: %w", u.UID, err)
	}
	return nil
}

// GetUserByUID retrieves a users/{uid} document, returning (nil, nil) if not found.
func (r *FirestoreMemberRepo) GetUserByUID(ctx context.Context, uid string) (*models.UserProfile, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colUsers).Doc(uid).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("get user %s: %w", uid, err)
	}
	var u models.UserProfile
	if err := doc.DataTo(&u); err != nil {
		return nil, fmt.Errorf("decode user %s: %w", uid, err)
	}
	// Fallback for legacy client-written docs that used full_name instead of display_name.
	if u.DisplayName == "" {
		if raw, ok := doc.Data()["full_name"].(string); ok {
			u.DisplayName = strings.TrimSpace(raw)
		}
	}
	if u.UID == "" {
		u.UID = doc.Ref.ID
	}
	return &u, nil
}

// UpdateUserRole syncs users/{uid}.role ("admin" or "user").
func (r *FirestoreMemberRepo) UpdateUserRole(ctx context.Context, uid, role string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	normalizedRole := "user"
	if role == string(models.RoleAdmin) {
		normalizedRole = "admin"
	}
	_, err := r.client.Collection(colUsers).Doc(uid).Set(ctx, map[string]any{
		"role":       normalizedRole,
		"updated_at": time.Now().UTC(),
	}, firestore.MergeAll)
	if err != nil {
		return fmt.Errorf("update user role %s: %w", uid, err)
	}
	return nil
}

// UpdateUserPhoto updates users/{uid}.photo_url (or clears it when empty).
func (r *FirestoreMemberRepo) UpdateUserPhoto(ctx context.Context, uid, photoURL string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colUsers).Doc(uid).Set(ctx, map[string]any{
		"photo_url":  strings.TrimSpace(photoURL),
		"updated_at": time.Now().UTC(),
	}, firestore.MergeAll)
	if err != nil {
		return fmt.Errorf("update user photo %s: %w", uid, err)
	}
	return nil
}

// UpdateUserDisplayName updates users/{uid}.display_name and company_members/{company_id}_{uid}.display_name.
func (r *FirestoreMemberRepo) UpdateUserDisplayName(ctx context.Context, uid, companyID, displayName string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	cleanName := strings.TrimSpace(displayName)
	_, err := r.client.Collection(colUsers).Doc(uid).Set(ctx, map[string]any{
		"display_name":       cleanName,
		"display_name_lower": strings.ToLower(cleanName),
		"updated_at":         time.Now().UTC(),
	}, firestore.MergeAll)
	if err != nil {
		return fmt.Errorf("update user display_name %s: %w", uid, err)
	}

	if strings.TrimSpace(companyID) != "" {
		docID := companyID + "_" + uid
		memberRef := r.client.Collection(colCompanyMembers).Doc(docID)
		if snap, getErr := memberRef.Get(ctx); getErr == nil && snap.Exists() {
			_, _ = memberRef.Set(ctx, map[string]any{
				"display_name": cleanName,
			}, firestore.MergeAll)
		}
	}
	return nil
}

// UserDisplayNameExistsExcludingUID checks whether another user already uses displayName (case-insensitive).
func (r *FirestoreMemberRepo) UserDisplayNameExistsExcludingUID(ctx context.Context, displayName, excludeUID string) (bool, error) {
	if r == nil || r.client == nil {
		return false, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(displayName))
	if target == "" {
		return false, nil
	}
	iter := r.client.Collection(colUsers).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if err != nil {
			if err == iterator.Done {
				break
			}
			return false, fmt.Errorf("scan users display_name: %w", err)
		}
		if doc.Ref.ID == excludeUID {
			continue
		}
		data := doc.Data()
		if lower, ok := data["display_name_lower"].(string); ok && strings.ToLower(strings.TrimSpace(lower)) == target {
			return true, nil
		}
		if dn, ok := data["display_name"].(string); ok && strings.ToLower(strings.TrimSpace(dn)) == target {
			return true, nil
		}
		if fn, ok := data["full_name"].(string); ok && strings.ToLower(strings.TrimSpace(fn)) == target {
			return true, nil
		}
	}
	return false, nil
}

// UserEmailExists checks whether an email already exists in Firestore users (case-insensitive).
func (r *FirestoreMemberRepo) UserEmailExists(ctx context.Context, email string) (bool, error) {
	if r == nil || r.client == nil {
		return false, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(email))
	if target == "" {
		return false, nil
	}
	iter := r.client.Collection(colUsers).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return false, fmt.Errorf("check user email: %w", err)
		}
		if val, ok := doc.Data()["email"].(string); ok && strings.ToLower(strings.TrimSpace(val)) == target {
			return true, nil
		}
	}
	return false, nil
}

// UserDisplayNameExists checks whether a full/display name already exists in Firestore users (case-insensitive).
func (r *FirestoreMemberRepo) UserDisplayNameExists(ctx context.Context, displayName string) (bool, error) {
	if r == nil || r.client == nil {
		return false, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(displayName))
	if target == "" {
		return false, nil
	}
	iter := r.client.Collection(colUsers).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return false, fmt.Errorf("check user display_name: %w", err)
		}
		data := doc.Data()
		for _, field := range []string{"display_name_lower", "display_name", "full_name"} {
			if val, ok := data[field].(string); ok && strings.ToLower(strings.TrimSpace(val)) == target {
				return true, nil
			}
		}
	}
	return false, nil
}

// GetMemberByUID finds the member document for a given Firebase UID.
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

// GetMemberByCompanyEmail finds a member in a company by lowercase email.
func (r *FirestoreMemberRepo) GetMemberByCompanyEmail(ctx context.Context, companyID, email string) (*models.CompanyMember, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(email))
	iter := r.client.Collection(colCompanyMembers).
		Where("company_id", "==", companyID).
		Documents(ctx)
	defer iter.Stop()

	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("query company_members by email: %w", err)
		}
		var member models.CompanyMember
		if err := doc.DataTo(&member); err != nil {
			return nil, fmt.Errorf("decode company_member: %w", err)
		}
		if strings.ToLower(strings.TrimSpace(member.Email)) == target {
			return &member, nil
		}
	}
	return nil, fmt.Errorf("member not found for email %s", target)
}

// ListMembersByCompany returns members of a company, optionally filtered by status.
func (r *FirestoreMemberRepo) ListMembersByCompany(ctx context.Context, companyID, statusFilter string) ([]models.CompanyMember, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	q := r.client.Collection(colCompanyMembers).Where("company_id", "==", companyID)
	if trimmed := strings.TrimSpace(statusFilter); trimmed != "" {
		q = q.Where("status", "==", trimmed)
	}
	iter := q.Documents(ctx)
	defer iter.Stop()

	members := make([]models.CompanyMember, 0)
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list company_members: %w", err)
		}
		var member models.CompanyMember
		if err := doc.DataTo(&member); err != nil {
			return nil, fmt.Errorf("decode company_member: %w", err)
		}
		if member.DisplayName == "" {
			if u, uErr := r.GetUserByUID(ctx, member.FirebaseUID); uErr == nil && u != nil && u.DisplayName != "" {
				member.DisplayName = u.DisplayName
			}
		}
		members = append(members, member)
	}
	return members, nil
}

// UpsertMember writes a company_members/{company_id}_{firebase_uid} document.
func (r *FirestoreMemberRepo) UpsertMember(ctx context.Context, m models.CompanyMember) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	m.Email = strings.ToLower(strings.TrimSpace(m.Email))
	m.DisplayName = strings.TrimSpace(m.DisplayName)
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

// SaveCompany writes a companies/{company_id} document with normalized name_lower.
func (r *FirestoreMemberRepo) SaveCompany(ctx context.Context, company models.CompanyProfile) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	company.Name = strings.TrimSpace(company.Name)
	company.NameLower = strings.ToLower(company.Name)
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

// GetCompanyByCodeHash looks up a company using its active HMAC-SHA256 code hash.
func (r *FirestoreMemberRepo) GetCompanyByCodeHash(ctx context.Context, codeHash string) (*models.CompanyProfile, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	iter := r.client.Collection(colCompanies).
		Where("active_code_hash", "==", strings.ToLower(strings.TrimSpace(codeHash))).
		Limit(1).
		Documents(ctx)
	defer iter.Stop()

	doc, err := iter.Next()
	if err == iterator.Done {
		return nil, fmt.Errorf("company not found for access code")
	}
	if err != nil {
		return nil, fmt.Errorf("query company by code hash: %w", err)
	}
	var profile models.CompanyProfile
	if err := doc.DataTo(&profile); err != nil {
		return nil, fmt.Errorf("decode company: %w", err)
	}
	return &profile, nil
}

// CompanyNameExists checks whether a company name already exists in Firestore (case-insensitive).
func (r *FirestoreMemberRepo) CompanyNameExists(ctx context.Context, name string) (bool, error) {
	if r == nil || r.client == nil {
		return false, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return false, nil
	}
	iter := r.client.Collection(colCompanies).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return false, fmt.Errorf("check company name: %w", err)
		}
		data := doc.Data()
		for _, field := range []string{"name_lower", "name"} {
			if val, ok := data[field].(string); ok && strings.ToLower(strings.TrimSpace(val)) == target {
				return true, nil
			}
		}
	}
	return false, nil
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

// GetCompanyAISettings retrieves company_ai_settings/{company_id}, returning (nil, nil) if not found.
func (r *FirestoreMemberRepo) GetCompanyAISettings(ctx context.Context, companyID string) (*models.CompanyAISettings, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colCompanyAISettings).Doc(companyID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("get company ai settings %s: %w", companyID, err)
	}
	var s models.CompanyAISettings
	if err := doc.DataTo(&s); err != nil {
		return nil, fmt.Errorf("decode company ai settings %s: %w", companyID, err)
	}
	if s.CompanyID == "" {
		s.CompanyID = doc.Ref.ID
	}
	return &s, nil
}

// SaveCompanyAISettings upserts company_ai_settings/{company_id}.
func (r *FirestoreMemberRepo) SaveCompanyAISettings(ctx context.Context, s models.CompanyAISettings) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = time.Now().UTC()
	}
	_, err := r.client.Collection(colCompanyAISettings).Doc(s.CompanyID).Set(ctx, s)
	if err != nil {
		return fmt.Errorf("save company ai settings %s: %w", s.CompanyID, err)
	}
	return nil
}

// GetCompanyByName finds a company by name (case-insensitive).
func (r *FirestoreMemberRepo) GetCompanyByName(ctx context.Context, name string) (*models.CompanyProfile, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(name))
	if target == "" {
		return nil, fmt.Errorf("company name is required")
	}
	iter := r.client.Collection(colCompanies).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("query company by name: %w", err)
		}
		var profile models.CompanyProfile
		if err := doc.DataTo(&profile); err != nil {
			continue
		}
		if strings.ToLower(strings.TrimSpace(profile.Name)) == target ||
			strings.ToLower(strings.TrimSpace(profile.NameLower)) == target {
			return &profile, nil
		}
	}
	return nil, fmt.Errorf("company not found")
}

// GetUserByEmail finds a users/{uid} document by normalized email (returning nil, nil if not found).
func (r *FirestoreMemberRepo) GetUserByEmail(ctx context.Context, email string) (*models.UserProfile, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	target := strings.ToLower(strings.TrimSpace(email))
	if target == "" {
		return nil, nil
	}
	iter := r.client.Collection(colUsers).Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("query user by email: %w", err)
		}
		var u models.UserProfile
		if err := doc.DataTo(&u); err != nil {
			continue
		}
		if strings.ToLower(strings.TrimSpace(u.Email)) == target {
			if u.UID == "" {
				u.UID = doc.Ref.ID
			}
			return &u, nil
		}
	}
	return nil, nil
}

// SaveOTPChallenge writes an otp_challenges/{id} document.
func (r *FirestoreMemberRepo) SaveOTPChallenge(ctx context.Context, challenge models.OTPChallenge) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colOTPChallenges).Doc(challenge.ID).Set(ctx, challenge)
	if err != nil {
		return fmt.Errorf("save otp challenge %s: %w", challenge.ID, err)
	}
	return nil
}

// GetOTPChallenge retrieves an otp_challenges/{id} document.
func (r *FirestoreMemberRepo) GetOTPChallenge(ctx context.Context, challengeID string) (*models.OTPChallenge, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colOTPChallenges).Doc(challengeID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, fmt.Errorf("otp challenge not found")
		}
		return nil, fmt.Errorf("get otp challenge %s: %w", challengeID, err)
	}
	var c models.OTPChallenge
	if err := doc.DataTo(&c); err != nil {
		return nil, fmt.Errorf("decode otp challenge %s: %w", challengeID, err)
	}
	return &c, nil
}

// UpdateOTPChallenge updates an otp_challenges/{id} document.
func (r *FirestoreMemberRepo) UpdateOTPChallenge(ctx context.Context, challenge models.OTPChallenge) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colOTPChallenges).Doc(challenge.ID).Set(ctx, challenge)
	if err != nil {
		return fmt.Errorf("update otp challenge %s: %w", challenge.ID, err)
	}
	return nil
}

// InvalidateActiveOTPChallenges marks all active OTP challenges for the same user/email & purpose as invalidated.
func (r *FirestoreMemberRepo) InvalidateActiveOTPChallenges(ctx context.Context, firebaseUID, email string, purpose models.OTPPurpose) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	targetEmail := strings.ToLower(strings.TrimSpace(email))
	iter := r.client.Collection(colOTPChallenges).
		Where("purpose", "==", string(purpose)).
		Where("invalidated", "==", false).
		Documents(ctx)
	defer iter.Stop()

	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("query active otp challenges: %w", err)
		}
		var c models.OTPChallenge
		if err := doc.DataTo(&c); err != nil {
			continue
		}
		match := (firebaseUID != "" && c.FirebaseUID == firebaseUID) ||
			(targetEmail != "" && strings.EqualFold(c.Email, targetEmail))
		if match {
			_, _ = doc.Ref.Update(ctx, []firestore.Update{{Path: "invalidated", Value: true}})
		}
	}
	return nil
}

// GetLatestOTPChallenge returns the most recent OTP challenge for a user/email & purpose.
func (r *FirestoreMemberRepo) GetLatestOTPChallenge(ctx context.Context, firebaseUID, email string, purpose models.OTPPurpose) (*models.OTPChallenge, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	targetEmail := strings.ToLower(strings.TrimSpace(email))
	iter := r.client.Collection(colOTPChallenges).
		Where("purpose", "==", string(purpose)).
		Documents(ctx)
	defer iter.Stop()

	var latest *models.OTPChallenge
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("query latest otp challenge: %w", err)
		}
		var c models.OTPChallenge
		if err := doc.DataTo(&c); err != nil {
			continue
		}
		match := (firebaseUID != "" && c.FirebaseUID == firebaseUID) ||
			(targetEmail != "" && strings.EqualFold(c.Email, targetEmail))
		if !match {
			continue
		}
		if latest == nil || c.CreatedAt.After(latest.CreatedAt) {
			cp := c
			latest = &cp
		}
	}
	return latest, nil
}

// SavePasswordResetToken stores a hashed password reset token document keyed by token_hash.
func (r *FirestoreMemberRepo) SavePasswordResetToken(ctx context.Context, token models.PasswordResetToken) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colPasswordResetTokens).Doc(token.TokenHash).Set(ctx, token)
	if err != nil {
		return fmt.Errorf("save password reset token: %w", err)
	}
	return nil
}

// GetPasswordResetToken retrieves a hashed password reset token document by token_hash.
func (r *FirestoreMemberRepo) GetPasswordResetToken(ctx context.Context, tokenHash string) (*models.PasswordResetToken, error) {
	if r == nil || r.client == nil {
		return nil, fmt.Errorf("firestore client is not initialized")
	}
	doc, err := r.client.Collection(colPasswordResetTokens).Doc(tokenHash).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, fmt.Errorf("reset token not found")
		}
		return nil, fmt.Errorf("get password reset token: %w", err)
	}
	var rec models.PasswordResetToken
	if err := doc.DataTo(&rec); err != nil {
		return nil, fmt.Errorf("decode password reset token: %w", err)
	}
	return &rec, nil
}

// DeletePasswordResetToken immediately removes a consumed/expired password reset token document.
func (r *FirestoreMemberRepo) DeletePasswordResetToken(ctx context.Context, tokenHash string) error {
	if r == nil || r.client == nil {
		return fmt.Errorf("firestore client is not initialized")
	}
	_, err := r.client.Collection(colPasswordResetTokens).Doc(tokenHash).Delete(ctx)
	if err != nil && status.Code(err) != codes.NotFound {
		return fmt.Errorf("delete password reset token: %w", err)
	}
	return nil
}
