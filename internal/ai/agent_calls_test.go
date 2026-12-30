package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNextAgentCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["tools"] == nil || body["toolConfig"] == nil {
			t.Error("missing tool declarations")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"plan_tasks","args":{"steps":"get_journals,calculate_cashflow,analyze_financial_metrics,finish"}}}]}}]}`))
	}))
	defer srv.Close()
	c := NewGeminiClient("test", "test", 0, 0)
	c.BaseURL = srv.URL
	call, e := c.NextAgentCall(context.Background(), "plan", []string{"plan_tasks"})
	if e != nil || call.Name != "plan_tasks" || call.Args["steps"] == "" {
		t.Fatal(call, e)
	}
}
