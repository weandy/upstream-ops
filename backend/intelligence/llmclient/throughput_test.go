package llmclient

import (
	"math"
	"strings"
	"testing"
	"time"
)

// 用相对到达时间回放，不依赖网络、调度精度或原文。
func replayReads(firstMS int64, tokens int, reads []visibleRead) *Response {
	res := responseFromReads(firstMS, tokens, reads)
	finalizeResponseMetrics(res)
	return res
}

func responseFromReads(firstMS int64, tokens int, reads []visibleRead) *Response {
	start := time.UnixMilli(firstMS)
	res := &Response{
		Complete: true, OutputTokens: tokens, FirstVisibleTextMS: firstMS,
		FirstVisibleAt: start, LastVisibleAt: start.Add(time.Duration(reads[len(reads)-1].relUS) * time.Microsecond),
		visibleReads: reads, VisibleChunkCount: len(reads), FirstVisibleBytes: reads[0].visBytes,
	}
	var gaps []int64
	for i, read := range reads {
		res.VisibleBytes += read.visBytes
		res.MaxVisibleChunkBytes = max(res.MaxVisibleChunkBytes, read.visBytes)
		if i > 0 {
			gaps = append(gaps, read.relUS-reads[i-1].relUS)
		}
	}
	res.Content = strings.Repeat("x", res.VisibleBytes)
	res.summarizeGaps(gaps)
	return res
}

func uniformReads(count int, spanUS int64) []visibleRead {
	reads := make([]visibleRead, count)
	for i := range reads {
		reads[i] = visibleRead{int64(i) * spanUS / int64(max(1, count-1)), 1}
	}
	return reads
}

func TestWaterfallFlushes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		firstMS int64
		tokens  int
		reads   []visibleRead
		peak    float64
	}{
		{"#13 long", 15370, 600, uniformReads(392, 83_330), 1},
		{"#12 short", 3688, 120, []visibleRead{{0, 2}, {130_000, 450}, {273_000, 539}, {360_660, 9}}, 0.989},
		{"#11 short", 4981, 134, uniformReads(14, 39_800), 1},
		{"#14 short", 7323, 138, uniformReads(14, 60_500), 1},
		{"#12 fast", 1500, 60, uniformReads(5, 221_000), 0.8},
		{"sub 250 ms", 900, 60, uniformReads(4, 249_999), 0.75},
		{"9 ms", 100, 25, uniformReads(8, 9_000), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := replayReads(tc.firstMS, tc.tokens, tc.reads)
			if res.StreamVerdict != "suspect_buffered" || res.TPSInvalidReason != "suspect_buffered" || res.TPS != 0 ||
				res.Peak200Ratio != tc.peak || res.VisibleSpanUS != tc.reads[len(tc.reads)-1].relUS || res.DeliveryGroupCount == 0 {
				t.Fatalf("flush: %+v", res)
			}
		})
	}
}

func TestWaterfallMissingUsage(t *testing.T) {
	res := replayReads(15370, 0, uniformReads(392, 83_330))
	if res.StreamVerdict != "suspect_buffered" || res.TPSInvalidReason != "estimated_usage" || res.TPS != 0 || res.Peak200Ratio != 1 {
		t.Fatalf("missing usage: %+v", res)
	}
}

func TestEstimatedUsagePeakThreshold(t *testing.T) {
	for _, size := range []int{399, 400} {
		reads := []visibleRead{{0, 20}, {100_000, 300}, {200_000, 20}, {300_000, size - 340}}
		res := replayReads(900, 0, reads)
		if res.TPSInvalidReason != "estimated_usage" || res.Peak200Ratio < 0.80 || (res.StreamVerdict == "suspect_buffered") != (size >= 400) {
			t.Fatalf("%d bytes: %+v", size, res)
		}
	}
}

func TestWaterfallBatchedStreams(t *testing.T) {
	// 按实测组数、跨度、集中度和密集读取比例构造分批流。首组更大，组内拆包不应放大 TPS。
	for _, tc := range []struct {
		name                                string
		groups, batches, firstBytes, tokens int
		spanUS                              int64
		burst, peak, minTPS, maxTPS         float64
	}{
		{"#12 long", 51, 288, 444, 560, 5_310_270, 0.826, 0.10, 95, 100},
		{"#9 long", 92, 317, 185, 635, 11_240_530, 0.712, 0.031, 55, 58},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads []visibleRead
			for i, group := range uniformReads(tc.groups, tc.spanUS) {
				size := 100
				if i == 0 {
					size = tc.firstBytes
				}
				count := (i+1)*tc.batches/tc.groups - len(reads)
				for j := 0; j < count; j++ {
					reads = append(reads, visibleRead{group.relUS, (j+1)*size/count - j*size/count})
				}
			}
			res := replayReads(1550, tc.tokens, reads)
			if res.DeliveryGroupCount != tc.groups || math.Abs(res.Sub5msBurstRatio-tc.burst) > 0.001 || math.Abs(res.Peak200Ratio-tc.peak) > 0.001 ||
				res.TPS < tc.minTPS || res.TPS > tc.maxTPS || res.TPSQuality != "high" || res.StreamVerdict != "genuine_sse" || res.TPSInvalidReason != "" {
				t.Fatalf("batched stream: %+v", res)
			}
		})
	}
}

func TestSteadyThroughput260Words(t *testing.T) {
	// 约 260 词，310 个可见 token，每 20 ms 到达一个。两端停顿不进入中段斜率。
	reads := uniformReads(310, 6_180_000)
	for i := 1; i < len(reads); i++ {
		reads[i].relUS += 1_000_000
	}
	reads[309].relUS += 2_000_000
	res := replayReads(2000, 310, reads)
	// 第 62 到 264 批共有 202 个等长区间，阶梯函数的精确斜率为 50*(1-1/202²)。
	want := 50 * (1 - 1.0/(202*202))
	if math.Abs(res.TPS-want) > 1e-9 || res.SteadySpanUS != 4_040_000 || res.SteadyActiveBuckets != 41 ||
		res.DeliveryGroupCount != 310 || res.StreamVerdict != "genuine_sse" || res.TPSQuality != "high" {
		t.Fatalf("steady stream: %+v", res)
	}
}

func TestSteadyThroughputHighSpeedBatched(t *testing.T) {
	// 300 个可见 token，每 160ms 到达一批，中段第 3 至 10 批占 8 个活跃桶。
	reads := uniformReads(11, 1_600_000)
	res := replayReads(12_000, 300, reads)
	if res.StreamVerdict != "genuine_sse" || res.TPSQuality != "high" || res.TPSInvalidReason != "" ||
		res.Peak200Ratio >= 0.50 || res.SteadyActiveBuckets != 8 || res.TPS < 160 || res.TPS > 200 {
		t.Fatalf("high-speed batched stream: %+v", res)
	}
}

func TestSteadyThroughput500TPS(t *testing.T) {
	for _, tokens := range []int{300, 350} {
		res := replayReads(900, tokens, uniformReads(tokens, int64(tokens-1)*2_000))
		if res.StreamVerdict != "genuine_sse" || res.TPSQuality != "high" || res.TPSInvalidReason != "" || math.Abs(res.TPS-500) > 0.1 {
			t.Fatalf("%d tokens at 500 tok/s: %+v", tokens, res)
		}
	}
}

func TestSteadyThroughputLargeEndpoints(t *testing.T) {
	reads := []visibleRead{{0, 148}, {250_000, 1}, {500_000, 2}, {750_000, 1}, {1_000_000, 148}}
	res := replayReads(900, 300, reads)
	if res.steadyInnerRatio != 4.0/300 || res.Peak200Ratio >= 0.50 || res.TPSInvalidReason != "insufficient_steady_window" || res.TPS != 0 {
		t.Fatalf("large endpoints: %+v", res)
	}
}

func TestSteadyThroughputPartiallyBuffered(t *testing.T) {
	// 复现 #13 R1 的集中度、总跨度和稳态跨度。
	reads := []visibleRead{{0, 150}, {101_000, 100}, {180_000, 415}, {225_000, 20}, {310_000, 65}, {377_000, 110}, {527_000, 140}}
	res := replayReads(900, 300, reads)
	if res.Peak200Ratio != 0.665 || res.VisibleSpanUS != 527_000 || res.SteadySpanUS != 276_000 ||
		res.TPSInvalidReason != "insufficient_steady_window" || res.TPS != 0 {
		t.Fatalf("partially buffered: %+v", res)
	}
}

func TestSteadyWindowLimits(t *testing.T) {
	boundary := []visibleRead{{0, 15}, {100_000, 23}, {220_000, 10}, {340_000, 10}, {460_000, 28}, {550_000, 14}}
	accepted := replayReads(900, 100, boundary)
	if accepted.TPSQuality != "high" || accepted.SteadySpanUS != 360_000 || accepted.SteadyActiveBuckets != 4 || accepted.steadyInnerRatio != 0.20 {
		t.Fatalf("minimum steady window: %+v", accepted)
	}
	concentrated := uniformReads(101, 10_000_000)
	concentrated[0].visBytes = 96 // 首个 200 ms 恰好占 98/196。
	for _, reads := range [][]visibleRead{
		uniformReads(100, 549_999), // 总跨度不足 550ms
		uniformReads(101, 553_845), // 中段 359999 微秒
		uniformReads(3, 3_000_000), // 中段活跃桶不足 4
		concentrated,
	} {
		res := replayReads(900, 100, reads)
		if res.TPSInvalidReason != "insufficient_steady_window" || res.TPS != 0 || res.TPSQuality != "low" ||
			res.Peak200Ratio == 0 || res.SteadySpanUS == 0 || res.DeliveryGroupCount == 0 {
			t.Fatalf("window: %+v", res)
		}
	}
	res := replayReads(900, 25, []visibleRead{{0, 4}, {19_999, 4}, {39_999, 4}, {200_000, 4}, {300_000, 5}})
	if res.DeliveryGroupCount != 4 || res.Peak200Ratio != 16.0/21 || res.TPSQuality != "normal" || res.TPS != 20e6/300_000 {
		t.Fatalf("short fallback: %+v", res)
	}
}
