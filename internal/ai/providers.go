package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var providerDefaultEndpoints = map[string]string{
	"gemini":            defaultGeminiBaseURL,
	"openai":            "https://api.openai.com/v1",
	"groq":              "https://api.groq.com/openai/v1",
	"openrouter":        "https://openrouter.ai/api/v1",
	"anthropic":         "https://api.anthropic.com/v1",
	"openai_compatible": "",
}

var providerDefaultModels = map[string]string{
	"gemini":            "gemini-2.5-flash",
	"openai":            "gpt-4o-mini",
	"groq":              "llama-3.3-70b-versatile",
	"openrouter":        "openai/gpt-4o-mini",
	"anthropic":         "claude-3-5-sonnet-latest",
	"openai_compatible": "gpt-4o-mini",
}

// SupportedProviders lists canonical provider IDs supported for BYOK and server config.
func SupportedProviders() []string {
	return []string{"gemini", "openai", "groq", "openrouter", "anthropic", "openai_compatible"}
}

// NormalizeProvider canonicalizes a provider name (empty defaults to "gemini").
func NormalizeProvider(p string) string {
	norm := strings.ToLower(strings.TrimSpace(p))
	if norm == "" {
		return "gemini"
	}
	return norm
}

// IsSupportedProvider reports whether p is a known provider ID.
func IsSupportedProvider(p string) bool {
	_, ok := providerDefaultEndpoints[NormalizeProvider(p)]
	return ok
}

// DefaultEndpointForProvider returns the default API base URL for a provider.
func DefaultEndpointForProvider(p string) string {
	return providerDefaultEndpoints[NormalizeProvider(p)]
}

// DefaultModelForProvider returns the fallback model name for a provider.
func DefaultModelForProvider(p string) string {
	if m := providerDefaultModels[NormalizeProvider(p)]; m != "" {
		return m
	}
	return "gemini-2.5-flash"
}

// NewBYOKClient constructs a unified AI client for any supported provider with strict
// SSRF validation on custom base URLs and a redirect-disabled safe HTTP client.
func NewBYOKClient(provider, apiKey, model, baseURL string, timeout time.Duration, retries int, allowLocal bool) (*GeminiClient, error) {
	prov := NormalizeProvider(provider)
	if !IsSupportedProvider(prov) {
		return nil, fmt.Errorf("provider AI tidak didukung: %q", provider)
	}
	cleanKey := strings.TrimSpace(apiKey)
	if cleanKey == "" {
		return nil, fmt.Errorf("API key wajib diisi untuk provider %s", prov)
	}
	validatedURL, err := ValidateCustomBaseURL(baseURL, allowLocal)
	if err != nil {
		return nil, err
	}
	endpoint := validatedURL
	if endpoint == "" {
		endpoint = DefaultEndpointForProvider(prov)
	}
	if endpoint == "" {
		return nil, fmt.Errorf("base URL wajib diisi untuk provider %s", prov)
	}
	cleanModel := strings.TrimSpace(model)
	if cleanModel == "" {
		cleanModel = DefaultModelForProvider(prov)
	}
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	c := NewGeminiClient(cleanKey, cleanModel, timeout, retries)
	c.Provider = prov
	c.BaseURL = endpoint
	c.HTTPClient = NewSafeHTTPClient(timeout, allowLocal)
	return c, nil
}

// TestConnection performs a minimal prompt round-trip to verify provider credentials,
// model name, and base URL reachability without leaking API keys in error messages.
func (c *GeminiClient) TestConnection(ctx context.Context) error {
	if c == nil || strings.TrimSpace(c.APIKey) == "" {
		return fmt.Errorf("API key belum dikonfigurasi")
	}
	testCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := c.GenerateChat(testCtx, "Balas singkat dengan satu kata: OK", "Test koneksi")
	if err != nil {
		return fmt.Errorf("uji koneksi %s gagal: %s", NormalizeProvider(c.Provider), strings.ReplaceAll(err.Error(), c.APIKey, "[REDACTED]"))
	}
	return nil
}

// NewConfiguredClient keeps the existing client contract for audit, chat and agent calls.
func NewConfiguredClient(geminiKey, geminiModel string, timeout time.Duration, retries int) (*GeminiClient, error) {
	provider := NormalizeProvider(os.Getenv("AI_PROVIDER"))
	if provider == "gemini" {
		c := NewGeminiClient(geminiKey, geminiModel, timeout, retries)
		c.Provider = "gemini"
		return c, nil
	}
	if !IsSupportedProvider(provider) {
		return nil, fmt.Errorf("unsupported AI_PROVIDER %q", provider)
	}
	key, model := strings.TrimSpace(os.Getenv("AI_API_KEY")), strings.TrimSpace(os.Getenv("AI_PROVIDER_MODEL"))
	if key == "" || model == "" {
		return nil, fmt.Errorf("AI_API_KEY and AI_PROVIDER_MODEL are required for %s", provider)
	}
	baseURL := strings.TrimSpace(os.Getenv("AI_BASE_URL"))
	allowLocal := strings.EqualFold(strings.TrimSpace(os.Getenv("AI_ALLOW_LOCAL_URLS")), "true")
	if baseURL != "" {
		return NewBYOKClient(provider, key, model, baseURL, timeout, retries, allowLocal)
	}
	c := NewGeminiClient(key, model, timeout, retries)
	c.Provider = provider
	c.BaseURL = DefaultEndpointForProvider(provider)
	return c, nil
}

func (c *GeminiClient) External() bool { return c != nil && c.Provider != "" && c.Provider != "gemini" }

func (c *GeminiClient) providerRequest(ctx context.Context, payload map[string]any) (map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	endpoint := c.BaseURL + "/chat/completions"
	if c.Provider == "anthropic" {
		endpoint = c.BaseURL + "/messages"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Provider == "anthropic" {
		req.Header.Set("x-api-key", c.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: c.Timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s request failed", c.Provider)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s returned HTTP %d", c.Provider, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("invalid %s response", c.Provider)
	}
	return out, nil
}

func (c *GeminiClient) providerChat(ctx context.Context, system, prompt string) (string, error) {
	payload := map[string]any{"model": c.Model}
	if c.Provider == "anthropic" {
		payload["max_tokens"] = 4096
		payload["system"] = system
		payload["messages"] = []any{map[string]any{"role": "user", "content": prompt}}
	} else {
		payload["messages"] = []any{map[string]any{"role": "system", "content": system}, map[string]any{"role": "user", "content": prompt}}
	}
	out, err := c.providerRequest(ctx, payload)
	if err != nil {
		return "", err
	}
	if c.Provider == "anthropic" {
		blocks, _ := out["content"].([]any)
		var text strings.Builder
		for _, b := range blocks {
			if m, ok := b.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					text.WriteString(t)
				}
			}
		}
		if text.Len() > 0 {
			return text.String(), nil
		}
	} else if msg := completionMessage(out); msg != nil {
		if t, ok := msg["content"].(string); ok && t != "" {
			return t, nil
		}
	}
	return "", fmt.Errorf("%s returned empty text", c.Provider)
}

func completionMessage(out map[string]any) map[string]any {
	choices, _ := out["choices"].([]any)
	if len(choices) == 0 {
		return nil
	}
	choice, _ := choices[0].(map[string]any)
	msg, _ := choice["message"].(map[string]any)
	return msg
}

func agentSchema(name string) map[string]any {
	props := map[string]any{}
	required := []string{}
	add := func(k, desc string) {
		props[k] = map[string]any{"type": "string", "description": desc}
		required = append(required, k)
	}
	if name == "plan_tasks" {
		add("steps", "Comma separated: get_journals, calculate_cashflow, analyze_financial_metrics, then propose_review_task or finish")
	}
	if name == "propose_review_task" {
		add("title", "Judul tugas review")
		add("reason", "Alasan berdasarkan hasil pemeriksaan")
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

func (c *GeminiClient) providerAgentCall(ctx context.Context, prompt string, allowed []string) (AgentCall, error) {
	var result AgentCall
	if len(allowed) == 0 {
		return result, fmt.Errorf("no allowed tools")
	}
	tools := []any{}
	for _, name := range allowed {
		if c.Provider == "anthropic" {
			tools = append(tools, map[string]any{"name": name, "description": "Execute the requested audit step", "input_schema": agentSchema(name)})
		} else {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name, "description": "Execute the requested audit step", "parameters": agentSchema(name)}})
		}
	}
	payload := map[string]any{"model": c.Model, "tools": tools, "messages": []any{map[string]any{"role": "user", "content": prompt}}}
	if c.Provider == "anthropic" {
		payload["max_tokens"] = 1024
		payload["tool_choice"] = map[string]any{"type": "any"}
	} else {
		payload["tool_choice"] = "required"
	}
	out, err := c.providerRequest(ctx, payload)
	if err != nil {
		return result, err
	}
	if c.Provider == "anthropic" {
		blocks, _ := out["content"].([]any)
		for _, b := range blocks {
			m, _ := b.(map[string]any)
			if m["type"] == "tool_use" {
				result.Name, _ = m["name"].(string)
				raw, _ := json.Marshal(m["input"])
				if err := json.Unmarshal(raw, &result.Args); err != nil {
					return AgentCall{}, err
				}
				break
			}
		}
	} else if msg := completionMessage(out); msg != nil {
		calls, _ := msg["tool_calls"].([]any)
		if len(calls) > 0 {
			call, _ := calls[0].(map[string]any)
			fn, _ := call["function"].(map[string]any)
			result.Name, _ = fn["name"].(string)
			args, _ := fn["arguments"].(string)
			if err := json.Unmarshal([]byte(args), &result.Args); err != nil {
				return AgentCall{}, err
			}
		}
	}
	for _, name := range allowed {
		if result.Name == name {
			return result, nil
		}
	}
	return AgentCall{}, fmt.Errorf("%s returned no allowed tool", c.Provider)
}
