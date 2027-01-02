package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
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

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read resend response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := string(bodyBytes)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return "", fmt.Errorf("resend error (%d): %s", resp.StatusCode, snippet)
	}

	var result struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(bodyBytes, &result)
	return result.ID, nil
}

func formatCodeEmail(req CodeEmailRequest) (string, string) {
	company := html.EscapeString(strings.TrimSpace(req.CompanyName))
	if company == "" {
		company = "aruna.org"
	}
	safeCycle := html.EscapeString(req.CycleID)
	safeCode := html.EscapeString(req.PlaintextCode)
	if req.RotationType == models.RotationManualAntiLeak {
		subject := fmt.Sprintf("[%s] Pembaruan Kode Akses Darurat (Anti-Bocor)", strings.TrimSpace(req.CompanyName))
		if strings.TrimSpace(req.CompanyName) == "" {
			subject = "[aruna.org] Pembaruan Kode Akses Darurat (Anti-Bocor)"
		}
		htmlBody := fmt.Sprintf(
			"<p>Halo,</p><p>Admin telah merotasi kode akses perusahaan secara manual (%s).</p>"+
				"<p><strong>Kode Baru:</strong> <code>%s</code></p>"+
				"<p>Seluruh karyawan diwajibkan melakukan login/verifikasi ulang.</p>",
			safeCycle, safeCode,
		)
		return subject, htmlBody
	}

	subject := fmt.Sprintf("[%s] Rotasi Kode Akses Rutin (%s)", strings.TrimSpace(req.CompanyName), req.CycleID)
	if strings.TrimSpace(req.CompanyName) == "" {
		subject = fmt.Sprintf("[aruna.org] Rotasi Kode Akses Rutin (%s)", req.CycleID)
	}
	htmlBody := fmt.Sprintf(
		"<p>Halo,</p><p>Berikut kode akses perusahaan terbaru untuk siklus rutin <strong>%s</strong>.</p>"+
			"<p><strong>Kode Baru:</strong> <code>%s</code></p>"+
			"<p>Seluruh pengguna (termasuk Admin) diwajibkan melakukan login/verifikasi ulang.</p>",
		safeCycle, safeCode,
	)
	return subject, htmlBody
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

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read resend response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := string(bodyBytes)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return "", fmt.Errorf("resend error (%d): %s", resp.StatusCode, snippet)
	}
	var result struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(bodyBytes, &result)
	return result.ID, nil
}

// OTPEmailRequest holds parameters for sending a 5-digit login or password-reset OTP email via Resend.
type OTPEmailRequest struct {
	ChallengeID    string
	RecipientEmail string
	RecipientName  string
	CompanyName    string
	OTPCode        string
	Purpose        models.OTPPurpose
	TTLMinutes     int
}

// SendOTPEmail sends a single-recipient 5-digit OTP verification email via Resend.
func (s *EmailService) SendOTPEmail(ctx context.Context, req OTPEmailRequest) (string, error) {
	if strings.TrimSpace(req.ChallengeID) == "" {
		return "", fmt.Errorf("challenge_id cannot be empty")
	}
	if strings.TrimSpace(req.OTPCode) == "" {
		return "", fmt.Errorf("otp code cannot be empty")
	}
	ttlMinutes := req.TTLMinutes
	if ttlMinutes <= 0 {
		ttlMinutes = 5
	}
	company := strings.TrimSpace(req.CompanyName)
	if company == "" {
		company = "aruna"
	}
	greeting := "Halo,"
	if name := strings.TrimSpace(req.RecipientName); name != "" {
		greeting = fmt.Sprintf("Halo %s,", html.EscapeString(name))
	}

	var subject, actionLine string
	if req.Purpose == models.OTPPurposePasswordReset {
		subject = fmt.Sprintf("[%s] Kode OTP Reset Kata Sandi", company)
		actionLine = "Gunakan kode OTP berikut untuk mengatur ulang kata sandi akun Anda:"
	} else {
		subject = fmt.Sprintf("[%s] Kode OTP Verifikasi Masuk", company)
		actionLine = "Gunakan kode OTP berikut untuk menyelesaikan proses masuk ke akun Anda:"
	}

	htmlBody := fmt.Sprintf(
		"<p>%s</p><p>%s</p>"+
			"<p style=\"font-size:24px;font-weight:700;letter-spacing:6px;margin:16px 0;\"><code>%s</code></p>"+
			"<p>Kode ini berlaku selama <strong>%d menit</strong> dan hanya dapat digunakan satu kali.</p>"+
			"<p>Jika Anda tidak merasa melakukan permintaan ini, abaikan email ini.</p>",
		greeting, actionLine, html.EscapeString(req.OTPCode), ttlMinutes,
	)

	return s.SendEventEmail(ctx, EventEmailRequest{
		IdempotencyKey: fmt.Sprintf("aruna-otp/%s/%s", req.Purpose, req.ChallengeID),
		RecipientEmail: req.RecipientEmail,
		Subject:        subject,
		HTMLBody:       htmlBody,
	})
}

// ModeChangeOTPEmailRequest holds parameters for sending a 5-digit OTP to confirm an operating mode change.
type ModeChangeOTPEmailRequest struct {
	RequestID      string
	ResendCount    int
	RecipientEmail string
	FromMode       string
	ToMode         string
	OTPCode        string
	TTLMinutes     int
}

// SendModeChangeOTPEmail sends a single-recipient 5-digit OTP email for single_admin_otp mode changes.
func (s *EmailService) SendModeChangeOTPEmail(ctx context.Context, req ModeChangeOTPEmailRequest) (string, error) {
	if strings.TrimSpace(req.RequestID) == "" {
		return "", fmt.Errorf("request_id cannot be empty")
	}
	if strings.TrimSpace(req.OTPCode) == "" {
		return "", fmt.Errorf("otp code cannot be empty")
	}
	ttlMinutes := req.TTLMinutes
	if ttlMinutes <= 0 {
		ttlMinutes = 5
	}
	fromLabel := html.EscapeString(strings.ToUpper(strings.TrimSpace(req.FromMode)))
	toLabel := html.EscapeString(strings.ToUpper(strings.TrimSpace(req.ToMode)))
	subject := fmt.Sprintf("[aruna] OTP Perubahan Mode Operasi (%s → %s)", strings.ToUpper(req.FromMode), strings.ToUpper(req.ToMode))
	htmlBody := fmt.Sprintf(
		"<p>Halo Admin/Owner,</p>"+
			"<p>Anda mengajukan perubahan mode operasi perusahaan dari <strong>%s</strong> ke <strong>%s</strong>.</p>"+
			"<p>Masukkan kode OTP 5-digit berikut untuk mengonfirmasi dan menerapkan perubahan:</p>"+
			"<p style=\"font-size:24px;font-weight:700;letter-spacing:6px;margin:16px 0;\"><code>%s</code></p>"+
			"<p>Kode ini berlaku selama <strong>%d menit</strong> dan hanya dapat digunakan satu kali.</p>"+
			"<p>Jika Anda tidak mengajukan perubahan ini, segera batalkan permintaan di menu Persetujuan Mode.</p>",
		fromLabel, toLabel, html.EscapeString(req.OTPCode), ttlMinutes,
	)
	return s.SendEventEmail(ctx, EventEmailRequest{
		IdempotencyKey: fmt.Sprintf("aruna-mode-otp/%s/%d", req.RequestID, req.ResendCount),
		RecipientEmail: req.RecipientEmail,
		Subject:        subject,
		HTMLBody:       htmlBody,
	})
}
