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
		Content:      content,
		Complete:     true,
		HTTPStatus:   200,
		FirstTokenMS: 420,
		LatencyMS:    1220,
		OutputTokens: 16,
		TPS:          20,
		ErrorClass:   llmclient.ErrorClassOK,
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
	body := `{"name":"codex-plus","family":"codex","source_kind":"direct","base_url":"https://api.example.com","api_key":"sk-secret123456","protocol":"openai_chat","enabled":true,"embed_visible":true}`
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

	// 4. 读取单目标总览
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/intelligence/targets/1/overview", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"sample_count":1`)) {
		t.Fatalf("GET overview status=%d body=%s", rec.Code, rec.Body.String())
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
			if err != nil || cfg.TimeoutSeconds != 120 || cfg.ModelName != "gpt-6.2-sol" {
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
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "sandbox") {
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
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bucket_minutes":10`) {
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
