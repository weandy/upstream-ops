package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

const promptCacheFastParams = `{"warm_rounds":1,"round_interval_ms":500}`

type promptCacheTestClient struct {
	complete func(context.Context, llmclient.Request) (*llmclient.Response, error)
}

func (c promptCacheTestClient) Complete(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
	return c.complete(ctx, req)
}

func (promptCacheTestClient) ListModels(context.Context, llmclient.Endpoint) ([]string, error) {
	return nil, nil
}

func cacheReply(echo string, input, read, write int) *llmclient.Response {
	return &llmclient.Response{
		Content: echo, Complete: true, HTTPStatus: 200, FirstTokenMS: 200, UsageReported: true,
		InputTokens: input, OutputTokens: 4, CacheReadTokens: read, CacheCreationTokens: write,
		CacheReadFieldPresent: true, CacheWriteFieldPresent: write > 0,
	}
}

func decodePromptCacheDetail(t *testing.T, res *DetectorRunResult) PromptCacheRunDetail {
	t.Helper()
	var detail PromptCacheRunDetail
	if err := json.Unmarshal([]byte(res.DetailJSON), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	return detail
}

func TestPromptCacheParametersAndThresholds(t *testing.T) {
	p, err := parsePromptCacheParams("")
	if err != nil || p != (promptCacheParams{WarmRounds: 3, ControlRound: "auto", PrefixTokensMode: "auto",
		SessionMode: "sticky", RoundIntervalMS: 1500, MaxTokens: 512}) {
		t.Fatalf("defaults: %+v, %v", p, err)
	}
	for _, invalid := range []string{
		`{"warm_rounds":0}`, `{"warm_rounds":5}`, `{"control_round":"sometimes"}`, `{"prefix_tokens_mode":"6500"}`,
		`{"prefix_tokens_mode":1500}`, `{"session_mode":"other"}`, `{"round_interval_ms":499}`, `{"round_interval_ms":10001}`,
		`{"max_tokens":15}`, `{"max_tokens":-1}`, `{"max_tokens":1025}`, `{"max_tokens":16.5}`, `{"expect_cache":"true"}`,
	} {
		if err := (PromptCacheDetector{}).ValidateParams(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
	for _, valid := range []string{
		`{"warm_rounds":1,"control_round":"off","prefix_tokens_mode":"1500","session_mode":"bare","round_interval_ms":500,"max_tokens":0}`,
		`{"warm_rounds":4,"control_round":"always","prefix_tokens_mode":"4800","round_interval_ms":10000,"max_tokens":1024,"expect_cache":true}`,
		`{"max_tokens":16}`,
	} {
		if err := (PromptCacheDetector{}).ValidateParams(valid); err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct {
		mode, protocol, model string
		threshold             int
		corpus                string
	}{
		{"auto", storage.ProbeProtocolOpenAIResponses, "gpt-6.2-sol", 1024, promptCacheLongCorpus},
		{"1500", storage.ProbeProtocolOpenAIResponses, "gpt-6.2-sol", 1024, promptCacheBaseCorpus},
		{"2600", storage.ProbeProtocolOpenAIResponses, "gpt-6.2-sol", 1024, promptCacheMediumCorpus},
		{"4800", storage.ProbeProtocolOpenAIResponses, "gpt-6.2-sol", 1024, promptCacheLongCorpus},
		{"auto", storage.ProbeProtocolOpenAIChat, "gpt-4o", 1024, promptCacheBaseCorpus},
		{"auto", storage.ProbeProtocolAnthropic, "claude-sonnet-4", 1024, promptCacheBaseCorpus},
		{"auto", storage.ProbeProtocolAnthropic, "claude-opus-4-5-20251101", 2048, promptCacheMediumCorpus},
		{"auto", storage.ProbeProtocolAnthropic, "claude-haiku-4.5", 4096, promptCacheLongCorpus},
		{"auto", storage.ProbeProtocolAnthropic, "CLAUDE-OPUS-4-6", 4096, promptCacheLongCorpus},
		{"auto", storage.ProbeProtocolAnthropic, "claude-opus-4.7", 4096, promptCacheLongCorpus},
		{"1500", storage.ProbeProtocolAnthropic, "claude-opus-4-7", 4096, promptCacheBaseCorpus},
		{"2600", storage.ProbeProtocolAnthropic, "claude-opus-4-7", 4096, promptCacheMediumCorpus},
		{"4800", storage.ProbeProtocolOpenAIChat, "gpt-4o", 1024, promptCacheLongCorpus},
	} {
		if corpus, threshold := promptCachePrefix(tc.mode, tc.protocol, tc.model); threshold != tc.threshold || corpus != tc.corpus {
			t.Errorf("%s/%s/%s selected %d bytes with threshold %d", tc.mode, tc.protocol, tc.model, len(corpus), threshold)
		}
	}
}

func TestPromptCacheVerdictsAndMetrics(t *testing.T) {
	chat, claude := storage.ProbeProtocolOpenAIChat, storage.ProbeProtocolAnthropic
	normal, suspected, unobservable := storage.IntelligenceStatusNormal, storage.IntelligenceStatusSuspected, storage.IntelligenceStatusUnobservable
	abnormal := storage.IntelligenceStatusAbnormal
	cold := cacheReply("OK_0", 1800, 0, 0)
	zero := cacheReply("OK_1", 1820, 0, 0)
	hit := cacheReply("OK_1", 1820, 1600, 0)
	missing := func(echo string) *llmclient.Response {
		res := cacheReply(echo, 1820, 0, 0)
		res.CacheReadFieldPresent = false
		return res
	}
	anthropicCold := cacheReply("OK_0", 200, 0, 1600)
	anthropicCold.CacheCreation5mTokens = 1400
	anthropicCold.CacheCreation1hTokens = 200
	tests := []struct {
		name, proto, status, verdict string
		cold                         *llmclient.Response
		warm                         []*llmclient.Response
		control                      *llmclient.Response
		priorHit, priorField         bool
		semantic                     string
	}{
		{name: "healthy", proto: chat, status: normal, verdict: "healthy", cold: cold,
			warm: []*llmclient.Response{hit}},
		{name: "low ratio despite hit", proto: chat, status: suspected, verdict: "degraded_sticky", cold: cold,
			warm: []*llmclient.Response{cacheReply("OK_1", 1800, 900, 0)}},
		{name: "sticky flaps", proto: chat, status: suspected, verdict: "degraded_sticky", cold: cold,
			warm: []*llmclient.Response{hit, cacheReply("OK_2", 1820, 0, 0), cacheReply("OK_3", 1820, 1600, 0)}},
		{name: "explicit zero without history", proto: chat, status: suspected, verdict: "zero_hit", cold: cold,
			warm: []*llmclient.Response{zero}},
		{name: "known hit", proto: chat, status: suspected, verdict: "zero_hit", cold: cold,
			warm: []*llmclient.Response{zero}, priorHit: true, priorField: true},
		{name: "all missing", proto: chat, status: unobservable, verdict: "no_cache_field", cold: cold,
			warm: []*llmclient.Response{missing("OK_1")}, priorHit: true, priorField: true},
		{name: "partial missing and explicit zero", proto: chat, status: unobservable, verdict: "incomplete_cache_field", cold: cold,
			warm: []*llmclient.Response{zero, missing("OK_2")}},
		{name: "one of three with zero fields omitted", proto: chat, status: suspected, verdict: "degraded_sticky", cold: cold,
			warm: []*llmclient.Response{hit, missing("OK_2"), missing("OK_3")}},
		{name: "two of three with zero field omitted", proto: chat, status: suspected, verdict: "degraded_sticky", cold: cold,
			warm: []*llmclient.Response{hit, missing("OK_2"), cacheReply("OK_3", 1820, 1600, 0)}},
		{name: "positive read below round threshold with omission", proto: chat, status: suspected, verdict: "degraded_sticky", cold: cold,
			warm: []*llmclient.Response{cacheReply("OK_1", 1820, 180, 0), missing("OK_2")}},
		{name: "positive read with missing usage", proto: chat, status: suspected, verdict: "degraded_sticky", cold: cold,
			warm: []*llmclient.Response{hit, {Complete: true, Content: "OK_2"}}},
		{name: "write evidence with absent read fields", proto: claude, status: suspected, verdict: "no_read_after_write", cold: anthropicCold,
			warm: []*llmclient.Response{missing("OK_1")}},
		{name: "write evidence with explicit zero", proto: claude, status: suspected, verdict: "zero_hit", cold: anthropicCold,
			warm: []*llmclient.Response{zero}},
		{name: "threshold has priority", proto: chat, status: unobservable, verdict: "threshold_unmet",
			cold: cacheReply("OK_0", 900, 0, 0), warm: []*llmclient.Response{zero}},
		{name: "missing usage", proto: chat, status: unobservable, verdict: "no_usage", cold: cold,
			warm: []*llmclient.Response{{Complete: true, Content: "OK_1"}}},
		{name: "exclusive", proto: claude, status: normal, verdict: "healthy", cold: anthropicCold,
			warm: []*llmclient.Response{cacheReply("OK_1", 220, 1600, 0)}, semantic: "exclusive"},
		{name: "correct wrapped Anthropic input", proto: claude, status: normal, verdict: "healthy", cold: anthropicCold,
			warm: []*llmclient.Response{hit}, semantic: "inclusive_detected"},
		{name: "Anthropic inclusive conflict", proto: claude, status: abnormal, verdict: "usage_conflict", cold: anthropicCold,
			warm: []*llmclient.Response{cacheReply("OK_1", 1750, 1600, 400)}, semantic: "inclusive_detected"},
		{name: "Chat inclusive conflict", proto: chat, status: abnormal, verdict: "usage_conflict", cold: cold,
			warm: []*llmclient.Response{cacheReply("OK_1", 1800, 1700, 200)}},
		{name: "Anthropic reads only", proto: claude, status: abnormal, verdict: "cache_count_mismatch", cold: anthropicCold,
			warm: []*llmclient.Response{cacheReply("OK_1", 0, 1700, 0)}, control: cacheReply("OK_CTRL", 1820, 0, 0)},
		{name: "echo replay and no net increase", proto: chat, status: abnormal, verdict: "echo_replay",
			cold:    cacheReply("OK_0", 1800, 250, 0),
			warm:    []*llmclient.Response{cacheReply("OK_1", 1820, 200, 0), cacheReply("OK_1", 1820, 250, 0)},
			control: cacheReply("OK_CTRL", 1820, 100, 0)},
		{name: "identical fully cached cold and warm", proto: chat, status: abnormal, verdict: "cache_count_mismatch",
			cold: cacheReply("OK_0", 1800, 1800, 0),
			warm: []*llmclient.Response{cacheReply("OK_1", 1800, 1800, 0)}, control: cacheReply("OK_CTRL", 1820, 0, 0)},
		{name: "invalid control", proto: chat, status: abnormal, verdict: "control_invalidated", cold: cold,
			warm: []*llmclient.Response{hit}, control: cacheReply("OK_CTRL", 1820, 546, 0)},
		{name: "wrong echo with valid counters", proto: chat, status: abnormal, verdict: "echo_mismatch", cold: cold,
			warm: []*llmclient.Response{cacheReply("different", 1820, 1600, 0)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := newPromptCacheRunDetail(DetectorRunRequest{PriorCacheHitSeen: tc.priorHit, PriorCacheFieldSeen: tc.priorField},
				promptCacheParams{WarmRounds: len(tc.warm)}, tc.proto, 1024)
			d.addRound(promptCacheCold, "OK_0", tc.cold, nil)
			for i, res := range tc.warm {
				d.addRound(promptCacheWarm, fmt.Sprintf("OK_%d", i+1), res, nil)
			}
			if tc.control != nil {
				d.addRound(promptCacheControl, "OK_CTRL", tc.control, nil)
			}
			res := d.finish(time.Now(), "gpt-4o", promptCacheFailure{})
			d = decodePromptCacheDetail(t, res)
			if d.SchemaVersion != 2 || res.Status != tc.status || d.ReasonCode != tc.verdict || d.Verdict != d.ReasonCode ||
				(tc.semantic != "" && d.UsageSemantic != tc.semantic) {
				t.Fatalf("status=%s reason=%s semantic=%s schema=%d", res.Status, d.ReasonCode, d.UsageSemantic, d.SchemaVersion)
			}
			if tc.status == abnormal && (res.Summary != "缓存数据可疑" || len(d.Anomalies) == 0 || d.Metrics.CacheAvailable || d.Metrics.WarmTokenHitRateAvailable) {
				t.Fatalf("missing evidence or usable rate for contradictory data: %+v", d)
			}
			if tc.verdict == "no_cache_field" && (!strings.Contains(d.RootCauseHint, "此前返回过") || !strings.Contains(d.RootCauseHint, llmclient.DefaultUserAgent)) {
				t.Fatalf("missing historical or default User-Agent context: %q", d.RootCauseHint)
			}
			if tc.name == "sticky flaps" && (d.Metrics.StickyFlaps != 2 || d.Metrics.StickyHitRate != 2.0/3) {
				t.Fatalf("sticky metrics: %+v", d.Metrics)
			}
			if tc.name == "healthy" && (d.Metrics.WarmTokenHitRate != 1600.0/1820 ||
				d.Metrics.TotalInputTokens != 3620 || d.Metrics.TotalCacheReadTokens != 1600 ||
				d.Metrics.EstimatedCostUSD == nil || *d.Metrics.EstimatedCostUSD <= 0) {
				t.Fatalf("unexpected healthy metrics: %+v", d.Metrics)
			}
			if tc.name == "correct wrapped Anthropic input" && d.Rounds[1].NormalizedTotalInput != 1820 {
				t.Fatalf("unexpected normalized usage: %+v", d.Rounds[1])
			}
			switch tc.name {
			case "one of three with zero fields omitted", "two of three with zero field omitted":
				wantHits := 1
				if tc.name == "two of three with zero field omitted" {
					wantHits = 2
				}
				m := d.Metrics
				if !m.CacheAvailable || !m.WarmTokenHitRateAvailable || m.WarmRoundsHit != wantHits ||
					m.WarmRoundsCacheReadReported != wantHits || m.StickyFlaps != 0 ||
					m.WarmTokenHitRate != float64(wantHits*1600)/(3*1820) || d.Rounds[2].CacheReadFieldPresent ||
					!strings.Contains(d.RootCauseHint, "未返回缓存读取字段") {
					t.Fatalf("partial reads lost or missing fields treated as explicit zero: %+v", d)
				}
			case "positive read with missing usage", "write evidence with absent read fields":
				if d.Metrics.WarmTokenHitRateAvailable {
					t.Fatalf("rate shown without sufficient counters: %+v", d.Metrics)
				}
			case "explicit zero without history":
				if !d.Metrics.WarmTokenHitRateAvailable || d.Metrics.WarmTokenHitRate != 0 || d.Metrics.CacheAvailable ||
					!d.Rounds[1].CacheReadFieldPresent || d.Rounds[1].CacheWriteFieldPresent {
					t.Fatalf("explicit zero was not recorded independently of writes: %+v", d)
				}
			}
		})
	}
}

func TestPromptCacheResponsesSingleMiss(t *testing.T) {
	const warmInput, highRead = 4853, 4736
	normal, suspected, abnormal := storage.IntelligenceStatusNormal, storage.IntelligenceStatusSuspected, storage.IntelligenceStatusAbnormal
	for _, tc := range []struct {
		name, status, reason string
		reads                []int
		adjustSecond         func(*llmclient.Response)
		control              *llmclient.Response
		wantHits             int
	}{
		{name: "all hit", status: normal, reason: "healthy", reads: []int{highRead, highRead, highRead}, wantHits: 3},
		{name: "two of three strong hits", status: normal, reason: "healthy_with_single_miss", reads: []int{highRead, 0, highRead}, wantHits: 2},
		{name: "three of four strong hits", status: normal, reason: "healthy_with_single_miss", reads: []int{highRead, highRead, highRead, 0}, wantHits: 3,
			control: cacheReply("OK_CTRL", warmInput, 0, 0)},
		{name: "single hit", status: suspected, reason: "degraded_sticky", reads: []int{0, 0, highRead}, wantHits: 1},
		{name: "no hits", status: suspected, reason: "zero_hit", reads: []int{0, 0, 0}},
		{name: "low reads below hit threshold", status: suspected, reason: "degraded_sticky", reads: []int{1024, 1024, 0}},
		{name: "one hit below strong threshold", status: suspected, reason: "degraded_sticky", reads: []int{4367, 0, highRead}, wantHits: 2},
		{name: "partial read in non-hit round", status: suspected, reason: "degraded_sticky", reads: []int{highRead, 1024, highRead}, wantHits: 2},
		{name: "missing read field", status: suspected, reason: "degraded_sticky", reads: []int{highRead, 0, highRead}, wantHits: 2,
			adjustSecond: func(r *llmclient.Response) { r.CacheReadFieldPresent = false }},
		{name: "missing usage", status: suspected, reason: "degraded_sticky", reads: []int{highRead, 0, highRead}, wantHits: 2,
			adjustSecond: func(r *llmclient.Response) { r.UsageReported = false }},
		{name: "too few rounds", status: suspected, reason: "degraded_sticky", reads: []int{highRead, 0}, wantHits: 1},
		{name: "invalid control", status: abnormal, reason: "control_invalidated", reads: []int{highRead, 0, highRead}, wantHits: 2,
			control: cacheReply("OK_CTRL", warmInput, 1500, 0)},
		{name: "invalid echo", status: abnormal, reason: "echo_mismatch", reads: []int{highRead, 0, highRead}, wantHits: 2,
			adjustSecond: func(r *llmclient.Response) { r.Content = "OK_1" }},
		{name: "contradictory usage", status: abnormal, reason: "usage_conflict", reads: []int{highRead, warmInput + 1, highRead}, wantHits: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newPromptCacheRunDetail(DetectorRunRequest{}, promptCacheParams{WarmRounds: len(tc.reads)},
				storage.ProbeProtocolOpenAIResponses, 1024)
			d.addRound(promptCacheCold, "OK_0", cacheReply("OK_0", 4829, 0, 0), nil)
			for i, read := range tc.reads {
				echo := fmt.Sprintf("OK_%d", i+1)
				reply := cacheReply(echo, warmInput, read, 0)
				if i == 1 && tc.adjustSecond != nil {
					tc.adjustSecond(reply)
				}
				d.addRound(promptCacheWarm, echo, reply, nil)
			}
			if tc.control != nil {
				d.addRound(promptCacheControl, "OK_CTRL", tc.control, nil)
			}
			res := d.finish(time.Now(), "gpt-6.2-sol", promptCacheFailure{})
			d = decodePromptCacheDetail(t, res)
			m := d.Metrics
			if res.Status != tc.status || d.ReasonCode != tc.reason || d.Verdict != tc.reason || m.WarmRoundsHit != tc.wantHits {
				t.Fatalf("got %s/%s with %d hits, want %s/%s with %d hits", res.Status, d.ReasonCode, m.WarmRoundsHit, tc.status, tc.reason, tc.wantHits)
			}
			if (tc.wantHits == 0 || tc.status == abnormal) && m.HitRoundTokenHitRate != nil {
				t.Fatalf("unexpected hit-round reuse: %v", *m.HitRoundTokenHitRate)
			}
			if tc.reason == "healthy_with_single_miss" {
				wantAll := float64(tc.wantHits*highRead) / float64(len(tc.reads)*warmInput)
				if !m.WarmTokenHitRateAvailable || m.WarmTokenHitRate != wantAll ||
					m.HitRoundTokenHitRate == nil || *m.HitRoundTokenHitRate != float64(highRead)/warmInput ||
					m.StickyHitRate != float64(tc.wantHits)/float64(len(tc.reads)) ||
					!strings.Contains(res.Summary, fmt.Sprintf("命中轮复用 98%%（%d/%d 轮命中）", tc.wantHits, len(tc.reads))) ||
					!strings.Contains(d.RootCauseHint, fmt.Sprintf("缓存率为 %.0f%%", wantAll*100)) {
					t.Fatalf("wrong single-miss metrics or labels: %+v, %q, %q", m, res.Summary, d.RootCauseHint)
				}
			}
		})
	}
}

func TestPromptCacheBaselineAndTiming(t *testing.T) {
	d := newPromptCacheRunDetail(DetectorRunRequest{}, promptCacheParams{WarmRounds: 3},
		storage.ProbeProtocolOpenAIChat, 1024)
	cold := cacheReply("OK_0", 1800, 50, 0)
	cold.FirstTokenMS = 900
	d.addRound(promptCacheCold, "OK_0", cold, nil)
	for i, ttft := range []int64{200, 100, 500} {
		echo := fmt.Sprintf("OK_%d", i+1)
		res := cacheReply(echo, 1800+i*60, 1710, 0)
		res.FirstTokenMS, res.StreamBuffered = ttft, i == 2
		d.addRound(promptCacheWarm, echo, res, nil)
	}
	d.addRound(promptCacheControl, "OK_CTRL", cacheReply("OK_CTRL", 1800, 90, 0), nil)
	d.finish(time.Now(), "deepseek-model-with-no-default-price", promptCacheFailure{})
	m := d.Metrics
	wantReuse := float64(3*1620) / (1800 + 1860 + 1920)
	if m.ColdBaselineReadTokens != 90 || m.WarmTokenHitRate != wantReuse ||
		m.HitRoundTokenHitRate == nil || *m.HitRoundTokenHitRate != wantReuse || m.WarmTTFTMedianMS != 150 ||
		m.ColdTTFTMS != 900 || m.TTFTSpeedupRatio != 6 || m.EstimatedCostUSD != nil ||
		d.Rounds[1].NetCacheReadTokens != 1620 || d.Rounds[4].NetCacheReadTokens != 0 {
		t.Fatalf("unexpected metrics %+v", m)
	}
}

func TestPromptCacheDetailLegacyRoundFields(t *testing.T) {
	detail := decodePromptCacheDetail(t, &DetectorRunResult{DetailJSON: `{
		"schema_version":1,"verdict":"healthy","metrics":{"warm_token_hit_rate":0.9},
		"rounds":[{"kind":"warm","usage_reported":true,"cache_read_tokens":1500}]
	}`})
	if detail.SchemaVersion != 1 || detail.Verdict != "healthy" || detail.ReasonCode != "" || detail.PriorCacheFieldSeen ||
		detail.Metrics.HitRoundTokenHitRate != nil ||
		detail.Rounds[0].CacheReadFieldPresent || detail.Rounds[0].CacheWriteFieldPresent || detail.Rounds[0].CacheReadTokens != 1500 {
		t.Fatalf("legacy details decoded with v2 presence: %+v", detail)
	}
}

func TestPromptCacheProtocolsAndControlPayload(t *testing.T) {
	for _, tc := range []struct {
		proto, path, turnsField string
	}{
		{storage.ProbeProtocolOpenAIChat, "/v1/chat/completions", "messages"},
		{storage.ProbeProtocolOpenAIResponses, "/v1/responses", "input"},
		{storage.ProbeProtocolAnthropic, "/v1/messages", "messages"},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			t.Parallel()
			type wire struct {
				body   map[string]json.RawMessage
				header http.Header
			}
			requests := make(chan wire, 3)
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != tc.path {
					t.Errorf("unexpected path %q", r.URL.Path)
				}
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				requests <- wire{body, r.Header.Clone()}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("x-codex-turn-state", "response-only")
				echo := []string{"OK_0", "OK_1", "OK_CTRL"}[calls-1]
				read := 0
				if calls == 2 {
					read = 1600
				}
				switch tc.proto {
				case storage.ProbeProtocolOpenAIChat:
					fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":1800,"completion_tokens":4,"cached_tokens":%d}}`, echo, read)
				case storage.ProbeProtocolOpenAIResponses:
					fmt.Fprintf(w, `{"status":"completed","output_text":%q,"usage":{"input_tokens":1800,"output_tokens":4,"input_tokens_details":{"cached_tokens":%d}}}`, echo, read)
				case storage.ProbeProtocolAnthropic:
					fmt.Fprintf(w, `{"content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":%d,"output_tokens":4,"cache_read_input_tokens":%d}}`, echo, 1800-read, read)
				}
			}))
			defer srv.Close()
			headers := map[string]string{" X-CoDeX-Turn-State ": "stale", "Session_ID": "stale", "X-Ample": "kept", "user-Agent": "configured-ua"}
			for _, h := range promptCacheSessionHeaders {
				headers[strings.ToUpper(h)] = "stale"
			}
			before := maps.Clone(headers)
			res, err := (PromptCacheDetector{}).Run(context.Background(), llmclient.New(), DetectorRunRequest{
				ParamsJSON: promptCacheFastParams, Manual: true,
				Request: llmclient.Request{BaseURL: srv.URL, Protocol: tc.proto, Model: "sample", ExtraHeaders: headers, ReasoningEffort: "high"},
			})
			if err != nil || res.Status != storage.IntelligenceStatusNormal {
				t.Fatalf("result=%+v err=%v", res, err)
			}
			d := decodePromptCacheDetail(t, res)
			if d.Trigger != "manual" || d.ControlTriggeredReason != "manual" || d.DefaultUserAgentUsed || d.Metrics.ColdTTFTMS != 0 || len(requests) != 3 ||
				len(d.CompatNotes) != len(promptCacheSessionHeaders) || !maps.Equal(before, headers) {
				t.Fatalf("unexpected detail or header mutation: %+v", d)
			}

			var firstUser, firstSession string
			for i := range 3 {
				wire := <-requests
				var turns []struct {
					Role    string          `json:"role"`
					Type    string          `json:"type"`
					Content json.RawMessage `json:"content"`
				}
				if err := json.Unmarshal(wire.body[tc.turnsField], &turns); err != nil {
					t.Fatal(err)
				}
				userIndex := 0
				if tc.proto == storage.ProbeProtocolOpenAIChat {
					userIndex = 1
					if turns[0].Role != "system" || string(turns[0].Content) != fmt.Sprintf("%q", promptCacheSystem) {
						t.Fatal("unexpected Chat system prompt")
					}
				}
				expected := userIndex + 1
				if i > 0 {
					expected += 2
				}
				if len(turns) != expected || turns[userIndex].Role != "user" {
					t.Fatalf("wrong turn roles and count: %d", len(turns))
				}
				wantType := ""
				if tc.proto == storage.ProbeProtocolOpenAIResponses {
					wantType = "message"
				}
				for _, turn := range turns {
					if turn.Type != wantType {
						t.Fatalf("%s %s turn type %q, want %q", tc.proto, turn.Role, turn.Type, wantType)
					}
				}
				userContent := turns[userIndex].Content
				if i == 0 {
					firstUser = string(userContent)
				}
				if (i == 1 && firstUser != string(userContent)) || (i == 2 && firstUser == string(userContent)) {
					t.Fatal("cold and warm first turns differ or control reused the original prefix")
				}
				if i > 0 {
					if turns[userIndex+1].Role != "assistant" || !strings.Contains(string(turns[userIndex+1].Content), "OK_0") ||
						!strings.Contains(string(turns[userIndex+2].Content), []string{"", "Verification step 1. Reply ONLY: OK_1",
							"Verification step ctrl. Reply ONLY: OK_CTRL"}[i]) {
						t.Fatal("wrong follow-up dialogue")
					}
				}

				sessionHeader := "session_id"
				if tc.proto == storage.ProbeProtocolAnthropic {
					sessionHeader = "x-claude-code-session-id"
				}
				session := wire.header.Get(sessionHeader)
				id, err := uuid.Parse(session)
				if err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 || id.String() != session {
					t.Fatal("session must be a bare UUIDv4")
				}
				if i == 0 {
					firstSession = session
				}
				if (i == 1 && firstSession != session) || (i == 2 && firstSession == session) {
					t.Fatal("incorrect session reuse or rotation")
				}
				for _, h := range promptCacheSessionHeaders {
					if h != sessionHeader && wire.header.Get(h) != "" {
						t.Errorf("conflicting header survived: %s", h)
					}
				}
				if wire.header.Get("User-Agent") != "configured-ua" || wire.header.Get("X-Ample") != "kept" {
					t.Error("target headers lost")
				}
				if tc.proto == storage.ProbeProtocolAnthropic {
					var blocks []struct {
						Text         string                  `json:"text"`
						CacheControl *llmclient.CacheControl `json:"cache_control"`
					}
					if err := json.Unmarshal(userContent, &blocks); err != nil || len(blocks) != 2 ||
						blocks[0].CacheControl == nil || blocks[0].CacheControl.Type != "ephemeral" ||
						blocks[1].CacheControl != nil || !regexp.MustCompile(`^[0-9a-f]{32}\n`).MatchString(blocks[0].Text) ||
						!strings.Contains(blocks[1].Text, "Reply ONLY: OK_0") ||
						strings.Contains(string(wire.body["system"]), "cache_control") ||
						!regexp.MustCompile(`"user_[a-f0-9]{64}_account__session_`+session+`"`).Match(wire.body["metadata"]) {
						t.Fatal("unexpected Anthropic cache breakpoint or metadata")
					}
				} else {
					if string(wire.body["prompt_cache_key"]) != fmt.Sprintf("%q", session) {
						t.Fatal("prompt_cache_key must equal the session_id header")
					}
					if tc.proto == storage.ProbeProtocolOpenAIResponses {
						var blocks []struct {
							Type string `json:"type"`
							Text string `json:"text"`
						}
						if err := json.Unmarshal(userContent, &blocks); err != nil || len(blocks) != 2 ||
							blocks[0].Type != "input_text" || !strings.HasSuffix(blocks[0].Text, promptCacheLongCorpus) ||
							d.PrefixTokensMode != "auto" || d.ExpectedMinThreshold != 1024 {
							t.Fatal("Responses auto request did not use the 4800 corpus with the 1024 threshold")
						}
						if string(wire.body["store"]) != "false" || string(wire.body["instructions"]) != fmt.Sprintf("%q", promptCacheSystem) {
							t.Fatal("unexpected Responses store or instructions")
						}
					}
				}
			}
		})
	}
}

func TestPromptCacheAutoControlAndBareMode(t *testing.T) {
	for _, tc := range []struct {
		name, proto, mode, reason string
		cold, warm                *llmclient.Response
	}{
		{"scheduled default", storage.ProbeProtocolOpenAIChat, "auto", "", cacheReply("OK_0", 1800, 0, 0), cacheReply("OK_1", 1820, 1550, 0)},
		{"cold high", storage.ProbeProtocolOpenAIChat, "auto", "cold_read_high", cacheReply("OK_0", 1800, 540, 0), cacheReply("OK_1", 1820, 1550, 0)},
		{"count conflict", storage.ProbeProtocolOpenAIChat, "auto", "usage_conflict", cacheReply("OK_0", 1800, 0, 0), cacheReply("OK_1", 1820, 1900, 0)},
		{"exclusive zero uncached", storage.ProbeProtocolAnthropic, "auto", "usage_conflict", cacheReply("OK_0", 1800, 0, 0), cacheReply("OK_1", 0, 1600, 0)},
		{"always", storage.ProbeProtocolOpenAIResponses, "always", "always", cacheReply("OK_0", 1800, 0, 0), cacheReply("OK_1", 1820, 1550, 0)},
		{"manual with off", storage.ProbeProtocolAnthropic, "off", "", cacheReply("OK_0", 1800, 900, 0), cacheReply("OK_1", 0, 1600, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			responses := []*llmclient.Response{tc.cold, tc.warm, cacheReply("OK_CTRL", 1820, 0, 0)}
			var requests []llmclient.Request
			client := promptCacheTestClient{complete: func(_ context.Context, req llmclient.Request) (*llmclient.Response, error) {
				requests = append(requests, req)
				if len(req.ExtraHeaders) != 0 || req.PromptCacheKey != "" || req.AnthropicMetadataUserID != "" {
					t.Fatal("bare mode used a session signal")
				}
				if tc.proto == storage.ProbeProtocolAnthropic && req.Turns[0].Blocks[0].CacheControl == nil {
					t.Fatal("bare mode dropped cache breakpoint")
				}
				return responses[len(requests)-1], nil
			}}
			res, err := (PromptCacheDetector{}).Run(context.Background(), client, DetectorRunRequest{
				Manual:     tc.mode == "off",
				ParamsJSON: fmt.Sprintf(`{"warm_rounds":1,"round_interval_ms":500,"session_mode":"bare","control_round":%q}`, tc.mode),
				Request:    llmclient.Request{Model: "unknown-model", Protocol: tc.proto, ExtraHeaders: map[string]string{"X-Session-ID": "stale"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			d := decodePromptCacheDetail(t, res)
			want := 2
			if tc.reason != "" {
				want = 3
			}
			if d.ControlTriggeredReason != tc.reason || len(requests) != want {
				t.Fatalf("control trigger=%q requests=%d", d.ControlTriggeredReason, len(requests))
			}
		})
	}
}

func TestPromptCacheChatDowngrade(t *testing.T) {
	for _, tc := range []struct {
		name, param, message, note string
		code, calls                int
		noUsage                    bool
		status                     string
	}{
		{"cache key", "prompt_cache_key", "unexpected field", "chat_drop_prompt_cache_key", 422, 3, false, "normal"},
		{"stream options", "", "Unknown parameter 'stream_options'", "chat_disable_stream_options", 400, 3, false, "normal"},
		{"stream options without usage", "stream_options", "unexpected field", "chat_disable_stream_options", 422, 2, true, "unobservable"},
		{"completion budget", "max_tokens", "Use max_completion_tokens instead", "chat_use_max_completion_tokens", 400, 3, false, "normal"},
		{"similar field", "", "Unknown parameter 'stream_options_suffix'", "", 400, 1, false, "error"},
		{"unrelated with field echoed", "", "invalid JSON. Received body includes stream_options and prompt_cache_key", "", 400, 1, false, "error"},
		{"other max tokens", "max_tokens", "max_tokens must be positive", "", 400, 1, false, "error"},
		{"ordinary 404", "", "model not found", "", 404, 1, false, "error"},
		{"specific unsupported feature", "", "This model does not support prompt caching", "", 400, 1, false, "unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests []llmclient.Request
			client := promptCacheTestClient{complete: func(_ context.Context, req llmclient.Request) (*llmclient.Response, error) {
				requests = append(requests, req)
				if len(requests) == 1 {
					return &llmclient.Response{HTTPStatus: tc.code, ErrorParam: tc.param, ErrorMessage: tc.message,
						ErrorClass: llmclient.ErrorClassConfig}, errors.New(tc.message)
				}
				if len(requests) == 2 {
					res := cacheReply("OK_0", 1800, 0, 0)
					res.UsageReported = !tc.noUsage
					return res, nil
				}
				return cacheReply("OK_1", 1820, 1600, 0), nil
			}}
			res, err := (PromptCacheDetector{}).Run(context.Background(), client, DetectorRunRequest{
				ParamsJSON: promptCacheFastParams, Request: llmclient.Request{Model: "example-chat"},
			})
			if err != nil || res.Status != tc.status || len(requests) != tc.calls {
				t.Fatalf("status or call count: res=%+v calls=%d err=%v", res, len(requests), err)
			}
			d := decodePromptCacheDetail(t, res)
			if tc.noUsage && d.Verdict != "no_usage" {
				t.Fatalf("verdict=%s", d.Verdict)
			}
			if tc.note != "" && !slices.Equal(d.CompatNotes, []string{tc.note}) {
				t.Fatalf("notes=%q", d.CompatNotes)
			}
			for _, req := range requests[1:] {
				if (req.PromptCacheKey == "") != (tc.note == "chat_drop_prompt_cache_key") ||
					req.DisableStreamOptions != (tc.note == "chat_disable_stream_options") ||
					req.UseMaxCompletionTokens != (tc.note == "chat_use_max_completion_tokens") ||
					req.ExtraHeaders["session_id"] != requests[0].ExtraHeaders["session_id"] {
					t.Fatal("downgrade was not preserved with the original session")
				}
			}
			if len(requests) > 1 && !reflect.DeepEqual(requests[0].Turns, requests[1].Turns) {
				t.Fatal("cold retry altered the dialogue")
			}
		})
	}
}

func TestPromptCacheChatHTTPFieldValidation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			if string(body["max_tokens"]) != "512" || body["max_completion_tokens"] != nil {
				t.Error("cold request did not use the original output limit")
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			fmt.Fprint(w, `{"detail":[{"loc":["body","max_completion_tokens"],"type":"missing","msg":"Field required"}]}`)
		case 2, 3:
			if body["max_tokens"] != nil || string(body["max_completion_tokens"]) != "512" {
				t.Error("cold downgrade did not switch the wire field for subsequent requests")
			}
			echo, read := "OK_0", 0
			if calls.Load() == 3 {
				echo, read = "OK_1", 1600
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":1800,"cached_tokens":%d}}`, echo, read)
		default:
			t.Error("unexpected additional call")
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	res, err := (PromptCacheDetector{}).Run(context.Background(), llmclient.New(), DetectorRunRequest{
		ParamsJSON: promptCacheFastParams, Request: llmclient.Request{BaseURL: srv.URL, Model: "fixture-model"},
	})
	if err != nil || res.Status != storage.IntelligenceStatusNormal || calls.Load() != 3 {
		t.Fatalf("unexpected fallback result: %+v, %v", res, err)
	}
	d := decodePromptCacheDetail(t, res)
	if !slices.Equal(d.CompatNotes, []string{"chat_use_max_completion_tokens"}) {
		t.Fatalf("notes=%q", d.CompatNotes)
	}
}

func TestPromptCacheRoundFailuresAndRetry(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		failRound, code, delay int
		timeout                time.Duration
		again, succeeds        bool
		calls                  int
	}{
		{"warm retry succeeds", 2, 429, 1, 10 * time.Second, true, true, 3},
		{"warm retry stops", 2, 429, 1, 10 * time.Second, true, false, 3},
		{"warm long delay", 2, 429, 11, 10 * time.Second, false, false, 2},
		{"warm deadline", 2, 429, 1, 2 * time.Second, false, false, 2},
		{"warm missing Retry-After", 2, 429, 0, 10 * time.Second, false, false, 2},
		{"cold 429", 1, 429, 1, 10 * time.Second, false, false, 1},
		{"warm 500", 2, 500, 1, 10 * time.Second, false, false, 2},
		{"warm truncation", 2, 200, 0, 10 * time.Second, false, false, 2},
		{"warm Chat 400", 2, 400, 0, 10 * time.Second, false, false, 2},
		{"required control 429", 3, 429, 1, 10 * time.Second, false, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests []llmclient.Request
			var started []time.Time
			var expectedClass string
			client := promptCacheTestClient{complete: func(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
				requests = append(requests, req)
				started = append(started, time.Now())
				if _, ok := ctx.Deadline(); !ok || req.Timeout <= 0 || req.Timeout > promptCacheRoundTimeout || req.Timeout > tc.timeout {
					t.Fatalf("invalid round timeout %v", req.Timeout)
				}
				if len(requests) == tc.failRound || len(requests) == tc.failRound+1 && !tc.succeeds {
					expectedClass = llmclient.ErrorClassUpstream
					switch tc.code {
					case 429:
						expectedClass = llmclient.ErrorClassRateLimit
					case 200:
						expectedClass = llmclient.ErrorClassTruncated
					case 400:
						expectedClass = llmclient.ErrorClassConfig
					}
					return &llmclient.Response{HTTPStatus: tc.code, ErrorClass: expectedClass, RetryAfterSec: tc.delay,
						ErrorMessage: "Unknown parameter 'stream_options'"}, nil
				}
				if len(requests) == 1 {
					return cacheReply("OK_0", 1800, 0, 0), nil
				}
				return cacheReply("OK_1", 1820, 1600, 0), nil
			}}
			res, err := (PromptCacheDetector{}).Run(context.Background(), client, DetectorRunRequest{
				ParamsJSON: promptCacheFastParams, Manual: tc.failRound == 3,
				Request: llmclient.Request{Model: "example", Timeout: tc.timeout},
			})
			if err != nil || len(requests) != tc.calls {
				t.Fatalf("calls %d, err %v", len(requests), err)
			}
			d := decodePromptCacheDetail(t, res)
			if tc.again && (!reflect.DeepEqual(requests[1].Turns, requests[2].Turns) ||
				!maps.Equal(requests[1].ExtraHeaders, requests[2].ExtraHeaders) ||
				started[2].Sub(started[1]) < time.Duration(tc.delay)*time.Second) {
				t.Fatal("unexpected retry delay or request")
			}
			if tc.succeeds {
				if res.Status != storage.IntelligenceStatusNormal || len(d.Rounds) != 2 {
					t.Fatalf("unexpected successful retry: %+v", res)
				}
			} else if res.Status != storage.IntelligenceStatusError || d.Verdict != "upstream_error" ||
				len(d.Rounds) != tc.failRound || res.ErrorClass != expectedClass || res.RetryAfterSec != tc.delay {
				t.Fatalf("unexpected error outcome: %+v", res)
			}
		})
	}
}
