package config

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/auth"
	"google.golang.org/api/option"
)

// NewFirebaseApp initializes the Firebase Admin SDK using inline JSON (raw or base64)
// or falls back to the service account JSON file path.
func NewFirebaseApp(ctx context.Context, projectID, credentialsFile, credentialsJSON string) (*firebase.App, error) {
	var fbCfg *firebase.Config
	if projectID != "" {
		fbCfg = &firebase.Config{ProjectID: projectID}
	}

	var credOpt option.ClientOption
	if trimmed := strings.TrimSpace(credentialsJSON); trimmed != "" {
		raw := []byte(trimmed)
		if !strings.HasPrefix(trimmed, "{") {
			decoded, err := base64.StdEncoding.DecodeString(trimmed)
			if err != nil {
				return nil, fmt.Errorf("decode base64 FIREBASE_CREDENTIALS_JSON: %w", err)
			}
			raw = decoded
		}
		credOpt = option.WithCredentialsJSON(raw)
	} else {
		if credentialsFile == "" {
			return nil, fmt.Errorf("FIREBASE_CREDENTIALS_JSON and FIREBASE_CREDENTIALS_FILE are both empty")
		}
		if _, err := os.Stat(credentialsFile); err != nil {
			return nil, fmt.Errorf("firebase credentials file not accessible (%s): %w", credentialsFile, err)
		}
		credOpt = option.WithCredentialsFile(credentialsFile)
	}

	app, err := firebase.NewApp(ctx, fbCfg, credOpt)
	if err != nil {
		return nil, fmt.Errorf("initialize firebase app: %w", err)
	}
	return app, nil
}

// NewFirebaseAuthClient returns the Firebase Auth client from an initialized app.
func NewFirebaseAuthClient(ctx context.Context, app *firebase.App) (*auth.Client, error) {
	if app == nil {
		return nil, fmt.Errorf("firebase app is nil")
	}
	client, err := app.Auth(ctx)
	if err != nil {
		return nil, fmt.Errorf("initialize firebase auth client: %w", err)
	}
	return client, nil
}
