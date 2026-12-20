package llmclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

func TestPromptCacheUsageAcrossProtocols(t *testing.T) {
	chatSSE := "data: " + `{"choices":[{"delta":{"content":"OK"},"finish_reason":"stop"}],"usage":null}` + "\n\n" +
		"data: " + `{"choices":[],"usage":{"prompt_tokens":1550,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":1300,"cached_creation_tokens":200},"completion_tokens_details":{"reasoning_tokens":2}}}` + "\n\n" +
		"data: [DONE]\n\n"
	responsesSSE := "data: " + `{"type":"response.output_text.delta","delta":"OK"}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1550,"output_tokens":5,"input_tokens_details":{"cached_tokens":1300,"cache_write_tokens":200,"cache_write_5m_tokens":150,"cache_write_1h_tokens":50},"output_tokens_details":{"reasoning_tokens":2}}}}` + "\n\n"
	anthropicSSE := "data: " + `{"type":"message_start","message":{"usage":{"cache_read_input_tokens":1300,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":150,"ephemeral_1h_input_tokens":50}}}}` + "\n\n" +
		"data: " + `{"type":"content_block_delta","delta":{"type":"text_delta","text":"OK"}}` + "\n\n" +
		"data: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":0,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}` + "\n\n" +
		"data: " + `{"type":"message_stop"}` + "\n\n"
	for _, tc := range []struct {
		name, proto, contentType, body string
		input, five, hour, reasoning   int
	}{
		{"chat SSE", storage.ProbeProtocolOpenAIChat, "text/event-stream", chatSSE, 1550, 0, 0, 2},
		{"responses SSE", storage.ProbeProtocolOpenAIResponses, "text/event-stream", responsesSSE, 1550, 150, 50, 2},
		{"anthropic SSE", storage.ProbeProtocolAnthropic, "text/event-stream", anthropicSSE, 0, 150, 50, 0},
		{"buffered SSE", storage.ProbeProtocolAnthropic, "text/plain", anthropicSSE, 0, 150, 50, 0},
		{"chat JSON", storage.ProbeProtocolOpenAIChat, "application/json",
			`{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1550,"completion_tokens":5,"cached_tokens":1300,"cached_creation_tokens":200}}`, 1550, 0, 0, 0},
		{"responses JSON", storage.ProbeProtocolOpenAIResponses, "application/json",
			`{"status":"completed","output_text":"OK","usage":{"input_tokens":1550,"output_tokens":5,"input_tokens_details":{"cached_tokens":1300,"cache_write_tokens":200},"output_tokens_details":{"reasoning_tokens":2}}}`, 1550, 0, 0, 2},
		{"anthropic JSON", storage.ProbeProtocolAnthropic, "application/json",
			`{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"cache_read_input_tokens":1300,"output_tokens":5,"cache_creation":{"ephemeral_5m_input_tokens":150,"ephemeral_1h_input_tokens":50}}}`, 0, 150, 50, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			res, err := New().Complete(context.Background(), Request{BaseURL: srv.URL, Protocol: tc.proto, Model: "example"})
			if err != nil || !res.Complete || res.Content != "OK" || !res.UsageReported || res.OutputTokens != 5 ||
				!res.CacheReadFieldPresent || !res.CacheWriteFieldPresent ||
				res.InputTokens != tc.input || res.CacheReadTokens != 1300 || res.CacheCreationTokens != 200 ||
				res.CacheCreation5mTokens != tc.five || res.CacheCreation1hTokens != tc.hour || res.ReasoningTokens != tc.reasoning {
				t.Fatalf("unexpected response: %+v, error %v", res, err)
			}
			if !res.StreamBuffered {
				t.Errorf("single-write response was treated as live: %+v", res)
			}
			if tc.contentType != "text/event-stream" && res.FirstTokenMS != 0 {
				t.Errorf("unexpected TTFT from buffered response: %+v", res)
			}
		})
	}
}

func TestPromptCacheUsagePresence(t *testing.T) {
	for _, tc := range []struct {
		name, proto, body     string
		reported, read, write bool
	}{
		{"Chat null", storage.ProbeProtocolOpenAIChat, `{"choices":[{"message":{"content":"OK"}}],"usage":null}`, false, false, false},
		{"Chat zero", storage.ProbeProtocolOpenAIChat, `{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens_details":{"cached_tokens":0}}}`, true, true, false},
		{"Responses empty", storage.ProbeProtocolOpenAIResponses, `{"output_text":"OK","usage":{}}`, true, false, false},
		{"Responses flat zero", storage.ProbeProtocolOpenAIResponses, `{"output_text":"OK","usage":{"cache_write_tokens":0}}`, true, false, true},
		{"Anthropic cache zero", storage.ProbeProtocolAnthropic, `{"content":[{"type":"text","text":"OK"}],"cache_read_input_tokens":0,"cache_creation_input_tokens":0}`, true, true, true},
		{"Anthropic absent", storage.ProbeProtocolAnthropic, `{"content":[{"type":"text","text":"OK"}]}`, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := parseNonStreamJSON([]byte(tc.body), tc.proto, time.Now())
			if !res.Complete || res.UsageReported != tc.reported || res.CacheReadFieldPresent != tc.read ||
				res.CacheWriteFieldPresent != tc.write || res.CacheReadTokens != 0 || res.CacheCreationTokens != 0 {
				t.Fatalf("unexpected response: %+v", res)
			}
		})
	}
}

func TestPromptCacheStreamedZeroFieldPresence(t *testing.T) {
	for _, tc := range []struct {
		proto, start, end string
		write             bool
	}{
		{storage.ProbeProtocolOpenAIChat,
			`{"choices":[{"finish_reason":"stop"}],"usage":{"prompt_tokens_details":{"cached_tokens":0}}}`,
			`{"choices":[],"usage":{"prompt_tokens":1500}}`, false},
		{storage.ProbeProtocolOpenAIResponses,
			`{"type":"response.in_progress","response":{"usage":{"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}}`,
			`{"type":"response.completed","response":{"usage":{"input_tokens":1500}}}`, true},
		{storage.ProbeProtocolAnthropic,
			`{"type":"message_start","message":{"usage":{"input_tokens":1500,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
			`{"type":"message_stop"}`, true},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			stream := "data: " + tc.start + "\n\ndata: " + tc.end + "\n\n"
			res, err := readSSEStream(strings.NewReader(stream), tc.proto, time.Now(), true)
			if err != nil || !res.Complete || !res.UsageReported || !res.CacheReadFieldPresent || res.CacheWriteFieldPresent != tc.write ||
				res.CacheReadTokens != 0 || res.CacheCreationTokens != 0 {
				t.Fatalf("streamed zero field lost: %+v, error %v", res, err)
			}
		})
	}
}

func TestScopedClientReusesTLSConnection(t *testing.T) {
	addresses := make(chan string, 3)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addresses <- r.RemoteAddr
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"O\"}}]}\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"K\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	client := &Client{baseTransport: srv.Client().Transport.(*http.Transport)}
	session, err := client.NewScopedSession("")
	if err != nil {
		t.Fatal(err)
	}
	req := Request{BaseURL: srv.URL, Model: "example", Timeout: time.Second}
	for range 2 {
		res, err := session.Complete(context.Background(), req)
		if err != nil || !res.Complete || res.StreamBuffered || res.FirstVisibleTextMS == 0 {
			t.Fatalf("unexpected live stream: %+v, %v", res, err)
		}
	}
	first, second := <-addresses, <-addresses
	if first != second {
		t.Fatalf("rounds used different TLS connections: %q, %q", first, second)
	}
	session.CloseIdleConnections()
	if _, err := session.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	session.CloseIdleConnections()
	if third := <-addresses; third == first {
		t.Fatalf("scope kept an idle connection after closing: %q", third)
	}
}
