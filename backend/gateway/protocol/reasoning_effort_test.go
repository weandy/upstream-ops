package protocol

import (
	"encoding/json"
	"testing"
)

func TestOpenAIToAnthropicRequest_ReasoningEffort(t *testing.T) {
	t.Run("none does not enable thinking", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}],"max_tokens":4096,"temperature":0.7,"reasoning_effort":"none"}`)
		outBytes, err := OpenAIToAnthropicRequest(body, "claude-sonnet-4-6", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out map[string]any
		if err := json.Unmarshal(outBytes, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if _, ok := out["thinking"]; ok {
			t.Fatalf("reasoning_effort=none should not set thinking, got %v", out["thinking"])
		}
		if out["temperature"] != 0.7 {
			t.Fatalf("temperature should remain 0.7 when thinking is disabled, got %v", out["temperature"])
		}
	})

	t.Run("small max_tokens skips thinking", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}],"max_tokens":1024,"reasoning_effort":"high"}`)
		outBytes, err := OpenAIToAnthropicRequest(body, "claude-sonnet-4-6", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out map[string]any
		if err := json.Unmarshal(outBytes, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if _, ok := out["thinking"]; ok {
			t.Fatalf("max_tokens<=1024 should not enable thinking, got %v", out["thinking"])
		}
	})

	t.Run("high clamps budget below max_tokens and removes sampling params", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}],"max_tokens":4096,"temperature":0.5,"top_p":0.9,"reasoning_effort":"high"}`)
		outBytes, err := OpenAIToAnthropicRequest(body, "claude-sonnet-4-6", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out map[string]any
		if err := json.Unmarshal(outBytes, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		thinking, ok := out["thinking"].(map[string]any)
		if !ok {
			t.Fatalf("expected thinking map, got %v", out["thinking"])
		}
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking.type = %v, want enabled", thinking["type"])
		}
		if int(thinking["budget_tokens"].(float64)) != 4095 {
			t.Fatalf("budget_tokens = %v, want 4095", thinking["budget_tokens"])
		}
		if _, exists := out["temperature"]; exists {
			t.Fatalf("temperature must be removed when thinking is enabled")
		}
		if _, exists := out["top_p"]; exists {
			t.Fatalf("top_p must be removed when thinking is enabled")
		}
	})
}
