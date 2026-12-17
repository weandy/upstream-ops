package embed

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

func openTestEmbedDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := storage.Open(storage.DBConfig{
		Driver: storage.DBDriverSQLite,
		Path:   filepath.Join(t.TempDir(), "embed.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func openTestEmbedEnv(t *testing.T) (*Service, *intelligence.Service) {
	t.Helper()
	db := openTestEmbedDB(t)
	cipher, err := crypto.NewCipher("test-embed-secret-0123456789abcdef")
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	intel := intelligence.NewService(db, cipher, nil, nil, nil)
	svc := NewService(db, intel)
	return svc, intel
}

func TestSecurityOriginSanitizeAndCSP(t *testing.T) {
	valid, err := SanitizeOriginList([]string{
		"https://portal.example.org/",
		"HTTPS://PORTAL.EXAMPLE.ORG",
		"https://*.example.com:8443",
		"http://localhost:3000",
	}, true)
	if err != nil {
		t.Fatalf("SanitizeOriginList failed: %v", err)
	}
	if len(valid) != 3 {
		t.Fatalf("expected 3 deduplicated origins, got %v", valid)
	}

	csp := BuildEmbedCSP(valid)
	if !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("missing default-src none: %s", csp)
	}
	if !strings.Contains(csp, "frame-ancestors 'self' https://portal.example.org https://*.example.com:8443 http://localhost:3000") {
		t.Fatalf("unexpected frame-ancestors: %s", csp)
	}

	for _, bad := range []string{
		"https://evil.com; script-src 'unsafe-inline'",
		"javascript:alert(1)",
		"https://evil.com/path",
		"https://evil.com\r\nX-Injected: 1",
		"ftp://example.com",
	} {
		if _, err := SanitizeOriginList([]string{bad}, true); err == nil {
			t.Fatalf("expected error for malicious origin %q", bad)
		}
	}

	if got, ok := MatchCORSOrigin("https://portal.example.org", valid); !ok || got != "https://portal.example.org" {
		t.Fatalf("expected CORS match, got (%q, %v)", got, ok)
	}
	if got, ok := MatchCORSOrigin("https://sub.example.com:8443", valid); !ok || got != "https://sub.example.com:8443" {
		t.Fatalf("expected wildcard subdomain CORS match, got (%q, %v)", got, ok)
	}
	if _, ok := MatchCORSOrigin("https://evil-example.com:8443", valid); ok {
		t.Fatalf("unexpected wildcard CORS match for non-subdomain")
	}
	if _, ok := MatchCORSOrigin("https://attacker.com", valid); ok {
		t.Fatalf("unexpected CORS match for attacker origin")
	}
}

func TestSiteCRUDAndResolveFallback(t *testing.T) {
	svc, _ := openTestEmbedEnv(t)

	// 数据库无任何站点时，default 可开箱解析且仅允许 'self'。
	fallback, err := svc.ResolveSite("")
	if err != nil {
		t.Fatalf("resolve empty fallback: %v", err)
	}
	if fallback.Slug != DefaultSiteSlug || len(fallback.AllowedOrigins) != 0 {
		t.Fatalf("unexpected fallback site: %+v", fallback)
	}

	created, err := svc.CreateSite(SiteInput{
		Slug:               "Portal_Main",
		Title:              "渠道性能",
		Eyebrow:            "CHANNEL PERFORMANCE",
		Enabled:            true,
		RefreshSeconds:     15,
		AllowedOrigins:     []string{"https://portal.example.com"},
		CORSOrigins:        []string{"https://portal.example.com"},
		Theme:              "paper",
		TargetIDs:          []uint{2, 1, 2},
		ShowIdentityColumn: true,
	})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}
	if created.Slug != "portal-main" {
		t.Fatalf("expected normalized slug portal-main, got %q", created.Slug)
	}
	if len(created.TargetIDs) != 2 || created.TargetIDs[0] != 2 || created.TargetIDs[1] != 1 {
		t.Fatalf("expected deduplicated ordered target_ids [2 1], got %v", created.TargetIDs)
	}

	resolved, err := svc.ResolveSite("portal-main")
	if err != nil || resolved.ID != created.ID {
		t.Fatalf("resolve created site failed: %v %+v", err, resolved)
	}

	// 禁用后对外必须返回 ErrSiteNotFound。
	if _, err := svc.UpdateSite(created.ID, SiteInput{
		Slug:               created.Slug,
		Title:              created.Title,
		Eyebrow:            created.Eyebrow,
		Enabled:            false,
		RefreshSeconds:     0,
		AllowedOrigins:     created.AllowedOrigins,
		CORSOrigins:        created.CORSOrigins,
		Theme:              "dark",
		TargetIDs:          created.TargetIDs,
		ShowIdentityColumn: false,
	}); err != nil {
		t.Fatalf("disable site: %v", err)
	}
	if _, err := svc.ResolveSite("portal-main"); err != ErrSiteNotFound {
		t.Fatalf("expected ErrSiteNotFound for disabled site, got %v", err)
	}
	if _, err := svc.ResolveSite(""); err != ErrSiteNotFound {
		t.Fatalf("expected ErrSiteNotFound when all sites disabled, got %v", err)
	}
}

func TestSnapshotAndArtifactAccessBoundary(t *testing.T) {
	svc, intel := openTestEmbedEnv(t)
	now := time.Date(2026, 11, 21, 8, 0, 0, 0, time.UTC)
	svc.NowFunc = func() time.Time { return now }

	publicTarget, err := intel.CreateTarget(intelligence.TargetInput{
		Name:         "codex-plus",
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://secret-upstream.internal",
		APIKey:       "sk-super-secret-value-9999",
		Protocol:     storage.ProbeProtocolOpenAIChat,
		Enabled:      true,
		EmbedVisible: true,
	})
	if err != nil {
		t.Fatalf("create public target: %v", err)
	}
	privateTarget, err := intel.CreateTarget(intelligence.TargetInput{
		Name:         "internal-only",
		Family:       storage.ProbeFamilyClaude,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://private.internal",
		APIKey:       "sk-private-9999",
		Protocol:     storage.ProbeProtocolAnthropic,
		Enabled:      true,
		EmbedVisible: false,
	})
	if err != nil {
		t.Fatalf("create private target: %v", err)
	}

	if _, err := intel.SaveTargetDetectors(publicTarget.ID, []intelligence.DetectorConfigInput{
		{DetectorKey: intelligence.DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 180, EmbedVisible: true},
		{DetectorKey: intelligence.DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600, EmbedVisible: true},
		{DetectorKey: intelligence.DetectorKeyLMFPD, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 10800, EmbedVisible: true},
		{DetectorKey: intelligence.DetectorKeyPelican, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600, EmbedVisible: true},
	}); err != nil {
		t.Fatalf("save public detectors: %v", err)
	}

	// 写入测活与各插件历史。
	_ = intel.Liveness.Append(&storage.ProbeLivenessSample{
		TargetID:     publicTarget.ID,
		ModelName:    "gpt-6.2-sol",
		Success:      true,
		HTTPStatus:   200,
		FirstTokenMS: 620,
		LatencyMS:    1620,
		OutputTokens: 50,
		TPS:          50.0,
		ObservedAt:   now.Add(-2 * time.Minute),
	})
	_ = intel.Runs.Append(&storage.ProbeIntelligenceRun{
		TargetID:    publicTarget.ID,
		DetectorKey: intelligence.DetectorKeyCandy,
		ModelName:   "gpt-6.2-sol",
		Status:      storage.IntelligenceStatusNormal,
		Summary:     "通过：答案为 21",
		DetailJSON:  `{"answer":"21","passed":true}`,
		ObservedAt:  now.Add(-5 * time.Minute),
	})
	_ = intel.Runs.Append(&storage.ProbeIntelligenceRun{
		TargetID:     publicTarget.ID,
		DetectorKey:  intelligence.DetectorKeyLMFPD,
		ModelName:    "gpt-6.2-sol",
		Status:       storage.IntelligenceStatusNormal,
		Summary:      "最像 gpt-6.2-sol（排第 1）",
		ClaimedRank:  1,
		TopCandidate: "gpt-6.2-sol",
		DetailJSON:   `{"claimed_model":"gpt-6.2-sol","claimed_in_bank":true,"decision":"model","probability":0.92,"top_candidates":[{"id":"gpt-6.2-sol","display_name":"gpt-6.2-sol","probability":0.92}]}`,
		ObservedAt:   now.Add(-4 * time.Minute),
	})
	pubPelican := &storage.ProbeIntelligenceRun{
		TargetID:    publicTarget.ID,
		DetectorKey: intelligence.DetectorKeyPelican,
		ModelName:   "gpt-6.2-sol",
		Status:      storage.IntelligenceStatusNormal,
		Summary:     "已生成画面",
		ArtifactSVG: "<!doctype html><html><body><svg></svg></body></html>",
		ObservedAt:  now.Add(-3 * time.Minute),
	}
	_ = intel.Runs.Append(pubPelican)

	privPelican := &storage.ProbeIntelligenceRun{
		TargetID:    privateTarget.ID,
		DetectorKey: intelligence.DetectorKeyPelican,
		ModelName:   "claude-opus",
		Status:      storage.IntelligenceStatusNormal,
		Summary:     "已生成画面",
		ArtifactSVG: "<!doctype html><html><body><svg>private</svg></body></html>",
		ObservedAt:  now.Add(-1 * time.Minute),
	}
	_ = intel.Runs.Append(privPelican)

	site, err := svc.CreateSite(SiteInput{
		Slug:               "portal",
		Title:              "渠道性能",
		Eyebrow:            "CHANNEL PERFORMANCE",
		Enabled:            true,
		RefreshSeconds:     15,
		AllowedOrigins:     []string{"https://portal.example.com"},
		Theme:              "paper",
		ShowIdentityColumn: true,
	})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}

	snap, err := svc.BuildSiteSnapshot(site)
	if err != nil {
		t.Fatalf("BuildSiteSnapshot: %v", err)
	}
	if len(snap.Targets) != 1 || snap.Targets[0].Slug != "codex-plus" {
		t.Fatalf("expected only 1 public target codex-plus, got %+v", snap.Targets)
	}
	row := snap.Targets[0]
	if row.Performance.SuccessRate != 100 || row.Candy == nil || row.Candy.Passed24h != 1 || row.Fingerprint == nil || row.Fingerprint.ClaimedRank != 1 || row.Pelican == nil || row.Pelican.LatestRunUUID != pubPelican.RunUUID {
		t.Fatalf("unexpected row metrics: %+v", row)
	}

	// 公开 Pelican 可访问，私有目标 Pelican 必须拦截防越权。
	if doc, err := svc.ResolvePelicanArtifact(site, pubPelican.RunUUID); err != nil || !strings.Contains(doc, "<svg>") {
		t.Fatalf("expected public pelican artifact, got err=%v", err)
	}
	if _, err := svc.ResolvePelicanArtifact(site, privPelican.RunUUID); err != ErrArtifactNotFound {
		t.Fatalf("expected ErrArtifactNotFound for private target artifact, got %v", err)
	}
}

func TestBuildPelicanGalleryGroupsByDayAndSkipsReusedOrFailed(t *testing.T) {
	svc, intel := openTestEmbedEnv(t)
	nowLocal := time.Date(2026, 11, 24, 18, 0, 0, 0, time.Local)
	svc.NowFunc = func() time.Time { return nowLocal.UTC() }

	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name:         "codex-gallery",
		Slug:         "codex-gallery",
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://api.example.com",
		APIKey:       "sk-test-123456",
		Protocol:     storage.ProbeProtocolOpenAIChat,
		Enabled:      true,
		EmbedVisible: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := intel.SaveTargetDetectors(target.ID, []intelligence.DetectorConfigInput{
		{DetectorKey: intelligence.DetectorKeyPelican, Enabled: true, ModelName: "gpt-5.3-codex", IntervalSeconds: 3600, EmbedVisible: true},
	}); err != nil {
		t.Fatalf("save detectors: %v", err)
	}

	site, err := svc.CreateSite(SiteInput{
		Slug:               "gallery-site",
		Title:              "画廊测试",
		Enabled:            true,
		ShowIdentityColumn: true,
	})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}

	appendRun := func(ts time.Time, status string, reusedFrom *uint) *storage.ProbeIntelligenceRun {
		r := &storage.ProbeIntelligenceRun{
			TargetID:        target.ID,
			DetectorKey:     intelligence.DetectorKeyPelican,
			ModelName:       "gpt-5.3-codex",
			Status:          status,
			Summary:         "已生成画面",
			LatencyMS:       2100,
			ArtifactSVG:     "<!doctype html><html><body><svg></svg></body></html>",
			ReusedFromRunID: reusedFrom,
			ObservedAt:      ts.UTC(),
		}
		if err := intel.Runs.Append(r); err != nil {
			t.Fatalf("append run: %v", err)
		}
		return r
	}

	todayLate := appendRun(nowLocal.Add(-1*time.Hour), storage.IntelligenceStatusNormal, nil)
	todayEarly := appendRun(nowLocal.Add(-5*time.Hour), storage.IntelligenceStatusNormal, nil)
	_ = appendRun(nowLocal.Add(-30*time.Minute), storage.IntelligenceStatusError, nil)
	_ = appendRun(nowLocal.Add(-10*time.Minute), storage.IntelligenceStatusNormal, &todayLate.ID)
	yesterdayRun := appendRun(nowLocal.AddDate(0, 0, -1).Add(-2*time.Hour), storage.IntelligenceStatusNormal, nil)
	olderDay := nowLocal.AddDate(0, 0, -2).Add(time.Hour)
	olderRun := appendRun(olderDay, storage.IntelligenceStatusNormal, nil)

	view, err := svc.BuildPelicanGallery(site, "codex-gallery", 48)
	if err != nil {
		t.Fatalf("BuildPelicanGallery: %v", err)
	}
	if len(view.Items) != 4 {
		t.Fatalf("expected 4 valid pelican items (skipping error & reused), got %d", len(view.Items))
	}
	if len(view.DayGroups) != 3 {
		t.Fatalf("expected 3 day groups, got %d: %+v", len(view.DayGroups), view.DayGroups)
	}

	if view.DayGroups[0].Label != "今天" || view.DayGroups[0].ShortLabel != "今天" || len(view.DayGroups[0].Items) != 2 {
		t.Fatalf("unexpected today group: %+v", view.DayGroups[0])
	}
	if view.DayGroups[0].Items[0].RunUUID != todayLate.RunUUID || view.DayGroups[0].Items[1].RunUUID != todayEarly.RunUUID {
		t.Fatalf("expected newest-first order within today group")
	}

	if view.DayGroups[1].Label != "昨天" || view.DayGroups[1].ShortLabel != "昨天" || len(view.DayGroups[1].Items) != 1 || view.DayGroups[1].Items[0].RunUUID != yesterdayRun.RunUUID {
		t.Fatalf("unexpected yesterday group: %+v", view.DayGroups[1])
	}

	wantOlderDate := olderDay.Format("2006-01-02")
	wantOlderShort := olderDay.Format("01-02")
	if view.DayGroups[2].Date != wantOlderDate || view.DayGroups[2].Label != wantOlderDate || view.DayGroups[2].ShortLabel != wantOlderShort || len(view.DayGroups[2].Items) != 1 || view.DayGroups[2].Items[0].RunUUID != olderRun.RunUUID {
		t.Fatalf("unexpected older group: %+v", view.DayGroups[2])
	}
}

func TestSnapshotLatestLivenessUsesVisible24hSamples(t *testing.T) {
	svc, intel := openTestEmbedEnv(t)
	now := time.Date(2026, 11, 30, 8, 30, 0, 0, time.UTC)
	svc.NowFunc = func() time.Time { return now }
	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name: "recent-probe", BaseURL: "https://probe.example.com",
		SourceKind: storage.ProbeSourceDirect, Enabled: true, EmbedVisible: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	site := &SiteDTO{Slug: "portal"}
	liveness := intelligence.DetectorConfigInput{
		DetectorKey: intelligence.DetectorKeyLiveness, ModelName: "example-model",
		Enabled: true, EmbedVisible: true, IntervalSeconds: 3600,
	}
	candy := intelligence.DetectorConfigInput{
		DetectorKey: intelligence.DetectorKeyCandy, ModelName: "example-model", Enabled: true, EmbedVisible: true,
	}
	save := func(inputs ...intelligence.DetectorConfigInput) {
		t.Helper()
		if _, err := intel.SaveTargetDetectors(target.ID, inputs); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() *SiteSnapshot {
		t.Helper()
		snap, err := svc.BuildSiteSnapshot(site)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	appendSample := func(sample storage.ProbeLivenessSample) {
		t.Helper()
		sample.TargetID = target.ID
		if err := intel.Liveness.Append(&sample); err != nil {
			t.Fatal(err)
		}
	}
	if snap := snapshot(); len(snap.Targets) != 0 || snap.LatestData != nil {
		t.Fatalf("target without configured plugins was included: %+v", snap)
	}
	save(liveness, candy)
	sampleless := snapshot().Targets[0]
	if sampleless.Performance == nil || sampleless.LatestLiveness != nil || len(sampleless.Trend) != 60 {
		t.Fatalf("unexpected public target without samples: %+v", sampleless)
	}
	appendSample(storage.ProbeLivenessSample{
		ObservedAt: now.Add(-25 * time.Hour), Success: true,
	})
	old := snapshot().Targets[0]
	if old.LatestLiveness != nil || old.Performance.SampleCount != 0 || old.TrendWindowMinutes != 3600 ||
		old.LastUpdatedAt == nil || !old.LastUpdatedAt.Equal(now.Add(-25*time.Hour)) {
		t.Fatalf("expected a trend sample outside latest-liveness and performance windows: %+v", old)
	}
	successAt := now.Add(-3 * time.Minute)
	appendSample(storage.ProbeLivenessSample{
		ObservedAt: successAt, Success: true, HTTPStatus: 200, FirstTokenMS: 200,
		LatencyMS: 900, OutputTokens: 74, TPS: 105.7,
	})
	success := snapshot().Targets[0].LatestLiveness
	if success == nil || !success.Success || success.LatencyMS != 900 ||
		success.HTTPStatus != 200 || success.FirstTokenMS != 200 || success.OutputTokens != 74 ||
		success.TPS != 105.7 || !success.ObservedAt.Equal(successAt) {
		t.Fatalf("unexpected success sample: %+v", success)
	}
	failureAt := now.Add(-time.Minute)
	appendSample(storage.ProbeLivenessSample{
		ObservedAt: failureAt, HTTPStatus: 429, ErrorClass: "rate_limit", ErrorMessage: "private upstream response",
	})
	appendSample(storage.ProbeLivenessSample{ObservedAt: now.Add(-2 * time.Minute), Success: true})
	failure := snapshot().Targets[0].LatestLiveness
	if failure == nil || failure.Success || failure.ErrorClass != "rate_limit" || !failure.ObservedAt.Equal(failureAt) {
		t.Fatalf("expected latest sample by observed time: %+v", failure)
	}
	appendSample(storage.ProbeLivenessSample{ObservedAt: now, ErrorClass: "private response text"})
	if got := snapshot().Targets[0].LatestLiveness; got == nil || got.ErrorClass != "" {
		t.Fatalf("non-public error class: %+v", got)
	}

	candyAt := now.Add(-time.Hour)
	if err := intel.Runs.Append(&storage.ProbeIntelligenceRun{
		TargetID: target.ID, DetectorKey: intelligence.DetectorKeyCandy, ObservedAt: candyAt,
		Status: storage.IntelligenceStatusNormal,
	}); err != nil {
		t.Fatal(err)
	}
	for _, visibility := range []struct{ enabled, published bool }{{false, true}, {true, false}} {
		liveness.Enabled, liveness.EmbedVisible = visibility.enabled, visibility.published
		save(liveness)
		site.ShowIdentityColumn = false
		if snap := snapshot(); len(snap.Targets) != 0 || snap.LatestData != nil {
			t.Fatalf("identity-disabled site included hidden data: %+v", snap)
		}
		site.ShowIdentityColumn = true
		snap := snapshot()
		row := snap.Targets[0]
		if row.Performance != nil || row.LatestLiveness != nil || row.Trend != nil ||
			row.TrendWindowMinutes != 0 || row.Candy == nil || row.LastUpdatedAt == nil ||
			!row.LastUpdatedAt.Equal(candyAt) || snap.LatestData == nil || !snap.LatestData.Equal(candyAt) {
			t.Fatalf("hidden liveness leaked into snapshot: %+v", snap)
		}
	}
	liveness.Enabled, liveness.EmbedVisible = true, true
	save(liveness)
	if got := snapshot().Targets[0].LatestLiveness; got == nil || !got.ObservedAt.Equal(now) {
		t.Fatalf("restored plugin did not reuse liveness history: %+v", got)
	}
}
