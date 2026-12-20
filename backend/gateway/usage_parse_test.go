package gateway

import (
	"strings"
	"testing"

	"github.com/bejix/upstream-ops/backend/config"
)

func TestParseCacheWriteUsage(t *testing.T) {
	for _, tc := range []struct {
		name, body        string
		parse             func([]byte) UsageTokens
		total, five, hour int
	}{
		{"Anthropic nested TTL", `{"usage":{"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":11}}}`,
			ParseAnthropicUsage, 21, 10, 11},
		{"Anthropic flat zero wins independently", `{"usage":{"cache_creation_input_tokens":11,"cache_creation_5m_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":11}}}`,
			ParseAnthropicUsage, 11, 0, 11},
		{"Anthropic total and nested duplicate", `{"usage":{"cache_creation_input_tokens":21,"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":11}}}`,
			ParseAnthropicUsage, 21, 10, 11},
		{"new-api flat", `{"usage":{"prompt_tokens":20,"cached_creation_tokens":7}}`,
			ParseOpenAIUsage, 7, 0, 0},
		{"new-api detail", `{"usage":{"prompt_tokens":20,"prompt_tokens_details":{"cached_creation_tokens":7}}}`,
			ParseOpenAIUsage, 7, 0, 0},
		{"OpenAI nested write buckets", `{"response":{"usage":{"input_tokens":20,"input_tokens_details":{"cache_write_tokens":7,"cache_write_5m_tokens":3,"cache_write_1h_tokens":4}}}}`,
			ParseOpenAIUsage, 7, 3, 4},
		{"OpenAI flat write buckets", `{"usage":{"input_tokens":20,"cached_creation_tokens":7,"cache_write_5m_input_tokens":3,"cache_write_1h_input_tokens":4}}`,
			ParseOpenAIUsage, 7, 3, 4},
		{"OpenAI existing fields win", `{"usage":{"input_tokens":20,"cache_creation_input_tokens":7,"cached_creation_tokens":8,"cache_creation_5m_tokens":3,"cache_creation_1h_tokens":4}}`,
			ParseOpenAIUsage, 7, 3, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.parse([]byte(tc.body))
			if !got.CacheWriteFieldPresent || got.CacheCreationTokens != tc.total || got.CacheCreation5mTokens != tc.five || got.CacheCreation1hTokens != tc.hour {
				t.Fatalf("unexpected cache write usage: %+v", got)
			}
		})
	}
}

func TestAnthropicSSECumulativeCacheUsage(t *testing.T) {
	stream := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"cache_read_input_tokens\":1600,\"cache_creation_input_tokens\":200,\"cache_creation\":{\"ephemeral_5m_input_tokens\":100,\"ephemeral_1h_input_tokens\":100}}}}\n\n" +
		"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":6,\"cache_read_input_tokens\":0,\"cache_creation_input_tokens\":0}}\n\n"
	got := ParseAnthropicSSEUsage([]byte(stream))
	if got.InputTokens != 0 || got.OutputTokens != 6 || got.CacheReadTokens != 1600 ||
		got.CacheCreationTokens != 200 || got.CacheCreation5mTokens != 100 || got.CacheCreation1hTokens != 100 ||
		!got.CacheReadFieldPresent || !got.CacheWriteFieldPresent {
		t.Fatalf("unexpected streamed usage: %+v", got)
	}
}

func TestCacheUsageFieldPresence(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		parse       func([]byte) UsageTokens
		read, write bool
	}{
		{"Chat nested zero", `{"usage":{"prompt_tokens_details":{"cached_tokens":0}}}`, ParseOpenAIUsage, true, false},
		{"Responses nested zeros", `{"response":{"usage":{"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}}`, ParseOpenAIUsage, true, true},
		{"flat aliases", `{"cache_hit_tokens":"0","cached_creation_tokens":0}`, ParseOpenAIUsage, true, true},
		{"new-api nested zero", `{"usage":{"prompt_tokens_details":{"cache_creation_input_tokens":0}}}`, ParseOpenAIUsage, false, true},
		{"missing", `{"usage":{"input_tokens_details":{},"cache_creation":{}}}`, ParseOpenAIUsage, false, false},
		{"malformed", `{"usage":{"input_tokens_details":{"cached_tokens":null},"cached_tokens":-1,"cache_write_tokens":0.5}}`, ParseOpenAIUsage, false, false},
		{"Anthropic flat read and nested bucket", `{"usage":{"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0}}}`, ParseAnthropicUsage, true, true},
		{"Anthropic no lexical counter", `{"usage":{"input_tokens":1500,"cache_read_input_tokens":"unknown"}}`, ParseAnthropicUsage, false, false},
		{"OpenAI SSE early zero", "data: {\"usage\":{\"cached_tokens\":0,\"cache_write_tokens\":0}}\n\ndata: {\"usage\":{\"prompt_tokens\":1500}}\n\ndata: [DONE]\n\n", ParseOpenAISSEUsage, true, true},
		{"OpenAI SSE missing", "data: {\"usage\":{\"prompt_tokens_details\":{}}}\n\ndata: [DONE]\n\n", ParseOpenAISSEUsage, false, false},
		{"OpenAI SSE null followed by metadata", "data: {\"input_tokens\":1500,\"usage\":null,\"metadata\":{\"cached_tokens\":50}}\n\n", ParseOpenAISSEUsage, false, false},
		{"Anthropic SSE split zero", "data: {\"message\":{\"usage\":{\"cache_read_input_tokens\":0}}}\n\ndata: {\"usage\":{\"cache_creation_input_tokens\":0}}\n\n", ParseAnthropicSSEUsage, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.parse([]byte(tc.body))
			if got.CacheReadFieldPresent != tc.read || got.CacheWriteFieldPresent != tc.write || got.CacheReadTokens != 0 || got.CacheCreationTokens != 0 {
				t.Fatalf("unexpected presence or counts: %+v", got)
			}
		})
	}
}

func TestSSEUsageLargeCompletionAndOversizedEventRecovery(t *testing.T) {
	const limit = config.DefaultGatewayStreamMaxLineBytes
	start := "data: {\"usage\":{\"input_tokens\":1,\"cached_tokens\":9}}\n\n"
	prefix := `data: {"type":"response.completed","response":{"encrypted_content":"`
	suffix := `","usage":{"input_tokens":27,"output_tokens":24000,"output_tokens_details":{"reasoning_tokens":20000}}}}`
	completed := prefix + strings.Repeat("x", limit-len(prefix)-len(suffix)) + suffix
	got := ParseOpenAISSEUsage([]byte(start + completed + "\r\n\r\n"))
	if got.InputTokens != 27 || got.OutputTokens != 24000 || got.ReasoningTokens != 20000 || got.CacheReadTokens != 9 {
		t.Fatalf("large response.completed usage=%+v", got)
	}

	// 超限事件中的其他 data 也要丢弃，随后仍能合并多行 JSON，兼容末尾无空行。
	tail := "data: {\"usage\":{\r\ndata: \"input_tokens\":12,\"output_tokens\":34}}"
	stream := []byte(start + completed + "x\ndata: {\"usage\":{\"cached_tokens\":100}}\n\n" + tail)
	for _, parse := range []func([]byte) UsageTokens{ParseOpenAISSEUsage, ParseAnthropicSSEUsage} {
		got = parse(stream)
		if got.InputTokens != 12 || got.OutputTokens != 34 || got.CacheReadTokens != 9 {
			t.Fatalf("missing usage after oversized event: %+v", got)
		}
	}
}
