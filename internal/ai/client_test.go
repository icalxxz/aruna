package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestGeminiClientGenerateAuditAndVerify(t *testing.T) {
	rules, err := LoadRules("./rules", "")
	if err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}

	expectedSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Query().Get("key") != "" {
			t.Errorf("API key must not be sent in URL query param")
		}
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("missing or wrong x-goog-api-key header")
		}
		var req geminiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("invalid request JSON: %v", err)
		}
		if req.GenerationConfig == nil || req.GenerationConfig.ResponseMimeType != "application/json" {
			t.Errorf("expected structured application/json response config")
		}

		auditJSON, _ := json.Marshal(AuditOutput{
			RuleVersion:         rules.Version,
			DataSHA256:          expectedSHA,
			ExecutiveSummary:    "Kas kuartalan sehat.",
			ReportedNetCashflow: "5000.00",
			Findings: []AuditFindingOutput{
				{
					Severity:       "low",
					Category:       "unusual_timing",
					Title:          "Posting di luar jam kerja",
					Description:    "Tinjau tx-1.",
					TransactionIDs: []string{"tx-1"},
				},
			},
		})

		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{
							map[string]any{"text": string(auditJSON)},
						},
					},
				},
			},
		})
	}))
	defer server.Close()

	client := NewGeminiClient("test-key", "gemini-2.5-flash", 5*time.Second, 1)
	client.BaseURL = server.URL

	out, err := client.GenerateAudit(context.Background(), rules, "audit snapshot")
	if err != nil {
		t.Fatalf("GenerateAudit failed: %v", err)
	}

	err = VerifyAuditOutput(*out, VerificationInput{
		ExpectedRuleVersion: rules.Version,
		ExpectedDataSHA256:  expectedSHA,
		ExpectedNetCashflow: 500000, // 5000.00
		AllowedTxIDs:        map[string]struct{}{"tx-1": {}},
	})
	if err != nil {
		t.Fatalf("VerifyAuditOutput failed: %v", err)
	}
}

func TestGeminiClientRetriesOnTransientError(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{
							map[string]any{"text": "OK"},
						},
					},
				},
			},
		})
	}))
	defer server.Close()

	client := NewGeminiClient("test-key", "gemini-2.5-flash", 5*time.Second, 2)
	client.BaseURL = server.URL

	reply, err := client.GenerateChat(context.Background(), "rules", "ping")
	if err != nil {
		t.Fatalf("expected retry to succeed, got error: %v", err)
	}
	if reply != "OK" {
		t.Errorf("got %q, want OK", reply)
	}
	if attempts.Load() != 2 {
		t.Errorf("expected 2 attempts, got %d", attempts.Load())
	}
}
