package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultGeminiBaseURL = "https://generativelanguage.googleapis.com"

// GeminiClient calls the Gemini REST API with structured JSON output, timeout, and bounded retries.
type GeminiClient struct {
	Provider   string
	APIKey     string
	Model      string
	BaseURL    string
	Timeout    time.Duration
	MaxRetries int
	HTTPClient *http.Client
}

// NewGeminiClient constructs a configured GeminiClient from env settings.
func NewGeminiClient(apiKey, model string, timeout time.Duration, maxRetries int) *GeminiClient {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	if maxRetries < 0 {
		maxRetries = 0
	}
	if model == "" {
		model = "gemini-2.5-flash"
	}
	return &GeminiClient{
		APIKey:     strings.TrimSpace(apiKey),
		Model:      strings.TrimSpace(model),
		BaseURL:    defaultGeminiBaseURL,
		Timeout:    timeout,
		MaxRetries: maxRetries,
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

type geminiRequest struct {
	SystemInstruction *geminiContent   `json:"systemInstruction,omitempty"`
	Contents          []geminiContent  `json:"contents"`
	GenerationConfig  *geminiGenConfig `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiGenConfig struct {
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
	Temperature      float64         `json:"temperature"`
}

type geminiResponse struct {
	Candidates []struct {
		Content geminiContent `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error,omitempty"`
}

// GenerateAudit sends a grounded audit prompt to Gemini using the versioned RuleBundle
// and parses the structured JSON AuditOutput. Call VerifyAuditOutput before persisting!
func (c *GeminiClient) GenerateAudit(ctx context.Context, rules *RuleBundle, prompt string) (*AuditOutput, error) {
	if c.External() {
		if rules == nil || strings.TrimSpace(prompt) == "" {
			return nil, fmt.Errorf("rules and prompt required")
		}
		raw, err := c.providerChat(ctx, rules.SystemRules+"\nReturn only JSON matching this schema: "+string(rules.ResponseSchema), prompt)
		if err != nil {
			return nil, err
		}
		var out AuditOutput
		if err = json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fmt.Errorf("invalid audit JSON: %w", err)
		}
		return &out, nil
	}
	if c == nil || c.APIKey == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY is not configured")
	}
	if rules == nil {
		return nil, fmt.Errorf("AI rule bundle is required")
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("audit prompt cannot be empty")
	}

	reqBody := geminiRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{{Text: rules.SystemRules}},
		},
		Contents: []geminiContent{
			{Parts: []geminiPart{{Text: prompt}}},
		},
		GenerationConfig: &geminiGenConfig{
			ResponseMimeType: "application/json",
			ResponseSchema:   json.RawMessage(rules.ResponseSchema),
			Temperature:      0.0,
		},
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal gemini request: %w", err)
	}

	rawJSON, err := c.doGenerateWithRetry(ctx, payload)
	if err != nil {
		return nil, err
	}

	var out AuditOutput
	if err := json.Unmarshal([]byte(rawJSON), &out); err != nil {
		return nil, fmt.Errorf("parse structured AuditOutput JSON: %w", err)
	}
	return &out, nil
}

// GenerateChat answers a read-only contextual question grounded in the provided snapshot prompt.
func (c *GeminiClient) GenerateChat(ctx context.Context, systemRules, prompt string) (string, error) {
	if c.External() {
		return c.providerChat(ctx, systemRules, prompt)
	}
	if c == nil || c.APIKey == "" {
		return "", fmt.Errorf("GEMINI_API_KEY is not configured")
	}
	reqBody := geminiRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{{Text: systemRules}},
		},
		Contents: []geminiContent{
			{Parts: []geminiPart{{Text: prompt}}},
		},
		GenerationConfig: &geminiGenConfig{
			Temperature: 0.1,
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal gemini chat request: %w", err)
	}
	return c.doGenerateWithRetry(ctx, payload)
}

func (c *GeminiClient) doGenerateWithRetry(ctx context.Context, payload []byte) (string, error) {
	baseURL := strings.TrimRight(c.BaseURL, "/")
	if baseURL == "" {
		baseURL = defaultGeminiBaseURL
	}
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, c.Model)

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: c.Timeout}
	}

	var lastErr error
	attempts := c.MaxRetries + 1
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(attempt) * 300 * time.Millisecond
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, c.Timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			cancel()
			return "", fmt.Errorf("build gemini request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", c.APIKey)

		resp, err := client.Do(req)
		if err != nil {
			cancel()
			sanitized := strings.ReplaceAll(err.Error(), c.APIKey, "[REDACTED]")
			lastErr = fmt.Errorf("gemini request failed (attempt %d/%d): %s", attempt+1, attempts, sanitized)
			continue
		}

		bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = fmt.Errorf("read gemini response: %w", readErr)
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("gemini transient error (%d)", resp.StatusCode)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("gemini API error (%d)", resp.StatusCode)
		}

		var parsed geminiResponse
		if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
			return "", fmt.Errorf("decode gemini response: %w", err)
		}
		if parsed.Error != nil {
			return "", fmt.Errorf("gemini API error (%d): %s", parsed.Error.Code, parsed.Error.Message)
		}
		if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
			return "", fmt.Errorf("gemini returned empty candidates")
		}
		return parsed.Candidates[0].Content.Parts[0].Text, nil
	}

	return "", lastErr
}
