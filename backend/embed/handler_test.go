package embed

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestOverviewDisplaysStandardSpeedMedians(t *testing.T) {
	snapshot := SiteSnapshot{Targets: []PublicTargetStatus{
		{Performance: &intelligence.PerformanceSummary{
			SpeedSummary: intelligence.SpeedSummary{SpeedSteadyTPSP50: 147.3, SpeedE2ETPSP50: 22.4},
		}},
		{Performance: &intelligence.PerformanceSummary{
			TPSStats:     intelligence.TPSStats{TPS: 999.9},
			SpeedSummary: intelligence.SpeedSummary{SpeedE2ETPSP50: 18.2},
		}},
	}}
	rendered, err := executeHTMLTemplate(ssrTemplates.overview, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	page := string(rendered)
	for _, want := range []string{
		`class="tps-pair"`, `class="tps-primary"><small>稳态</small>147.3`,
		`class="tps-secondary"><small>端到端</small>22.4`,
		"<small>稳态</small>—", "<small>端到端</small>18.2", "不含首字等待", "包含首字等待",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(page, "999.9") || strings.Count(page, `class="tps-note"`) != 1 {
		t.Error("expected standard speed data only and one explanation per page")
	}
}

func TestEmbedSSROverviewSubpagesXSSAndZeroScript(t *testing.T) {
	svc, intel := openTestEmbedEnv(t)
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	svc.NowFunc = func() time.Time { return now }

	xssPayload := `<script>alert("xss")</script><img src=x onerror=alert(1)>`
	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name:             "codex-" + xssPayload,
		Slug:             "codex-xss",
		PriceMultiplier:  0.123789,
		RechargeRate:     6.7038,
		RechargeRateMode: "manual",
		Tags:             []string{"private-tag"},
		Notes:            "private-note",
		Family:           storage.ProbeFamilyCodex,
		SourceKind:       storage.ProbeSourceDirect,
		BaseURL:          "https://secret-upstream-host.local",
		APIKey:           "sk-never-leak-this-key-123456",
		Protocol:         storage.ProbeProtocolOpenAIChat,
		Enabled:          true,
		EmbedVisible:     true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := intel.SaveTargetDetectors(target.ID, []intelligence.DetectorConfigInput{
		{DetectorKey: intelligence.DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 180, EmbedVisible: true},
		{DetectorKey: intelligence.DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600, EmbedVisible: true},
		{DetectorKey: intelligence.DetectorKeyLMFPD, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 10800, EmbedVisible: true},
		{DetectorKey: intelligence.DetectorKeyPelican, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600, EmbedVisible: true},
	}); err != nil {
		t.Fatalf("save detectors: %v", err)
	}

	_ = intel.Liveness.Append(&storage.ProbeLivenessSample{
		TargetID:     target.ID,
		ModelName:    "gpt-6.2-sol",
		Success:      true,
		HTTPStatus:   200,
		FirstTokenMS: 510,
		LatencyMS:    1510,
		OutputTokens: 48,
		TPS:          48.0,
		ObservedAt:   now.Add(-time.Minute),
	})
	_ = intel.Runs.Append(&storage.ProbeIntelligenceRun{
		TargetID:    target.ID,
		DetectorKey: intelligence.DetectorKeyCandy,
		ModelName:   "gpt-6.2-sol",
		Status:      storage.IntelligenceStatusSuspected,
		Summary:     "未通过：回答包含注入 " + xssPayload,
		DetailJSON:  `{"answer":"` + strings.ReplaceAll(xssPayload, `"`, `\"`) + `","passed":false}`,
		ObservedAt:  now.Add(-2 * time.Minute),
	})
	_ = intel.Runs.Append(&storage.ProbeIntelligenceRun{
		TargetID:     target.ID,
		DetectorKey:  intelligence.DetectorKeyLMFPD,
		ModelName:    "gpt-6.2-sol",
		Status:       storage.IntelligenceStatusNormal,
		Summary:      "最像 gpt-6.2-sol（排第 1）",
		ClaimedRank:  1,
		TopCandidate: "gpt-6.2-sol",
		DetailJSON:   `{"claimed_model":"gpt-6.2-sol","claimed_in_bank":true,"decision":"model","probability":0.89,"top_candidates":[{"id":"gpt-6.2-sol","display_name":"gpt-6.2-sol","probability":0.89}]}`,
		ObservedAt:   now.Add(-3 * time.Minute),
	})
	pelicanRun := &storage.ProbeIntelligenceRun{
		TargetID:    target.ID,
		DetectorKey: intelligence.DetectorKeyPelican,
		ModelName:   "gpt-6.2-sol",
		Status:      storage.IntelligenceStatusNormal,
		Summary:     "已生成画面",
		ArtifactSVG: `<!doctype html><html><body><svg viewBox="0 0 100 100"><circle cx="50" cy="50" r="20"/></svg></body></html>`,
		ObservedAt:  now.Add(-4 * time.Minute),
	}
	_ = intel.Runs.Append(pelicanRun)

	_, err = svc.CreateSite(SiteInput{
		Slug:               "portal",
		Title:              "渠道性能 " + xssPayload,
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

	assertPublic := func(body string) {
		t.Helper()
		for _, private := range []string{"price_multiplier", "recharge_rate", `"tags"`, `"notes"`, "0.123789", "6.7038", "private-tag", "private-note"} {
			if strings.Contains(body, private) {
				t.Errorf("公开响应包含管理字段或值 %q", private)
			}
		}
	}
	pages := []string{
		"/embed?site=portal",
		"/embed/candy?site=portal&target=codex-xss",
		"/embed/fingerprint?site=portal&target=codex-xss",
		"/embed/pelican?site=portal&target=codex-xss",
	}
	for _, u := range pages {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", u, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		assertPublic(body)
		lower := strings.ToLower(body)
		if strings.Contains(lower, "<script") {
			t.Fatalf("GET %s must contain zero <script> tags, body snippet found script", u)
		}
		if strings.Contains(body, xssPayload) {
			t.Fatalf("GET %s failed to escape XSS payload", u)
		}
		if strings.Contains(body, "sk-never-leak") || strings.Contains(body, "secret-upstream-host.local") {
			t.Fatalf("GET %s leaked internal secret or upstream URL", u)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'self' https://portal.example.com") {
			t.Fatalf("GET %s unexpected CSP: %s", u, csp)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s expected Cache-Control: no-store, got %q", u, rec.Header().Get("Cache-Control"))
		}
	}

	// 验证主表自动刷新 meta 与双沙箱缩略图 iframe。
	recOverview := httptest.NewRecorder()
	router.ServeHTTP(recOverview, httptest.NewRequest(http.MethodGet, "/embed?site=portal", nil))
	ovBody := recOverview.Body.String()
	if !strings.Contains(ovBody, `<meta http-equiv="refresh" content="15">`) {
		t.Fatalf("overview missing meta refresh")
	}
	if !strings.Contains(ovBody, `<iframe sandbox="allow-scripts"`) || !strings.Contains(ovBody, pelicanRun.RunUUID) {
		t.Fatalf("overview missing sandboxed pelican thumbnail iframe")
	}

	// 验证单张 Pelican 隔离端点强沙箱 CSP。
	recPelican := httptest.NewRecorder()
	router.ServeHTTP(recPelican, httptest.NewRequest(http.MethodGet, "/embed/pelican/"+pelicanRun.RunUUID+"?site=portal", nil))
	assertPublic(recPelican.Body.String())
	if recPelican.Code != http.StatusOK {
		t.Fatalf("pelican artifact status=%d", recPelican.Code)
	}
	wantPelicanCSP := "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'; sandbox allow-scripts; frame-ancestors 'self' https://portal.example.com"
	if recPelican.Header().Get("Content-Security-Policy") != wantPelicanCSP {
		t.Fatalf("unexpected pelican CSP: got %q want %q", recPelican.Header().Get("Content-Security-Policy"), wantPelicanCSP)
	}
	if !strings.Contains(recPelican.Body.String(), "<svg") {
		t.Fatalf("pelican body missing svg")
	}

	// 验证公开 JSON API + CORS 白名单 + 零敏感信息泄漏。
	reqAllowed := httptest.NewRequest(http.MethodGet, "/api/public/status?site=portal", nil)
	reqAllowed.Header.Set("Origin", "https://portal.example.com")
	recJSON := httptest.NewRecorder()
	router.ServeHTTP(recJSON, reqAllowed)
	if recJSON.Code != http.StatusOK {
		t.Fatalf("public status code=%d", recJSON.Code)
	}
	if recJSON.Header().Get("Access-Control-Allow-Origin") != "https://portal.example.com" {
		t.Fatalf("expected CORS allow origin https://portal.example.com, got %q", recJSON.Header().Get("Access-Control-Allow-Origin"))
	}
	rawJSON := recJSON.Body.String()
	assertPublic(rawJSON)
	if strings.Contains(rawJSON, "sk-never-leak") || strings.Contains(rawJSON, "secret-upstream-host.local") {
		t.Fatalf("public status JSON leaked internal fields: %s", rawJSON)
	}
	var parsed struct {
		Data SiteSnapshot `json:"data"`
	}
	if err := json.Unmarshal(recJSON.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode public status: %v", err)
	}
	if len(parsed.Data.Targets) != 1 || parsed.Data.Targets[0].Slug != "codex-xss" {
		t.Fatalf("unexpected public targets: %+v", parsed.Data.Targets)
	}

	// 非白名单 Origin 不应收到 Access-Control-Allow-Origin。
	reqDenied := httptest.NewRequest(http.MethodGet, "/api/public/status?site=portal", nil)
	reqDenied.Header.Set("Origin", "https://evil.example")
	recDenied := httptest.NewRecorder()
	router.ServeHTTP(recDenied, reqDenied)
	if recDenied.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS header for disallowed origin: %q", recDenied.Header().Get("Access-Control-Allow-Origin"))
	}

	// OPTIONS 预检返回 204 并携带允许头。
	reqOpt := httptest.NewRequest(http.MethodOptions, "/api/public/status?site=portal", nil)
	reqOpt.Header.Set("Origin", "https://portal.example.com")
	recOpt := httptest.NewRecorder()
	router.ServeHTTP(recOpt, reqOpt)
	if recOpt.Code != http.StatusNoContent || recOpt.Header().Get("Access-Control-Allow-Origin") != "https://portal.example.com" {
		t.Fatalf("unexpected OPTIONS response: code=%d cors=%q", recOpt.Code, recOpt.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestPelicanGalleryMultiRowAndDayGroupingHTML(t *testing.T) {
	svc, intel := openTestEmbedEnv(t)
	nowLocal := time.Date(2026, 11, 24, 15, 0, 0, 0, time.Local)
	svc.NowFunc = func() time.Time { return nowLocal.UTC() }

	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name:         "codex-multi",
		Slug:         "codex-multi",
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://api.example.com",
		APIKey:       "sk-test-secret",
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
	if _, err := svc.CreateSite(SiteInput{
		Slug:               "portal",
		Title:              "渠道性能",
		Enabled:            true,
		ShowIdentityColumn: true,
	}); err != nil {
		t.Fatalf("create site: %v", err)
	}

	runs := []*storage.ProbeIntelligenceRun{
		{
			TargetID:    target.ID,
			DetectorKey: intelligence.DetectorKeyPelican,
			ModelName:   "gpt-5.3-codex",
			Status:      storage.IntelligenceStatusNormal,
			Summary:     "已生成画面",
			LatencyMS:   1800,
			ArtifactSVG: "<!doctype html><html><body><svg></svg></body></html>",
			ObservedAt:  nowLocal.Add(-1 * time.Hour).UTC(),
		},
		{
			TargetID:    target.ID,
			DetectorKey: intelligence.DetectorKeyPelican,
			ModelName:   "gpt-5.3-codex",
			Status:      storage.IntelligenceStatusNormal,
			Summary:     "已生成画面",
			LatencyMS:   2200,
			ArtifactSVG: "<!doctype html><html><body><svg></svg></body></html>",
			ObservedAt:  nowLocal.AddDate(0, 0, -1).UTC(),
		},
	}
	for _, r := range runs {
		if err := intel.Runs.Append(r); err != nil {
			t.Fatalf("append run: %v", err)
		}
	}

	router := gin.New()
	svc.RegisterPublic(router)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/pelican?site=portal&target=codex-multi", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(strings.ToLower(body), "<script") {
		t.Fatalf("pelican gallery must remain zero-script")
	}
	for _, want := range []string{
		`class="gallery-stage"`,
		`name="pelican-cols"`,
		`id="day-2026-11-24"`,
		`id="day-2026-11-23"`,
		`>今天<`,
		`>昨天<`,
		`class="gallery-grid"`,
		`<iframe class="gallery-frame" sandbox="allow-scripts"`,
		`共 2 幅 · 2 天`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("pelican gallery HTML missing %q", want)
		}
	}
}

func TestPublicLatestLivenessAndPelicanTokens(t *testing.T) {
	svc, intel := openTestEmbedEnv(t)
	off := false
	svc.UpdateRuntimeConfig(config.EmbedConfig{RateLimitEnabled: &off})
	now := time.Date(2026, 11, 30, 10, 20, 0, 0, time.UTC)
	svc.NowFunc = func() time.Time { return now }
	intel.SetOnPublicDataChanged(svc.InvalidateSnapshots)
	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name: "public-metrics", BaseURL: "https://probe.example.com",
		SourceKind: storage.ProbeSourceDirect, Enabled: true, EmbedVisible: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateSite(SiteInput{
		Slug: "portal", Title: "public metrics", Enabled: true, ShowIdentityColumn: true,
	}); err != nil {
		t.Fatal(err)
	}
	liveness := intelligence.DetectorConfigInput{
		DetectorKey: intelligence.DetectorKeyLiveness, Enabled: true, EmbedVisible: true, ModelName: "probe-model",
	}
	pelican := intelligence.DetectorConfigInput{
		DetectorKey: intelligence.DetectorKeyPelican, Enabled: true, EmbedVisible: true, ModelName: "pelican-model",
	}
	save := func(inputs ...intelligence.DetectorConfigInput) {
		t.Helper()
		if _, err := intel.SaveTargetDetectors(target.ID, inputs); err != nil {
			t.Fatal(err)
		}
	}
	save(liveness, pelican)
	router := gin.New()
	svc.RegisterPublic(router)
	get := func(path string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != status {
			t.Fatalf("GET %s: status %d, want %d", path, rec.Code, status)
		}
		return rec.Body.String()
	}
	const overview = "/embed?site=portal"
	const status = "/api/public/status?site=portal"
	const gallery = "/embed/pelican?site=portal&target=public-metrics"
	publicRow := func() map[string]json.RawMessage {
		t.Helper()
		var reply struct {
			Data struct{ Targets []map[string]json.RawMessage }
		}
		if err := json.Unmarshal([]byte(get(status, http.StatusOK)), &reply); err != nil {
			t.Fatal(err)
		}
		if len(reply.Data.Targets) != 1 {
			t.Fatalf("expected one target: %+v", reply.Data.Targets)
		}
		return reply.Data.Targets[0]
	}
	row := publicRow()
	if row["latest_liveness"] != nil || row["performance"] == nil || row["trend_window_minutes"] == nil {
		t.Fatalf("incorrect fields for enabled probe without samples: %+v", row)
	}
	var trend []json.RawMessage
	if err := json.Unmarshal(row["trend"], &trend); err != nil || len(trend) != 60 {
		t.Fatalf("expected 60 visible trend cells: count=%d err=%v", len(trend), err)
	}
	if page := get(overview, http.StatusOK); !strings.Contains(page, "最近测活 · 待测") || strings.Count(page, `class="tcell"`) != 60 {
		t.Fatal("sampleless overview did not render pending label and 60 trend cells")
	}

	for _, sample := range []storage.ProbeLivenessSample{
		{Success: true, LatencyMS: 900, FirstTokenMS: 123, OutputTokens: 45, TPS: 55.5, HTTPStatus: 200, ObservedAt: now.Add(-time.Minute)},
		{ErrorClass: "timeout", ErrorMessage: "private upstream response", ObservedAt: now},
	} {
		sample.TargetID = target.ID
		sample.Trigger, sample.ServiceTier, sample.RequestIDShape = "manual", "private-tier", "uuid"
		if err := intel.Liveness.Append(&sample); err != nil {
			t.Fatal(err)
		}
		svc.InvalidateSnapshots()
		for _, body := range []string{get(status, http.StatusOK), get(overview, http.StatusOK)} {
			for _, field := range []string{"request_id_shape", "service_tier", "private-tier", `"trigger"`, "headers_ms", "first_visible_text_ms", "usage_estimated"} {
				if strings.Contains(body, field) {
					t.Fatalf("public diagnostics leak: %s", field)
				}
			}
		}
		raw := publicRow()["latest_liveness"]
		var latest PublicLivenessLatest
		wantError := sample.ErrorClass
		if sample.Success {
			wantError = ""
		}
		if err := json.Unmarshal(raw, &latest); err != nil || latest.Success != sample.Success ||
			latest.LatencyMS != sample.LatencyMS || latest.OutputTokens != sample.OutputTokens ||
			latest.ErrorClass != wantError || !latest.ObservedAt.Equal(sample.ObservedAt) ||
			strings.Contains(string(raw), "error_message") || strings.Contains(string(raw), "private upstream response") {
			t.Fatalf("unexpected JSON latest sample: %s, err=%v", raw, err)
		}
		page := get(overview, http.StatusOK)
		clock := sample.ObservedAt.Local().Format("15:04")
		marker := "最近测活 · 失败 · " + clock + " · timeout"
		if sample.Success {
			marker = "最近测活 · 成功 · " + clock + " · 900ms"
			if !strings.Contains(page, "首字 123ms · 延迟 900ms · 输出 45 tok · TPS 55.5 · HTTP 200 · "+
				sample.ObservedAt.Local().Format("2006-01-02 15:04:05")) {
				t.Fatal("latest-sample tooltip is missing metrics")
			}
		}
		if !strings.Contains(page, marker) || strings.Contains(page, "private upstream response") {
			t.Fatal("overview latest-sample marker missing or leaked private data")
		}
	}
	for i, tokens := range []int{1832, 0} {
		latest := &storage.ProbeIntelligenceRun{
			TargetID: target.ID, DetectorKey: intelligence.DetectorKeyPelican,
			ModelName: pelican.ModelName, Status: storage.IntelligenceStatusNormal,
			LatencyMS: 986, OutputTokens: tokens, ObservedAt: now.Add(time.Duration(i-1) * time.Second),
			ArtifactSVG: "<svg></svg>",
		}
		if err := intel.Runs.Append(latest); err != nil {
			t.Fatal(err)
		}
		svc.InvalidateSnapshots()
		var summary map[string]json.RawMessage
		if err := json.Unmarshal(publicRow()["pelican"], &summary); err != nil {
			t.Fatal(err)
		}
		main := get(overview, http.StatusOK)
		wall := get(gallery, http.StatusOK)
		if tokens > 0 {
			if string(summary["latest_output_tokens"]) != "1832" ||
				!strings.Contains(main, `画廊 · 1832 tok"`) ||
				!strings.Contains(wall, `pelican-model · 986ms · 1832 tok"`) {
				t.Fatal("pelican token count differs between JSON, thumbnail and gallery")
			}
		} else if summary["latest_output_tokens"] != nil || strings.Contains(main, "1832 tok") ||
			!strings.Contains(wall, `title="pelican-model · 986ms">pelican-model · 986ms</span>`) ||
			strings.Contains(wall, " · 0 tok") {
			t.Fatal("zero-token pelican run rendered a token count")
		}
	}

	for _, state := range []struct{ enabled, published bool }{{false, true}, {true, false}} {
		liveness.Enabled, liveness.EmbedVisible = state.enabled, state.published
		save(liveness)
		row := publicRow()
		for _, key := range []string{"latest_liveness", "performance", "trend", "trend_window_minutes"} {
			if row[key] != nil {
				t.Fatalf("hidden liveness field %q present in JSON", key)
			}
		}
		page := get(overview, http.StatusOK)
		if strings.Contains(page, "最近测活 ·") || strings.Contains(page, `class="tcell"`) ||
			strings.Count(page, ">—</td>") != 5 ||
			!strings.Contains(page, `data-label="测活可用率">—</td>`) {
			t.Fatal("hidden liveness should render five placeholders and no details")
		}
	}
	pelican.Enabled = false
	save(pelican)
	if body := get(status, http.StatusOK); !strings.Contains(body, `"targets":[]`) ||
		strings.Contains(get(overview, http.StatusOK), "public-metrics") {
		t.Fatal("target without any public plugin was still rendered")
	}
}

func TestEmbedChannelNameWrapsWithoutEllipsisTruncation(t *testing.T) {
	if !strings.Contains(sharedCSS, "table.perf-table .col-channel  { width: 18%; }") {
		t.Fatal("expected wider channel column width in embed overview table")
	}
	if !strings.Contains(sharedCSS, "white-space: normal;") || !strings.Contains(sharedCSS, "overflow-wrap: anywhere;") {
		t.Fatal("expected channel pill/name styles to wrap long channel names instead of truncating")
	}
	pillStart := strings.Index(sharedCSS, ".channel-pill {")
	pillEnd := strings.Index(sharedCSS, ".fam-codex")
	if pillStart < 0 || pillEnd <= pillStart {
		t.Fatal("could not locate channel pill CSS block")
	}
	block := sharedCSS[pillStart:pillEnd]
	if strings.Contains(block, "text-overflow: ellipsis") || strings.Contains(block, "white-space: nowrap") {
		t.Fatalf("channel pill/name CSS should not truncate channel names: %s", block)
	}
}
