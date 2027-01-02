package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	"firebase.google.com/go/v4/auth"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
)

const firebaseCallTimeout = 10 * time.Second

func withFirebaseTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, firebaseCallTimeout)
}

// FirebaseTokenVerifier implements middleware.TokenVerifier using Firebase Admin SDK,
// FirestoreMemberRepo, and MemberCache (with short TTL + explicit invalidation).
type FirebaseTokenVerifier struct {
	authClient *auth.Client
	memberRepo *repositories.FirestoreMemberRepo
	cache      *middleware.MemberCache
}

// NewFirebaseTokenVerifier constructs a FirebaseTokenVerifier.
func NewFirebaseTokenVerifier(
	authClient *auth.Client,
	memberRepo *repositories.FirestoreMemberRepo,
	cache *middleware.MemberCache,
) *FirebaseTokenVerifier {
	return &FirebaseTokenVerifier{
		authClient: authClient,
		memberRepo: memberRepo,
		cache:      cache,
	}
}

// VerifiedIdentity represents a decoded Firebase ID token before membership lookup.
type VerifiedIdentity struct {
	UID   string
	Email string
}

// wrapVerifyTokenError classifies Firebase Admin SDK verification errors using sentinel errors
// so middleware and controllers can return structured 401 codes and non-sensitive logs.
func wrapVerifyTokenError(err error) error {
	if auth.IsIDTokenExpired(err) {
		return fmt.Errorf("%w: %v", middleware.ErrTokenExpired, err)
	}
	if auth.IsIDTokenRevoked(err) {
		return fmt.Errorf("%w: %v", middleware.ErrTokenRevoked, err)
	}
	return fmt.Errorf("%w: %v", middleware.ErrTokenInvalid, err)
}

// VerifyIDToken verifies a raw Firebase ID token and returns basic identity claims.
// Used by bootstrap and join endpoints where the user may not yet be an active member.
func (v *FirebaseTokenVerifier) VerifyIDToken(ctx context.Context, idToken string) (*VerifiedIdentity, error) {
	if v == nil || v.authClient == nil {
		return nil, fmt.Errorf("firebase auth client is not initialized")
	}
	fbCtx, cancel := withFirebaseTimeout(ctx)
	defer cancel()
	decoded, err := v.authClient.VerifyIDToken(fbCtx, idToken)
	if err != nil {
		return nil, wrapVerifyTokenError(err)
	}
	email, _ := decoded.Claims["email"].(string)
	return &VerifiedIdentity{
		UID:   decoded.UID,
		Email: email,
	}, nil
}

// VerifyAndResolve verifies the Firebase ID token and resolves the member's AuthContext.
func (v *FirebaseTokenVerifier) VerifyAndResolve(ctx context.Context, idToken string) (*models.AuthContext, error) {
	if v == nil || v.authClient == nil {
		return nil, fmt.Errorf("firebase auth client is not initialized")
	}
	fbCtx, cancel := withFirebaseTimeout(ctx)
	defer cancel()
	decoded, err := v.authClient.VerifyIDToken(fbCtx, idToken)
	if err != nil {
		return nil, wrapVerifyTokenError(err)
	}

	if v.cache != nil {
		if cached, ok := v.cache.Get(decoded.UID); ok {
			return cached, nil
		}
	}

	member, err := v.memberRepo.GetMemberByUID(ctx, decoded.UID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "member not found") {
			return nil, fmt.Errorf("%w: %v", middleware.ErrMemberNotFound, err)
		}
		return nil, fmt.Errorf("%w: %v", middleware.ErrMemberLookup, err)
	}

	email := strings.ToLower(strings.TrimSpace(member.Email))
	if email == "" {
		if claimEmail, ok := decoded.Claims["email"].(string); ok {
			email = strings.ToLower(strings.TrimSpace(claimEmail))
		}
	}

	ac := &models.AuthContext{
		FirebaseUID: decoded.UID,
		Email:       email,
		CompanyID:   member.CompanyID,
		UserCode:    member.UserCode,
		Role:        member.Role,
		Scopes:      member.Scopes,
		Status:      member.Status,
	}

	if v.cache != nil {
		v.cache.Set(decoded.UID, ac)
	}
	return ac, nil
}

// GetUserByEmail looks up a Firebase Auth user by email using the Firebase Admin SDK.
// Returns (nil, nil) if the user is not found.
func (v *FirebaseTokenVerifier) GetUserByEmail(ctx context.Context, email string) (*VerifiedIdentity, error) {
	if v == nil || v.authClient == nil {
		return nil, fmt.Errorf("firebase auth client is not initialized")
	}
	fbCtx, cancel := withFirebaseTimeout(ctx)
	defer cancel()
	u, err := v.authClient.GetUserByEmail(fbCtx, strings.ToLower(strings.TrimSpace(email)))
	if err != nil {
		if auth.IsUserNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("firebase get user by email: %w", err)
	}
	return &VerifiedIdentity{
		UID:   u.UID,
		Email: strings.ToLower(strings.TrimSpace(u.Email)),
	}, nil
}

// UpdatePassword updates a user's Firebase Auth password via Admin SDK
// and revokes existing refresh tokens so old sessions must re-authenticate.
func (v *FirebaseTokenVerifier) UpdatePassword(ctx context.Context, uid, newPassword string) error {
	if v == nil || v.authClient == nil {
		return fmt.Errorf("firebase auth client is not initialized")
	}
	fbCtx, cancel := withFirebaseTimeout(ctx)
	defer cancel()
	params := (&auth.UserToUpdate{}).Password(newPassword)
	if _, err := v.authClient.UpdateUser(fbCtx, uid, params); err != nil {
		return fmt.Errorf("update firebase password: %w", err)
	}
	_ = v.authClient.RevokeRefreshTokens(fbCtx, uid)
	return nil
}
