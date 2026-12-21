package intelligence

import (
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/storage"
)

func boolRef(v bool) *bool { return &v }
func intRef(v int) *int    { return &v }

func TestSchedulePolicyQuietHoursWindowAndMultipliers(t *testing.T) {
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	cfg := config.IntelligenceConfig{
		QuietHours: config.QuietHoursConfig{
			Enabled:            boolRef(true),
			Timezone:           "Asia/Shanghai",
			Start:              "01:00",
			End:                "09:00",
			LivenessMultiplier: 3,
			SpeedMultiplier:    4,
			HeavyMultiplier:    2,
			DetectorMultipliers: map[string]float64{
				"candy":   4,
				"pelican": 2,
			},
		},
		JitterPct: intRef(0),
	}
	policy := BackoffPolicyFromConfig(cfg)

	// 高峰期（北京时间 15:00）：全部按原间隔调度。
	peakNow := time.Date(2026, 12, 21, 15, 0, 0, 0, shanghai)
	resOK := &DetectorRunResult{Status: storage.IntelligenceStatusNormal}
	dPeak := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyPelican,
		IntervalSeconds: 7200,
	}, resOK, nil, peakNow, noJitter)
	if !dPeak.NextRunAt.Equal(peakNow.UTC().Add(2 * time.Hour)) {
		t.Fatalf("peak pelican expected +2h, got %v", dPeak.NextRunAt.Sub(peakNow.UTC()))
	}

	// 低谷期（北京时间 02:00）：按分类/检测器覆盖倍率放大。
	valleyNow := time.Date(2026, 12, 22, 2, 0, 0, 0, shanghai)
	dLive := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyLiveness,
		IntervalSeconds: 60,
	}, resOK, nil, valleyNow, noJitter)
	if !dLive.NextRunAt.Equal(valleyNow.UTC().Add(180 * time.Second)) {
		t.Fatalf("valley liveness expected +180s, got %v", dLive.NextRunAt.Sub(valleyNow.UTC()))
	}

	dCandy := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyCandy,
		IntervalSeconds: 900,
	}, resOK, nil, valleyNow, noJitter)
	if !dCandy.NextRunAt.Equal(valleyNow.UTC().Add(60 * time.Minute)) {
		t.Fatalf("valley candy expected +60m (4x), got %v", dCandy.NextRunAt.Sub(valleyNow.UTC()))
	}

	dPelican := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyPelican,
		IntervalSeconds: 7200,
	}, resOK, nil, valleyNow, noJitter)
	if !dPelican.NextRunAt.Equal(valleyNow.UTC().Add(4 * time.Hour)) {
		t.Fatalf("valley pelican expected +4h (2x), got %v", dPelican.NextRunAt.Sub(valleyNow.UTC()))
	}

	dCache := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyPromptCache,
		IntervalSeconds: 3600,
	}, resOK, nil, valleyNow, noJitter)
	if !dCache.NextRunAt.Equal(valleyNow.UTC().Add(2 * time.Hour)) {
		t.Fatalf("valley prompt_cache expected +2h (heavyMultiplier 2x), got %v", dCache.NextRunAt.Sub(valleyNow.UTC()))
	}

	speedNext := policy.Schedule.NextSpeedRunAt(30*time.Minute, valleyNow, noJitter)
	if !speedNext.Equal(valleyNow.UTC().Add(2 * time.Hour)) {
		t.Fatalf("valley speed expected +2h (4x), got %v", speedNext.Sub(valleyNow.UTC()))
	}

	// 低谷边界封顶：07:30 跑完 2h pelican（低谷 4h 会落到 11:30），应封顶到 max(09:00, 07:30+2h)=09:30。
	nearEnd := time.Date(2026, 12, 22, 7, 30, 0, 0, shanghai)
	dNearEnd := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyPelican,
		IntervalSeconds: 7200,
	}, resOK, nil, nearEnd, noJitter)
	wantNearEnd := time.Date(2026, 12, 22, 9, 30, 0, 0, shanghai).UTC()
	if !dNearEnd.NextRunAt.Equal(wantNearEnd) {
		t.Fatalf("near-end pelican expected cap at %s, got %s", wantNearEnd, dNearEnd.NextRunAt)
	}

	// 06:30 跑完 1h candy（低谷 4h 会落到 10:30），应封顶到低谷结束时刻 09:00。
	earlyNearEnd := time.Date(2026, 12, 22, 6, 30, 0, 0, shanghai)
	dEarlyCap := ComputeNextSchedule(policy, &storage.ProbeDetectorConfig{
		DetectorKey:     DetectorKeyCandy,
		IntervalSeconds: 3600,
	}, resOK, nil, earlyNearEnd, noJitter)
	wantQuietEnd := time.Date(2026, 12, 22, 9, 0, 0, 0, shanghai).UTC()
	if !dEarlyCap.NextRunAt.Equal(wantQuietEnd) {
		t.Fatalf("valley candy crossing quiet end expected %s, got %s", wantQuietEnd, dEarlyCap.NextRunAt)
	}
}

func TestSchedulePolicyCrossMidnightAndQuietPause(t *testing.T) {
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	sp := SchedulePolicyFromConfig(config.IntelligenceConfig{
		QuietHours: config.QuietHoursConfig{
			Enabled:  boolRef(true),
			Timezone: "Asia/Shanghai",
			Start:    "23:00",
			End:      "07:00",
			DetectorMultipliers: map[string]float64{
				"pelican": 0, // 低谷暂停
			},
		},
		JitterPct: intRef(10),
	})

	// 23:30 位于跨午夜窗口内，结束时间为次日 07:00。
	tLate := time.Date(2026, 12, 21, 23, 30, 0, 0, shanghai)
	active, _, endUTC := sp.QuietWindowBounds(tLate)
	wantEnd := time.Date(2026, 12, 22, 7, 0, 0, 0, shanghai).UTC()
	if !active || !endUTC.Equal(wantEnd) {
		t.Fatalf("23:30 expected active with end=%s, got active=%v end=%s", wantEnd, active, endUTC)
	}

	pauseUntil, paused := sp.QuietPauseUntil(DetectorKeyPelican, tLate, 2*time.Hour, noJitter)
	if !paused || !pauseUntil.Equal(wantEnd) {
		t.Fatalf("pelican pause expected %s, got paused=%v until=%s", wantEnd, paused, pauseUntil)
	}

	// 02:30 同样在跨午夜窗口内，结束时间仍为当日 07:00。
	tAfterMidnight := time.Date(2026, 12, 22, 2, 30, 0, 0, shanghai)
	active2, _, endUTC2 := sp.QuietWindowBounds(tAfterMidnight)
	if !active2 || !endUTC2.Equal(wantEnd) {
		t.Fatalf("02:30 expected active with end=%s, got active=%v end=%s", wantEnd, active2, endUTC2)
	}

	// 07:00 整点已退出低谷。
	if active3, _, _ := sp.QuietWindowBounds(wantEnd); active3 {
		t.Fatalf("07:00 exact should be outside quiet window")
	}
}

func TestSchedulePolicyJitterPreservesLivenessAndJittersHeavy(t *testing.T) {
	sp := SchedulePolicyFromConfig(config.IntelligenceConfig{
		JitterPct: intRef(10),
	})
	planned := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	finished := planned.Add(5 * time.Second)
	highJitter := func() float64 { return 1.1 }
	lowJitter := func() float64 { return 0.9 }

	// liveness 绝不加抖动，保持 drift-free 锚点防止 60s 格跳过整分钟。
	liveNext := sp.ComputeNormalNextRun(DetectorKeyLiveness, 60*time.Second, &planned, finished, highJitter)
	if !liveNext.Equal(planned.Add(60 * time.Second)) {
		t.Fatalf("liveness must stay drift-free without jitter, got %s", liveNext)
	}

	// candy 高低抖动分别落在 +10% 与 -10%。
	candyHigh := sp.ComputeNormalNextRun(DetectorKeyCandy, 1000*time.Second, &planned, finished, highJitter)
	if !candyHigh.Equal(finished.Add(1100 * time.Second)) {
		t.Fatalf("candy high jitter expected +1100s, got %v", candyHigh.Sub(finished))
	}
	candyLow := sp.ComputeNormalNextRun(DetectorKeyCandy, 1000*time.Second, &planned, finished, lowJitter)
	if !candyLow.Equal(finished.Add(900 * time.Second)) {
		t.Fatalf("candy low jitter expected +900s, got %v", candyLow.Sub(finished))
	}

	// 默认随机抖动 50 次采样均落在 [900s, 1100s]。
	for i := 0; i < 50; i++ {
		n := sp.ComputeNormalNextRun(DetectorKeyPelican, 1000*time.Second, nil, finished, nil)
		d := n.Sub(finished)
		if d < 900*time.Second || d > 1100*time.Second {
			t.Fatalf("random jitter out of [900s, 1100s]: %v", d)
		}
	}
}

func TestSchedulePolicyEffectiveTrendIntervalSmoothTransition(t *testing.T) {
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	sp := SchedulePolicyFromConfig(config.IntelligenceConfig{
		QuietHours: config.QuietHoursConfig{
			Enabled:            boolRef(true),
			Timezone:           "Asia/Shanghai",
			Start:              "01:00",
			End:                "09:00",
			LivenessMultiplier: 3,
		},
	})

	// 03:00 低谷中 -> 180s
	if got := sp.EffectiveTrendIntervalSeconds(60, time.Date(2026, 12, 22, 3, 0, 0, 0, shanghai)); got != 180 {
		t.Fatalf("03:00 expected 180s, got %d", got)
	}
	// 09:30 刚出低谷 30 分钟，正常 60 格窗口（08:30~09:30）仍覆盖低谷 -> 仍用 180s 避免灰格锯齿
	if got := sp.EffectiveTrendIntervalSeconds(60, time.Date(2026, 12, 22, 9, 30, 0, 0, shanghai)); got != 180 {
		t.Fatalf("09:30 transition expected 180s, got %d", got)
	}
	// 10:05 离开低谷超过 60 分钟 -> 恢复 60s
	if got := sp.EffectiveTrendIntervalSeconds(60, time.Date(2026, 12, 22, 10, 5, 0, 0, shanghai)); got != 60 {
		t.Fatalf("10:05 peak expected 60s, got %d", got)
	}
}
