package intelligence

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	// TrendBucketCount 可用率条的格子数。每一格的时长等于该目标的测活间隔，
	// 因此 1 分钟一测时整条约 60 分钟，5 分钟一测时整条约 300 分钟。
	TrendBucketCount = 60
)

// LivenessBucketDuration 把测活间隔收成趋势条的单格时长。未配置或短于最小间隔时用默认 60 秒。
func LivenessBucketDuration(intervalSeconds int) time.Duration {
	if intervalSeconds < MinDetectorIntervalSec {
		intervalSeconds = DefaultLivenessIntervalSec
	}
	if intervalSeconds < MinDetectorIntervalSec {
		intervalSeconds = MinDetectorIntervalSec
	}
	return time.Duration(intervalSeconds) * time.Second
}

// TrendWindowMinutes 返回 60 格合计覆盖的分钟数，供「近 N 分钟可用率」文案使用。
func TrendWindowMinutes(intervalSeconds int) int {
	bucket := LivenessBucketDuration(intervalSeconds)
	minutes := int(time.Duration(TrendBucketCount) * bucket / time.Minute)
	if minutes <= 0 {
		return TrendBucketCount
	}
	return minutes
}

// TrendLookback 趋势条需要回看的时长。多取一格，便于当前这一格还没采样时把窗口对齐到上一格。
func TrendLookback(intervalSeconds int) time.Duration {
	return time.Duration(TrendBucketCount+1) * LivenessBucketDuration(intervalSeconds)
}

func alignBucket(ts time.Time, bucket time.Duration) time.Time {
	sec := ts.UTC().Unix()
	size := int64(bucket / time.Second)
	if size <= 0 {
		size = int64(DefaultLivenessIntervalSec)
	}
	return time.Unix(sec-(sec%size), 0).UTC()
}

// PerformanceSummary 24 小时主动测活性能汇总。
type PerformanceSummary struct {
	Window           string  `json:"window"`
	SampleCount      int     `json:"sample_count"`
	SuccessCount     int     `json:"success_count"`
	SuccessRate      float64 `json:"success_rate"`
	AvgFirstTokenMS  int64   `json:"avg_first_token_ms"`
	AvgLatencyMS     int64   `json:"avg_latency_ms"`
	TPS              float64 `json:"tps"`
	TPSInvalidReason string  `json:"tps_invalid_reason,omitempty"`
}

// AvailabilityBucket 单分钟可用率趋势桶。
type AvailabilityBucket struct {
	Timestamp    time.Time `json:"timestamp"`
	SampleCount  int       `json:"sample_count"`
	SuccessCount int       `json:"success_count"`
	SuccessRate  float64   `json:"success_rate"`
	Tone         string    `json:"tone"` // ok | warn | down | none
}

type livenessThroughput struct {
	tokens, milliseconds float64
	lastInvalid          time.Time
	reason               string
}

func (t *livenessThroughput) add(s storage.ProbeLivenessSample) {
	reason := s.TPSInvalidReason
	if reason == "" && s.GenerationMS > 0 && s.GenerationMS < llmclient.MinGenerationSpan.Milliseconds() {
		reason = "span_too_short"
	}
	if reason != "" {
		if !s.ObservedAt.Before(t.lastInvalid) {
			t.reason, t.lastInvalid = reason, s.ObservedAt
		}
		return
	}
	if s.TPS <= 0 || math.IsInf(s.TPS, 0) || math.IsNaN(s.TPS) {
		return
	}
	if s.GenerationMS > 0 {
		// 样本 TPS 已扣除首批正文和推理，按可见生成时长加权。
		t.tokens += s.TPS * float64(s.GenerationMS) / 1000
		t.milliseconds += float64(s.GenerationMS)
	} else if s.OutputTokens > 0 && s.FirstTokenMS > 0 && s.LatencyMS > s.FirstTokenMS {
		// Legacy rows use the original token count and their saved TPS as an estimate.
		// A legacy JSON response recorded the same first-token and total latency.
		t.tokens += float64(s.OutputTokens)
		t.milliseconds += float64(s.OutputTokens) * 1000 / s.TPS
	}
}

func (t livenessThroughput) rate() float64 {
	if t.milliseconds <= 0 {
		return 0
	}
	return round2(t.tokens * 1000 / t.milliseconds)
}

// AggregateLiveness 根据样本计算 24h 性能汇总，并按测活间隔把最近 60 格铺成可用率条。
// 24h 汇总只统计真实采样；空格子表示这一格时间窗里没有采样。纯内存计算，不依赖数据库方言。
func AggregateLiveness(samples []storage.ProbeLivenessSample, now time.Time, interval time.Duration) (PerformanceSummary, []AvailabilityBucket) {
	nowUTC := now.UTC()
	cutoff24h := nowUTC.Add(-24 * time.Hour)
	bucket := interval
	if bucket < time.Duration(MinDetectorIntervalSec)*time.Second {
		bucket = LivenessBucketDuration(int(interval / time.Second))
	}
	currentStart := alignBucket(nowUTC, bucket)
	// 当前这一格刚开始、采样还没落到这一格时，右端对齐到上一格，避免最右侧固定空一格。
	hasCurrentSample := false
	hasRecentSample := false
	recentCutoff := currentStart.Add(-time.Duration(TrendBucketCount) * bucket)
	for _, s := range samples {
		ts := s.ObservedAt.UTC()
		if !ts.Before(currentStart) && ts.Before(currentStart.Add(bucket)) {
			hasCurrentSample = true
			break
		}
		if !ts.Before(recentCutoff) && ts.Before(currentStart) {
			hasRecentSample = true
		}
	}
	end := currentStart
	if !hasCurrentSample && hasRecentSample {
		end = currentStart.Add(-bucket)
	}
	start := end.Add(-time.Duration(TrendBucketCount-1) * bucket)

	buckets := make([]AvailabilityBucket, TrendBucketCount)
	for i := 0; i < TrendBucketCount; i++ {
		buckets[i] = AvailabilityBucket{
			Timestamp: start.Add(time.Duration(i) * bucket),
			Tone:      "none",
		}
	}

	var (
		total24h     int
		success24h   int
		ttftSum      int64
		ttftCount    int64
		latencySum   int64
		latencyCount int64
		throughput   livenessThroughput
	)

	for _, s := range samples {
		ts := s.ObservedAt.UTC()
		if !ts.Before(cutoff24h) && !ts.After(nowUTC.Add(bucket)) {
			total24h++
			if s.Success {
				success24h++
				if s.FirstTokenMS > 0 {
					ttftSum += s.FirstTokenMS
					ttftCount++
				}
				if s.LatencyMS > 0 {
					latencySum += s.LatencyMS
					latencyCount++
				}
				throughput.add(s)
			}
		}

		idx := int(ts.Sub(start) / bucket)
		if idx >= 0 && idx < TrendBucketCount {
			buckets[idx].SampleCount++
			if s.Success {
				buckets[idx].SuccessCount++
			}
		}
	}

	perf := PerformanceSummary{
		Window:       "24h",
		SampleCount:  total24h,
		SuccessCount: success24h,
	}
	if total24h > 0 {
		perf.SuccessRate = round2(float64(success24h) * 100.0 / float64(total24h))
	}
	if ttftCount > 0 {
		perf.AvgFirstTokenMS = ttftSum / ttftCount
	}
	if latencyCount > 0 {
		perf.AvgLatencyMS = latencySum / latencyCount
	}
	perf.TPS = throughput.rate()
	if perf.TPS == 0 {
		perf.TPSInvalidReason = throughput.reason
	}

	for i := range buckets {
		if buckets[i].SampleCount == 0 {
			buckets[i].Tone = "none"
			continue
		}
		rate := float64(buckets[i].SuccessCount) * 100.0 / float64(buckets[i].SampleCount)
		buckets[i].SuccessRate = round2(rate)
		switch {
		case rate >= 90.0:
			buckets[i].Tone = "ok"
		case rate >= 50.0:
			buckets[i].Tone = "warn"
		default:
			buckets[i].Tone = "down"
		}
	}

	return perf, buckets
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// PerformanceTrendPoint 分桶性能趋势单点（用于 6h / 24h / 7d 折线图与多目标对比）。
type PerformanceTrendPoint struct {
	Timestamp        time.Time `json:"timestamp"`
	SampleCount      int       `json:"sample_count"`
	SuccessCount     int       `json:"success_count"`
	SuccessRate      float64   `json:"success_rate"`
	AvgFirstTokenMS  int64     `json:"avg_first_token_ms"`
	P95FirstTokenMS  int64     `json:"p95_first_token_ms"`
	AvgLatencyMS     int64     `json:"avg_latency_ms"`
	TPS              float64   `json:"tps"`
	TPSInvalidReason string    `json:"tps_invalid_reason,omitempty"`
}

// PerformanceTrendSeries 单目标分桶性能趋势响应。
type PerformanceTrendSeries struct {
	TargetID      uint                    `json:"target_id"`
	Window        string                  `json:"window"`
	BucketMinutes int                     `json:"bucket_minutes"`
	Points        []PerformanceTrendPoint `json:"points"`
}

// NormalizeTrendWindow 解析趋势窗口并返回规范窗口名、总时长、单桶时长和桶数。
func NormalizeTrendWindow(raw string) (window string, span time.Duration, bucket time.Duration, count int) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "6h":
		return "6h", 6 * time.Hour, 10 * time.Minute, 36
	case "7d":
		return "7d", 7 * 24 * time.Hour, 3 * time.Hour, 56
	default:
		return "24h", 24 * time.Hour, 30 * time.Minute, 48
	}
}

// AggregatePerformanceTrend 按指定时间窗口将主动测活样本聚合成对齐的分桶时间序列（纯 Go 内存计算，跨库零方言差异）。
func AggregatePerformanceTrend(samples []storage.ProbeLivenessSample, windowRaw string, now time.Time) (string, int, []PerformanceTrendPoint) {
	window, _, bucketDur, count := NormalizeTrendWindow(windowRaw)
	nowUTC := now.UTC()
	endBucket := nowUTC.Truncate(bucketDur)
	startBucket := endBucket.Add(-time.Duration(count-1) * bucketDur)

	type accum struct {
		samples      int
		success      int
		ttftValues   []int64
		ttftSum      int64
		latencySum   int64
		latencyCount int64
		throughput   livenessThroughput
	}
	buckets := make([]accum, count)

	for _, s := range samples {
		ts := s.ObservedAt.UTC().Truncate(bucketDur)
		idx := int(ts.Sub(startBucket) / bucketDur)
		if idx < 0 || idx >= count {
			continue
		}
		b := &buckets[idx]
		b.samples++
		if !s.Success {
			continue
		}
		b.success++
		if s.FirstTokenMS > 0 {
			b.ttftSum += s.FirstTokenMS
			b.ttftValues = append(b.ttftValues, s.FirstTokenMS)
		}
		if s.LatencyMS > 0 {
			b.latencySum += s.LatencyMS
			b.latencyCount++
		}
		b.throughput.add(s)
	}

	points := make([]PerformanceTrendPoint, count)
	for i := 0; i < count; i++ {
		b := &buckets[i]
		pt := PerformanceTrendPoint{
			Timestamp:    startBucket.Add(time.Duration(i) * bucketDur),
			SampleCount:  b.samples,
			SuccessCount: b.success,
		}
		if b.samples > 0 {
			pt.SuccessRate = round2(float64(b.success) * 100.0 / float64(b.samples))
		}
		if len(b.ttftValues) > 0 {
			pt.AvgFirstTokenMS = b.ttftSum / int64(len(b.ttftValues))
			pt.P95FirstTokenMS = percentileInt64(b.ttftValues, 0.95)
		}
		if b.latencyCount > 0 {
			pt.AvgLatencyMS = b.latencySum / b.latencyCount
		}
		pt.TPS = b.throughput.rate()
		if pt.TPS == 0 {
			pt.TPSInvalidReason = b.throughput.reason
		}
		points[i] = pt
	}
	return window, int(bucketDur / time.Minute), points
}

func percentileInt64(values []int64, p float64) int64 {
	if len(values) == 0 {
		return 0
	}
	cp := make([]int64, len(values))
	copy(cp, values)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if p <= 0 {
		return cp[0]
	}
	if p >= 1 {
		return cp[len(cp)-1]
	}
	idx := int(math.Ceil(float64(len(cp))*p)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}
