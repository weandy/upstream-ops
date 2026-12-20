package gateway

import "testing"

func TestUsageBucketsForProtocol(t *testing.T) {
	in := UsageTokens{
		InputTokens:         1000,
		OutputTokens:        200,
		CacheReadTokens:     600,
		CacheCreationTokens: 150,
	}

	// OpenAI: prompt_tokens 含缓存读/写明细，拆互斥桶时需扣减。
	oai := UsageBucketsForProtocol(in, string(protocolOpenAI))
	if oai.InputTokens != 250 || oai.CacheReadTokens != 600 || oai.CacheCreationTokens != 150 {
		t.Fatalf("OpenAI buckets = %+v, want input=250 cacheRead=600 cacheCreate=150", oai)
	}

	// Anthropic: input_tokens 本身独立于缓存读写，不可重复扣减。
	anth := UsageBucketsForProtocol(in, string(protocolAnthropic))
	if anth.InputTokens != 1000 || anth.CacheReadTokens != 600 || anth.CacheCreationTokens != 150 {
		t.Fatalf("Anthropic buckets = %+v, want input=1000 cacheRead=600 cacheCreate=150", anth)
	}
}
