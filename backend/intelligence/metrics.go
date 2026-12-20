package intelligence

import (
	"math"
	"sort"
	"strings"
	"time"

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
	SpeedSummary
	Window          string  `json:"window"`
	SampleCount     int     `json:"sample_count"`
	SuccessCount    int     `json:"success_count"`
	SuccessRate     float64 `json:"success_rate"`
	AvgFirstTokenMS int64   `json:"avg_first_token_ms"`
	AvgLatencyMS    int64   `json:"avg_latency_ms"`
	TPSStats
}

// AvailabilityBucket 单分钟可用率趋势桶。
type AvailabilityBucket struct {
	Timestamp    time.Time `json:"timestamp"`
	SampleCount  int       `json:"sample_count"`
	SuccessCount int       `json:"success_count"`
	SuccessRate  float64   `json:"success_rate"`
	Tone         string    `json:"tone"` // ok | warn | down | none
}

// SpeedSummary 仅统计标准测速。两种流式占比的分母均为测速成功次数。
type SpeedSummary struct {
	SpeedTotal                   int     `json:"speed_total"`
	SpeedSuccess                 int     `json:"speed_success"`
	SpeedGenuineCount            int     `json:"speed_genuine_count"`
	SpeedSuspectBufferedCount    int     `json:"speed_suspect_buffered_count"`
	SpeedBufferedCount           int     `json:"speed_buffered_count"`
	SpeedInsufficientSteadyCount int     `json:"speed_insufficient_steady_count"`
	SpeedGenuineRate             float64 `json:"speed_genuine_rate"`
	SpeedBufferedRate            float64 `json:"speed_buffered_rate"`
	SpeedSteadyTPSP50            float64 `json:"speed_steady_tps_p50"`
	SpeedE2ETPSP50               float64 `json:"speed_e2e_tps_p50"`
	SpeedTTFTP50MS               int64   `json:"speed_ttft_p50_ms"`
	SpeedTTFTP95MS               int64   `json:"speed_ttft_p95_ms"`
}

type speedAccumulator struct {
	SpeedSummary
	steady, e2e []float64
	ttft        []int64
}

func (a *speedAccumulator) add(s storage.ProbeLivenessSample) {
	a.SpeedTotal++
	if !s.Success {
		return
	}
	a.SpeedSuccess++
	if s.StreamVerdict == "genuine_sse" {
		a.SpeedGenuineCount++
		if s.TPSQuality == "high" && s.TPS > 0 && !math.IsInf(s.TPS, 0) {
			a.steady = append(a.steady, s.TPS)
		}
	}
	switch {
	case s.StreamVerdict == "buffered":
		a.SpeedBufferedCount++
	case s.StreamVerdict == "suspect_buffered" || s.TPSInvalidReason == "suspect_buffered":
		a.SpeedSuspectBufferedCount++
	case s.TPSInvalidReason == "insufficient_steady_window":
		a.SpeedInsufficientSteadyCount++
	}
	if s.VisibleTokens > 0 && s.LatencyMS > 0 && s.TPSInvalidReason != "hidden_reasoning_unsplit" {
		a.e2e = append(a.e2e, float64(s.VisibleTokens)*1000/float64(s.LatencyMS))
	}
	if s.FirstTokenMS > 0 {
		a.ttft = append(a.ttft, s.FirstTokenMS)
	}
}

func medianTPS(rates []float64) float64 {
	n := len(rates)
	if n == 0 {
		return 0
	}
	sort.Float64s(rates)
	return round2((rates[(n-1)/2] + rates[n/2]) / 2)
}

func (a *speedAccumulator) summary() SpeedSummary {
	out := a.SpeedSummary
	if out.SpeedSuccess > 0 {
		out.SpeedGenuineRate = round2(float64(out.SpeedGenuineCount) * 100 / float64(out.SpeedSuccess))
		out.SpeedBufferedRate = round2(float64(out.SpeedSuspectBufferedCount+out.SpeedBufferedCount) * 100 / float64(out.SpeedSuccess))
	}
	out.SpeedSteadyTPSP50 = medianTPS(a.steady)
	out.SpeedE2ETPSP50 = medianTPS(a.e2e)
	out.SpeedTTFTP50MS = percentileInt64(a.ttft, 0.5)
	out.SpeedTTFTP95MS = percentileInt64(a.ttft, 0.95)
	return out
}

// TPSStats 的覆盖率与攒包次数均按选用的测速来源计算。
type TPSStats struct {
	TPS                  float64 `json:"tps"`
	TPSP50               float64 `json:"tps_p50"`
	TPSWeighted          float64 `json:"tps_weighted"`
	TPSSource            string  `json:"tps_source,omitempty"`
	TPSValidSamples      int     `json:"tps_valid_samples"`
	TPSTotalSamples      int     `json:"tps_total_samples"`
	SuspectBufferedCount int     `json:"suspect_buffered_count"`
	TPSInvalidReason     string  `json:"tps_invalid_reason,omitempty"`
}

type throughputGroup struct {
	buffered                int
	total                   int
	rates                   []float64
	weightedSum, durationUS float64
	lastInvalid             time.Time
	reason                  string
}

type livenessThroughput struct {
	speed, live, legacy throughputGroup
	standard            speedAccumulator
}

func (t *livenessThroughput) add(s storage.ProbeLivenessSample) {
	group := &t.live
	if s.ProbeKind == storage.ProbeKindSpeed {
		group = &t.speed
		t.standard.add(s)
	} else if s.MetricsVersion < 2 {
		group = &t.legacy
	}
	group.total++
	reason := s.TPSInvalidReason
	if s.StreamVerdict == "suspect_buffered" || reason == "suspect_buffered" {
		reason = "suspect_buffered"
	} else if s.StreamVerdict == "buffered" {
		reason = "buffered"
	}
	if reason == "suspect_buffered" || reason == "buffered" {
		group.buffered++
	}
	if s.LegacyShortSpan() && reason == "" {
		reason = "span_too_short"
	}
	if reason != "" {
		if !s.ObservedAt.Before(group.lastInvalid) {
			group.reason, group.lastInvalid = reason, s.ObservedAt
		}
		return
	}
	if !s.Success || s.TPSQuality == "low" || s.TPS <= 0 || math.IsInf(s.TPS, 0) || math.IsNaN(s.TPS) {
		return
	}
	duration := float64(s.VisibleSpanUS)
	if s.TPSQuality == "high" && s.SteadySpanUS > 0 {
		duration = float64(s.SteadySpanUS)
	}
	if duration <= 0 {
		duration = float64(s.GenerationMS) * 1000
	}
	if s.MetricsVersion < 2 && duration <= 0 && s.OutputTokens > 0 && s.FirstTokenMS > 0 && s.LatencyMS > s.FirstTokenMS {
		duration = float64(s.OutputTokens) * 1e6 / s.TPS
		if duration < 120000 {
			return
		}
	}
	if duration <= 0 {
		return
	}
	group.rates = append(group.rates, s.TPS)
	group.weightedSum += s.TPS * duration
	group.durationUS += duration
}

func (t *livenessThroughput) stats() TPSStats {
	group, source := &t.live, storage.ProbeKindLiveness
	switch {
	case t.speed.total > 0:
		group, source = &t.speed, storage.ProbeKindSpeed
	case t.live.total == 0 && t.legacy.total > 0:
		group, source = &t.legacy, "legacy"
	case t.live.total == 0:
		return TPSStats{}
	}
	n := len(group.rates)
	stats := TPSStats{TPSSource: source, TPSValidSamples: n, TPSTotalSamples: group.total, SuspectBufferedCount: group.buffered}
	if n == 0 {
		stats.TPSInvalidReason = group.reason
		return stats
	}
	stats.TPSP50 = medianTPS(group.rates)
	stats.TPSWeighted = round2(group.weightedSum / group.durationUS)
	stats.TPS = stats.TPSP50
	// 仅有历史样本时保留旧接口的加权值。
	if source == "legacy" {
		stats.TPS = stats.TPSWeighted
	}
	return stats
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
		if s.ProbeKind == storage.ProbeKindSpeed || s.ObservedAt.After(nowUTC) {
			continue
		}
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
		if ts.After(nowUTC) {
			continue
		}
		if !ts.Before(cutoff24h) {
			throughput.add(s)
		}
		if s.ProbeKind == storage.ProbeKindSpeed {
			continue
		}
		if !ts.Before(cutoff24h) {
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
			}
		}

		if ts.Before(start) {
			continue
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
	perf.TPSStats = throughput.stats()
	perf.SpeedSummary = throughput.standard.summary()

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
	SpeedSummary
	Timestamp       time.Time `json:"timestamp"`
	SampleCount     int       `json:"sample_count"`
	SuccessCount    int       `json:"success_count"`
	SuccessRate     float64   `json:"success_rate"`
	AvgFirstTokenMS int64     `json:"avg_first_token_ms"`
	P95FirstTokenMS int64     `json:"p95_first_token_ms"`
	AvgLatencyMS    int64     `json:"avg_latency_ms"`
	TPSStats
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
		return "6h", 6 * time.Hour, 15 * time.Minute, 24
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
		if s.ObservedAt.After(nowUTC) {
			continue
		}
		b.throughput.add(s)
		if s.ProbeKind == storage.ProbeKindSpeed {
			continue
		}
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
		pt.TPSStats = b.throughput.stats()
		pt.SpeedSummary = b.throughput.standard.summary()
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
