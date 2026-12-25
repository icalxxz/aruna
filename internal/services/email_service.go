package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"backend/internal/models"
	"backend/internal/utils"
)

const defaultResendBaseURL = "https://api.resend.com"

// EmailService sends transactional code-rotation broadcasts via Resend with Idempotency-Key.
type EmailService struct {
	APIKey     string
	FromEmail  string
	AppEnv     string
	BaseURL    string
	HTTPClient *http.Client
}

// NewEmailService creates a Resend-backed EmailService.
func NewEmailService(apiKey, fromEmail, appEnv string) *EmailService {
	return &EmailService{
		APIKey:     strings.TrimSpace(apiKey),
		FromEmail:  strings.TrimSpace(fromEmail),
		AppEnv:     strings.TrimSpace(appEnv),
		BaseURL:    defaultResendBaseURL,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// CodeEmailRequest holds parameters for sending one recipient's code-rotation email.
type CodeEmailRequest struct {
	CompanyID      string
	CompanyName    string
	CycleID        string
	RecipientEmail string
	RotationType   models.CodeRotationType
	PlaintextCode  string
}

// SendCompanyCodeEmail sends a single email (never mass BCC) with a deterministic Idempotency-Key.
func (s *EmailService) SendCompanyCodeEmail(ctx context.Context, req CodeEmailRequest) (string, error) {
	if s == nil || s.APIKey == "" {
		return "", fmt.Errorf("RESEND_API_KEY is not configured")
	}
	if !utils.IsValidEmail(req.RecipientEmail) {
		return "", fmt.Errorf("invalid recipient email: %q", req.RecipientEmail)
	}
	if s.AppEnv == "production" && strings.EqualFold(s.FromEmail, "onboarding@resend.dev") {
		return "", fmt.Errorf("onboarding@resend.dev is forbidden in production")
	}
	if strings.TrimSpace(req.PlaintextCode) == "" {
		return "", fmt.Errorf("plaintext code cannot be empty")
	}

	idempotencyKey, err := utils.BuildIdempotencyKey(req.CompanyID, req.CycleID, req.RecipientEmail)
	if err != nil {
		return "", err
	}

	subject, htmlBody := formatCodeEmail(req)
	payload, err := json.Marshal(map[string]any{
		"from":    s.FromEmail,
		"to":      []string{req.RecipientEmail},
		"subject": subject,
		"html":    htmlBody,
	})
	if err != nil {
		return "", fmt.Errorf("marshal resend payload: %w", err)
	}

	baseURL := strings.TrimRight(s.BaseURL, "/")
	if baseURL == "" {
		baseURL = defaultResendBaseURL
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/emails", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build resend request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", idempotencyKey)

	client := s.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("resend request failed: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read resend response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("resend error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	var result struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(bodyBytes, &result)
	return result.ID, nil
}

func formatCodeEmail(req CodeEmailRequest) (string, string) {
	company := strings.TrimSpace(req.CompanyName)
	if company == "" {
		company = "aruna.org"
	}
	if req.RotationType == models.RotationManualAntiLeak {
		subject := fmt.Sprintf("[%s] Pembaruan Kode Akses Darurat (Anti-Bocor)", company)
		html := fmt.Sprintf(
			"<p>Halo,</p><p>Admin telah merotasi kode akses perusahaan secara manual (%s).</p>"+
				"<p><strong>Kode Baru:</strong> <code>%s</code></p>"+
				"<p>Seluruh karyawan diwajibkan melakukan login/verifikasi ulang.</p>",
			req.CycleID, req.PlaintextCode,
		)
		return subject, html
	}

	subject := fmt.Sprintf("[%s] Rotasi Kode Akses Rutin (%s)", company, req.CycleID)
	html := fmt.Sprintf(
		"<p>Halo,</p><p>Berikut kode akses perusahaan terbaru untuk siklus rutin <strong>%s</strong>.</p>"+
			"<p><strong>Kode Baru:</strong> <code>%s</code></p>"+
			"<p>Seluruh pengguna (termasuk Admin) diwajibkan melakukan login/verifikasi ulang.</p>",
		req.CycleID, req.PlaintextCode,
	)
	return subject, html
}

// EventEmailRequest holds parameters for deduplicated enterprise notification emails.
type EventEmailRequest struct {
	IdempotencyKey string
	RecipientEmail string
	Subject        string
	HTMLBody       string
}

// SendEventEmail sends a deduplicated notification email via Resend (e.g. RBAC queue or AI STALE alert).
func (s *EmailService) SendEventEmail(ctx context.Context, req EventEmailRequest) (string, error) {
	if s == nil || s.APIKey == "" {
		return "", fmt.Errorf("RESEND_API_KEY is not configured")
	}
	if !utils.IsValidEmail(req.RecipientEmail) {
		return "", fmt.Errorf("invalid recipient email: %q", req.RecipientEmail)
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		return "", fmt.Errorf("idempotency key cannot be empty")
	}
	if s.AppEnv == "production" && strings.EqualFold(s.FromEmail, "onboarding@resend.dev") {
		return "", fmt.Errorf("onboarding@resend.dev is forbidden in production")
	}

	payload, err := json.Marshal(map[string]any{
		"from":    s.FromEmail,
		"to":      []string{req.RecipientEmail},
		"subject": req.Subject,
		"html":    req.HTMLBody,
	})
	if err != nil {
		return "", fmt.Errorf("marshal resend payload: %w", err)
	}

	baseURL := strings.TrimRight(s.BaseURL, "/")
	if baseURL == "" {
		baseURL = defaultResendBaseURL
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/emails", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build resend request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)

	client := s.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("resend request failed: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read resend response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("resend error (%d): %s", resp.StatusCode, string(bodyBytes))
	}
	var result struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(bodyBytes, &result)
	return result.ID, nil
}
