package intelligence

import (
	"context"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/storage"
)

func boolRef(v bool) *bool { return &v }
func intRef(v int) *int    { return &v }

func TestDetectorQuietPolicyIsolation(t *testing.T) {
	policy := BackoffPolicyFromConfig(config.IntelligenceConfig{
		QuietHours: config.QuietHoursConfig{
			Enabled: boolRef(true), Timezone: "UTC", Start: "01:00", End: "08:00",
			DetectorMultipliers: map[string]float64{"liveness": 2, "speed": 0, "candy": 4},
		},
		JitterPct: intRef(30),
	})
	three, one := 3.0, 1.0
	anchor := time.Date(2026, 12, 22, 23, 15, 0, 0, time.UTC)
	cfg := storage.ProbeDetectorConfig{
		DetectorKey: DetectorKeyLiveness, IntervalSeconds: 60, NextRunAt: &anchor,
		QuietHours: storage.QuietHoursOverride{Multiplier: &three, Start: "23:00", End: "05:00"},
	}
	result := &DetectorRunResult{Status: storage.IntelligenceStatusNormal}
	next := ComputeNextSchedule(policy, &cfg, result, nil, anchor.Add(7*time.Second), func() float64 { return 1.1 })
	if !next.NextRunAt.Equal(anchor.Add(3 * time.Minute)) {
		t.Fatalf("低谷测活偏离锚点：%v", next.NextRunAt)
	}
	local := policy.Schedule.forDetector(cfg.DetectorKey, cfg.QuietHours)
	for _, test := range []struct {
		offset time.Duration
		want   int
	}{
		{0, 180}, {6 * time.Hour, 180}, {7 * time.Hour, 60},
	} {
		if got := local.EffectiveTrendIntervalSeconds(60, anchor.Add(test.offset)); got != test.want {
			t.Fatalf("跨午夜趋势间隔为 %d，期望 %d", got, test.want)
		}
	}
	if got := policy.Schedule.EffectiveTrendIntervalSeconds(60, anchor); got != 60 {
		t.Fatalf("覆盖影响其他目标：%d", got)
	}
	now := anchor.Add(3 * time.Hour)
	if _, paused := policy.Schedule.forDetector("speed", cfg.SpeedQuietHours).QuietPauseUntil("speed", now, time.Minute, noJitter); !paused {
		t.Fatal("测速未继承全局暂停")
	}
	for _, key := range []string{"speed", "candy", "pelican", "prompt_cache", "lmfpd", "custom_prompt"} {
		p := policy.Schedule.forDetector(key, storage.QuietHoursOverride{Multiplier: &one})
		if got := p.ComputeNormalNextRun(key, 5*time.Minute, nil, now, noJitter); !got.Equal(now.Add(5 * time.Minute)) {
			t.Fatalf("%s 未按原周期执行：%v", key, got)
		}
	}
	if mult, _ := policy.Schedule.DetectorMultiplier("candy"); mult != 4 {
		t.Fatal("全局倍率被目标覆盖污染")
	}
}

func TestQuietHoursLocalBoundaryAcrossDST(t *testing.T) {
	p := SchedulePolicyFromConfig(config.IntelligenceConfig{QuietHours: config.QuietHoursConfig{
		Enabled: boolRef(true), Timezone: "America/New_York", Start: "23:00", End: "07:00",
	}})
	for _, day := range []time.Time{
		time.Date(2026, 3, 8, 5, 0, 0, 0, p.Location),
		time.Date(2026, 11, 1, 5, 0, 0, 0, p.Location),
	} {
		active, start, end := p.QuietWindowBounds(day)
		if !active || start.In(p.Location).Hour() != 23 || end.In(p.Location).Hour() != 7 {
			t.Fatalf("夏令时切换时低谷窗口发生偏移：%v 至 %v", start, end)
		}
	}
}

func TestDetectorQuietOverrideSaveDispatchAndReload(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("detector-limit-test-key-32-bytes")
	stub := &countingStubLLM{}
	svc := NewService(db, cipher, nil, stub, nil)
	target := createLimitTestTarget(t, svc, "低谷测试")
	now := time.Now().UTC()
	start, end := now.Add(-time.Hour).Format("15:04"), now.Add(time.Hour).Format("15:04")
	global := config.IntelligenceConfig{QuietHours: config.QuietHoursConfig{
		Enabled: boolRef(true), Timezone: "UTC", Start: start, End: end, LivenessMultiplier: 2,
	}}
	if err := svc.UpdateBackoffConfig(global); err != nil {
		t.Fatal(err)
	}
	zero, bad := 0.0, 0.5
	input := DetectorConfigInput{
		DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "test", IntervalSeconds: 60,
		QuietHours:      &storage.QuietHoursOverride{Multiplier: &zero},
		SpeedQuietHours: &storage.QuietHoursOverride{Multiplier: &zero, Start: start, End: end},
	}
	save := func() storage.ProbeDetectorConfig {
		t.Helper()
		rows, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{input})
		if err != nil || len(rows) != 1 {
			t.Fatalf("保存失败：%v", err)
		}
		return rows[0]
	}
	save()
	input.QuietHours, input.SpeedQuietHours = nil, nil
	row := save()
	if row.QuietHours.Multiplier == nil || *row.QuietHours.Multiplier != 0 || row.SpeedQuietHours.Start != start {
		t.Fatalf("旧客户端覆盖了原配置：%+v", row)
	}
	for _, invalid := range []storage.QuietHoursOverride{
		{Multiplier: &bad}, {Start: start, End: end}, {Multiplier: &zero, Start: start},
		{Multiplier: &zero, Start: "1:30", End: "02:30"}, {Multiplier: &zero, Start: end, End: end},
	} {
		input.QuietHours = &invalid
		if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{input}); err == nil {
			t.Fatalf("错误接受无效覆盖：%+v", invalid)
		}
	}
	if err := db.Model(&row).Update("next_speed_at", now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	svc.dispatchDueJobs(ctx, ctx, newRunnerSlots(3))
	svc.jobWG.Wait()
	saved, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	_, _, until := svc.currentBackoffPolicy().Schedule.QuietWindowBounds(now)
	if err != nil || stub.calls.Load() != 0 || saved.LastRunAt != nil ||
		saved.NextRunAt == nil || !saved.NextRunAt.Equal(until) || saved.NextSpeedAt == nil || !saved.NextSpeedAt.Equal(until) {
		t.Fatalf("暂停应推迟两条排期且不产生运行记录：%+v，%v", saved, err)
	}
	input.QuietHours = &storage.QuietHoursOverride{}
	row = save()
	if row.QuietHours.Multiplier != nil || row.NextRunAt.After(time.Now()) || !row.NextSpeedAt.Equal(until) {
		t.Fatalf("恢复测活继承时应保留测速暂停：%+v", row)
	}
	if err := svc.UpdateBackoffConfig(config.IntelligenceConfig{}); err != nil {
		t.Fatal(err)
	}
	saved, err = svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil || saved.NextSpeedAt == nil || saved.NextSpeedAt.After(time.Now()) {
		t.Fatalf("关闭总开关后测速仍被旧排期推迟：%+v，%v", saved, err)
	}
	input.SpeedQuietHours = &storage.QuietHoursOverride{}
	if row = save(); row.SpeedQuietHours != (storage.QuietHoursOverride{}) {
		t.Fatalf("测速恢复继承失败：%+v", row)
	}
}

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
