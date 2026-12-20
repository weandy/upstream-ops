package intelligence

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

type stubLLMClient struct {
	mu   sync.Mutex
	resp *llmclient.Response
	err  error
	reqs []llmclient.Request
}

func (s *stubLLMClient) Complete(_ context.Context, req llmclient.Request) (*llmclient.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	return s.resp, s.err
}

func (s *stubLLMClient) ListModels(_ context.Context, _ llmclient.Endpoint) ([]string, error) {
	return []string{"gpt-6.2-sol"}, nil
}

func TestAggregateLivenessMetricsAnd60MinBuckets(t *testing.T) {
	now := time.Date(2026, 11, 21, 10, 0, 30, 0, time.UTC)
	samples := []storage.ProbeLivenessSample{
		// 20 小时前：计入 24h 性能，不计入 60m 趋势条。
		{
			Success:      true,
			FirstTokenMS: 1000,
			LatencyMS:    3000, // 生成耗时 2s
			OutputTokens: 100,
			TPS:          50,
			ObservedAt:   now.Add(-20 * time.Hour),
		},
		// 当前分钟内 2 次：1 成 1 败 -> 50% -> warn
		{
			Success:      true,
			FirstTokenMS: 2000,
			LatencyMS:    6000, // 生成耗时 4s
			OutputTokens: 200,
			TPS:          50,
			ObservedAt:   now.Add(-10 * time.Second),
		},
		{
			Success:    false,
			HTTPStatus: 502,
			ErrorClass: llmclient.ErrorClassUpstream,
			LatencyMS:  500,
			ObservedAt: now.Add(-5 * time.Second),
		},
		// 10 分钟前 1 次全成功 -> ok
		{
			Success:      true,
			FirstTokenMS: 1500,
			LatencyMS:    3500, // 生成耗时 2s
			OutputTokens: 100,
			TPS:          50,
			ObservedAt:   now.Add(-10 * time.Minute),
		},
		// 20 分钟前 1 次全失败 -> down
		{
			Success:    false,
			HTTPStatus: 500,
			ErrorClass: llmclient.ErrorClassUpstream,
			ObservedAt: now.Add(-20 * time.Minute),
		},
	}

	perf, buckets := AggregateLiveness(samples, now, time.Minute)
	if perf.SampleCount != 5 || perf.SuccessCount != 3 {
		t.Fatalf("expected 5 samples / 3 success, got %+v", perf)
	}
	if math.Abs(perf.SuccessRate-60.0) > 0.01 {
		t.Fatalf("expected success rate 60.0, got %.2f", perf.SuccessRate)
	}
	// 成功样本的平均首字：(1000 + 2000 + 1500) / 3 = 1500ms
	if perf.AvgFirstTokenMS != 1500 {
		t.Fatalf("expected avg ttft 1500, got %d", perf.AvgFirstTokenMS)
	}
	// 成功样本的平均延迟：(3000 + 6000 + 3500) / 3 = 4166ms
	if perf.AvgLatencyMS != 4166 && perf.AvgLatencyMS != 4167 {
		t.Fatalf("expected avg latency ~4166, got %d", perf.AvgLatencyMS)
	}
	// 加权 TPS：(100+200+100) / (2+4+2) = 50.0
	if math.Abs(perf.TPS-50.0) > 0.01 {
		t.Fatalf("expected weighted TPS 50.0, got %.2f", perf.TPS)
	}

	if len(buckets) != 60 {
		t.Fatalf("expected 60 buckets, got %d", len(buckets))
	}
	// 最后一个桶是当前分钟（index 59）-> 1/2 = 50% -> warn
	if buckets[59].Tone != "warn" || buckets[59].SampleCount != 2 {
		t.Fatalf("unexpected bucket[59]: %+v", buckets[59])
	}
	// 10 分钟前（index 49）-> 1/1 -> ok
	if buckets[49].Tone != "ok" || buckets[49].SampleCount != 1 {
		t.Fatalf("unexpected bucket[49]: %+v", buckets[49])
	}
	// 20 分钟前（index 39）-> 0/1 -> down
	if buckets[39].Tone != "down" || buckets[39].SampleCount != 1 {
		t.Fatalf("unexpected bucket[39]: %+v", buckets[39])
	}
	// 其余无样本桶 -> none
	if buckets[0].Tone != "none" || buckets[0].SampleCount != 0 {
		t.Fatalf("unexpected bucket[0]: %+v", buckets[0])
	}
}

func TestAggregateLivenessUsesConfiguredInterval(t *testing.T) {
	now := time.Date(2026, 11, 21, 10, 0, 30, 0, time.UTC)
	samples := []storage.ProbeLivenessSample{
		{Success: true, ObservedAt: now.Add(-10 * time.Second)},
		{Success: false, ObservedAt: now.Add(-10 * time.Minute)},
		{Success: true, ObservedAt: now.Add(-20 * time.Minute)},
		{Success: true, ObservedAt: now.Add(-20 * time.Hour)},
	}

	if got := TrendWindowMinutes(300); got != 300 {
		t.Fatalf("expected 300 minute window, got %d", got)
	}
	_, buckets := AggregateLiveness(samples, now, 5*time.Minute)
	if len(buckets) != 60 {
		t.Fatalf("expected 60 buckets, got %d", len(buckets))
	}
	if buckets[59].Tone != "ok" || buckets[59].SampleCount != 1 {
		t.Fatalf("current 5m bucket: %+v", buckets[59])
	}
	if buckets[57].Tone != "down" || buckets[57].SampleCount != 1 {
		t.Fatalf("10m-ago 5m bucket: %+v", buckets[57])
	}
	if buckets[55].Tone != "ok" || buckets[55].SampleCount != 1 {
		t.Fatalf("20m-ago 5m bucket: %+v", buckets[55])
	}
	if buckets[59].Timestamp.Sub(buckets[57].Timestamp) != 10*time.Minute {
		t.Fatalf("expected 10 minute gap between 5 minute buckets, got %s", buckets[59].Timestamp.Sub(buckets[57].Timestamp))
	}
}

func TestLivenessProbeExecution(t *testing.T) {
	stub := &stubLLMClient{
		resp: &llmclient.Response{
			Content:      "Service is operational and streaming normally.",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 900,
			LatencyMS:    1900,
			GenerationMS: 950,
			OutputTokens: 20,
			TPS:          20.0,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}

	sample := RunLivenessProbe(context.Background(), stub, llmclient.Request{
		BaseURL:  "https://api.example.com",
		APIKey:   "sk-test",
		Protocol: storage.ProbeProtocolOpenAIChat,
		Model:    "gpt-6.2-sol",
	}, 42)

	if !sample.Success || sample.TargetID != 42 || sample.FirstTokenMS != 900 || sample.GenerationMS != 950 || sample.TPS != 20.0 {
		t.Fatalf("unexpected liveness sample: %+v", sample)
	}
	if len(stub.reqs) != 1 || stub.reqs[0].Prompt == "" {
		t.Fatalf("expected default liveness prompt to be set")
	}

	// 响应不完整或空内容应记为失败。
	stubFail := &stubLLMClient{
		resp: &llmclient.Response{
			Content:      "",
			Complete:     false,
			HTTPStatus:   200,
			ErrorClass:   llmclient.ErrorClassTruncated,
			ErrorMessage: "stream ended early",
		},
	}
	failSample := RunLivenessProbe(context.Background(), stubFail, llmclient.Request{
		BaseURL:  "https://api.example.com",
		APIKey:   "sk-test",
		Protocol: storage.ProbeProtocolOpenAIChat,
		Model:    "gpt-6.2-sol",
	}, 42)
	if failSample.Success || failSample.ErrorClass != llmclient.ErrorClassTruncated {
		t.Fatalf("expected failed liveness sample, got %+v", failSample)
	}
}

func TestAggregatePerformanceTrendWindowsAndP95(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 15, 0, 0, time.UTC)
	samples := []storage.ProbeLivenessSample{
		// 当前 30 分钟桶（12:00）放入 4 个样本，验证均值与 P95 TTFT。
		{Success: true, FirstTokenMS: 400, LatencyMS: 1400, OutputTokens: 40, TPS: 40, ObservedAt: now.Add(-10 * time.Minute)},
		{Success: true, FirstTokenMS: 600, LatencyMS: 1600, OutputTokens: 40, TPS: 40, ObservedAt: now.Add(-8 * time.Minute)},
		{Success: true, FirstTokenMS: 800, LatencyMS: 1800, OutputTokens: 40, TPS: 40, ObservedAt: now.Add(-6 * time.Minute)},
		{Success: true, FirstTokenMS: 2200, LatencyMS: 3200, OutputTokens: 40, TPS: 40, ObservedAt: now.Add(-4 * time.Minute)},
		{Success: false, HTTPStatus: 502, ObservedAt: now.Add(-2 * time.Minute)},
		// 2 小时前（10:00 桶）放 1 个样本。
		{Success: true, FirstTokenMS: 500, LatencyMS: 1500, OutputTokens: 50, TPS: 50, ObservedAt: now.Add(-2 * time.Hour)},
	}

	win, bucketMin, points := AggregatePerformanceTrend(samples, "24h", now)
	if win != "24h" || bucketMin != 30 || len(points) != 48 {
		t.Fatalf("expected 24h / 30m / 48 points, got %s / %dm / %d", win, bucketMin, len(points))
	}
	last := points[len(points)-1]
	if last.SampleCount != 5 || last.SuccessCount != 4 || math.Abs(last.SuccessRate-80.0) > 0.01 {
		t.Fatalf("unexpected last bucket counts: %+v", last)
	}
	if last.AvgFirstTokenMS != 1000 || last.P95FirstTokenMS != 2200 {
		t.Fatalf("expected avg TTFT 1000 / P95 2200, got avg=%d p95=%d", last.AvgFirstTokenMS, last.P95FirstTokenMS)
	}
	if math.Abs(last.TPS-40.0) > 0.01 {
		t.Fatalf("expected bucket TPS 40.0, got %.2f", last.TPS)
	}

	// 校验 6h 与 7d 窗口以及非法窗口回退。
	w6, m6, p6 := AggregatePerformanceTrend(samples, "6h", now)
	if w6 != "6h" || m6 != 15 || len(p6) != 24 {
		t.Fatalf("unexpected 6h window: %s / %d / %d", w6, m6, len(p6))
	}
	w7, m7, p7 := AggregatePerformanceTrend(samples, "7d", now)
	if w7 != "7d" || m7 != 180 || len(p7) != 56 {
		t.Fatalf("unexpected 7d window: %s / %d / %d", w7, m7, len(p7))
	}
	wDef, _, _ := AggregatePerformanceTrend(samples, "invalid", now)
	if wDef != "24h" {
		t.Fatalf("expected invalid window fallback to 24h, got %s", wDef)
	}
}

func TestLivenessTPSWeightsOnlyMeasuredStreamsAndUsableLegacyRows(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Hour).Add(25 * time.Minute)
	at := now.Add(-time.Minute)
	samples := []storage.ProbeLivenessSample{
		{ObservedAt: at, Success: true, FirstTokenMS: 500, LatencyMS: 1200, GenerationMS: 200, OutputTokens: 21, TPS: 100},
		{ObservedAt: at, Success: true, FirstTokenMS: 800, LatencyMS: 2300, GenerationMS: 400, OutputTokens: 31, TPS: 75},
		{ObservedAt: at, Success: true, FirstTokenMS: 600, LatencyMS: 1400, OutputTokens: 25, TPS: 50},
		{ObservedAt: at, Success: true, FirstTokenMS: 1500, LatencyMS: 1500, OutputTokens: 12, TPS: 8},
		{ObservedAt: at, Success: true, LatencyMS: 2000, OutputTokens: 16},
		{ObservedAt: at, Success: true, FirstTokenMS: 1000, LatencyMS: 1500, OutputTokens: 20},
		{ObservedAt: at, FirstTokenMS: 100, LatencyMS: 200, GenerationMS: 100, OutputTokens: 21, TPS: 200},
	}
	// The measured spans contribute 20/0.2s and 30/0.4s. The legacy stream adds 25/0.5s from its saved TPS.
	const wantTPS = 68.18
	perf, _ := AggregateLiveness(samples, now, time.Minute)
	if perf.TPS != wantTPS || perf.SuccessCount != 6 || perf.SampleCount != 7 || perf.AvgLatencyMS != 1650 {
		t.Fatalf("unexpected 24h summary %+v", perf)
	}
	_, _, points := AggregatePerformanceTrend(samples, "24h", now)
	last := points[len(points)-1]
	if last.TPS != wantTPS || last.SuccessCount != perf.SuccessCount || last.AvgLatencyMS != perf.AvgLatencyMS {
		t.Fatalf("unexpected trend bucket %+v", last)
	}
}

func TestAggregateUsesVisibleRateAndSkipsBurst(t *testing.T) {
	now := time.Now().UTC()
	samples := []storage.ProbeLivenessSample{
		{ObservedAt: now, Success: true, OutputTokens: 27, GenerationMS: 9, TPS: 2888.89},
		{ObservedAt: now.Add(-time.Second), Success: true, TPSInvalidReason: "estimated_usage", OutputTokens: 100, GenerationMS: 500},
	}
	perf, _ := AggregateLiveness(samples, now, time.Minute)
	if perf.TPS != 0 || perf.TPSInvalidReason != "span_too_short" {
		t.Fatal(perf)
	}
	samples = append(samples, storage.ProbeLivenessSample{ObservedAt: now, Success: true, OutputTokens: 100, GenerationMS: 200, TPS: 60})
	perf, _ = AggregateLiveness(samples, now, time.Minute)
	if perf.TPS != 60 || perf.TPSInvalidReason != "" || perf.SuccessCount != 3 {
		t.Fatal(perf)
	}
}

func TestSpeedSummaryAndTrendIsolation(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 9, 0, 0, time.UTC)
	live := now.Add(-time.Minute)
	samples := []storage.ProbeLivenessSample{
		{ObservedAt: live, Success: true, GenerationMS: 9, TPS: 2888.89},
		{ObservedAt: live, Success: true, MetricsVersion: 2, VisibleSpanUS: 48000, GenerationMS: 48, TPS: 458.33, FirstTokenMS: 120, LatencyMS: 170},
		{ObservedAt: now, Success: true, MetricsVersion: 2, ProbeKind: "speed", StreamVerdict: "suspect_buffered", TPS: 2888.89},
		{ObservedAt: now, Success: true, MetricsVersion: 2, ProbeKind: "speed", VisibleSpanUS: 3_000_000, SteadySpanUS: 1_500_000, TPSQuality: "high", TPS: 400, FirstTokenMS: 800, LatencyMS: 3800},
		{ObservedAt: now, Success: true, MetricsVersion: 2, ProbeKind: "speed", VisibleSpanUS: 4_500_000, SteadySpanUS: 3_000_000, TPSQuality: "high", TPS: 200},
		{ObservedAt: now, MetricsVersion: 2, ProbeKind: "speed"},
	}
	liveOnly, _ := AggregateLiveness(samples[:2], now, time.Minute)
	if liveOnly.TPS != 458.33 || liveOnly.TPSSource != "liveness" || liveOnly.SpeedTotal != 0 {
		t.Fatalf("fallback %+v", liveOnly)
	}
	buffered, _ := AggregateLiveness(samples[:3], now, time.Minute)
	if buffered.TPS != 0 || buffered.TPSSource != "speed" || buffered.TPSTotalSamples != 1 || buffered.SuspectBufferedCount != 1 || buffered.SpeedBufferedRate != 100 {
		t.Fatalf("buffered %+v", buffered)
	}
	perf, strip := AggregateLiveness(samples, now, time.Minute)
	if perf.TPS != 300 || perf.TPSP50 != 300 || perf.TPSWeighted != 266.67 || perf.TPSSource != "speed" || perf.TPSTotalSamples != 4 || perf.TPSValidSamples != 2 || perf.SuspectBufferedCount != 1 {
		t.Fatalf("summary %+v", perf)
	}
	if perf.SampleCount != 2 || perf.SuccessCount != 2 || perf.AvgFirstTokenMS != 120 || perf.AvgLatencyMS != 170 || len(strip) != 60 || strip[59].SampleCount != 2 || !strip[59].Timestamp.Equal(live) {
		t.Fatalf("liveness %+v last %+v", perf, strip[59])
	}
	_, _, trend := AggregatePerformanceTrend(samples, "6h", now)
	last := trend[len(trend)-1]
	if last.TPSStats != perf.TPSStats || last.SampleCount != 2 || last.P95FirstTokenMS != 120 {
		t.Fatalf("trend %+v", last)
	}
	_, _, trend = AggregatePerformanceTrend(samples[2:], "6h", now)
	if last := trend[len(trend)-1]; last.SampleCount != 0 || last.TPS != 300 {
		t.Fatalf("speed-only %+v", last)
	}
}

func TestSpeedE2EExcludesUnsplitReasoning(t *testing.T) {
	now := time.Now().UTC()
	samples := []storage.ProbeLivenessSample{
		{ObservedAt: now, ProbeKind: storage.ProbeKindSpeed, Success: true, VisibleTokens: 200, LatencyMS: 4000},
		{ObservedAt: now, ProbeKind: storage.ProbeKindSpeed, Success: true, VisibleTokens: 900, LatencyMS: 1000, TPSInvalidReason: "hidden_reasoning_unsplit"},
	}
	perf, _ := AggregateLiveness(samples, now, time.Minute)
	_, _, points := AggregatePerformanceTrend(samples, "6h", now)
	last := points[len(points)-1]
	if perf.SpeedSuccess != 2 || perf.SpeedE2ETPSP50 != 50 || last.SpeedE2ETPSP50 != 50 {
		t.Fatalf("summary %+v trend %+v", perf.SpeedSummary, last.SpeedSummary)
	}
}

func TestSpeedQualityIndependentOfLiveness(t *testing.T) {
	now := time.Now().UTC()
	samples := []storage.ProbeLivenessSample{
		{Success: true, StreamVerdict: "genuine_sse", TPSQuality: "high", TPS: 60, FirstTokenMS: 100, VisibleTokens: 120, LatencyMS: 2000},
		{Success: true, StreamVerdict: "genuine_sse", TPSQuality: "high", TPS: 120, FirstTokenMS: 300, VisibleTokens: 100, LatencyMS: 1000},
		{Success: true, StreamVerdict: "genuine_sse", TPSQuality: "normal", TPS: 999, FirstTokenMS: 200},
		{Success: true, StreamVerdict: "buffered", VisibleTokens: 20, LatencyMS: 1000},
		{Success: true, TPSInvalidReason: "suspect_buffered", VisibleTokens: 40, LatencyMS: 1000},
		{Success: true, TPSInvalidReason: "insufficient_steady_window"},
		{StreamVerdict: "buffered", FirstTokenMS: 999, VisibleTokens: 999, LatencyMS: 1},
		{Success: true, StreamVerdict: "suspect_buffered"},
	}
	for i := range samples {
		samples[i].ObservedAt = now
		samples[i].MetricsVersion = 2
		if i < len(samples)-1 {
			samples[i].ProbeKind = storage.ProbeKindSpeed
		}
	}
	want := SpeedSummary{
		SpeedTotal: 7, SpeedSuccess: 6, SpeedGenuineCount: 3,
		SpeedBufferedCount: 1, SpeedSuspectBufferedCount: 1, SpeedInsufficientSteadyCount: 1,
		SpeedGenuineRate: 50, SpeedBufferedRate: 33.33,
		SpeedSteadyTPSP50: 90, SpeedE2ETPSP50: 50, SpeedTTFTP50MS: 200, SpeedTTFTP95MS: 300,
	}
	perf, _ := AggregateLiveness(samples, now, time.Minute)
	_, _, points := AggregatePerformanceTrend(samples, "6h", now)
	last := points[len(points)-1]
	if perf.SpeedSummary != want || last.SpeedSummary != want || perf.SuspectBufferedCount != 3 || last.SuspectBufferedCount != 3 {
		t.Fatalf("summary %+v trend %+v", perf, last)
	}
}
