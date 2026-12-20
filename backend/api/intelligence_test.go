package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/embed"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

type apiStubLLM struct{}

func (apiStubLLM) Complete(_ context.Context, req llmclient.Request) (*llmclient.Response, error) {
	content := "A gentle sunrise warms the calm blue ocean horizon."
	switch {
	case strings.Contains(req.Prompt, "糖果"):
		content = "21"
	case strings.Contains(req.Prompt, "鹈鹕"):
		content = "```svg\n<svg viewBox=\"0 0 100 100\" xmlns=\"http://www.w3.org/2000/svg\"><circle cx=\"50\" cy=\"50\" r=\"20\"/></svg>\n```"
	}
	return &llmclient.Response{
		Content:            content,
		Complete:           true,
		HTTPStatus:         200,
		FirstTokenMS:       420,
		HeadersMS:          12,
		FirstVisibleTextMS: 430,
		ServiceTier:        "priority",
		RequestIDShape:     "hex32",
		UsageEstimated:     true,
		LatencyMS:          1220,
		OutputTokens:       16,
		TPS:                20,
		ErrorClass:         llmclient.ErrorClassOK,
	}, nil
}

func (apiStubLLM) ListModels(_ context.Context, _ llmclient.Endpoint) ([]string, error) {
	return []string{"gpt-6.2-sol", "gpt-6.2-astra"}, nil
}

func TestIntelligenceTargetsHTTPAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := storage.Open(storage.DBConfig{
		Driver: storage.DBDriverSQLite,
		Path:   filepath.Join(t.TempDir(), "api_intel.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	cipher, _ := crypto.NewCipher("api-test-secret-32-bytes-minimum!")
	intelSvc := intelligence.NewService(db, cipher, nil, apiStubLLM{}, nil)

	r := gin.New()
	Register(r, &Deps{
		DB:           db,
		Cipher:       cipher,
		Intelligence: intelSvc,
	})

	// 1. 创建目标
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/status" || req.Header.Get("Authorization") != "" {
			t.Errorf("unexpected status request: %s", req.URL.Path)
		}
		fmt.Fprint(w, `{"data":{"payment_fx_rate_cny_per_usd":"6.7038"}}`)
	}))
	defer status.Close()
	body := fmt.Sprintf(`{"name":"codex-plus","family":"codex","source_kind":"direct","base_url":%q,"api_key":"sk-secret123456","protocol":"openai_chat","enabled":true,"embed_visible":true,"price_multiplier":0.02,"tags":[" a ","a"],"notes":"internal"}`, status.URL)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/intelligence/targets", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST target status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Data storage.ProbeTarget `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.Data.ID == 0 || created.Data.Slug != "codex-plus" {
		t.Fatalf("unexpected created target: %+v", created.Data)
	}

	if created.Data.PriceMultiplier != 0.02 || created.Data.RechargeRate != 6.7038 || created.Data.RechargeRateSyncedAt == nil || len(created.Data.Tags) != 1 || created.Data.Tags[0] != "a" {
		t.Fatalf("unexpected pricing: %s", rec.Body.String())
	}
	for _, input := range []string{`{"target_id":1}`, fmt.Sprintf(`{"base_url":%q,"proxy_enabled":false}`, status.URL)} {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/detect-recharge-rate", strings.NewReader(input)))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rate":6.7038`) {
			t.Fatalf("detect: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/detect-recharge-rate", strings.NewReader(`{"base_url":"file:///tmp"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid URL: %d", rec.Code)
	}

	// 2. 拉取模型列表
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/targets/1/models", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("gpt-6.2-sol")) {
		t.Fatalf("GET models status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. 手动执行主动测活
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/1/liveness", bytes.NewBufferString(`{"model_name":"gpt-6.2-sol"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST liveness status=%d body=%s", rec.Code, rec.Body.String())
	}

	if _, err := intelSvc.SaveTargetDetectors(1, []intelligence.DetectorConfigInput{{DetectorKey: "liveness", Enabled: true, ModelName: "gpt-6.2-sol", ParamsJSON: `{"speed_interval_seconds":0}`}}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/1/speed", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"probe_kind":"speed"`) || !strings.Contains(rec.Body.String(), `"metrics_version":2`) {
		t.Fatalf("POST speed status=%d body=%s", rec.Code, rec.Body.String())
	}

	t.Run("sample history", func(t *testing.T) {
		const path = "/api/intelligence/targets/1/samples?"
		fetch := func(query string) intelligence.ProbeSamplePage {
			t.Helper()
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+query, nil))
			var resp struct {
				Data intelligence.ProbeSamplePage `json:"data"`
			}
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &resp) != nil {
				t.Fatalf("GET samples %s: %d %s", query, rec.Code, rec.Body.String())
			}
			return resp.Data
		}
		manual := fetch("trigger=manual")
		if len(manual.Items) != 2 || manual.Summary.SpeedTotal != 1 {
			t.Fatal(manual)
		}
		for _, s := range manual.Items {
			if s.HeadersMS != 12 || s.FirstVisibleTextMS != 430 || s.ServiceTier != "priority" || s.RequestIDShape != "hex32" || !s.UsageEstimated || s.Trigger != "manual" {
				t.Fatal("manual diagnostics missing")
			}
		}
		at := time.Date(2024, 1, 1, 1, 0, 0, 0, time.UTC)
		rows := []storage.ProbeLivenessSample{
			{Success: true, StreamVerdict: "buffered", ObservedAt: at.Add(time.Hour)},
			{Success: true, StreamVerdict: "genuine_sse", ObservedAt: at.Add(time.Hour)},
			{Success: true, TPSInvalidReason: "suspect_buffered", ObservedAt: at},
			{Success: true, StreamVerdict: "buffered", ObservedAt: at.Add(9 * time.Hour)},
			{ObservedAt: at},
		}
		for i := range rows {
			s := &rows[i]
			s.TargetID, s.ProbeKind, s.Trigger, s.ServiceTier, s.RequestIDShape = 1, "speed", "auto", "default", "uuid"
			if err := intelSvc.Liveness.Append(s); err != nil {
				t.Fatal(err)
			}
		}
		const span = "kind=speed&trigger=auto&from=2024-01-01T09:00:00%2B08:00&to=2024-01-01T18:00:00%2B08:00&limit=1"
		first := fetch(span)
		if !first.HasMore || len(first.Items) != 1 || first.NextBeforeID != rows[1].ID ||
			first.Summary.SpeedTotal != 4 || first.Summary.SpeedSuccess != 3 ||
			first.Summary.ServiceTierCounts["default"] != 4 || first.Summary.RequestIDShapeCounts["uuid"] != 4 {
			t.Fatal(first)
		}
		second := fetch(fmt.Sprintf("%s&before_id=%d", span, first.NextBeforeID))
		if len(second.Items) != 1 || second.Items[0].ID != rows[0].ID {
			t.Fatal(second)
		}
		buffered := fetch(fmt.Sprintf("%s&verdict=buffered&before_id=%d", span, second.NextBeforeID))
		if buffered.HasMore || len(buffered.Items) != 1 || buffered.Items[0].ID != rows[2].ID || buffered.Summary.SpeedTotal != 4 || buffered.Summary.SpeedBufferedRate != 66.67 {
			t.Fatal(buffered)
		}
		for _, query := range []string{"limit=-1", "before_id=x", "kind=bad", "trigger=bad", "verdict=bad", "from=bad", "from=2025-01-01T00:00:00Z&to=2024-12-31T00:00:00Z"} {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+query, nil))
			if rec.Code != 400 {
				t.Fatalf("invalid query %s: %d", query, rec.Code)
			}
		}
	})

	// 4. 读取单目标总览
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/targets/1/overview", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"sample_count":1`)) {
		t.Fatalf("GET overview status=%d body=%s", rec.Code, rec.Body.String())
	}

	for _, field := range []string{`"price_multiplier":0.02`, `"recharge_rate":6.7038`, `"tags":["a"]`, `"notes":"internal"`} {
		if !strings.Contains(rec.Body.String(), field) {
			t.Errorf("overview missing %s", field)
		}
	}

	// 4.5 停用与重新启用目标
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/1/disable", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"enabled":false`)) {
		t.Fatalf("POST disable status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/1/enable", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"enabled":true`)) {
		t.Fatalf("POST enable status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/999/disable", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST disable missing target expected 404, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. 删除目标
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/intelligence/targets/1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE target status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestIntelligencePluginWorkflowAndArtifactSandboxAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := storage.Open(storage.DBConfig{
		Driver: storage.DBDriverSQLite,
		Path:   filepath.Join(t.TempDir(), "api_plugins.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	cipher, _ := crypto.NewCipher("api-plugin-secret-32-bytes!!!!!!!")
	intelSvc := intelligence.NewService(db, cipher, nil, apiStubLLM{}, nil)

	r := gin.New()
	Register(r, &Deps{DB: db, Cipher: cipher, Intelligence: intelSvc})

	// 1. 拉取已注册插件清单
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/detectors", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"candy"`) || !strings.Contains(rec.Body.String(), `"pelican"`) {
		t.Fatalf("GET detectors status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. 创建目标
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/intelligence/targets", bytes.NewBufferString(`{"name":"demo","source_kind":"direct","base_url":"https://api.example.com","api_key":"sk-12345678","protocol":"openai_chat","enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. 保存插件开关矩阵（勾选 candy 和 pelican）
	cfgBody := `{"items":[{"detector_key":"candy","enabled":true,"model_name":"gpt-6.2-sol","interval_seconds":3600,"embed_visible":true},{"detector_key":"pelican","enabled":true,"model_name":"gpt-6.2-sol","interval_seconds":3600,"params_json":"{\"variant\":\"original\",\"max_tokens\":65536}","embed_visible":true}]}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/intelligence/targets/1/detectors", bytes.NewBufferString(cfgBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT detectors status=%d body=%s", rec.Code, rec.Body.String())
	}

	for _, tc := range []struct{ name, params, field string }{
		{"string timeout", `"timeout_seconds":"90"`, "timeout_seconds"},
		{"fractional timeout", `"timeout_seconds":5.5`, "timeout_seconds"},
		{"oversized timeout", `"timeout_seconds":601`, "timeout_seconds"},
		{"string budget", `"params_json":"{\"max_tokens\":\"2048\"}"`, "max_tokens"},
		{"fractional budget", `"params_json":"{\"max_tokens\":1.5}"`, "max_tokens"},
		{"oversized budget", `"params_json":"{\"max_tokens\":65537}"`, "max_tokens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"items":[{"detector_key":"candy","enabled":true,"model_name":"changed","timeout_seconds":250},{"detector_key":"pelican",%s}]}`, tc.params)
			req := httptest.NewRequest(http.MethodPut, "/api/intelligence/targets/1/detectors", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.field) {
				t.Fatalf("invalid detector config: status=%d body=%s", rec.Code, rec.Body.String())
			}
			cfg, err := intelSvc.Configs.Find(1, intelligence.DetectorKeyCandy)
			if err != nil || cfg.TimeoutSeconds != intelligence.NewCandyDetector().Meta().DefaultTimeoutSec || cfg.ModelName != "gpt-6.2-sol" {
				t.Fatalf("invalid batch changed an earlier config: %+v, %v", cfg, err)
			}
		})
	}

	// 4. 手动执行全部已启用插件
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/intelligence/targets/1/run", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"candy"`) || !strings.Contains(rec.Body.String(), `"pelican"`) {
		t.Fatalf("POST run all status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. 查询 pelican 历史列表（应有 run_uuid，且不含大字段 artifact_svg）
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/targets/1/runs?detector=pelican&limit=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET runs status=%d body=%s", rec.Code, rec.Body.String())
	}
	var runsResp struct {
		Data []storage.ProbeIntelligenceRun `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runsResp); err != nil || len(runsResp.Data) != 1 {
		t.Fatalf("decode runs failed: len=%d err=%v body=%s", len(runsResp.Data), err, rec.Body.String())
	}
	if runsResp.Data[0].ArtifactSVG != "" {
		t.Fatal("runs list should omit artifact_svg")
	}

	// 6. 访问单张 Pelican 隔离沙箱预览接口，必须带严格 sandbox CSP！
	runUUID := runsResp.Data[0].RunUUID
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/runs/"+runUUID+"/artifact", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET artifact status=%d body=%s", rec.Code, rec.Body.String())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if csp != "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'; sandbox allow-scripts" {
		t.Fatalf("expected strict sandbox CSP, got %q", csp)
	}
	if !strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("expected svg html body, got %s", rec.Body.String())
	}

	// 7. 读取 Overview 与批量 Overviews，均应包含 latest_runs（candy 与 pelican）与 candy_24h 计数。
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/targets/1/overview", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latest_runs"`) || !strings.Contains(rec.Body.String(), `"candy_passed_24h":1`) {
		t.Fatalf("GET overview missing latest_runs/candy_24h: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/overviews", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"candy_passed_24h":1`) {
		t.Fatalf("GET overviews failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 8. 读取单目标性能趋势与多目标横向对比接口。
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/targets/1/trend?window=6h", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bucket_minutes":15`) {
		t.Fatalf("GET trend failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/compare?ids=1&window=24h", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"candy_passed_24h":1`) || !strings.Contains(rec.Body.String(), `"bucket_minutes":30`) {
		t.Fatalf("GET compare failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/compare?ids=abc", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid compare ids, got %d", rec.Code)
	}
}

type gatedIntelLLM struct {
	started chan struct{}
	release chan struct{}
}

func (g *gatedIntelLLM) Complete(ctx context.Context, _ llmclient.Request) (*llmclient.Response, error) {
	select {
	case g.started <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &llmclient.Response{
		Content:      "21",
		Complete:     true,
		HTTPStatus:   200,
		FirstTokenMS: 80,
		LatencyMS:    150,
		OutputTokens: 12,
		ErrorClass:   llmclient.ErrorClassOK,
	}, nil
}

func (g *gatedIntelLLM) ListModels(_ context.Context, _ llmclient.Endpoint) ([]string, error) {
	return []string{"gpt-6.2-sol"}, nil
}

func TestIntelligenceManualRunAsyncJobAndDetachedContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := storage.Open(storage.DBConfig{
		Driver: storage.DBDriverSQLite,
		Path:   filepath.Join(t.TempDir(), "api_intel_async.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	cipher, err := crypto.NewCipher("intel-async-job-secret-32-bytes!")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	gated := &gatedIntelLLM{
		started: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
	intelSvc := intelligence.NewService(db, cipher, nil, gated, nil)
	defer intelSvc.Stop()

	r := gin.New()
	Register(r, &Deps{
		DB:           db,
		Cipher:       cipher,
		Intelligence: intelSvc,
	})

	target, err := intelSvc.CreateTarget(intelligence.TargetInput{
		Name:       "async-target",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://async.example.com",
		APIKey:     "sk-async-1234",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := intelSvc.SaveTargetDetectors(target.ID, []intelligence.DetectorConfigInput{
		{DetectorKey: intelligence.DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save detectors: %v", err)
	}

	// 1. 异步单插件触发应立刻返回 202 Accepted（不阻塞等待上游）。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/intelligence/targets/%d/run", target.ID),
		bytes.NewBufferString(`{"detector_key":"candy","async":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for async run, got %d body=%s", rec.Code, rec.Body.String())
	}
	var startResp struct {
		Data intelligence.ManualRunJob `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &startResp); err != nil || startResp.Data.JobID == "" {
		t.Fatalf("decode async start resp: err=%v body=%s", err, rec.Body.String())
	}
	jobID := startResp.Data.JobID

	// 等待后台探测真正进入上游调用。
	select {
	case <-gated.started:
	case <-time.After(2 * time.Second):
		t.Fatal("async manual run did not invoke upstream")
	}

	// 运行中查询任务应返回 running。
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/jobs/"+jobID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET running job status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pollResp struct {
		Data intelligence.ManualRunJob `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pollResp); err != nil || pollResp.Data.Status != intelligence.ManualJobStatusRunning {
		t.Fatalf("expected running status, got %+v err=%v", pollResp.Data, err)
	}

	// 放行上游，轮询应拿到 done + 完整结果。
	close(gated.release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/jobs/"+jobID, nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &pollResp); err == nil && pollResp.Data.Status == intelligence.ManualJobStatusDone {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pollResp.Data.Status != intelligence.ManualJobStatusDone || pollResp.Data.Result == nil || pollResp.Data.Result.Status != storage.IntelligenceStatusNormal {
		t.Fatalf("expected completed normal result, got %+v", pollResp.Data)
	}

	// 2. 不存在的 job_id 应返回 404。
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/jobs/nonexistent-job", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown job_id, got %d", rec.Code)
	}

	// 3. 同步路径即使前端/代理中途取消 HTTP 请求上下文，后端探测也不应被 context canceled 掐死。
	gated.release = make(chan struct{})
	reqCtx, cancelReq := context.WithCancel(context.Background())
	syncDone := make(chan int, 1)
	go func() {
		recSync := httptest.NewRecorder()
		syncReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/intelligence/targets/%d/run", target.ID),
			bytes.NewBufferString(`{"detector_key":"candy"}`)).WithContext(reqCtx)
		syncReq.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(recSync, syncReq)
		syncDone <- recSync.Code
	}()
	select {
	case <-gated.started:
	case <-time.After(2 * time.Second):
		t.Fatal("sync manual run did not invoke upstream")
	}
	cancelReq()
	time.Sleep(40 * time.Millisecond)
	close(gated.release)
	select {
	case code := <-syncDone:
		if code != http.StatusOK {
			t.Fatalf("expected detached sync run to complete cleanly (200), got %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sync manual run did not finish")
	}
	runs, err := intelSvc.ListTargetRuns(target.ID, intelligence.DetectorKeyCandy, 10)
	if err != nil || len(runs) != 2 || runs[0].Status != storage.IntelligenceStatusNormal {
		t.Fatalf("expected both async and detached-sync runs persisted as normal, got %+v err=%v", runs, err)
	}

	// 4. 异步运行目标下全部已启用插件（detector_key 为空）应返回 202 并返回完整 results 映射。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/intelligence/targets/%d/run", target.ID),
		bytes.NewBufferString(`{"async":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for async run-all, got %d body=%s", rec.Code, rec.Body.String())
	}
	var allStart struct {
		Data intelligence.ManualRunJob `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &allStart); err != nil || allStart.Data.JobID == "" {
		t.Fatalf("decode async run-all start: err=%v body=%s", err, rec.Body.String())
	}
	var allPoll struct {
		Data intelligence.ManualRunJob `json:"data"`
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/jobs/"+allStart.Data.JobID, nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &allPoll); err == nil && allPoll.Data.Status == intelligence.ManualJobStatusDone {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if allPoll.Data.Status != intelligence.ManualJobStatusDone || allPoll.Data.Completed != 1 || allPoll.Data.Results[intelligence.DetectorKeyCandy] == nil {
		t.Fatalf("expected async run-all completed with candy result, got %+v", allPoll.Data)
	}
}

type recordingRetestProbe struct {
	apiStubLLM
	requests chan llmclient.Request
}

func (p recordingRetestProbe) Complete(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
	p.requests <- req
	return p.apiStubLLM.Complete(ctx, req)
}

func TestIntelligenceRetestKeepsOriginalAndPublishesOriginalTime(t *testing.T) {
	db, err := storage.Open(storage.DBConfig{Driver: storage.DBDriverSQLite, Path: filepath.Join(t.TempDir(), "retest.db")})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher("retest-test-secret-32-bytes!!!!")
	if err != nil {
		t.Fatal(err)
	}
	probe := recordingRetestProbe{requests: make(chan llmclient.Request, 2)}
	intel := intelligence.NewService(db, cipher, nil, probe, nil)
	defer intel.Stop()
	public := embed.NewService(db, intel)
	intel.SetOnPublicDataChanged(public.InvalidateSnapshots)

	target, err := intel.CreateTarget(intelligence.TargetInput{
		Name: "Retest", Slug: "retest-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://retest.example.com", APIKey: "test-key", Protocol: storage.ProbeProtocolOpenAIChat,
		Enabled: true, EmbedVisible: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	candy, pelican := intelligence.DetectorKeyCandy, intelligence.DetectorKeyPelican
	if _, err := intel.SaveTargetDetectors(target.ID, []intelligence.DetectorConfigInput{
		{DetectorKey: candy, Enabled: true, ModelName: "current-model", EmbedVisible: true},
		{DetectorKey: pelican, Enabled: true, ModelName: "current-model", EmbedVisible: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := public.CreateSite(embed.SiteInput{Slug: "retests", Title: "Retests", Enabled: true, ShowIdentityColumn: true}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	seedRun := func(key, status, summary string, ts time.Time) *storage.ProbeIntelligenceRun {
		t.Helper()
		run := &storage.ProbeIntelligenceRun{
			TargetID: target.ID, DetectorKey: key, ModelName: "recorded-model", ReasoningEffort: "high",
			Status: status, Summary: summary, ObservedAt: ts,
		}
		if err := intel.Runs.Append(run); err != nil {
			t.Fatal(err)
		}
		return run
	}
	failedCandy := seedRun(candy, storage.IntelligenceStatusAbnormal, "private original failure", now.Add(-time.Hour))
	seedRun(candy, storage.IntelligenceStatusError, "private unresolved error", now.Add(-2*time.Hour))
	seedRun(candy, storage.IntelligenceStatusNormal, "older public result", now.Add(-36*time.Hour))
	seedRun(candy, storage.IntelligenceStatusNormal, "outside public window", now.Add(-49*time.Hour))
	failedPelican := seedRun(pelican, storage.IntelligenceStatusError, "private gallery failure", now.Add(-time.Hour))

	router := gin.New()
	Register(router, &Deps{DB: db, Cipher: cipher, Intelligence: intel, Embed: public})

	request := func(method, path string, code int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		if rec.Code != code {
			t.Fatalf("%s %s returned %d, want %d", method, path, rec.Code, code)
		}
		return rec.Body.String()
	}
	candyPage := "/embed/candy?site=retests&target=retest-target"
	artifactPath := "/embed/pelican/" + failedPelican.RunUUID + "?site=retests"
	before := request(http.MethodGet, candyPage, http.StatusOK)
	if strings.Contains(before, "private original failure") || strings.Contains(before, "private unresolved error") ||
		strings.Count(before, "暂无结果") != 2 || strings.Contains(before, "older public result") {
		t.Fatal("default public history must leave failed observations blank and use 24h")
	}
	request(http.MethodGet, artifactPath, http.StatusNotFound)

	retest := func(original *storage.ProbeIntelligenceRun) storage.ProbeIntelligenceRun {
		t.Helper()
		configBefore, err := intel.Configs.Find(target.ID, original.DetectorKey)
		if err != nil {
			t.Fatal(err)
		}
		body := request(http.MethodPost, "/api/intelligence/runs/"+original.RunUUID+"/retest", http.StatusAccepted)
		var jobResponse struct {
			Data intelligence.ManualRunJob `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &jobResponse); err != nil || jobResponse.Data.RetestOf != original.RunUUID {
			t.Fatalf("invalid retest job: %+v %v", jobResponse.Data, err)
		}
		jobID := jobResponse.Data.JobID
		deadline := time.Now().Add(5 * time.Second)
		for jobResponse.Data.Status == intelligence.ManualJobStatusRunning && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			body = request(http.MethodGet, "/api/intelligence/jobs/"+jobID, http.StatusOK)
			if err := json.Unmarshal([]byte(body), &jobResponse); err != nil {
				t.Fatal(err)
			}
		}
		result := jobResponse.Data.Result
		if jobResponse.Data.Status != intelligence.ManualJobStatusDone || result == nil || result.Status != storage.IntelligenceStatusNormal {
			t.Fatalf("unexpected retest result: %+v", jobResponse.Data)
		}
		select {
		case sent := <-probe.requests:
			if sent.Model != original.ModelName || sent.ReasoningEffort != original.ReasoningEffort {
				t.Fatalf("retest changed model or effort: %s %s", sent.Model, sent.ReasoningEffort)
			}
		default:
			t.Fatal("retest did not send a fresh upstream request")
		}
		configAfter, err := intel.Configs.Find(target.ID, original.DetectorKey)
		if err != nil || configBefore.NextRunAt == nil || configAfter.NextRunAt == nil ||
			!configBefore.NextRunAt.Equal(*configAfter.NextRunAt) {
			t.Fatalf("retest changed automatic scheduling: %v", err)
		}

		historyPath := fmt.Sprintf("/api/intelligence/targets/%d/runs?detector=%s", target.ID, original.DetectorKey)
		var history struct {
			Data []intelligence.TargetRunHistory `json:"data"`
		}
		if err := json.Unmarshal([]byte(request(http.MethodGet, historyPath, http.StatusOK)), &history); err != nil {
			t.Fatal(err)
		}
		if len(history.Data) == 0 {
			t.Fatal("empty admin history")
		}
		row := history.Data[0]
		if row.RunUUID != original.RunUUID || row.Status != original.Status || row.Summary != original.Summary ||
			!row.ObservedAt.Equal(original.ObservedAt) || len(row.Retests) != 1 {
			t.Fatalf("original row and retest were not retained: %+v", row)
		}
		attempt := row.Retests[0]
		if attempt.Status != storage.IntelligenceStatusNormal || !attempt.ObservedAt.After(original.ObservedAt) {
			t.Fatalf("invalid stored retest: %+v", attempt)
		}
		return attempt
	}
	candyRetest := retest(failedCandy)
	if err := intel.Runs.AppendRetest(failedCandy.RunUUID, &storage.ProbeIntelligenceRun{
		TargetID: target.ID, ModelName: failedCandy.ModelName, Status: storage.IntelligenceStatusError,
		Summary: "private later retest failure", ObservedAt: candyRetest.ObservedAt.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	after := request(http.MethodGet, candyPage, http.StatusOK)
	if strings.Contains(after, "private ") || strings.Contains(after, "older public result") ||
		strings.Count(after, "暂无结果") != 1 || strings.Count(after, `class="run-item"`) != 1 ||
		!strings.Contains(after, `window=24h" aria-current="page"`) {
		t.Fatal("24h public history should publish a single passing result and keep the unresolved slot blank")
	}
	wide := request(http.MethodGet, candyPage+"&window=48h", http.StatusOK)
	if !strings.Contains(wide, "older public result") || strings.Contains(wide, "outside public window") ||
		!strings.Contains(wide, `window=48h" aria-current="page"`) {
		t.Fatal("the 48h page must use its own cache and show the selected window")
	}

	var status struct {
		Data embed.SiteSnapshot `json:"data"`
	}
	body := request(http.MethodGet, "/api/public/status?site=retests", http.StatusOK)
	if err := json.Unmarshal([]byte(body), &status); err != nil || len(status.Data.Targets) != 1 {
		t.Fatalf("invalid status snapshot: %v", err)
	}
	summary := status.Data.Targets[0].Candy
	if summary == nil || summary.LatestStatus != storage.IntelligenceStatusNormal ||
		summary.LatestAt == nil || !summary.LatestAt.Equal(failedCandy.ObservedAt) || summary.Passed24h != 1 {
		t.Fatalf("public summary did not use the original time: %+v", summary)
	}

	pelicanRetest := retest(failedPelican)
	if doc := request(http.MethodGet, artifactPath, http.StatusOK); !strings.Contains(doc, "<svg") {
		t.Fatal("original artwork URL did not publish the passing retest")
	}
	request(http.MethodGet, "/embed/pelican/"+pelicanRetest.RunUUID+"?site=retests", http.StatusNotFound)
	gallery := request(http.MethodGet, "/embed/pelican?site=retests&target=retest-target", http.StatusOK)
	if !strings.Contains(gallery, failedPelican.RunUUID) || strings.Contains(gallery, pelicanRetest.RunUUID) ||
		strings.Count(gallery, `class="gallery-card"`) != 1 {
		t.Fatal("gallery must use the original slot and only show one card")
	}
	request(http.MethodPost, "/api/intelligence/runs/"+candyRetest.RunUUID+"/retest", http.StatusBadRequest)
}
