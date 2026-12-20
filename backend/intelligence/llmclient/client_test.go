package llmclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

func TestOpenAIChatStreamSuccessAndReasoningStripping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("unexpected auth header: %s", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body["stream"] != true {
			t.Errorf("expected stream=true, got %v", body["stream"])
		}
		if body["reasoning_effort"] != "high" {
			t.Errorf("expected reasoning_effort=high, got %v", body["reasoning_effort"])
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-ID", "req_example")
		w.Header().Set("X-OneAPI-Request-ID", "other")
		flusher := w.(http.Flusher)
		chunks := []string{
			`data: {"service_tier":"default","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"let me think: 20+1"},"finish_reason":null}]}`,
			`data: {"choices":[{"index":0,"delta":{"content":"21"},"finish_reason":null}]}`,
			`data: {"choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":20}}`,
			`data: [DONE]`,
		}
		for i, c := range chunks {
			if i == 1 {
				time.Sleep(15 * time.Millisecond)
			}
			if i == 2 {
				time.Sleep(20 * time.Millisecond)
			}
			_, _ = fmt.Fprintf(w, "%s\n\n", c)
			flusher.Flush()
		}
	}))
	defer srv.Close()

	c := New()
	resp, err := c.Complete(context.Background(), Request{
		BaseURL:         srv.URL,
		APIKey:          "sk-test",
		Protocol:        storage.ProbeProtocolOpenAIChat,
		Model:           "gpt-6.2-sol",
		Prompt:          "answer 21",
		ReasoningEffort: "high",
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if resp.HeadersMS < 1 || resp.RequestIDShape != "req_ts" || resp.ServiceTier != "default" {
		t.Fatal("missing chat diagnostics")
	}
	if !resp.Complete {
		t.Fatalf("expected Complete=true, got false (errClass=%s)", resp.ErrorClass)
	}
	if strings.TrimSpace(resp.Content) != "21" {
		t.Fatalf("expected content '21', got %q", resp.Content)
	}
	if !strings.Contains(resp.Reasoning, "20+1") {
		t.Fatalf("expected reasoning preserved separately, got %q", resp.Reasoning)
	}
	if resp.InputTokens != 12 || resp.OutputTokens != 20 {
		t.Fatalf("expected tokens 12/20, got %d/%d", resp.InputTokens, resp.OutputTokens)
	}
	if resp.FirstTokenMS <= 0 || resp.LatencyMS < resp.FirstTokenMS {
		t.Fatalf("invalid timings: ttft=%d latency=%d", resp.FirstTokenMS, resp.LatencyMS)
	}
	if resp.TPS != 0 || resp.TPSInvalidReason != "buffered" {
		t.Fatalf("unexpected single-batch TPS: %+v", resp)
	}
}

func TestOpenAIChatStripInlineThinkTagAndNonStreamFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices":[{"index":0,"message":{"role":"assistant","content":"<think>intermediate 99</think>\n21"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":15}
		}`))
	}))
	defer srv.Close()

	resp, err := New().Complete(context.Background(), Request{
		BaseURL:  srv.URL,
		APIKey:   "sk-test",
		Protocol: storage.ProbeProtocolOpenAIChat,
		Model:    "deepseek-r1",
		Prompt:   "test",
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Complete non-stream fallback failed: %v", err)
	}
	if !resp.Complete || strings.TrimSpace(resp.Content) != "21" {
		t.Fatalf("expected stripped content '21' and Complete=true, got content=%q complete=%v", resp.Content, resp.Complete)
	}
	if !strings.Contains(resp.Reasoning, "intermediate 99") {
		t.Fatalf("expected think block captured in reasoning, got %q", resp.Reasoning)
	}
	if resp.FirstTokenMS != 0 || resp.GenerationMS != 0 || resp.TPS != 0 || resp.OutputTokens != 15 || resp.LatencyMS <= 0 {
		t.Fatalf("JSON response had unexpected measurements: %+v", resp)
	}
}

func TestSingleVisibleBatchExcludesReasoningAndTrailer(t *testing.T) {
	for _, tc := range []struct {
		protocol  string
		reasoning string
		content   string
		end       string
	}{
		{
			storage.ProbeProtocolOpenAIChat,
			`data: {"choices":[{"delta":{"reasoning":"thinking"}}]}`,
			`data: {"choices":[{"delta":{"content":"done"}}]}`,
			"data: {\"choices\":[{\"finish_reason\":\"stop\"}],\"usage\":{\"completion_tokens\":25}}\n\ndata: [DONE]",
		},
		{
			storage.ProbeProtocolOpenAIResponses,
			`data: {"type":"response.reasoning_summary_text.delta","delta":"thinking"}`,
			`data: {"type":"response.output_text.delta","delta":"done"}`,
			`data: {"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":25}}}`,
		},
		{
			storage.ProbeProtocolAnthropic,
			`data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"thinking"}}`,
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"done"}}`,
			"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":25}}\n\ndata: {\"type\":\"message_stop\"}",
		},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher := w.(http.Flusher)
				fmt.Fprintf(w, "%s\n\n", tc.reasoning)
				flusher.Flush()
				time.Sleep(30 * time.Millisecond)
				fmt.Fprintf(w, "%s\n\n", tc.content)
				flusher.Flush()
				time.Sleep(120 * time.Millisecond)
				fmt.Fprintf(w, "%s\n\n", tc.end)
				flusher.Flush()
				time.Sleep(60 * time.Millisecond)
			}))
			defer srv.Close()

			res, err := New().Complete(context.Background(), Request{BaseURL: srv.URL, Protocol: tc.protocol, Model: "test"})
			if err != nil || !res.Complete || res.Content != "done" || res.Reasoning != "thinking" || res.OutputTokens != 25 {
				t.Fatalf("unexpected completion: %+v, %v", res, err)
			}
			if res.FirstTokenMS <= 0 || res.VisibleChunkCount != 1 || res.TPS != 0 || res.TPSInvalidReason != "buffered" {
				t.Fatalf("unexpected timing: %+v", res)
			}
		})
	}
}

func TestBufferedStreamHasNoThroughput(t *testing.T) {
	const text = `data: {"choices":[{"delta":{"content":"example output"}}]}` + "\n\n"
	const done = `data: {"choices":[{"finish_reason":"stop"}],"usage":{"completion_tokens":24}}` + "\n\ndata: [DONE]\n\n"
	for _, tc := range []struct {
		name, contentType, events string
		wantTTFT                  bool
	}{
		{"single delta", "text/event-stream", text, true},
		{"events in one read", "text/event-stream", text + text, true},
		{"unlabelled SSE", "text/plain", text + text, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, tc.events)
				w.(http.Flusher).Flush()
				time.Sleep(30 * time.Millisecond)
				fmt.Fprint(w, done)
			}))
			defer srv.Close()
			res, err := New().Complete(context.Background(), Request{BaseURL: srv.URL, Model: "test"})
			if err != nil || !res.Complete || res.OutputTokens != 24 || res.GenerationMS != 0 || res.TPS != 0 ||
				(res.FirstTokenMS > 0) != tc.wantTTFT {
				t.Fatalf("unexpected buffered completion: %+v, %v", res, err)
			}
		})
	}
}

func TestCompleteLongSSE(t *testing.T) {
	// 单个 delta 很小，累计协议开销超过旧的 2 MiB 读取上限，usage 和结束标记都在其后。
	const count = 8000
	padding := strings.Repeat("p", 256)
	chat := `data: {"id":"` + padding + `","choices":[{"delta":{"content":"x"}}]}` + "\n\n"
	chatEnd := `data: {"choices":[],"usage":{"completion_tokens":8001}}` + "\n\ndata: [DONE]\n\n"
	responses := `data: {"type":"response.output_text.delta","item_id":"` + padding + `","delta":"x"}` + "\n\n"
	responsesEnd := `data: {"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":8001}}}`
	for _, tc := range []struct {
		name, protocol, contentType, delta, end string
	}{
		{"chat", storage.ProbeProtocolOpenAIChat, "text/event-stream", chat, chatEnd},
		{"responses", storage.ProbeProtocolOpenAIResponses, "text/event-stream", responses, responsesEnd},
		{"mislabelled", storage.ProbeProtocolOpenAIChat, "application/json", chat, chatEnd},
		{"comment first", storage.ProbeProtocolOpenAIResponses, "text/plain", ": ping\n" + responses, responsesEnd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, strings.Repeat(tc.delta, count), tc.end)
			}))
			defer srv.Close()
			resp, err := New().Complete(context.Background(), Request{BaseURL: srv.URL, Protocol: tc.protocol, Model: "test"})
			if err != nil || !resp.Complete || resp.ErrorClass != ErrorClassOK || resp.Content != strings.Repeat("x", count) ||
				!resp.UsageReported || resp.OutputTokens != 8001 {
				t.Fatalf("got %d bytes, complete=%t tokens=%d class=%s message=%q err=%v",
					len(resp.Content), resp.Complete, resp.OutputTokens, resp.ErrorClass, resp.ErrorMessage, err)
			}
		})
	}
}

func TestResponsesLargeTerminalEvent(t *testing.T) {
	stream := `data: {"type":"response.completed","response":{"status":"completed","output_text":"ok","output":[{"type":"reasoning","encrypted_content":"` +
		strings.Repeat("x", 3<<20) + `"}],"usage":{"output_tokens":99}}}` + "\r\n\r\n"
	resp, err := readSSEStream(strings.NewReader(stream), storage.ProbeProtocolOpenAIResponses, time.Now(), false)
	if err != nil || !resp.Complete || resp.Content != "ok" || resp.Reasoning != "" || resp.OutputTokens != 99 {
		t.Fatalf("large terminal event: %+v err=%v", resp, err)
	}
}

func TestCompleteLocalReadLimits(t *testing.T) {
	const jsonBody = " \r\n" + `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`
	exactJSON := jsonBody + strings.Repeat(" ", maxJSONBytes-len(jsonBody))
	half := strings.Repeat("a", MaxCaptureBytes/2)
	exactText := `data: {"choices":[{"delta":{"content":"` + half + `","reasoning_content":"` + half + `"}}]}` + "\n\n"
	const done = "data: [DONE]\n\n"
	for _, tc := range []struct {
		name, protocol, contentType, body string
		wantErr                           error
	}{
		{"exact JSON", "openai_chat", "application/json", exactJSON, nil},
		{"oversized JSON", "openai_chat", "application/json", exactJSON + " ", errJSONLimit},
		{"exact capture", "openai_chat", "text/event-stream", exactText + done, nil},
		{"combined capture", "openai_chat", "text/event-stream",
			exactText + `data: {"choices":[{"delta":{"reasoning":"x"}}]}` + "\n\n" + done, errCaptureLimit},
		{"terminal snapshot", "openai_responses", "text/event-stream",
			`data: {"type":"response.completed","response":{"output_text":"` + half + half + `x"}}`, errCaptureLimit},
		{"thinking", "anthropic", "text/event-stream",
			`data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"` + half + half + `x"}}` + "\n\n", errCaptureLimit},
		{"single line", "openai_chat", "text/event-stream", "data: " + strings.Repeat("a", maxSSEEventBytes) + "\n\n" + done, errSSELimit},
		{"multiline event", "openai_chat", "text/plain", strings.Repeat("data: "+half+"\n", maxSSEEventBytes/len(half)) + "\n" + done, errSSELimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			resp, err := New().Complete(context.Background(), Request{BaseURL: srv.URL, Model: "test", Protocol: tc.protocol})
			if !errors.Is(err, tc.wantErr) || resp.HTTPStatus != http.StatusOK || len(resp.Content)+len(resp.Reasoning) > MaxCaptureBytes {
				t.Fatalf("status=%d captured=%d err=%v want=%v", resp.HTTPStatus, len(resp.Content)+len(resp.Reasoning), err, tc.wantErr)
			}
			if tc.wantErr == nil {
				if !resp.Complete || resp.ErrorClass != ErrorClassOK || resp.Content == "" {
					t.Fatalf("exact limit failed: %s %s", resp.ErrorClass, resp.ErrorMessage)
				}
			} else if resp.Complete || resp.ErrorClass != ErrorClassLocalLimit || resp.ErrorMessage != tc.wantErr.Error() {
				t.Fatalf("complete=%t class=%s message=%q", resp.Complete, resp.ErrorClass, resp.ErrorMessage)
			}
		})
	}
}

func TestOpenAIResponsesStreamNoDuplicateOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["input"] == nil {
			t.Errorf("expected input field in responses body")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		events := []string{
			"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\",\"status\":\"in_progress\"}}",
			"event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"thinking...\"}",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"2\"}",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"1\"}",
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"21\"}]}],\"usage\":{\"input_tokens\":18,\"output_tokens\":25}}}",
		}
		for _, e := range events {
			_, _ = fmt.Fprintf(w, "%s\n\n", e)
			flusher.Flush()
		}
	}))
	defer srv.Close()

	resp, err := New().Complete(context.Background(), Request{
		BaseURL:         srv.URL,
		APIKey:          "sk-test",
		Protocol:        storage.ProbeProtocolOpenAIResponses,
		Model:           "gpt-6.2-sol",
		Prompt:          "answer 21",
		ReasoningEffort: "medium",
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Responses Complete failed: %v", err)
	}
	if !resp.Complete {
		t.Fatalf("expected Complete=true, got false")
	}
	// 严禁把 delta("21") 和 completed 里的 output("21") 重复拼成 "2121"。
	if resp.Content != "21" {
		t.Fatalf("expected exact content '21', got %q", resp.Content)
	}
	if resp.InputTokens != 18 || resp.OutputTokens != 25 {
		t.Fatalf("expected tokens 18/25, got %d/%d", resp.InputTokens, resp.OutputTokens)
	}
}

func TestAnthropicStreamTextAndThinkingSeparation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "sk-ant" {
			t.Errorf("expected x-api-key header, got %q", r.Header.Get("x-api-key"))
		}
		if r.Header.Get("anthropic-version") == "" {
			t.Errorf("expected anthropic-version header")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		events := []string{
			`event: message_start` + "\n" + `data: {"type":"message_start","message":{"usage":{"input_tokens":30,"output_tokens":1}}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hidden 42"}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"OK"}}`,
			`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":12}}`,
			`event: message_stop` + "\n" + `data: {"type":"message_stop"}`,
		}
		for _, e := range events {
			_, _ = fmt.Fprintf(w, "%s\n\n", e)
			flusher.Flush()
		}
	}))
	defer srv.Close()

	resp, err := New().Complete(context.Background(), Request{
		BaseURL:   srv.URL,
		APIKey:    "sk-ant",
		Protocol:  storage.ProbeProtocolAnthropic,
		AuthStyle: storage.GatewayProviderAuthXAPIKey,
		Model:     "claude-opus-5-5",
		Prompt:    "say OK",
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Anthropic Complete failed: %v", err)
	}
	if !resp.Complete || resp.Content != "OK" {
		t.Fatalf("expected Complete=true content='OK', got complete=%v content=%q", resp.Complete, resp.Content)
	}
	if resp.InputTokens != 30 || resp.OutputTokens != 12 {
		t.Fatalf("expected tokens 30/12, got %d/%d", resp.InputTokens, resp.OutputTokens)
	}
}

func TestAnthropicReasoningEffortMapping(t *testing.T) {
	t.Run("adaptive_claude_4_6_and_5_x", func(t *testing.T) {
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"21"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`))
		}))
		defer srv.Close()

		_, err := New().Complete(context.Background(), Request{
			BaseURL:         srv.URL,
			APIKey:          "sk-ant",
			Protocol:        storage.ProbeProtocolAnthropic,
			Model:           "claude-opus-4-6",
			Prompt:          "answer 21",
			ReasoningEffort: "high",
			MaxTokens:       4096,
			Timeout:         5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Complete failed: %v", err)
		}
		thinking, _ := gotBody["thinking"].(map[string]any)
		outCfg, _ := gotBody["output_config"].(map[string]any)
		if thinking["type"] != "adaptive" {
			t.Fatalf("expected thinking.type=adaptive, got %#v", gotBody["thinking"])
		}
		if outCfg["effort"] != "high" {
			t.Fatalf("expected output_config.effort=high, got %#v", gotBody["output_config"])
		}
	})

	t.Run("manual_budget_claude_4_5_raises_max_tokens", func(t *testing.T) {
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"21"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`))
		}))
		defer srv.Close()

		temp := 0.5
		_, err := New().Complete(context.Background(), Request{
			BaseURL:         srv.URL,
			APIKey:          "sk-ant",
			Protocol:        storage.ProbeProtocolAnthropic,
			Model:           "claude-sonnet-4-5-20250929",
			Prompt:          "answer 21",
			ReasoningEffort: "high",
			MaxTokens:       4096,
			Temperature:     &temp,
			Timeout:         5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Complete failed: %v", err)
		}
		thinking, _ := gotBody["thinking"].(map[string]any)
		if thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(8192) {
			t.Fatalf("expected manual thinking enabled with budget_tokens=8192, got %#v", gotBody["thinking"])
		}
		if gotBody["max_tokens"] != float64(9216) {
			t.Fatalf("expected max_tokens auto-raised to 9216 (> 8192), got %#v", gotBody["max_tokens"])
		}
		if _, hasTemp := gotBody["temperature"]; hasTemp {
			t.Fatalf("expected temperature omitted when thinking enabled, got %#v", gotBody["temperature"])
		}
	})

	t.Run("explicit_output_limit_is_preserved", func(t *testing.T) {
		req := Request{
			Model: "claude-sonnet-4-5-20250929", ReasoningEffort: "high",
			MaxTokens: 4096, ExplicitMaxTokens: true,
		}
		_, raw, err := buildRequestBody(storage.ProbeProtocolAnthropic, req)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			MaxTokens int `json:"max_tokens"`
			Thinking  struct {
				Budget int `json:"budget_tokens"`
			} `json:"thinking"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if body.MaxTokens != req.MaxTokens || body.Thinking.Budget != 3072 {
			t.Fatalf("unexpected output and thinking limits: %+v", body)
		}
		req.MaxTokens = 1024
		if _, _, err := buildRequestBody(storage.ProbeProtocolAnthropic, req); err == nil {
			t.Fatal("expected an error when the configured output limit cannot fit manual thinking")
		}
	})

	t.Run("none_disables_thinking_and_omit_skips", func(t *testing.T) {
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			bodies = append(bodies, b)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
		}))
		defer srv.Close()

		for _, effort := range []string{"none", "omit"} {
			if _, err := New().Complete(context.Background(), Request{
				BaseURL:         srv.URL,
				APIKey:          "sk-ant",
				Protocol:        storage.ProbeProtocolAnthropic,
				Model:           "claude-opus-4-6",
				Prompt:          "hi",
				ReasoningEffort: effort,
				Timeout:         5 * time.Second,
			}); err != nil {
				t.Fatalf("Complete(%s) failed: %v", effort, err)
			}
		}
		thinkingNone, _ := bodies[0]["thinking"].(map[string]any)
		if thinkingNone["type"] != "disabled" {
			t.Fatalf("expected thinking.type=disabled for effort=none, got %#v", bodies[0]["thinking"])
		}
		if _, exists := bodies[1]["thinking"]; exists {
			t.Fatalf("expected no thinking field for effort=omit, got %#v", bodies[1]["thinking"])
		}
	})
}

func TestStreamTruncationAndHTTPErrorClassification(t *testing.T) {
	t.Run("truncated stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			// 缺失 [DONE] 且 finish_reason 为空。
			_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n\n"))
		}))
		defer srv.Close()
		resp, err := New().Complete(context.Background(), Request{
			BaseURL:  srv.URL,
			APIKey:   "sk-test",
			Protocol: storage.ProbeProtocolOpenAIChat,
			Model:    "gpt-6.2-sol",
			Prompt:   "hi",
			Timeout:  5 * time.Second,
		})
		if err != nil {
			t.Fatalf("unexpected transport err: %v", err)
		}
		if resp.Complete {
			t.Fatal("expected Complete=false for truncated SSE stream")
		}
		if resp.ErrorClass != ErrorClassTruncated {
			t.Fatalf("expected ErrorClass=%s, got %s", ErrorClassTruncated, resp.ErrorClass)
		}
	})

	cases := []struct {
		status int
		want   string
	}{
		{401, ErrorClassAuth},
		{403, ErrorClassAuth},
		{429, ErrorClassRateLimit},
		{400, ErrorClassConfig},
		{404, ErrorClassConfig},
		{502, ErrorClassUpstream},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("http_%d", tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-ID", "req_echo")
				w.WriteHeader(tc.status)
				if tc.status == 502 {
					_, _ = w.Write([]byte(`{"title":"Error 502: Bad gateway","detail":"origin overloaded"}`))
					return
				}
				_, _ = w.Write([]byte(`{"error":{"message":"upstream error req_echo sk-test"}}`))
			}))
			defer srv.Close()

			resp, err := New().Complete(context.Background(), Request{
				BaseURL:  srv.URL,
				APIKey:   "sk-test",
				Protocol: storage.ProbeProtocolOpenAIChat,
				Model:    "gpt-6.2-sol",
				Prompt:   "hi",
				Timeout:  5 * time.Second,
			})
			if err == nil {
				t.Fatalf("expected error for HTTP %d", tc.status)
			}
			if resp == nil || resp.HeadersMS < 1 || resp.RequestIDShape != "req_ts" || strings.Contains(resp.ErrorMessage, "req_echo") || strings.Contains(err.Error(), "sk-test") {
				t.Fatal("unsafe or missing HTTP failure diagnostics")
			}
			if resp.HTTPStatus != tc.status || resp.ErrorClass != tc.want {
				t.Fatalf("unexpected error classification: resp=%+v want=%s", resp, tc.want)
			}
		})
	}
}

func TestListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6.2-sol"},{"id":"gpt-6.2-astra"}]}`))
	}))
	defer srv.Close()

	models, err := New().ListModels(context.Background(), Endpoint{
		BaseURL: srv.URL,
		APIKey:  "sk-test",
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	if len(models) != 2 || models[0] != "gpt-6.2-sol" {
		t.Fatalf("unexpected models: %+v", models)
	}
}

func TestRetryAfterHeaderParsing(t *testing.T) {
	t.Run("integer_seconds", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded"}}`))
		}))
		defer srv.Close()

		resp, err := New().Complete(context.Background(), Request{
			BaseURL:  srv.URL,
			APIKey:   "sk-test",
			Protocol: storage.ProbeProtocolOpenAIChat,
			Model:    "gpt-6.2-sol",
			Prompt:   "hi",
			Timeout:  5 * time.Second,
		})
		if err == nil {
			t.Fatal("expected error for HTTP 429")
		}
		if resp == nil || resp.ErrorClass != ErrorClassRateLimit || resp.RetryAfterSec != 45 {
			t.Fatalf("expected rate_limit with RetryAfterSec=45, got %+v", resp)
		}
	})

	t.Run("http_date_and_cap", func(t *testing.T) {
		future := time.Now().UTC().Add(120 * time.Second).Format(http.TimeFormat)
		srvDate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", future)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
		}))
		defer srvDate.Close()

		resp, _ := New().Complete(context.Background(), Request{
			BaseURL:  srvDate.URL,
			APIKey:   "sk-test",
			Protocol: storage.ProbeProtocolOpenAIChat,
			Model:    "gpt-6.2-sol",
			Prompt:   "hi",
			Timeout:  5 * time.Second,
		})
		if resp == nil || resp.RetryAfterSec < 110 || resp.RetryAfterSec > 125 {
			t.Fatalf("expected HTTP-date RetryAfterSec in [110,125], got %+v", resp)
		}

		srvCap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "999999")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"way too long"}}`))
		}))
		defer srvCap.Close()

		respCap, _ := New().Complete(context.Background(), Request{
			BaseURL:  srvCap.URL,
			APIKey:   "sk-test",
			Protocol: storage.ProbeProtocolOpenAIChat,
			Model:    "gpt-6.2-sol",
			Prompt:   "hi",
			Timeout:  5 * time.Second,
		})
		if respCap == nil || respCap.RetryAfterSec != 86400 {
			t.Fatalf("expected capped RetryAfterSec=86400, got %+v", respCap)
		}
	})
}

// TestLiveEndpoint 仅在显式提供环境变量时运行，避免离线 CI 失败及密钥硬编码。
func TestLiveEndpoint(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("LIVE_TEST_BASE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("LIVE_TEST_API_KEY"))
	model := strings.TrimSpace(os.Getenv("LIVE_TEST_MODEL"))
	if baseURL == "" || apiKey == "" || model == "" {
		t.Skip("LIVE_TEST_BASE_URL / LIVE_TEST_API_KEY / LIVE_TEST_MODEL not set")
	}

	c := New()
	models, err := c.ListModels(context.Background(), Endpoint{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Timeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("live ListModels failed: %v", err)
	}
	t.Logf("live models count=%d sample=%v", len(models), models)

	for _, proto := range []string{storage.ProbeProtocolOpenAIChat, storage.ProbeProtocolOpenAIResponses} {
		resp, err := c.Complete(context.Background(), Request{
			BaseURL:   baseURL,
			APIKey:    apiKey,
			Protocol:  proto,
			Model:     model,
			Prompt:    "Reply with exactly: OK",
			MaxTokens: 32,
			Timeout:   30 * time.Second,
		})
		if err != nil {
			t.Fatalf("live Complete (%s) failed: %v (resp=%+v)", proto, err, resp)
		}
		if !resp.Complete || strings.TrimSpace(resp.Content) == "" {
			t.Fatalf("live Complete (%s) incomplete: %+v", proto, resp)
		}
		t.Logf("live [%s] content=%q ttft=%dms latency=%dms out_tokens=%d tps=%.1f",
			proto, resp.Content, resp.FirstTokenMS, resp.LatencyMS, resp.OutputTokens, resp.TPS)
	}
}

func TestCompleteSendsFullOutputBudgetInEachProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, field, stream string
		complete                      bool
	}{
		{"chat", storage.ProbeProtocolOpenAIChat, "max_tokens",
			`data: {"choices":[{"delta":{"content":"21"}}]}

data: [DONE]

`, true},
		{"responses", storage.ProbeProtocolOpenAIResponses, "max_output_tokens",
			`event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"21"}

event: response.completed
data: {"type":"response.completed","response":{"status":"completed"}}

`, true},
		{"responses-budget-exhausted", storage.ProbeProtocolOpenAIResponses, "max_output_tokens",
			`event: response.reasoning_text.delta
data: {"type":"response.reasoning_text.delta","delta":"thinking"}

event: response.incomplete
data: {"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}

`, false},
		{"anthropic", storage.ProbeProtocolAnthropic, "max_tokens",
			`event: content_block_delta
data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"21"}}

event: message_stop
data: {"type":"message_stop"}

`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				} else if got := string(payload[tc.field]); got != "65536" {
					t.Errorf("%s=%s, want 65536", tc.field, got)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, tc.stream)
			}))
			defer srv.Close()

			resp, err := New().Complete(context.Background(), Request{
				BaseURL: srv.URL, Model: "model", Protocol: tc.protocol, Prompt: "test", MaxTokens: 65536,
			})
			if err != nil || resp == nil || resp.Complete != tc.complete {
				t.Fatalf("complete=%t, resp=%+v err=%v", tc.complete, resp, err)
			}
			if tc.complete && resp.Content != "21" {
				t.Fatalf("complete stream content=%q", resp.Content)
			}
			if !tc.complete && (resp.Content != "" || resp.ErrorClass != ErrorClassTruncated) {
				t.Fatalf("incomplete output budget was misclassified: %+v", resp)
			}
		})
	}
}

func TestCompleteHonorsTimeoutAndParentCancellationDuringStreamRead(t *testing.T) {
	for _, cancelParent := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel-parent=%v", cancelParent), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			flushed := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"21\"}}]}\n\n")
				w.(http.Flusher).Flush()
				close(flushed)
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
			}))
			defer srv.Close()
			if cancelParent {
				go func() {
					select {
					case <-flushed:
						cancel()
					case <-ctx.Done():
					}
				}()
			}

			timeout := 350 * time.Millisecond
			if cancelParent {
				timeout = 3 * time.Second
			}
			resp, err := New().Complete(ctx, Request{
				BaseURL: srv.URL, Protocol: storage.ProbeProtocolOpenAIChat, Model: "model", Prompt: "test", Timeout: timeout,
			})
			if resp == nil || resp.Complete || err == nil {
				t.Fatalf("partially read stream should fail: resp=%+v err=%v", resp, err)
			}
			if cancelParent {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected parent cancellation, got %v", err)
				}
			} else if resp.ErrorClass != ErrorClassTimeout || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected request timeout, got %+v err=%v", resp, err)
			}
		})
	}
}

func TestCompleteAcceptEncoding(t *testing.T) {
	for _, tc := range []struct {
		extra map[string]string
		want  string
	}{
		{nil, "identity"},
		{map[string]string{"accept-encoding": "gzip"}, "gzip"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Accept-Encoding"); got != tc.want {
					t.Errorf("Accept-Encoding = %q, want %q", got, tc.want)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			if _, err := New().Complete(context.Background(), Request{BaseURL: srv.URL, Model: "test", ExtraHeaders: tc.extra}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStreamBufferedWithDelayedTerminalEvents(t *testing.T) {
	const delta = `data: {"type":"response.output_text.delta","delta":"abc"}` + "\n\n"
	const tail = `data: {"type":"response.completed","response":{"status":"completed"}}` + "\n\ndata: [DONE]\n\n"
	body, writer := io.Pipe()
	go func() {
		defer writer.Close()
		io.WriteString(writer, delta+delta)
		time.Sleep(500 * time.Millisecond)
		io.WriteString(writer, tail)
	}()
	res, err := readSSEStream(body, storage.ProbeProtocolOpenAIResponses, time.Now(), false)
	if err != nil || !res.Complete || res.Content != "abcabc" || res.VisibleChunkCount != 1 || !res.StreamBuffered {
		t.Fatalf("delayed terminal events: %+v err=%v", res, err)
	}
}

func TestVisibleStreamThroughput(t *testing.T) {
	const delta = `data: {"choices":[{"delta":{"content":"abcd"}}]}` + "\n\n"
	for _, reasoning := range []int{0, 80} {
		end := fmt.Sprintf(`data: {"choices":[{"finish_reason":"stop"}],"usage":{"completion_tokens":%d,"completion_tokens_details":{"reasoning_tokens":%d}}}`, 20+reasoning, reasoning) + "\n\n"
		body, writer := io.Pipe()
		go func() {
			defer writer.Close()
			io.WriteString(writer, delta+delta)
			time.Sleep(125 * time.Millisecond)
			io.WriteString(writer, delta)
			time.Sleep(125 * time.Millisecond)
			io.WriteString(writer, delta+delta+end)
		}()
		res, err := readSSEStream(body, storage.ProbeProtocolOpenAIChat, time.Now(), false)
		if err != nil || !res.Complete || res.VisibleChunkCount != 3 || res.FirstVisibleBytes != 8 || res.MaxVisibleChunkBytes != 8 || res.FirstVisibleAt.IsZero() || res.LastVisibleAt.Before(res.FirstVisibleAt) || res.ReasoningTokens != reasoning {
			t.Fatalf("timeline %+v err=%v", res, err)
		}

		finalizeResponseMetrics(res)
		if res.GenerationMS < 200 || res.TPS != 12e6/float64(res.VisibleSpanUS) || res.VisibleBytes != 20 || res.MaxGapUS < 70000 || res.ITLP50MS < 70 || res.Sub5msBurstRatio != 0 || res.TPSInvalidReason != "" ||
			res.Peak200Ratio > 0.60 || res.DeliveryGroupCount != 3 || res.SteadySpanUS != res.VisibleSpanUS || res.SteadyActiveBuckets != 3 {
			t.Fatalf("visible TPS %+v", res)
		}
	}
}

func TestRejectUnreliableThroughput(t *testing.T) {
	for _, tc := range []struct {
		reason                            string
		spanMS, chunks, output, reasoning int
		buffered                          bool
	}{
		{"suspect_buffered", 9, 3, 27, 0, false},
		{"span_too_short", 119, 3, 27, 0, false},
		{"buffered", 150, 3, 27, 0, true},
		{"buffered", 0, 1, 27, 0, false},
		{"too_few_chunks", 50, 2, 27, 0, false},
		{"too_few_tokens", 200, 3, 87, 80, false},
		{"estimated_usage", 200, 3, 0, 0, false},
		{"hidden_reasoning_unsplit", 200, 3, 27, 27, false},
	} {
		res := responseFromReads(100, tc.output, uniformReads(tc.chunks, int64(tc.spanMS)*1000))
		res.ReasoningTokens = tc.reasoning
		res.StreamBuffered = tc.buffered
		finalizeResponseMetrics(res)
		if res.TPS != 0 || res.TPSInvalidReason != tc.reason {
			t.Errorf("want %s got %+v", tc.reason, res)
		}
	}
}

func TestShortUniformStream120TPS(t *testing.T) {
	res := replayReads(1200, 25, uniformReads(25, 200_000))
	if res.Peak200Ratio != 1 || res.StreamVerdict != "genuine_sse" || res.TPSQuality != "normal" || res.TPS != 120 || res.TPSInvalidReason != "" {
		t.Fatalf("short uniform stream: %+v", res)
	}
}

func TestVisibleCadence(t *testing.T) {
	delayed := []visibleRead{{0, 3}, {4_000, 3}, {8_000, 3}, {24_000, 3}, {28_000, 3}, {32_000, 3}, {36_000, 3}, {40_000, 4}}
	dominant := uniformReads(6, 60_000)
	dominant[2].visBytes = 20
	largeFirst := uniformReads(6, 200_000)
	largeFirst[0].visBytes = 3
	largeFirst[5].visBytes = 3
	for _, tc := range []struct {
		name            string
		tokens          int
		reads           []visibleRead
		ttft            int64
		wantRate        float64
		quality, reason string
	}{
		{"fast", 25, uniformReads(8, 48_000), 200, 22e6 / 48_000, "normal", ""},
		{"fractional ms", 25, uniformReads(8, 48_512), 200, 22e6 / 48_512, "normal", ""},
		{"short flush", 27, uniformReads(3, 9_000), 100, 0, "low", "suspect_buffered"},
		{"two reads", 25, []visibleRead{{0, 1}, {50_000, 24}}, 100, 0, "low", "too_few_chunks"},
		{"delayed burst", 25, delayed, 1200, 0, "low", "suspect_buffered"},
		{"dominant read", 25, dominant, 200, 0, "low", "span_too_short"},
		{"benchmark", 140, uniformReads(70, 345_000), 1200, 0, "low", "insufficient_steady_window"},
		{"insufficient after first", 10, largeFirst, 100, 0, "low", "too_few_tokens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := replayReads(tc.ttft, tc.tokens, tc.reads)
			if tc.name == "delayed burst" {
				if res.Sub5msBurstRatio != 6.0/7 || res.ITLP50MS != 4 || res.MaxGapUS != 16000 {
					t.Fatal(res)
				}
			}
			if res.VisibleSpanUS != tc.reads[len(tc.reads)-1].relUS || res.VisibleTokens != tc.tokens || res.TPS != tc.wantRate || res.TPSQuality != tc.quality || res.TPSInvalidReason != tc.reason {
				t.Fatalf("unexpected measurement: %+v", res)
			}
			if tc.wantRate > 0 && res.StreamVerdict != "genuine_sse" || tc.reason == "suspect_buffered" && res.StreamVerdict != tc.reason {
				t.Fatalf("verdict: %s", res.StreamVerdict)
			}
		})
	}
}

func TestDiagnosticShapesAndResponsesTier(t *testing.T) {
	for raw, want := range map[string]string{"": "", "12345678-abcd-ABCD-0000-123456789012": "uuid", "12345678-abcd-ABCD-0000-12345678901g": "other", strings.Repeat("A", 32): "hex32", "req_test": "req_ts"} {
		h := http.Header{}
		h.Set("X-OneAPI-Request-ID", raw)
		if got := requestIDShape(h); got != want {
			t.Fatalf("shape = %q, want %q", got, want)
		}
	}
	for _, event := range []string{"response.created", "response.completed"} {
		stream := fmt.Sprintf(`data: {"type":"%s","response":{"service_tier":"%s"}}`+"\n\n", event, strings.Repeat("层", 35))
		res, err := readSSEStream(strings.NewReader(stream), storage.ProbeProtocolOpenAIResponses, time.Now(), false)
		if err != nil || res.ServiceTier != strings.Repeat("层", 32) {
			t.Fatalf("%s: tier extraction failed: %v", event, err)
		}
	}
}
