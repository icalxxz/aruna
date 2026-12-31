package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestConfiguredProviders(t *testing.T) {
	for _, provider := range []string{"openai", "groq", "openrouter", "anthropic"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("AI_PROVIDER", provider)
			t.Setenv("AI_API_KEY", "test-key")
			t.Setenv("AI_PROVIDER_MODEL", "test-model")
			c, err := NewConfiguredClient("", "", time.Second, 0)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if body["model"] != "test-model" {
					t.Error("missing model")
				}
				if r.URL.Path == "/messages" {
					if r.Header.Get("x-api-key") != "test-key" {
						t.Error("missing key")
					}
					if body["tools"] != nil {
						_, _ = w.Write([]byte(`{"content":[{"type":"tool_use","name":"finish","input":{}}]}`))
					} else {
						_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hello"}]}`))
					}
				} else {
					if r.URL.Path != "/chat/completions" {
						t.Error("unexpected endpoint")
					}
					if body["tools"] != nil {
						_, _ = w.Write([]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"finish","arguments":"{}"}}]}}]}`))
					} else {
						_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hello"}}]}`))
					}
				}
			}))
			defer srv.Close()
			c.BaseURL = srv.URL
			call, err := c.NextAgentCall(context.Background(), "test", []string{"finish"})
			if err != nil || call.Name != "finish" {
				t.Fatalf("call: %v %v", call, err)
			}
			answer, err := c.GenerateChat(context.Background(), "system", "test")
			if err != nil || answer != "hello" {
				t.Fatalf("chat: %q %v", answer, err)
			}
		})
	}
}

func TestUnknownProvider(t *testing.T) {
	t.Setenv("AI_PROVIDER", "unknown")
	if _, err := NewConfiguredClient("", "", time.Second, 0); err == nil {
		t.Fatal("expected error")
	}
}
