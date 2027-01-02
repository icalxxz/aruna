package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type AgentCall struct {
	Name string            `json:"name"`
	Args map[string]string `json:"args"`
}

// NextAgentCall asks Gemini to select one of the currently available business tools.
func (c *GeminiClient) NextAgentCall(ctx context.Context, prompt string, allowed []string) (AgentCall, error) {
	var result AgentCall
	if c.External() {
		return c.providerAgentCall(ctx, prompt, allowed)
	}
	if c == nil || c.APIKey == "" {
		return result, fmt.Errorf("AI belum dikonfigurasi")
	}
	declarations := []any{}
	for _, name := range allowed {
		props := map[string]any{}
		required := []string{}
		if name == "plan_tasks" {
			props["steps"] = map[string]string{"type": "STRING", "description": "Urutan nama alat dipisahkan koma. Gunakan get_journals, calculate_cashflow, analyze_financial_metrics, lalu propose_review_task atau finish."}
			required = []string{"steps"}
		}
		if name == "propose_review_task" {
			props["title"] = map[string]string{"type": "STRING", "description": "Judul tugas review"}
			props["reason"] = map[string]string{"type": "STRING", "description": "Alasan berdasarkan hasil pemeriksaan"}
			required = []string{"title", "reason"}
		}
		declaration := map[string]any{"name": name, "description": map[string]string{
			"plan_tasks":                "Susun rencana tugas berdasarkan tujuan pengguna.",
			"get_journals":              "Ambil ringkasan jurnal posted periode.",
			"calculate_cashflow":        "Hitung arus kas deterministik periode.",
			"analyze_financial_metrics": "Evaluasi hasil keuangan yang telah diambil.",
			"propose_review_task":       "Ajukan tugas review untuk keputusan manusia.",
			"finish":                    "Selesaikan pemeriksaan tanpa usulan.",
		}[name]}
		if len(required) > 0 {
			declaration["parameters"] = map[string]any{"type": "OBJECT", "properties": props, "required": required}
		}
		declarations = append(declarations, declaration)
	}
	payload := map[string]any{
		"contents":   []any{map[string]any{"role": "user", "parts": []any{map[string]string{"text": prompt}}}},
		"tools":      []any{map[string]any{"functionDeclarations": declarations}},
		"toolConfig": map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY", "allowedFunctionNames": allowed}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return result, err
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = defaultGeminiBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1beta/models/"+c.Model+":generateContent", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.APIKey)
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: c.Timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return result, fmt.Errorf("AI request gagal: %s", strings.ReplaceAll(err.Error(), c.APIKey, "[REDACTED]"))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("AI mengembalikan HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					FunctionCall *AgentCall `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return result, err
	}
	if len(parsed.Candidates) > 0 {
		for _, part := range parsed.Candidates[0].Content.Parts {
			if part.FunctionCall != nil {
				for _, n := range allowed {
					if n == part.FunctionCall.Name {
						return *part.FunctionCall, nil
					}
				}
			}
		}
	}
	return result, fmt.Errorf("AI tidak mengembalikan pemanggilan alat yang tersedia")
}
