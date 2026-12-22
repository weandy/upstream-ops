package embed

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupEmbedBenchmarkFixture(t testing.TB) (*Service, *gin.Engine, *SiteDTO) {
	t.Helper()
	// 复用测试环境初始化逻辑，兼容 *testing.T 和 *testing.B。
	db, err := storage.Open(storage.DBConfig{
		Driver: storage.DBDriverSQLite,
		Path:   t.TempDir() + "/embed-cache.db",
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

	intel := intelligence.NewService(db, nil, nil, nil, nil)
	svc := NewService(db, intel)
	off := false
	ttl := 5
	svc.UpdateRuntimeConfig(config.EmbedConfig{
		CacheTTLSeconds:  &ttl,
		RateLimitEnabled: &off,
	})

	now := time.Now().UTC()
	for i := 1; i <= 6; i++ {
		target, err := intel.CreateTarget(intelligence.TargetInput{
			Name:         fmt.Sprintf("channel-%d", i),
			Slug:         fmt.Sprintf("channel-%d", i),
			Family:       storage.ProbeFamilyCodex,
			SourceKind:   storage.ProbeSourceDirect,
			BaseURL:      "https://api.example.com",
			Protocol:     storage.ProbeProtocolOpenAIChat,
			Enabled:      true,
			EmbedVisible: true,
		})
		if err != nil {
			t.Fatalf("create target: %v", err)
		}
		_, _ = intel.SaveTargetDetectors(target.ID, []intelligence.DetectorConfigInput{
			{DetectorKey: intelligence.DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 180, EmbedVisible: true},
			{DetectorKey: intelligence.DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600, EmbedVisible: true},
		})
		_ = intel.Liveness.Append(&storage.ProbeLivenessSample{
			TargetID:     target.ID,
			ModelName:    "gpt-6.2-sol",
			Success:      true,
			HTTPStatus:   200,
			FirstTokenMS: 450,
			LatencyMS:    1450,
			OutputTokens: 45,
			TPS:          45,
			ObservedAt:   now.Add(-time.Minute),
		})
		_ = intel.Runs.Append(&storage.ProbeIntelligenceRun{
			TargetID:    target.ID,
			DetectorKey: intelligence.DetectorKeyCandy,
			ModelName:   "gpt-6.2-sol",
			Status:      storage.IntelligenceStatusNormal,
			Summary:     "通过：答案为 21",
			ObservedAt:  now.Add(-2 * time.Minute),
		})
	}

	site, err := svc.CreateSite(SiteInput{
		Slug:               "portal",
		Title:              "渠道性能",
		Eyebrow:            "CHANNEL PERFORMANCE",
		Enabled:            true,
		RefreshSeconds:     15,
		AllowedOrigins:     []string{"https://portal.example.com"},
		CORSOrigins:        []string{"https://portal.example.com"},
		Theme:              "paper",
		ShowIdentityColumn: true,
	})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}

	router := gin.New()
	svc.RegisterPublic(router)
	return svc, router, site
}

func TestEmbedMicroCacheSingleflightInvalidationAndCORSIsolation(t *testing.T) {
	svc, router, site := setupEmbedBenchmarkFixture(t)
	now := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	svc.NowFunc = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	// 1. 50 个并发请求同时打 /embed?site=portal，singleflight 必须合并为仅 1 次查库构建。
	const workers = 50
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
			if rec.Code != http.StatusOK {
				errs <- fmt.Errorf("status=%d", rec.Code)
				return
			}
			if !strings.Contains(rec.Body.String(), "theme-paper") {
				errs <- fmt.Errorf("missing theme-paper")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent request failed: %v", err)
	}
	if got := svc.SnapshotBuildCount(); got != 1 {
		t.Fatalf("expected exactly 1 snapshot DB build under 50 concurrent requests, got %d", got)
	}

	// 2. 紧接着查 /api/public/status 共享主快照缓存（不增加查库次数），且多 Origin CORS 头严格隔离！
	reqOK := httptest.NewRequest(http.MethodGet, "/api/public/status?site=portal", nil)
	reqOK.Header.Set("Origin", "https://portal.example.com")
	recOK := httptest.NewRecorder()
	router.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || recOK.Header().Get("X-Embed-Cache") != cacheStatusHit || recOK.Header().Get("Access-Control-Allow-Origin") != "https://portal.example.com" {
		t.Fatalf("unexpected cached CORS hit: code=%d cache=%q cors=%q", recOK.Code, recOK.Header().Get("X-Embed-Cache"), recOK.Header().Get("Access-Control-Allow-Origin"))
	}

	reqBad := httptest.NewRequest(http.MethodGet, "/api/public/status?site=portal", nil)
	reqBad.Header.Set("Origin", "https://evil.example")
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusOK || recBad.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("CORS header leaked across cached responses: %q", recBad.Header().Get("Access-Control-Allow-Origin"))
	}
	if got := svc.SnapshotBuildCount(); got != 1 {
		t.Fatalf("public status should share snapshot cache, got build count %d", got)
	}

	// 3. 管理员更新站点主题为 dark：写穿透主动失效缓存，无需等 5s TTL 立刻生效！
	if _, err := svc.UpdateSite(site.ID, SiteInput{
		Slug:               site.Slug,
		Title:              "暗色性能看板",
		Eyebrow:            site.Eyebrow,
		Enabled:            true,
		RefreshSeconds:     15,
		AllowedOrigins:     site.AllowedOrigins,
		CORSOrigins:        site.CORSOrigins,
		Theme:              "dark",
		ShowIdentityColumn: true,
	}); err != nil {
		t.Fatalf("update site: %v", err)
	}
	recAfterUpdate := httptest.NewRecorder()
	router.ServeHTTP(recAfterUpdate, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
	if recAfterUpdate.Code != http.StatusOK ||
		recAfterUpdate.Header().Get("X-Embed-Cache") != cacheStatusMiss ||
		!strings.Contains(recAfterUpdate.Body.String(), "theme-dark") ||
		!strings.Contains(recAfterUpdate.Body.String(), "暗色性能看板") {
		t.Fatalf("expected immediate cache invalidation after UpdateSite, cache=%q", recAfterUpdate.Header().Get("X-Embed-Cache"))
	}
	if got := svc.SnapshotBuildCount(); got != 2 {
		t.Fatalf("expected build count 2 after invalidation, got %d", got)
	}

	// 4. 推进虚拟时钟超过 5s TTL 后应重新构建一次。
	mu.Lock()
	now = now.Add(6 * time.Second)
	mu.Unlock()
	recExpired := httptest.NewRecorder()
	router.ServeHTTP(recExpired, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
	if recExpired.Code != http.StatusOK || recExpired.Header().Get("X-Embed-Cache") != cacheStatusMiss || svc.SnapshotBuildCount() != 3 {
		t.Fatalf("expected cache expiry rebuild, cache=%q builds=%d", recExpired.Header().Get("X-Embed-Cache"), svc.SnapshotBuildCount())
	}

	// 5. 关闭微缓存（TTL=0）应返回 X-Embed-Cache: BYPASS 并实时查库。
	zero := 0
	off := false
	svc.UpdateRuntimeConfig(config.EmbedConfig{CacheTTLSeconds: &zero, RateLimitEnabled: &off})
	recBypass := httptest.NewRecorder()
	router.ServeHTTP(recBypass, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
	if recBypass.Header().Get("X-Embed-Cache") != cacheStatusBypass || svc.SnapshotBuildCount() != 4 {
		t.Fatalf("expected BYPASS when TTL=0, cache=%q builds=%d", recBypass.Header().Get("X-Embed-Cache"), svc.SnapshotBuildCount())
	}
}

func TestBoundedCacheEvictsWhenFull(t *testing.T) {
	c := newBoundedCache[int](3)
	now := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	c.Set("k1", 1, 5*time.Second, now)
	c.Set("k2", 2, 10*time.Second, now)
	c.Set("k3", 3, 15*time.Second, now)
	// 插入第 4 个时，容量限制 3 必须淘汰最早过期的 k1。
	c.Set("k4", 4, 20*time.Second, now)
	if _, ok := c.Get("k1", now); ok {
		t.Fatalf("expected oldest key k1 to be evicted")
	}
	if v, ok := c.Get("k4", now); !ok || v != 4 {
		t.Fatalf("expected k4=4 present, got (%d, %v)", v, ok)
	}
}

func TestSingleflightGroupRecoversFromPanicWithoutDeadlock(t *testing.T) {
	var sf singleflightGroup[string]
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_, _, _ = sf.Do("k", func() (string, error) {
			panic("embed boom")
		})
	}()
	if !panicked {
		t.Fatal("expected panic to propagate")
	}

	done := make(chan struct{})
	go func() {
		v, shared, err := sf.Do("k", func() (string, error) {
			return "recovered", nil
		})
		if err != nil || shared || v != "recovered" {
			t.Errorf("unexpected follow-up result: v=%q shared=%v err=%v", v, shared, err)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("deadlock detected after panic in singleflightGroup.Do")
	}
}

func BenchmarkEmbedOverviewCache(b *testing.B) {
	svc, router, _ := setupEmbedBenchmarkFixture(b)
	off := false

	b.Run("NoCache_TTL0", func(b *testing.B) {
		zero := 0
		svc.UpdateRuntimeConfig(config.EmbedConfig{CacheTTLSeconds: &zero, RateLimitEnabled: &off})
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})

	b.Run("MicroCache_TTL5s", func(b *testing.B) {
		five := 5
		svc.UpdateRuntimeConfig(config.EmbedConfig{CacheTTLSeconds: &five, RateLimitEnabled: &off})
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}

func TestQuietHoursTrendByTarget(t *testing.T) {
	svc, _, site := setupEmbedBenchmarkFixture(t)
	intel := svc.intel
	now := time.Now().UTC()
	svc.NowFunc = func() time.Time { return now }
	on := true
	if err := intel.UpdateBackoffConfig(config.IntelligenceConfig{QuietHours: config.QuietHoursConfig{
		Enabled: &on, Timezone: "UTC", Start: now.Add(-time.Hour).Format("15:04"),
		End:   now.Add(time.Hour).Format("15:04"),
		Rules: map[string]config.QuietHoursRule{"liveness": {Mode: "interval", IntervalSeconds: 360}},
	}}); err != nil {
		t.Fatal(err)
	}
	targets, err := intel.ListTargets()
	if err != nil || len(targets) < 2 {
		t.Fatalf("获取测试目标失败：%v", err)
	}
	first := targets[0]
	if _, err := intel.SaveTargetDetectors(first.ID, []intelligence.DetectorConfigInput{{
		DetectorKey: intelligence.DetectorKeyLiveness, Enabled: true, ModelName: "test",
		IntervalSeconds: 180, EmbedVisible: true, QuietHours: &storage.QuietHoursOverride{Mode: "interval", IntervalSeconds: 540},
	}}); err != nil {
		t.Fatal(err)
	}
	single, err := intel.GetTargetOverview(first.ID)
	if err != nil || single.TrendWindowMinutes != 540 {
		t.Fatalf("单目标趋势未按自定义周期分桶：%v，%v", single, err)
	}
	all, err := intel.ListTargetOverviews()
	if err != nil || len(all) != len(targets) {
		t.Fatalf("批量概览失败：%v", err)
	}
	public, err := svc.BuildSiteSnapshot(site)
	if err != nil || len(public.Targets) != len(targets) {
		t.Fatalf("公开页快照失败：%v", err)
	}
	check := func(slug string, minutes int) {
		t.Helper()
		want := 360
		if slug == first.Slug {
			want = 540
		}
		if minutes != want {
			t.Fatalf("目标 %s 趋势窗为 %d 分钟，期望 %d", slug, minutes, want)
		}
	}
	for _, row := range all {
		check(row.Target.Slug, row.TrendWindowMinutes)
	}
	for _, row := range public.Targets {
		check(row.Slug, row.TrendWindowMinutes)
	}
}

func TestDetectorSavePublicCacheInvalidation(t *testing.T) {
	db := openTestEmbedDB(t)
	intel := intelligence.NewService(db, nil, nil, nil, nil)
	svc := NewService(db, intel)
	intel.SetOnPublicDataChanged(svc.InvalidateSnapshots)
	now := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)
	svc.NowFunc = func() time.Time { return now }
	off, ttl := false, 60
	svc.UpdateRuntimeConfig(config.EmbedConfig{CacheTTLSeconds: &ttl, RateLimitEnabled: &off})
	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name: "cache-probe", BaseURL: "https://probe.example.com",
		SourceKind: storage.ProbeSourceDirect, Enabled: true, EmbedVisible: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateSite(SiteInput{
		Slug: "portal", Title: "public cache", Enabled: true, ShowIdentityColumn: true,
	}); err != nil {
		t.Fatal(err)
	}
	keys := []string{intelligence.DetectorKeyLiveness, intelligence.DetectorKeyCandy,
		intelligence.DetectorKeyLMFPD, intelligence.DetectorKeyPelican}
	save := func(enabled, published bool) {
		t.Helper()
		configs := make([]intelligence.DetectorConfigInput, 0, len(keys))
		for _, key := range keys {
			configs = append(configs, intelligence.DetectorConfigInput{
				DetectorKey: key, ModelName: "cache-model", Enabled: enabled, EmbedVisible: published,
			})
		}
		if _, err := intel.SaveTargetDetectors(target.ID, configs); err != nil {
			t.Fatal(err)
		}
	}
	if err := intel.Liveness.Append(&storage.ProbeLivenessSample{
		TargetID: target.ID, Success: true, LatencyMS: 123, ObservedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	var pelicanUUID string
	for _, key := range keys[1:] {
		run := &storage.ProbeIntelligenceRun{
			TargetID: target.ID, DetectorKey: key, Status: storage.IntelligenceStatusNormal,
			ObservedAt: now, OutputTokens: 882, ArtifactSVG: "<svg>cache-marker</svg>",
		}
		if err := intel.Runs.Append(run); err != nil {
			t.Fatal(err)
		}
		if key == intelligence.DetectorKeyPelican {
			pelicanUUID = run.RunUUID
		}
	}

	router := gin.New()
	svc.RegisterPublic(router)
	request := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	type routeCase struct {
		path, marker string
		hiddenStatus int
	}
	routes := []routeCase{
		{"/embed?site=portal", "最近测活 · 成功", http.StatusOK},
		{"/api/public/status?site=portal", `"latest_output_tokens":882`, http.StatusOK},
		{"/embed/candy?site=portal&target=cache-probe", "cache-probe", http.StatusNotFound},
		{"/embed/fingerprint?site=portal&target=cache-probe", "cache-probe", http.StatusNotFound},
		{"/embed/pelican?site=portal&target=cache-probe", "882 tok", http.StatusNotFound},
		{"/embed/pelican/" + pelicanUUID + "?site=portal", "cache-marker", http.StatusNotFound},
	}
	check := func(t *testing.T, route routeCase, rec *httptest.ResponseRecorder, visible bool) {
		t.Helper()
		wantStatus := route.hiddenStatus
		if visible {
			wantStatus = http.StatusOK
		}
		body := rec.Body.String()
		if rec.Code != wantStatus || strings.Contains(body, route.marker) != visible {
			t.Fatalf("GET %s visibility=%v: status=%d, marker present=%v", route.path, visible, rec.Code, strings.Contains(body, route.marker))
		}
		if strings.Contains(route.path, "/api/public/status") {
			if strings.Contains(body, `"latest_liveness":`) != visible {
				t.Fatal("latest liveness JSON does not match visibility")
			}
			if !visible && !strings.Contains(body, `"targets":[]`) {
				t.Fatal("hidden target was included in JSON")
			}
		}
	}

	// Verify initial private writes, warm success/404 caches, and restore the original UUID.
	for _, state := range []struct{ enabled, published bool }{
		{true, false}, {true, true}, {false, true}, {true, true}, {true, false}, {true, true},
	} {
		save(state.enabled, state.published)
		for _, route := range routes {
			check(t, route, request(route.path), state.enabled && state.published)
			warm := request(route.path)
			check(t, route, warm, state.enabled && state.published)
			if got := warm.Header().Get("X-Embed-Cache"); got != cacheStatusHit {
				t.Fatalf("GET %s should hit the warmed cache, got %q", route.path, got)
			}
		}
	}

	type configReadGate struct {
		read    chan struct{}
		release chan struct{}
	}
	var nextConfigRead atomic.Pointer[configReadGate]
	if err := db.Callback().Query().After("gorm:after_query").Register("embed_test:hold_config_read", func(tx *gorm.DB) {
		if tx.Statement.Table != "probe_detector_configs" {
			return
		}
		if gate := nextConfigRead.Swap(nil); gate != nil {
			close(gate.read)
			<-gate.release
		}
	}); err != nil {
		t.Fatal(err)
	}

	for _, route := range routes {
		for _, initiallyVisible := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/initially-visible=%t", strings.Split(route.path, "?")[0], initiallyVisible), func(t *testing.T) {
				save(initiallyVisible, true)
				gate := &configReadGate{read: make(chan struct{}), release: make(chan struct{})}
				nextConfigRead.Store(gate)
				unblock := sync.OnceFunc(func() { close(gate.release) })
				defer unblock()
				defer nextConfigRead.Store(nil)

				previous := make(chan *httptest.ResponseRecorder, 1)
				go func() { previous <- request(route.path) }()
				select {
				case <-gate.read:
				case <-time.After(3 * time.Second):
					t.Fatal("old request did not reach the configuration read")
				}
				save(!initiallyVisible, true)
				current := make(chan *httptest.ResponseRecorder, 1)
				go func() { current <- request(route.path) }()
				select {
				case rec := <-current:
					check(t, route, rec, !initiallyVisible)
				case <-time.After(3 * time.Second):
					t.Fatal("post-save request joined the old in-flight build")
				}

				unblock()
				select {
				case rec := <-previous:
					check(t, route, rec, initiallyVisible)
				case <-time.After(3 * time.Second):
					t.Fatal("old request did not complete")
				}
				check(t, route, request(route.path), !initiallyVisible)
			})
		}
	}
	runs, err := intel.Runs.ListByTargetAndDetector(target.ID, intelligence.DetectorKeyPelican, 10)
	if err != nil || len(runs) != 1 || runs[0].RunUUID != pelicanUUID {
		t.Fatalf("management history lost the original run: count=%d err=%v", len(runs), err)
	}
	artifact, err := intel.Runs.FindByUUID(pelicanUUID)
	if err != nil || artifact.ArtifactSVG != "<svg>cache-marker</svg>" {
		t.Fatalf("management history lost the original artifact: %v", err)
	}
}
