package storage

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProbeTargetPricingAndTags(t *testing.T) {
	repo := NewProbeTargets(openTestDB(t))
	long := strings.Repeat("测", 32)
	target := &ProbeTarget{Name: "pricing", Slug: "pricing", PriceMultiplier: 0.02,
		Tags: []string{"  自用  ", "", "自用", long + "试", long, "a", "b", "c", "d", "e", "f", "g"}}
	if err := repo.Create(target); err != nil {
		t.Fatal(err)
	}
	saved, err := repo.FindByID(target.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"自用", long, "a", "b", "c", "d", "e", "f"}
	if !slices.Equal(saved.Tags, want) || saved.PriceMultiplier != 0.02 || saved.RechargeRate != 1 || saved.RechargeRateMode != "auto" {
		t.Fatalf("unexpected defaults or tags: %+v", saved)
	}
	raw, err := json.Marshal(saved)
	if err != nil || !strings.Contains(string(raw), `"tags":[`) || strings.Contains(string(raw), "TagsJSON") {
		t.Fatalf("unexpected projection: %s, %v", raw, err)
	}
	saved.Tags = nil
	if err := repo.Update(saved); err != nil {
		t.Fatal(err)
	}
	saved, err = repo.FindBySlug("pricing")
	if err != nil || len(saved.Tags) != 0 {
		t.Fatalf("clear tags: %+v %v", saved, err)
	}
}

func TestIntelligenceRunHistoryFilters(t *testing.T) {
	repo := NewProbeIntelligenceRuns(openTestDB(t))
	at := time.Now().UTC()
	appendRun := func(targetID uint, model, status, detail string, reused *uint) {
		t.Helper()
		if err := repo.Append(&ProbeIntelligenceRun{
			TargetID: targetID, DetectorKey: "prompt_cache", ModelName: model, Status: status,
			DetailJSON: detail, ReusedFromRunID: reused, ObservedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	reused := uint(7)
	appendRun(1, "model", IntelligenceStatusSuspected, `{"schema_version":2,"protocol":"openai_chat","trigger":"manual","metrics":{"cache_available":true,"warm_rounds_hit":1,"warm_rounds_completed":3},"rounds":[{"kind":"warm","cache_read_field_present":true,"cache_read_tokens":1500}]}`, nil)
	appendRun(1, "model", IntelligenceStatusNormal, `{"schema_version":2,"protocol":"openai_responses","metrics":{"cache_available":true},"rounds":[{"cache_read_field_present":true}]}`, &reused)
	appendRun(2, "model", IntelligenceStatusNormal, `{"schema_version":2,"protocol":"anthropic","metrics":{"cache_available":true},"rounds":[{"cache_read_field_present":true}]}`, nil)
	appendRun(1, "other", IntelligenceStatusSuspected, `{"schema_version":1,"protocol":"anthropic","verdict":"degraded_sticky","metrics":{"cache_available":true},"rounds":[{"kind":"warm","echo_ok":true,"cache_read_tokens":1500,"net_cache_read_tokens":1400}]}`, nil)
	appendRun(1, "model", IntelligenceStatusSuspected, `{"schema_version":2,"protocol":"anthropic","reason_code":"zero_hit","rounds":[{"kind":"warm","cache_read_field_present":true,"cache_read_tokens":0}]}`, nil)
	appendRun(1, "model", IntelligenceStatusNormal, "invalid legacy detail", nil)
	appendRun(1, "legacy-write", IntelligenceStatusSuspected, `{"schema_version":1,"protocol":"anthropic","metrics":{"cache_available":true},"rounds":[{"kind":"cold","cache_creation_tokens":1600,"cache_read_tokens":0}]}`, nil)
	appendRun(1, "legacy-suspicious", IntelligenceStatusSuspected, `{"schema_version":1,"protocol":"anthropic","verdict":"fake_hit_suspected","metrics":{"cache_available":true},"rounds":[{"kind":"warm","echo_ok":true,"cache_read_tokens":1600,"net_cache_read_tokens":1600}]}`, nil)

	for _, tc := range []struct {
		target          uint
		model, protocol string
		want            PromptCacheHistory
	}{
		{1, "model", "openai_chat", PromptCacheHistory{HitSeen: true, FieldSeen: true}},
		{1, "model", "anthropic", PromptCacheHistory{FieldSeen: true}},
		{1, "model", "openai_responses", PromptCacheHistory{}},
		{1, "MODEL", "openai_chat", PromptCacheHistory{}},
		{1, "legacy-write", "anthropic", PromptCacheHistory{}},
		{1, "legacy-suspicious", "anthropic", PromptCacheHistory{FieldSeen: true}},
		{1, "other", "anthropic", PromptCacheHistory{HitSeen: true, FieldSeen: true}},
		{2, "model", "anthropic", PromptCacheHistory{HitSeen: true, FieldSeen: true}},
	} {
		got, err := repo.FindPromptCacheHistory(tc.target, "prompt_cache", tc.model, tc.protocol)
		if err != nil || got != tc.want {
			t.Fatalf("history %v: got %v err %v", tc, got, err)
		}
	}

	appendRun(1, "model", IntelligenceStatusUnobservable, `{"trigger":"scheduled"}`, nil)
	for range 20 {
		appendRun(1, "model", IntelligenceStatusNormal, `{"trigger":"manual"}`, nil)
	}
	appendRun(1, "model", IntelligenceStatusSuspected, `{"trigger":"scheduled"}`, nil)
	got, err := repo.ListRecentScheduledStatuses(1, "prompt_cache", 2)
	if err != nil || len(got) != 2 || got[0] != IntelligenceStatusSuspected || got[1] != IntelligenceStatusUnobservable {
		t.Fatalf("unexpected scheduled history: %v, %v", got, err)
	}
}

func TestDetectorQuietHoursMigration(t *testing.T) {
	db := openTestDB(t)
	for _, col := range []string{"quiet_mode", "quiet_interval_seconds", "speed_quiet_mode", "speed_quiet_interval_seconds"} {
		if err := db.Exec("ALTER TABLE probe_detector_configs DROP COLUMN " + col).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, prefix := range []string{"quiet_", "speed_quiet_"} {
		for _, column := range []string{"multiplier REAL", "start TEXT NOT NULL DEFAULT ''", "end TEXT NOT NULL DEFAULT ''"} {
			if err := db.Exec("ALTER TABLE probe_detector_configs ADD COLUMN " + prefix + column).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Exec(`INSERT INTO probe_detector_configs
		(target_id, detector_key, interval_seconds, enabled, quiet_multiplier, quiet_start, quiet_end, speed_quiet_multiplier)
		VALUES (1, 'liveness', 120, true, 0, '23:00', '07:00', 2)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	repo := NewProbeDetectorConfigs(db)
	row, err := repo.Find(1, "liveness")
	if err != nil || row.QuietHours != (QuietHoursOverride{}) || row.SpeedQuietHours != (QuietHoursOverride{}) || row.IntervalSeconds != 120 {
		t.Fatalf("旧配置迁移后未默认继承全局：%+v，%v", row, err)
	}
	now := time.Now().UTC()
	if ok, err := repo.AdvanceDueSchedule(*row, now, now.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("无法领取缺少更新时间的旧配置：%v", err)
	}
	row.QuietHours = QuietHoursOverride{Mode: "pause"}
	row.SpeedQuietHours = QuietHoursOverride{Mode: "interval", IntervalSeconds: 7200}
	if err := repo.Upsert(row); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	row, err = repo.Find(1, "liveness")
	if err != nil || row.QuietHours.Mode != "pause" || row.SpeedQuietHours.Mode != "interval" || row.SpeedQuietHours.IntervalSeconds != 7200 {
		t.Fatalf("重复迁移丢失了独立配置：%+v，%v", row, err)
	}
}

func TestLivenessGenerationDurationMigration(t *testing.T) {
	db := openTestDB(t)
	for _, column := range []string{"tps_invalid_reason", "generation_ms", "probe_kind", "metrics_version", "visible_span_us", "stream_verdict",
		"peak200_ratio", "delivery_group_count", "steady_span_us"} {
		if err := db.Exec("ALTER TABLE probe_liveness_samples DROP COLUMN " + column).Error; err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().UTC()
	err := db.Exec(`INSERT INTO probe_liveness_samples (target_id, success, first_token_ms, latency_ms, output_tokens, tps, observed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, 1, true, 800, 1200, 20, 50, at).Error
	if err != nil {
		t.Fatal(err)
	}
	if err = AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	repo := NewProbeLivenessSamples(db)
	sample := &ProbeLivenessSample{TargetID: 1, Success: true, FirstTokenMS: 500, LatencyMS: 1300,
		ProbeKind: ProbeKindSpeed, MetricsVersion: 2, VisibleSpanUS: 200123, StreamVerdict: "genuine_sse",
		GenerationMS: 200, OutputTokens: 21, TPS: 100, ObservedAt: at.Add(time.Minute)}
	if err = repo.Append(sample); err != nil {
		t.Fatal(err)
	}
	samples, err := repo.ListByTargetSince(1, at.Add(-time.Second))
	if err != nil || len(samples) != 2 || samples[0].GenerationMS != 0 || samples[0].TPS != 50 || samples[0].TPSInvalidReason != "" ||
		samples[0].ProbeKind != ProbeKindLiveness || samples[0].MetricsVersion != 0 || samples[0].VisibleSpanUS != 0 ||
		samples[0].HeadersMS != 0 || samples[0].FirstVisibleTextMS != 0 || samples[0].ServiceTier != "" ||
		samples[0].RequestIDShape != "" || samples[0].Trigger != "" || samples[0].UsageEstimated ||
		samples[0].Peak200Ratio != 0 || samples[0].DeliveryGroupCount != 0 || samples[0].SteadySpanUS != 0 ||
		samples[1].ProbeKind != ProbeKindSpeed || samples[1].MetricsVersion != 2 || samples[1].VisibleSpanUS != 200123 || samples[1].StreamVerdict != "genuine_sse" ||
		samples[1].GenerationMS != 200 || samples[1].TPS != 100 {
		t.Fatal(samples, err)
	}
	missing := &ProbeLivenessSample{TargetID: 1, Success: true, TPSInvalidReason: "buffered", ObservedAt: at.Add(2 * time.Minute)}
	if err := repo.Append(missing); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListRecentByTarget(1, 1)
	if err != nil || len(got) != 1 || got[0].TPSInvalidReason != "buffered" {
		t.Fatal(got, err)
	}
}

func TestIntelligenceAutoMigrateAndTargetCRUD(t *testing.T) {
	db := openTestDB(t)
	// 重复执行 AutoMigrate 必须幂等。
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("second AutoMigrate failed: %v", err)
	}

	targets := NewProbeTargets(db)
	detectors := NewProbeDetectorConfigs(db)
	liveness := NewProbeLivenessSamples(db)
	runs := NewProbeIntelligenceRuns(db)

	target := &ProbeTarget{
		Name:         "codex-plus",
		Slug:         "codex-plus",
		Family:       "codex",
		SourceKind:   ProbeSourceDirect,
		BaseURL:      "https://api.example.com",
		APIKeySource: ProbeAPIKeyManual,
		APIKeyCipher: "enc-secret",
		APIKeyHint:   "sk-ab...89",
		Protocol:     ProbeProtocolOpenAIChat,
		AuthStyle:    GatewayProviderAuthBearer,
		SortOrder:    10,
		Enabled:      true,
		EmbedVisible: true,
	}
	if err := targets.Create(target); err != nil {
		t.Fatalf("create target: %v", err)
	}
	if target.ID == 0 {
		t.Fatal("expected target ID > 0")
	}

	got, err := targets.FindBySlug("codex-plus")
	if err != nil {
		t.Fatalf("find by slug: %v", err)
	}
	if got.Name != "codex-plus" || got.Family != "codex" || !got.EmbedVisible {
		t.Fatalf("unexpected target: %+v", got)
	}

	second := &ProbeTarget{
		Name:         "cc-max",
		Slug:         "cc-max",
		Family:       "claude",
		SourceKind:   ProbeSourceDirect,
		BaseURL:      "https://claude.example.com",
		APIKeySource: ProbeAPIKeyManual,
		APIKeyCipher: "enc-2",
		Protocol:     ProbeProtocolAnthropic,
		AuthStyle:    GatewayProviderAuthXAPIKey,
		SortOrder:    1,
		Enabled:      true,
		EmbedVisible: false,
	}
	if err := targets.Create(second); err != nil {
		t.Fatalf("create second target: %v", err)
	}

	list, err := targets.List()
	if err != nil {
		t.Fatalf("list targets: %v", err)
	}
	if len(list) != 2 || list[0].Slug != "cc-max" || list[1].Slug != "codex-plus" {
		t.Fatalf("expected sort_order ASC order, got %+v", list)
	}

	// 写入关联数据，验证删除目标时级联清理。
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID:        target.ID,
		DetectorKey:     "candy",
		Enabled:         true,
		ModelName:       "gpt-6.2-sol",
		IntervalSeconds: 3600,
		TimeoutSeconds:  60,
		AlertEnabled:    true,
		AlertThreshold:  3,
	}); err != nil {
		t.Fatalf("upsert detector config: %v", err)
	}
	if err := liveness.Append(&ProbeLivenessSample{
		TargetID:     target.ID,
		ModelName:    "gpt-6.2-sol",
		Success:      true,
		HTTPStatus:   200,
		ErrorClass:   "ok",
		FirstTokenMS: 1200,
		LatencyMS:    3200,
		OutputTokens: 40,
		TPS:          20.0,
		ObservedAt:   time.Now(),
	}); err != nil {
		t.Fatalf("append liveness: %v", err)
	}
	if err := runs.Append(&ProbeIntelligenceRun{
		RunUUID:     "uuid-del-1",
		TargetID:    target.ID,
		DetectorKey: "candy",
		ModelName:   "gpt-6.2-sol",
		Status:      IntelligenceStatusNormal,
		Summary:     "答案为 21",
		ObservedAt:  time.Now(),
	}); err != nil {
		t.Fatalf("append run: %v", err)
	}

	if err := targets.Delete(target.ID); err != nil {
		t.Fatalf("delete target: %v", err)
	}
	cfgs, err := detectors.ListByTarget(target.ID)
	if err != nil {
		t.Fatalf("list detectors after delete: %v", err)
	}
	if len(cfgs) != 0 {
		t.Fatalf("expected 0 detector configs after target delete, got %d", len(cfgs))
	}
	samples, err := liveness.ListByTargetSince(target.ID, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("list samples after delete: %v", err)
	}
	if len(samples) != 0 {
		t.Fatalf("expected 0 liveness samples after target delete, got %d", len(samples))
	}
	runList, err := runs.ListByTargetAndDetector(target.ID, "candy", 10)
	if err != nil {
		t.Fatalf("list runs after delete: %v", err)
	}
	if len(runList) != 0 {
		t.Fatalf("expected 0 runs after target delete, got %d", len(runList))
	}
}

func TestIntelligenceBatchQueriesEquivalentToSingleQueries(t *testing.T) {
	db := openTestDB(t)
	targets := NewProbeTargets(db)
	detectors := NewProbeDetectorConfigs(db)
	liveness := NewProbeLivenessSamples(db)
	runs := NewProbeIntelligenceRuns(db)

	t1 := &ProbeTarget{Name: "batch-1", Slug: "batch-1", SourceKind: ProbeSourceDirect, BaseURL: "https://b1.test", Protocol: ProbeProtocolOpenAIChat, Enabled: true, EmbedVisible: true}
	t2 := &ProbeTarget{Name: "batch-2", Slug: "batch-2", SourceKind: ProbeSourceDirect, BaseURL: "https://b2.test", Protocol: ProbeProtocolOpenAIChat, Enabled: true, EmbedVisible: true}
	if err := targets.Create(t1); err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if err := targets.Create(t2); err != nil {
		t.Fatalf("create t2: %v", err)
	}
	_ = detectors.Upsert(&ProbeDetectorConfig{TargetID: t1.ID, DetectorKey: "liveness", Enabled: true, ModelName: "m1", IntervalSeconds: 60})
	_ = detectors.Upsert(&ProbeDetectorConfig{TargetID: t1.ID, DetectorKey: "candy", Enabled: true, ModelName: "m1", IntervalSeconds: 3600})
	_ = detectors.Upsert(&ProbeDetectorConfig{TargetID: t2.ID, DetectorKey: "pelican", Enabled: true, ModelName: "m2", IntervalSeconds: 3600})

	now := time.Now().UTC()
	_ = liveness.Append(&ProbeLivenessSample{TargetID: t1.ID, ModelName: "m1", Success: true, ObservedAt: now.Add(-2 * time.Minute)})
	_ = liveness.Append(&ProbeLivenessSample{TargetID: t1.ID, ModelName: "m1", Success: false, ObservedAt: now.Add(-1 * time.Minute)})
	_ = liveness.Append(&ProbeLivenessSample{TargetID: t2.ID, ModelName: "m2", Success: true, ObservedAt: now.Add(-3 * time.Minute)})

	_ = runs.Append(&ProbeIntelligenceRun{TargetID: t1.ID, DetectorKey: "candy", ModelName: "m1", Status: IntelligenceStatusSuspected, Summary: "old", ObservedAt: now.Add(-2 * time.Hour)})
	_ = runs.Append(&ProbeIntelligenceRun{TargetID: t1.ID, DetectorKey: "candy", ModelName: "m1", Status: IntelligenceStatusNormal, Summary: "latest-candy", ObservedAt: now.Add(-10 * time.Minute)})
	_ = runs.Append(&ProbeIntelligenceRun{TargetID: t2.ID, DetectorKey: "pelican", ModelName: "m2", Status: IntelligenceStatusNormal, Summary: "art-1", ArtifactSVG: "<svg>huge</svg>", ObservedAt: now.Add(-20 * time.Minute)})
	_ = runs.Append(&ProbeIntelligenceRun{TargetID: t2.ID, DetectorKey: "pelican", ModelName: "m2", Status: IntelligenceStatusError, Summary: "art-err", ObservedAt: now.Add(-5 * time.Minute)})

	ids := []uint{t1.ID, t2.ID}
	cfgMap, err := detectors.ListByTargets(ids)
	if err != nil {
		t.Fatalf("ListByTargets configs: %v", err)
	}
	if len(cfgMap[t1.ID]) != 2 || len(cfgMap[t2.ID]) != 1 {
		t.Fatalf("unexpected batch configs: %+v", cfgMap)
	}

	sampleMap, err := liveness.ListByTargetsSince(ids, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ListByTargetsSince liveness: %v", err)
	}
	if len(sampleMap[t1.ID]) != 2 || len(sampleMap[t2.ID]) != 1 {
		t.Fatalf("unexpected batch liveness samples: t1=%d t2=%d", len(sampleMap[t1.ID]), len(sampleMap[t2.ID]))
	}

	candy24h, err := runs.ListByTargetsSince(ids, "candy", now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("ListByTargetsSince candy: %v", err)
	}
	if len(candy24h[t1.ID]) != 2 || len(candy24h[t2.ID]) != 0 {
		t.Fatalf("unexpected batch candy runs: t1=%d t2=%d", len(candy24h[t1.ID]), len(candy24h[t2.ID]))
	}

	latestMap, err := runs.ListLatestByTargets(ids, []string{"candy", "pelican"}, 2)
	if err != nil {
		t.Fatalf("ListLatestByTargets: %v", err)
	}
	if got := latestMap[t1.ID]["candy"]; len(got) != 2 || got[0].Summary != "latest-candy" {
		t.Fatalf("unexpected latest candy runs: %+v", got)
	}
	if got := latestMap[t2.ID]["pelican"]; len(got) != 2 || got[0].Status != IntelligenceStatusError || got[1].ArtifactSVG != "" {
		t.Fatalf("expected pelican runs ordered DESC and ArtifactSVG omitted, got %+v", got)
	}
}

func TestProbeDetectorConfigUpsertAndDueQuery(t *testing.T) {
	db := openTestDB(t)
	targets := NewProbeTargets(db)
	detectors := NewProbeDetectorConfigs(db)

	target := &ProbeTarget{
		Name:       "t1",
		Slug:       "t1",
		SourceKind: ProbeSourceDirect,
		BaseURL:    "https://a.test",
		Protocol:   ProbeProtocolOpenAIChat,
		Enabled:    true,
	}
	if err := targets.Create(target); err != nil {
		t.Fatalf("create target: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	past := now.Add(-time.Minute)
	future := now.Add(10 * time.Minute)

	// 首次插入
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID:        target.ID,
		DetectorKey:     "liveness",
		Enabled:         true,
		ModelName:       "gpt-6.2-sol",
		IntervalSeconds: 180,
		TimeoutSeconds:  30,
		NextRunAt:       &past,
	}); err != nil {
		t.Fatalf("upsert liveness: %v", err)
	}
	// 同 (target_id, detector_key) 再次 Upsert 应该原地更新而非报错。
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID:        target.ID,
		DetectorKey:     "liveness",
		Enabled:         true,
		ModelName:       "gpt-6.2-astra",
		IntervalSeconds: 240,
		TimeoutSeconds:  45,
		NextRunAt:       &past,
	}); err != nil {
		t.Fatalf("upsert update liveness: %v", err)
	}
	// 未到期的任务
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID:        target.ID,
		DetectorKey:     "candy",
		Enabled:         true,
		ModelName:       "gpt-6.2-sol",
		IntervalSeconds: 3600,
		TimeoutSeconds:  60,
		NextRunAt:       &future,
	}); err != nil {
		t.Fatalf("upsert candy: %v", err)
	}
	// 未启用的任务（即使 NextRunAt 为空也不应返回）
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID:        target.ID,
		DetectorKey:     "pelican",
		Enabled:         false,
		ModelName:       "gpt-6.2-sol",
		IntervalSeconds: 3600,
		TimeoutSeconds:  120,
	}); err != nil {
		t.Fatalf("upsert pelican: %v", err)
	}

	due, err := detectors.ListDue(now)
	if err != nil {
		t.Fatalf("list due: %v", err)
	}
	if len(due) != 1 || due[0].DetectorKey != "liveness" || due[0].ModelName != "gpt-6.2-astra" {
		t.Fatalf("unexpected due configs: %+v", due)
	}

	// 推进执行时间后，不再到期。
	nextRun := now.Add(4 * time.Minute)
	if err := detectors.UpdateSchedule(due[0].ID, now, nextRun); err != nil {
		t.Fatalf("update schedule: %v", err)
	}
	dueAfter, err := detectors.ListDue(now)
	if err != nil {
		t.Fatalf("list due after update: %v", err)
	}
	if len(dueAfter) != 0 {
		t.Fatalf("expected 0 due configs after update, got %d", len(dueAfter))
	}
}

func TestProbeLivenessAndIntelligenceRunsQueriesAndRetention(t *testing.T) {
	db := openTestDB(t)
	liveness := NewProbeLivenessSamples(db)
	runs := NewProbeIntelligenceRuns(db)

	now := time.Now().UTC()
	old := now.AddDate(0, 0, -20)

	if err := liveness.Append(&ProbeLivenessSample{
		TargetID:     1,
		ModelName:    "gpt-6.2-sol",
		Success:      true,
		HTTPStatus:   200,
		ErrorClass:   "ok",
		FirstTokenMS: 800,
		LatencyMS:    2800,
		OutputTokens: 100,
		TPS:          50,
		ObservedAt:   old,
	}); err != nil {
		t.Fatalf("append old liveness: %v", err)
	}
	if err := liveness.Append(&ProbeLivenessSample{
		TargetID:     1,
		ModelName:    "gpt-6.2-sol",
		Success:      false,
		HTTPStatus:   502,
		ErrorClass:   "upstream",
		ErrorMessage: "bad gateway",
		LatencyMS:    1500,
		ObservedAt:   now.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatalf("append recent liveness: %v", err)
	}

	deleted, err := liveness.DeleteBefore(now.AddDate(0, 0, -14))
	if err != nil {
		t.Fatalf("delete old liveness: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted liveness sample, got %d", deleted)
	}

	// 测试智力检测记录：列表排除 artifact_svg，按 UUID 读取包含 artifact_svg，且支持同源共享查询。
	if err := runs.Append(&ProbeIntelligenceRun{
		RunUUID:        "pelican-uuid-1",
		TargetID:       1,
		DetectorKey:    "pelican",
		ModelName:      "gpt-6.2-sol",
		Status:         IntelligenceStatusNormal,
		Summary:        "已生成画面",
		ArtifactSVG:    "<svg><circle r=\"10\"/></svg>",
		SharedCacheKey: "sha256-same-source",
		ObservedAt:     now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("append pelican run: %v", err)
	}
	if err := runs.Append(&ProbeIntelligenceRun{
		RunUUID:        "pelican-uuid-old",
		TargetID:       1,
		DetectorKey:    "pelican",
		ModelName:      "gpt-6.2-sol",
		Status:         IntelligenceStatusNormal,
		Summary:        "旧记录",
		ArtifactSVG:    "<svg/>",
		SharedCacheKey: "sha256-old",
		ObservedAt:     now.AddDate(0, 0, -100),
	}); err != nil {
		t.Fatalf("append old pelican run: %v", err)
	}

	list, err := runs.ListByTargetAndDetector(1, "pelican", 10)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 runs, got %d", len(list))
	}
	if list[0].RunUUID != "pelican-uuid-1" {
		t.Fatalf("expected newest first, got %s", list[0].RunUUID)
	}
	if list[0].ArtifactSVG != "" {
		t.Fatalf("expected list query to omit artifact_svg, got %q", list[0].ArtifactSVG)
	}

	full, err := runs.FindByUUID("pelican-uuid-1")
	if err != nil {
		t.Fatalf("find by uuid: %v", err)
	}
	if full.ArtifactSVG == "" {
		t.Fatal("expected FindByUUID to include artifact_svg")
	}

	fresh, err := runs.FindLatestFreshBySharedKey("sha256-same-source", now.Add(-10*time.Minute), 0)
	if err != nil {
		t.Fatalf("find fresh by shared key: %v", err)
	}
	if fresh == nil || fresh.RunUUID != "pelican-uuid-1" {
		t.Fatalf("expected fresh shared run, got %+v", fresh)
	}
	own, err := runs.FindLatestFreshBySharedKey("sha256-same-source", now.Add(-10*time.Minute), 1)
	if err != nil {
		t.Fatalf("find fresh excluding own target: %v", err)
	}
	if own != nil {
		t.Fatalf("expected own target to be excluded from shared cache, got %+v", own)
	}

	deletedRuns, err := runs.DeleteBefore(now.AddDate(0, 0, -90))
	if err != nil {
		t.Fatalf("delete old runs: %v", err)
	}
	if deletedRuns != 1 {
		t.Fatalf("expected 1 deleted run, got %d", deletedRuns)
	}
}

func TestEmbedSitesCRUD(t *testing.T) {
	db := openTestDB(t)
	sites := NewEmbedSites(db)

	site := &EmbedSite{
		Slug:               "portal",
		Title:              "渠道性能",
		Eyebrow:            "CHANNEL PERFORMANCE",
		Enabled:            true,
		RefreshSeconds:     15,
		AllowedOriginsJSON: `["https://portal.example.com"]`,
		Theme:              "paper",
		ShowIdentityColumn: true,
	}
	if err := sites.Create(site); err != nil {
		t.Fatalf("create embed site: %v", err)
	}
	got, err := sites.FindBySlug("portal")
	if err != nil {
		t.Fatalf("find embed site by slug: %v", err)
	}
	if got.Title != "渠道性能" || got.RefreshSeconds != 15 {
		t.Fatalf("unexpected embed site: %+v", got)
	}

	got.Title = "实时性能"
	if err := sites.Update(got); err != nil {
		t.Fatalf("update embed site: %v", err)
	}
	updated, err := sites.FindByID(got.ID)
	if err != nil {
		t.Fatalf("find updated embed site: %v", err)
	}
	if updated.Title != "实时性能" {
		t.Fatalf("expected updated title, got %q", updated.Title)
	}

	all, err := sites.List()
	if err != nil || len(all) != 1 {
		t.Fatalf("expected 1 embed site, got %d, err=%v", len(all), err)
	}
	if err := sites.Delete(got.ID); err != nil {
		t.Fatalf("delete embed site: %v", err)
	}
}

func TestAutoMigrateRelaxesProbeTargetNameUniqueIndex(t *testing.T) {
	db := openTestDB(t)
	// 模拟老版本数据库已存在的唯一索引 idx_probe_targets_name。
	_ = db.Exec("DROP INDEX IF EXISTS idx_probe_targets_name").Error
	if err := db.Exec("CREATE UNIQUE INDEX idx_probe_targets_name ON probe_targets (name)").Error; err != nil {
		t.Fatalf("create legacy unique index: %v", err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("re-run AutoMigrate: %v", err)
	}
	targets := NewProbeTargets(db)
	t1 := &ProbeTarget{Name: "站内监测", Slug: "site-a", SourceKind: ProbeSourceDirect, BaseURL: "https://api.portal.example.com"}
	t2 := &ProbeTarget{Name: "站内监测", Slug: "site-b", SourceKind: ProbeSourceDirect, BaseURL: "https://api.portal.example.com"}
	if err := targets.Create(t1); err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if err := targets.Create(t2); err != nil {
		t.Fatalf("create t2 with same name after migrate failed: %v", err)
	}
}

func TestAutoMigrateSoftensLegacyLMFPDConfigs(t *testing.T) {
	db := openTestDB(t)
	targets := NewProbeTargets(db)
	detectors := NewProbeDetectorConfigs(db)

	t1 := &ProbeTarget{Name: "legacy-lmfpd-1", Slug: "legacy-lmfpd-1", SourceKind: ProbeSourceDirect, BaseURL: "https://a.example.com", Enabled: true}
	t2 := &ProbeTarget{Name: "explicit-lmfpd-2", Slug: "explicit-lmfpd-2", SourceKind: ProbeSourceDirect, BaseURL: "https://b.example.com", Enabled: true}
	if err := targets.Create(t1); err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if err := targets.Create(t2); err != nil {
		t.Fatalf("create t2: %v", err)
	}

	// 1. 旧版自动保存的 lmfpd（concurrency=3 且无 round_interval_ms）-> 应被平滑降为 concurrency=1 + round_interval_ms=1500。
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID: t1.ID, DetectorKey: "lmfpd", Enabled: true, ModelName: "m1",
		ParamsJSON: `{"max_tokens":2048,"concurrency":3,"claimed_model":"gpt-6.2-sol"}`,
	}); err != nil {
		t.Fatalf("upsert legacy lmfpd: %v", err)
	}
	// 2. 新版用户显式带 round_interval_ms 且将 concurrency 改为 2 -> 应保持用户选择不动。
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID: t2.ID, DetectorKey: "lmfpd", Enabled: true, ModelName: "m2",
		ParamsJSON: `{"max_tokens":2048,"concurrency":2,"round_interval_ms":1500}`,
	}); err != nil {
		t.Fatalf("upsert explicit lmfpd: %v", err)
	}
	// 3. 非 lmfpd 插件 -> 不应被触碰。
	if err := detectors.Upsert(&ProbeDetectorConfig{
		TargetID: t1.ID, DetectorKey: "candy", Enabled: true, ModelName: "m1",
		ParamsJSON: `{"max_tokens":4096}`,
	}); err != nil {
		t.Fatalf("upsert candy: %v", err)
	}

	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	got1, err := detectors.Find(t1.ID, "lmfpd")
	if err != nil {
		t.Fatalf("find t1 lmfpd: %v", err)
	}
	var p1 map[string]any
	if err := json.Unmarshal([]byte(got1.ParamsJSON), &p1); err != nil {
		t.Fatalf("unmarshal t1 params %q: %v", got1.ParamsJSON, err)
	}
	if p1["concurrency"] != float64(1) || p1["round_interval_ms"] != float64(1500) || p1["claimed_model"] != "gpt-6.2-sol" || p1["max_tokens"] != float64(2048) {
		t.Fatalf("expected legacy lmfpd softened to concurrency=1 & round_interval_ms=1500, got %v", p1)
	}

	got2, err := detectors.Find(t2.ID, "lmfpd")
	if err != nil {
		t.Fatalf("find t2 lmfpd: %v", err)
	}
	var p2 map[string]any
	if err := json.Unmarshal([]byte(got2.ParamsJSON), &p2); err != nil {
		t.Fatalf("unmarshal t2 params %q: %v", got2.ParamsJSON, err)
	}
	if p2["concurrency"] != float64(2) || p2["round_interval_ms"] != float64(1500) {
		t.Fatalf("expected explicit newer lmfpd config preserved, got %v", p2)
	}

	gotCandy, err := detectors.Find(t1.ID, "candy")
	if err != nil || gotCandy.ParamsJSON != `{"max_tokens":4096}` {
		t.Fatalf("expected candy untouched, got %+v err=%v", gotCandy, err)
	}

	// 二次执行幂等。
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
}
