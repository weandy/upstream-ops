package intelligence

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

type countingStubLLM struct {
	calls   atomic.Int32
	delay   time.Duration
	resp    *llmclient.Response
	err     error
	onEnter chan struct{}
}

func (c *countingStubLLM) Complete(ctx context.Context, _ llmclient.Request) (*llmclient.Response, error) {
	c.calls.Add(1)
	if c.onEnter != nil {
		select {
		case c.onEnter <- struct{}{}:
		default:
		}
	}
	if c.delay > 0 {
		select {
		case <-time.After(c.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.resp == nil {
		return nil, c.err
	}
	cp := *c.resp
	return &cp, c.err
}

func (c *countingStubLLM) ListModels(_ context.Context, _ llmclient.Endpoint) ([]string, error) {
	return []string{"gpt-6.2-sol"}, nil
}

func TestSaveTargetDetectorsAndSharedCacheDeduplication(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("runner-test-secret-32-bytes!!!!!!")
	stub := &countingStubLLM{
		resp: &llmclient.Response{
			Content:      "21",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 500,
			LatencyMS:    1200,
			OutputTokens: 12,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}
	svc := NewService(db, cipher, nil, stub, nil)

	// 校验默认注册了内置插件。
	metas := svc.ListDetectorMetas()
	if len(metas) < 4 {
		t.Fatalf("expected at least 4 built-in detectors, got %d", len(metas))
	}

	// 创建两个指向同一上游 + 同 APIKey 的目标。
	t1, err := svc.CreateTarget(TargetInput{
		Name:       "group-a",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://same-upstream.example.com",
		APIKey:     "sk-shared-key-123456",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	t2, err := svc.CreateTarget(TargetInput{
		Name:       "group-b",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://same-upstream.example.com",
		APIKey:     "sk-shared-key-123456",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}

	// 非法插件名应被拒绝。
	if _, err := svc.SaveTargetDetectors(t1.ID, []DetectorConfigInput{
		{DetectorKey: "unknown_plugin", Enabled: true, ModelName: "gpt-6.2-sol"},
	}); err == nil {
		t.Fatal("expected error for unregistered detector_key")
	}

	// 未启用的 custom_prompt 即使携带前端默认参数（无 prompt/expected）也绝不应阻塞其他插件保存；
	// 但若显式启用 custom_prompt 且缺必填项则必须拒绝。
	if _, err := svc.SaveTargetDetectors(t1.ID, []DetectorConfigInput{
		{
			DetectorKey: DetectorKeyLiveness,
			Enabled:     true,
			ModelName:   "gpt-6.2-sol",
		},
		{
			DetectorKey: DetectorKeyCustomPrompt,
			Enabled:     false,
			ParamsJSON:  `{"match_mode":"contains","case_sensitive":false,"max_tokens":1024}`,
		},
	}); err != nil {
		t.Fatalf("expected disabled custom_prompt with default params to save cleanly, got: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(t1.ID, []DetectorConfigInput{
		{
			DetectorKey: DetectorKeyCustomPrompt,
			Enabled:     true,
			ModelName:   "gpt-6.2-sol",
			ParamsJSON:  `{"match_mode":"contains","case_sensitive":false,"max_tokens":1024}`,
		},
	}); err == nil {
		t.Fatal("expected error when enabling custom_prompt without required prompt/expected")
	}

	// 开启两个目标的 candy 监测。
	for _, tid := range []uint{t1.ID, t2.ID} {
		if _, err := svc.SaveTargetDetectors(tid, []DetectorConfigInput{
			{
				DetectorKey:     DetectorKeyCandy,
				Enabled:         true,
				ModelName:       "gpt-6.2-sol",
				IntervalSeconds: 3600,
				TimeoutSeconds:  60,
				AlertEnabled:    true,
				AlertThreshold:  3,
				EmbedVisible:    true,
			},
		}); err != nil {
			t.Fatalf("save detectors for %d: %v", tid, err)
		}
	}

	// 1. 定时路径执行 t1，应调用上游 1 次。
	res1, err := svc.ExecuteDetector(context.Background(), t1.ID, DetectorKeyCandy, RunOptions{Manual: false})
	if err != nil || res1.Status != storage.IntelligenceStatusNormal {
		t.Fatalf("execute t1 failed: res=%+v err=%v", res1, err)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("expected 1 upstream call after t1, got %d", stub.calls.Load())
	}

	// 2. 定时路径执行同源 t2，在 TTL 内应直接复用 t1 的结果，不增加上游调用！
	res2, err := svc.ExecuteDetector(context.Background(), t2.ID, DetectorKeyCandy, RunOptions{Manual: false})
	if err != nil || res2.Status != storage.IntelligenceStatusNormal {
		t.Fatalf("execute t2 failed: res=%+v err=%v", res2, err)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("expected shared cache reuse (still 1 upstream call), got %d", stub.calls.Load())
	}

	runsT2, err := svc.Runs.ListByTargetAndDetector(t2.ID, DetectorKeyCandy, 10)
	if err != nil || len(runsT2) != 1 || runsT2[0].ReusedFromRunID == nil {
		t.Fatalf("expected t2 run marked with ReusedFromRunID, got %+v err=%v", runsT2, err)
	}

	// 3. 手动触发 t2 应跳过旧缓存，强制重新调用上游！
	if _, err := svc.ExecuteDetector(context.Background(), t2.ID, DetectorKeyCandy, RunOptions{Manual: true}); err != nil {
		t.Fatalf("manual execute t2 failed: %v", err)
	}
	if stub.calls.Load() != 2 {
		t.Fatalf("expected manual run to bypass completed cache (2 calls), got %d", stub.calls.Load())
	}
}

func TestScheduledRunDoesNotReuseOwnPreviousResult(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("own-cache-secret-32-bytes-long!!")
	stub := &countingStubLLM{
		resp: &llmclient.Response{
			Content:      "21",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 10,
			LatencyMS:    20,
			OutputTokens: 2,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}
	svc := NewService(db, cipher, nil, stub, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name: "solo", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://solo.example.com", APIKey: "sk-solo-1234", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save detectors: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.ExecuteDetector(context.Background(), target.ID, DetectorKeyCandy, RunOptions{Manual: false}); err != nil {
			t.Fatalf("scheduled execute %d: %v", i+1, err)
		}
	}
	if stub.calls.Load() != 2 {
		t.Fatalf("expected two upstream calls for two scheduled runs of the same target, got %d", stub.calls.Load())
	}
	runs, err := svc.Runs.ListByTargetAndDetector(target.ID, DetectorKeyCandy, 10)
	if err != nil || len(runs) != 2 {
		t.Fatalf("expected 2 runs, got %d err=%v", len(runs), err)
	}
	for _, run := range runs {
		if run.ReusedFromRunID != nil {
			t.Fatalf("same-target run was copied from cache: %+v", run)
		}
	}
}

func TestSingleflightInflightDeduplication(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("singleflight-secret-32-bytes!!!!!")
	stub := &countingStubLLM{
		delay: 80 * time.Millisecond,
		resp: &llmclient.Response{
			Content:      "21",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 50,
			LatencyMS:    80,
			OutputTokens: 5,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}
	svc := NewService(db, cipher, nil, stub, nil)

	t1, _ := svc.CreateTarget(TargetInput{
		Name: "sf-1", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://sf.example.com", APIKey: "sk-sf-1234", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	t2, _ := svc.CreateTarget(TargetInput{
		Name: "sf-2", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://sf.example.com", APIKey: "sk-sf-1234", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	for _, tid := range []uint{t1.ID, t2.ID} {
		_, _ = svc.SaveTargetDetectors(tid, []DetectorConfigInput{
			{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
		})
	}

	// 并发同时触发 t1 和 t2，应通过 singleflight 合并为 1 次上游 HTTP。
	var wg sync.WaitGroup
	wg.Add(2)
	for _, tid := range []uint{t1.ID, t2.ID} {
		tid := tid
		go func() {
			defer wg.Done()
			if _, err := svc.ExecuteDetector(context.Background(), tid, DetectorKeyCandy, RunOptions{Manual: true}); err != nil {
				t.Errorf("concurrent execute %d failed: %v", tid, err)
			}
		}()
	}
	wg.Wait()

	if stub.calls.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce 2 concurrent identical probes into 1 call, got %d", stub.calls.Load())
	}
}

func TestBackgroundRunnerExecutesDueJobsAndStopsCleanly(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("bg-runner-secret-32-bytes!!!!!!!!")
	stub := &countingStubLLM{
		resp: &llmclient.Response{
			Content:      "A quiet sunrise illuminates the sea.",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 100,
			LatencyMS:    200,
			OutputTokens: 10,
			TPS:          100,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}
	svc := NewService(db, cipher, nil, stub, nil)
	target, _ := svc.CreateTarget(TargetInput{
		Name: "bg-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://bg.example.com", APIKey: "sk-bg-1234", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	_, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 180},
	})
	if err != nil {
		t.Fatalf("save liveness config: %v", err)
	}

	svc.Start(20*time.Millisecond, 2)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if stub.calls.Load() >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	svc.Stop()

	if stub.calls.Load() != 1 {
		t.Fatalf("expected runner to execute due liveness job exactly once, got %d", stub.calls.Load())
	}
	samples, err := svc.Liveness.ListRecentByTarget(target.ID, 5)
	if err != nil || len(samples) != 1 || !samples[0].Success {
		t.Fatalf("expected 1 persisted liveness sample, got %+v err=%v", samples, err)
	}
	cfg, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil || cfg.LastRunAt == nil || cfg.NextRunAt == nil || !cfg.NextRunAt.After(time.Now().Add(2*time.Minute)) {
		t.Fatalf("expected schedule advanced by 180s, got %+v err=%v", cfg, err)
	}
}

func TestReconfigureNonBlockingWhileSlowJobInflightAndIdempotent(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("reconf-test-secret-32-bytes!!!!!!")
	entered := make(chan struct{}, 2)
	stub := &countingStubLLM{
		delay:   500 * time.Millisecond,
		onEnter: entered,
		resp: &llmclient.Response{
			Content:      "A quiet sunrise illuminates the sea.",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 120,
			LatencyMS:    500,
			OutputTokens: 12,
			TPS:          48,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}
	svc := NewService(db, cipher, nil, stub, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name: "slow-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://slow.example.com", APIKey: "sk-slow-1234", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 180},
	}); err != nil {
		t.Fatalf("save liveness config: %v", err)
	}

	svc.Start(15*time.Millisecond, 1)
	defer svc.Stop()

	// 等待慢任务进入执行中。
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow job to start")
	}

	// 慢任务在途期间热重建调度器：必须在毫秒级返回，严禁阻塞等待 500ms 慢任务。
	startReconf := time.Now()
	rebuilt := svc.Reconfigure(30*time.Millisecond, 4)
	elapsed := time.Since(startReconf)
	if !rebuilt {
		t.Fatal("expected Reconfigure to return true when parameters changed")
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("expected non-blocking Reconfigure (<200ms), took %s", elapsed)
	}

	running, tick, conc, gen := svc.RunnerStats()
	if !running || tick != 30*time.Millisecond || conc != 4 || gen != 2 {
		t.Fatalf("unexpected runner stats after reconfigure: running=%v tick=%s conc=%d gen=%d", running, tick, conc, gen)
	}

	// 重复以相同参数调用 Reconfigure 必须幂等返回 false 且不递增代际。
	if svc.Reconfigure(30*time.Millisecond, 4) {
		t.Fatal("expected idempotent Reconfigure with same params to return false")
	}
	_, _, _, genAfter := svc.RunnerStats()
	if genAfter != gen {
		t.Fatalf("expected generation unchanged (%d), got %d", gen, genAfter)
	}

	// 验证旧在途慢任务没有被取消，仍优雅完成落库。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		samples, err := svc.Liveness.ListRecentByTarget(target.ID, 5)
		if err == nil && len(samples) >= 1 && samples[0].Success {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("expected inflight slow job to finish and persist sample after Reconfigure")
}

func TestScheduledBackoffAndResetOnTargetUpdate(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("backoff-runner-secret-32-bytes!!!")
	stub := &countingStubLLM{
		resp: &llmclient.Response{
			HTTPStatus:    429,
			ErrorClass:    llmclient.ErrorClassRateLimit,
			ErrorMessage:  "rate limit exceeded",
			RetryAfterSec: 300,
		},
		err: errors.New("http 429: rate limit exceeded"),
	}
	svc := NewService(db, cipher, nil, stub, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name: "rl-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://rl.example.com", APIKey: "sk-rl-old-key", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 60},
	}); err != nil {
		t.Fatalf("save liveness config: %v", err)
	}

	svc.Start(15*time.Millisecond, 2)
	deadline := time.Now().Add(2 * time.Second)
	var cfg *storage.ProbeDetectorConfig
	for time.Now().Before(deadline) {
		c, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
		if err == nil && c.ConsecutiveErrors >= 1 && c.BackoffUntil != nil {
			cfg = c
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	svc.Stop()

	if cfg == nil {
		t.Fatal("expected scheduled 429 job to persist consecutive_errors and backoff_until")
	}
	if cfg.ConsecutiveErrors != 1 {
		t.Fatalf("expected ConsecutiveErrors=1, got %d", cfg.ConsecutiveErrors)
	}
	if cfg.LastErrorClass != llmclient.ErrorClassRateLimit {
		t.Fatalf("expected LastErrorClass=rate_limit, got %q", cfg.LastErrorClass)
	}
	if cfg.NextRunAt == nil || !cfg.NextRunAt.After(time.Now().UTC().Add(240*time.Second)) {
		t.Fatalf("expected NextRunAt backed off >= 240s (Retry-After=300s with jitter), got %+v", cfg.NextRunAt)
	}

	// 更新目标（例如更换 API Key）后，应立即清零退避状态并恢复即时可调度。
	if _, err := svc.UpdateTarget(target.ID, TargetInput{
		Name:       target.Name,
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    target.BaseURL,
		APIKey:     "sk-rl-new-key",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("UpdateTarget: %v", err)
	}
	afterReset, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil {
		t.Fatalf("find config after target update: %v", err)
	}
	if afterReset.ConsecutiveErrors != 0 || afterReset.LastErrorClass != "" || afterReset.BackoffUntil != nil {
		t.Fatalf("expected backoff state reset after UpdateTarget, got %+v", afterReset)
	}
}

func TestComputeSharedCacheKeyHandlesMixedCaseHeaders(t *testing.T) {
	base := resolvedEndpoint{
		BaseURL:   "https://api.example.com",
		APIKey:    "sk-test-key",
		Protocol:  storage.ProbeProtocolOpenAIChat,
		AuthStyle: storage.GatewayProviderAuthBearer,
	}
	epA := base
	epA.ExtraHeaders = map[string]string{"X-Tenant-ID": "alpha"}
	epB := base
	epB.ExtraHeaders = map[string]string{"X-Tenant-ID": "beta"}
	epALower := base
	epALower.ExtraHeaders = map[string]string{"x-tenant-id": "alpha"}

	kA := computeSharedCacheKey(&epA, DetectorKeyCandy, "gpt-6.2-sol", "omit", "", time.Minute)
	kB := computeSharedCacheKey(&epB, DetectorKeyCandy, "gpt-6.2-sol", "omit", "", time.Minute)
	kALower := computeSharedCacheKey(&epALower, DetectorKeyCandy, "gpt-6.2-sol", "omit", "", time.Minute)

	if kA == kB {
		t.Fatalf("expected distinct cache keys for different mixed-case header values, both got %s", kA)
	}
	if kA != kALower {
		t.Fatalf("expected case-insensitive header name normalization to match, got %s vs %s", kA, kALower)
	}
}

func TestInflightGroupRecoversFromPanicWithoutDeadlock(t *testing.T) {
	var g inflightGroup
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_, _, _ = g.Do("boom", func() (*DetectorRunResult, error) {
			panic("unexpected boom")
		})
	}()
	if !panicked {
		t.Fatal("expected panic to propagate to caller")
	}

	done := make(chan struct{})
	go func() {
		res, shared, err := g.Do("boom", func() (*DetectorRunResult, error) {
			return &DetectorRunResult{Status: storage.IntelligenceStatusNormal}, nil
		})
		if err != nil || shared || res == nil || res.Status != storage.IntelligenceStatusNormal {
			t.Errorf("unexpected follow-up Do result: res=%+v shared=%v err=%v", res, shared, err)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("deadlock detected after panic in inflightGroup.Do")
	}
}

func TestDispatchDueJobsDoesNotAdvanceScheduleBeforeAcquiringSlot(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("slot-order-secret-32-bytes!!!!!!!")
	stub := &countingStubLLM{
		resp: &llmclient.Response{
			Content:    "ok",
			Complete:   true,
			HTTPStatus: 200,
			ErrorClass: llmclient.ErrorClassOK,
		},
	}
	svc := NewService(db, cipher, nil, stub, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name: "slot-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://slot.example.com", APIKey: "sk-slot-1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save detector: %v", err)
	}
	dueAt := time.Now().UTC().Add(-time.Minute)
	cfgBefore, _ := svc.Configs.Find(target.ID, DetectorKeyCandy)
	if err := svc.Configs.UpdateSchedule(cfgBefore.ID, dueAt.Add(-time.Hour), dueAt); err != nil {
		t.Fatalf("seed due schedule: %v", err)
	}

	// 占满信号量并在短时间后取消 tickCtx，模拟并发满载时触发 Reconfigure。
	sem := newRunnerSlots(1)
	sem.regular <- struct{}{}
	tickCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	svc.dispatchDueJobs(tickCtx, context.Background(), sem)

	cfgAfter, err := svc.Configs.Find(target.ID, DetectorKeyCandy)
	if err != nil {
		t.Fatalf("find config after dispatch: %v", err)
	}
	if cfgAfter.NextRunAt == nil || cfgAfter.NextRunAt.After(time.Now().UTC()) {
		t.Fatalf("expected NextRunAt to remain due when slot was not acquired, got %v", cfgAfter.NextRunAt)
	}
	if stub.calls.Load() != 0 {
		t.Fatalf("expected 0 executions when slot full, got %d", stub.calls.Load())
	}
}

func TestDispatchDueJobsSkipsBusyDetector(t *testing.T) {
	stub := &countingStubLLM{
		resp: &llmclient.Response{Content: "ok", Complete: true, HTTPStatus: 200},
	}
	cipher, err := crypto.NewCipher("detector-limit-test-key-32-bytes")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(openIntelTestDB(t), cipher, nil, stub, nil)
	busy := createLimitTestTarget(t, svc, "busy-liveness")
	ready := createLimitTestTarget(t, svc, "ready-liveness")
	for _, target := range []*storage.ProbeTarget{busy, ready} {
		if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
			{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "probe-model"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	unlock := svc.lockTargetDetector(busy.ID, DetectorKeyLiveness)
	defer func() {
		unlock()
		svc.jobWG.Wait()
	}()
	tickCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	svc.dispatchDueJobs(tickCtx, context.Background(), newRunnerSlots(1))

	busyConfig, err := svc.Configs.Find(busy.ID, DetectorKeyLiveness)
	if err != nil || busyConfig.LastRunAt != nil {
		t.Fatalf("busy detector was dispatched again: %+v, %v", busyConfig, err)
	}
	readyConfig, err := svc.Configs.Find(ready.ID, DetectorKeyLiveness)
	if err != nil || readyConfig.LastRunAt == nil {
		t.Fatalf("ready detector was delayed by an unrelated busy detector: %+v, %v", readyConfig, err)
	}
}

func TestSaveTargetDetectorsShorteningIntervalPullsNextRunForward(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("shorten-interval-secret-32-bytes!")
	svc := NewService(db, cipher, nil, nil, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name: "shorten-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://shorten.example.com", APIKey: "sk-short-1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save initial detector: %v", err)
	}
	cfg, _ := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	now := time.Now().UTC()
	if err := svc.Configs.UpdateSchedule(cfg.ID, now.Add(-10*time.Minute), now.Add(50*time.Minute)); err != nil {
		t.Fatalf("set future schedule: %v", err)
	}

	// 将间隔从 3600s 缩短为 60s，NextRunAt 必须收敛，不再滞留 50 分钟后。
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 60},
	}); err != nil {
		t.Fatalf("save shortened detector: %v", err)
	}
	updated, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil {
		t.Fatalf("find updated config: %v", err)
	}
	if updated.NextRunAt == nil || updated.NextRunAt.After(time.Now().UTC().Add(70*time.Second)) {
		t.Fatalf("expected NextRunAt pulled forward after shortening interval to 60s, got %v", updated.NextRunAt)
	}
}

type blockingStubLLM struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingStubLLM) Complete(ctx context.Context, _ llmclient.Request) (*llmclient.Response, error) {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &llmclient.Response{
		Content:    "ok",
		Complete:   true,
		HTTPStatus: 200,
		ErrorClass: llmclient.ErrorClassOK,
	}, nil
}

func (b *blockingStubLLM) ListModels(_ context.Context, _ llmclient.Endpoint) ([]string, error) {
	return []string{"gpt-6.2-sol"}, nil
}

func TestSaveTargetDetectorsScheduleAdjustmentsAndInFlightConfigReload(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("schedule-adjust-secret-32-bytes!!")
	blocker := &blockingStubLLM{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc := NewService(db, cipher, nil, blocker, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name: "schedule-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://sched.example.com", APIKey: "sk-sched-1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 300},
	}); err != nil {
		t.Fatalf("save initial detector: %v", err)
	}
	cfg, _ := svc.Configs.Find(target.ID, DetectorKeyLiveness)

	// 1) 缩短间隔但原 NextRunAt 尚未超过 now+newDur 时，若距 LastRunAt 已超过新周期，必须立即到期。
	now := time.Now().UTC()
	if err := svc.Configs.UpdateSchedule(cfg.ID, now.Add(-210*time.Second), now.Add(90*time.Second)); err != nil {
		t.Fatalf("seed overdue-after-shorten schedule: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 120},
	}); err != nil {
		t.Fatalf("shorten interval 300->120: %v", err)
	}
	shortened, _ := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if shortened.NextRunAt == nil || shortened.NextRunAt.After(time.Now().UTC().Add(5*time.Second)) {
		t.Fatalf("expected immediate run when last_run+120s is already past, got %v", shortened.NextRunAt)
	}

	// 2) 拉长间隔时（60s -> 3600s），NextRunAt 应基于 LastRunAt 向后推迟到 ~1 小时后。
	if err := svc.Configs.UpdateSchedule(cfg.ID, now.Add(-20*time.Second), now.Add(40*time.Second)); err != nil {
		t.Fatalf("seed short schedule: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 60},
	}); err != nil {
		t.Fatalf("set 60s interval: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("lengthen interval 60->3600: %v", err)
	}
	lengthened, _ := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if lengthened.NextRunAt == nil || lengthened.NextRunAt.Before(time.Now().UTC().Add(3500*time.Second)) {
		t.Fatalf("expected NextRunAt delayed ~3600s after lengthening interval, got %v", lengthened.NextRunAt)
	}

	// 3) 在途探测执行期间修改周期（60s -> 3600s），探测完成后必须按最新 3600s 排期，不能被旧 cfg 覆盖。
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 60},
	}); err != nil {
		t.Fatalf("reset 60s interval: %v", err)
	}
	if err := svc.Configs.UpdateSchedule(cfg.ID, now.Add(-2*time.Minute), now.Add(-time.Second)); err != nil {
		t.Fatalf("seed due schedule: %v", err)
	}
	svc.Start(20*time.Millisecond, 1)
	defer svc.Stop()
	select {
	case <-blocker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight probe did not start")
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("update interval during in-flight probe: %v", err)
	}
	close(blocker.release)
	svc.Stop()

	afterFinish, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil {
		t.Fatalf("find config after in-flight completion: %v", err)
	}
	if afterFinish.IntervalSeconds != 3600 {
		t.Fatalf("expected IntervalSeconds=3600, got %d", afterFinish.IntervalSeconds)
	}
	if afterFinish.NextRunAt == nil || afterFinish.NextRunAt.Before(time.Now().UTC().Add(3500*time.Second)) {
		t.Fatalf("stale in-flight cfg overwrote NextRunAt after completion: %v", afterFinish.NextRunAt)
	}
}

func createLimitTestTarget(t *testing.T, svc *Service, name string) *storage.ProbeTarget {
	t.Helper()
	target, err := svc.CreateTarget(TargetInput{
		Name: name, SourceKind: storage.ProbeSourceDirect, Protocol: storage.ProbeProtocolOpenAIChat,
		BaseURL: "https://budget.example.com", APIKey: "test-key", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestSaveAndRunBuiltInDetectorLimits(t *testing.T) {
	cipher, err := crypto.NewCipher("detector-limit-test-key-32-bytes")
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubLLMClient{resp: &llmclient.Response{Content: "21", Complete: true}}
	svc := NewService(openIntelTestDB(t), cipher, nil, stub, nil)
	target := createLimitTestTarget(t, svc, "budget-target")
	for _, tc := range []struct {
		key                           string
		defaultParams, overrideParams string
		tokens, timeout, calls        int
	}{
		{DetectorKeyLiveness, "", `{"max_tokens":65536}`, 1024, 30, 1},
		{DetectorKeyCandy, "", `{"max_tokens":65536}`, 16384, 300, 1},
		{DetectorKeyLMFPD, "", `{"max_tokens":65536,"concurrency":2}`, 16384, 300, 3},
		{DetectorKeyPelican, "", `{"max_tokens":65536}`, 32768, 600, 1},
		{DetectorKeyCustomPrompt, `{"prompt":"test","match_mode":"contains","expected":"21"}`,
			`{"prompt":"test","match_mode":"contains","expected":"21","max_tokens":65536}`, 4096, 90, 1},
	} {
		t.Run(tc.key, func(t *testing.T) {
			in := DetectorConfigInput{DetectorKey: tc.key, Enabled: true, ModelName: "example-model"}
			for _, overridden := range []bool{false, true} {
				wantTokens, wantTimeout := tc.tokens, tc.timeout
				in.ParamsJSON = tc.defaultParams
				if overridden {
					in.ParamsJSON, in.TimeoutSeconds = tc.overrideParams, 600
					wantTokens, wantTimeout = 65536, 600
				}
				if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{in}); err != nil {
					t.Fatal(err)
				}
				stored, err := svc.Configs.Find(target.ID, tc.key)
				if err != nil || stored.TimeoutSeconds != wantTimeout || stored.ParamsJSON != in.ParamsJSON ||
					stored.AlertEnabled || stored.EmbedVisible {
					t.Fatalf("incorrect persisted limits: cfg=%+v err=%v", stored, err)
				}
				start := len(stub.reqs)
				if _, err := svc.ExecuteDetector(context.Background(), target.ID, tc.key, RunOptions{Manual: overridden}); err != nil {
					t.Fatal(err)
				}
				requests := stub.reqs[start:]
				if len(requests) != tc.calls {
					t.Fatalf("got %d requests, want %d", len(requests), tc.calls)
				}
				for _, req := range requests {
					if req.MaxTokens != wantTokens || req.Timeout != time.Duration(wantTimeout)*time.Second ||
						req.ExplicitMaxTokens != overridden {
						t.Fatalf("request limits = (%d, %v, explicit=%t), want (%d, %ds, explicit=%t)",
							req.MaxTokens, req.Timeout, req.ExplicitMaxTokens, wantTokens, wantTimeout, overridden)
					}
				}
			}
		})
	}
}

func TestDetectorLimitBatchValidationAndLegacyCompatibility(t *testing.T) {
	cipher, err := crypto.NewCipher("detector-limit-test-key-32-bytes")
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubLLMClient{resp: &llmclient.Response{Content: "21", Complete: true}}
	svc := NewService(openIntelTestDB(t), cipher, nil, stub, nil)
	target := createLimitTestTarget(t, svc, "legacy-target")
	save := func(input ...DetectorConfigInput) error {
		_, err := svc.SaveTargetDetectors(target.ID, input)
		return err
	}
	candy := DetectorConfigInput{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "model", TimeoutSeconds: 5}
	if err := save(candy); err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int{-1, 1, 4, 601} {
		candy.TimeoutSeconds = seconds
		if err := save(candy); err == nil || !strings.Contains(err.Error(), "timeout_seconds") || !strings.Contains(err.Error(), "candy") {
			t.Fatalf("new timeout %d: %v", seconds, err)
		}
	}
	candy.TimeoutSeconds = 600
	disabled := DetectorConfigInput{DetectorKey: DetectorKeyCustomPrompt, ParamsJSON: `{"max_tokens":65537}`}
	if err := save(candy, disabled); err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("disabled invalid max_tokens: %v", err)
	}
	savedCandy, err := svc.Configs.Find(target.ID, candy.DetectorKey)
	if err != nil || savedCandy.TimeoutSeconds != 5 {
		t.Fatalf("invalid second item partially saved the first: %+v, %v", savedCandy, err)
	}
	disabled.ParamsJSON = ""
	disabled.TimeoutSeconds = 4
	if err := save(candy, disabled); err == nil || !strings.Contains(err.Error(), "timeout_seconds") {
		t.Fatalf("disabled invalid timeout: %v", err)
	}
	disabled.TimeoutSeconds = 0
	if err := save(candy, disabled); err != nil {
		t.Fatalf("disabled empty custom configuration: %v", err)
	}

	candy.ParamsJSON = "[]"
	if err := save(candy); err == nil {
		t.Fatal("expected new Candy params to require an object")
	}
	if err := svc.Configs.Upsert(&storage.ProbeDetectorConfig{
		TargetID: target.ID, DetectorKey: candy.DetectorKey, Enabled: true,
		ModelName: candy.ModelName, ParamsJSON: candy.ParamsJSON,
	}); err != nil {
		t.Fatal(err)
	}
	if err := save(candy); err != nil {
		t.Fatalf("unchanged legacy Candy parameters should save: %v", err)
	}
	if _, err := svc.ExecuteDetector(context.Background(), target.ID, candy.DetectorKey, RunOptions{Manual: true}); err != nil {
		t.Fatal(err)
	}
	if got := stub.reqs[len(stub.reqs)-1].MaxTokens; got != 16384 {
		t.Fatalf("legacy Candy budget = %d, want 16384", got)
	}

	custom := DetectorConfigInput{
		DetectorKey: DetectorKeyCustomPrompt, Enabled: true, ModelName: "model", TimeoutSeconds: 601,
		ParamsJSON: `{"prompt":"test","match_mode":"contains","expected":"21","max_tokens":70000}`,
	}
	if err := svc.Configs.Upsert(&storage.ProbeDetectorConfig{
		TargetID: target.ID, DetectorKey: custom.DetectorKey, Enabled: true, ModelName: "old-model",
		TimeoutSeconds: custom.TimeoutSeconds, ParamsJSON: custom.ParamsJSON,
	}); err != nil {
		t.Fatal(err)
	}
	if err := save(custom); err != nil {
		t.Fatalf("unchanged legacy values should save with a different model: %v", err)
	}
	if _, err := svc.ExecuteDetector(context.Background(), target.ID, custom.DetectorKey, RunOptions{Manual: true}); err != nil {
		t.Fatal(err)
	}
	latest := stub.reqs[len(stub.reqs)-1]
	if latest.MaxTokens != 70000 || latest.Timeout != 601*time.Second || latest.Model != "model" {
		t.Fatalf("legacy limits lost: tokens=%d timeout=%v model=%q", latest.MaxTokens, latest.Timeout, latest.Model)
	}
	if _, err := svc.ExecuteDetector(context.Background(), target.ID, custom.DetectorKey, RunOptions{
		Manual: true, ParamsOverride: custom.ParamsJSON,
	}); err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("expected a strict manual override, got %v", err)
	}
	changed := custom
	changed.ParamsJSON = strings.Replace(custom.ParamsJSON, "70000", "70001", 1)
	if err := save(changed); err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("changed out-of-range budget was allowed: %v", err)
	}
	changed = custom
	changed.ParamsJSON = strings.Replace(custom.ParamsJSON, `"expected":"21"`, `"expected":""`, 1)
	if err := save(changed); err == nil || !strings.Contains(err.Error(), "expected") {
		t.Fatalf("legacy exception suppressed other validation: %v", err)
	}
	changed = custom
	changed.TimeoutSeconds = 602
	if err := save(changed); err == nil || !strings.Contains(err.Error(), "timeout_seconds") {
		t.Fatalf("changed out-of-range timeout was allowed: %v", err)
	}

	for _, legacy := range []struct {
		timeout int
		want    time.Duration
	}{
		{4, 4 * time.Second},
		{-10, 90 * time.Second},
	} {
		if err := svc.Configs.Upsert(&storage.ProbeDetectorConfig{
			TargetID: target.ID, DetectorKey: custom.DetectorKey, Enabled: true, ModelName: "model",
			TimeoutSeconds: legacy.timeout, ParamsJSON: strings.Replace(custom.ParamsJSON, "70000", "-2", 1),
		}); err != nil {
			t.Fatal(err)
		}
		custom.TimeoutSeconds = legacy.timeout
		custom.ParamsJSON = strings.Replace(custom.ParamsJSON, "70000", "-2", 1)
		if err := save(custom); err != nil {
			t.Fatalf("legacy default override could not be retained: %v", err)
		}
		stored, err := svc.Configs.Find(target.ID, custom.DetectorKey)
		if err != nil || stored.TimeoutSeconds != legacy.timeout || stored.ParamsJSON != custom.ParamsJSON {
			t.Fatalf("legacy overrides were rewritten: %+v, %v", stored, err)
		}
		if _, err := svc.ExecuteDetector(context.Background(), target.ID, custom.DetectorKey, RunOptions{Manual: true}); err != nil {
			t.Fatal(err)
		}
		got := stub.reqs[len(stub.reqs)-1]
		if got.MaxTokens != 4096 || got.Timeout != legacy.want {
			t.Fatalf("legacy fallback limits = (%d, %v)", got.MaxTokens, got.Timeout)
		}
	}
	overflow := maxDurationSeconds + 1
	if int64(int(overflow)) == overflow {
		if _, err := effectiveDetectorTimeout(CandyDetector{}.Meta(), int(overflow), true); err == nil || !strings.Contains(err.Error(), "timeout_seconds") {
			t.Fatalf("duration overflow should be rejected: %v", err)
		}
	}
}

func TestSharedDetectorCacheSeparatesBudgetsAndTimeouts(t *testing.T) {
	cipher, err := crypto.NewCipher("detector-limit-test-key-32-bytes")
	if err != nil {
		t.Fatal(err)
	}
	stub := &countingStubLLM{resp: &llmclient.Response{Content: "21", Complete: true}}
	svc := NewService(openIntelTestDB(t), cipher, nil, stub, nil)
	save := func(target *storage.ProbeTarget, timeout int, params string) {
		t.Helper()
		_, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{{
			DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "model", TimeoutSeconds: timeout, ParamsJSON: params,
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(target *storage.ProbeTarget, manual bool, wantCalls int32) {
		t.Helper()
		if _, err := svc.ExecuteDetector(context.Background(), target.ID, DetectorKeyCandy, RunOptions{Manual: manual}); err != nil {
			t.Fatal(err)
		}
		if got := stub.calls.Load(); got != wantCalls {
			t.Fatalf("target %s: total calls=%d, want %d", target.Name, got, wantCalls)
		}
	}
	a := createLimitTestTarget(t, svc, "budget-a")
	b := createLimitTestTarget(t, svc, "budget-b")
	save(a, 0, "")
	save(b, defaultCandyTimeoutSec, "")
	run(a, false, 1)
	run(b, false, 1)
	save(b, 150, "")
	run(b, false, 2)
	save(a, 150, `{"max_tokens":8192}`)
	run(a, false, 3)
	save(b, 150, `{"max_tokens":8192}`)
	run(b, false, 3)
	run(b, true, 4)
}

func TestInFlightDetectorCacheSeparatesTimeouts(t *testing.T) {
	cipher, err := crypto.NewCipher("detector-limit-test-key-32-bytes")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	entered := make(chan time.Duration, 2)
	release := make(chan struct{})
	stub := probeLLMFunc(func(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
		entered <- req.Timeout
		select {
		case <-release:
			return &llmclient.Response{Content: "21", Complete: true}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	svc := NewService(openIntelTestDB(t), cipher, nil, stub, nil)
	launch := func(name string, timeout int) <-chan error {
		t.Helper()
		target := createLimitTestTarget(t, svc, name)
		if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{{
			DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "model", TimeoutSeconds: timeout,
		}}); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() {
			_, err := svc.ExecuteDetector(ctx, target.ID, DetectorKeyCandy, RunOptions{Manual: true})
			result <- err
		}()
		select {
		case actual := <-entered:
			if actual != time.Duration(timeout)*time.Second {
				t.Fatalf("request timeout=%v, want %ds", actual, timeout)
			}
		case <-ctx.Done():
			t.Fatalf("target with timeout %ds joined a different timeout's request", timeout)
		}
		return result
	}
	first := launch("inflight-a", 30)
	second := launch("inflight-b", 250)
	close(release)
	for _, result := range []<-chan error{first, second} {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedDetectorKeyPreservesLegacyBudgetPrecision(t *testing.T) {
	ep := &resolvedEndpoint{BaseURL: "https://budget.example.com"}
	key := func(params string) string {
		return computeSharedCacheKey(ep, DetectorKeyCustomPrompt, "model", "", params, time.Minute)
	}
	a := key(`{"max_tokens":9007199254740992,"prompt":"test"}`)
	b := key(`{"prompt":"test", "max_tokens":9007199254740992}`)
	c := key(`{"max_tokens":9007199254740993,"prompt":"test"}`)
	if a != b || a == c {
		t.Fatalf("canonicalization dropped a budget distinction or depended on field order")
	}
	if key(`{"max_tokens":4096,"MAX_TOKENS":8192}`) == key(`{"MAX_TOKENS":8192,"max_tokens":4096}`) {
		t.Fatal("cache key shared between different effective budgets")
	}
}

func TestIndependentSpeedSchedule(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("bg-runner-secret-32-bytes!!!!!!!!")
	stub := &stubLLMClient{resp: &llmclient.Response{
		Content: "paragraph", Complete: true, VisibleTokens: 140, ReasoningTokens: 20, OutputTokens: 160,
		VisibleSpanUS: 2_500_000, TPS: 56, TPSQuality: "high", StreamVerdict: "genuine_sse",
		Peak200Ratio: 0.12, DeliveryGroupCount: 23, SteadySpanUS: 1_600_000,
	}}
	svc := NewService(db, cipher, nil, stub, nil)
	ctx := context.Background()
	slots := newRunnerSlots(3)
	start := time.Now().UTC()
	var ids []uint
	for _, name := range []string{"first", "second", "off"} {
		target, err := svc.CreateTarget(TargetInput{Name: name, SourceKind: storage.ProbeSourceDirect, BaseURL: "https://speed.example.com", APIKey: "sk-test", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, target.ID)
		params := `{"prompt":"custom","max_tokens":32}`
		if name == "off" {
			params = `{"speed_interval_seconds":0}`
		}
		cfgs, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "test", ParamsJSON: params, IntervalSeconds: 3600}})
		if err != nil {
			t.Fatal(err)
		}
		cfg := cfgs[0]
		if name != "off" && (cfg.NextSpeedAt == nil || cfg.NextSpeedAt.Before(start.Add(15*time.Minute))) {
			t.Fatalf("initial schedule %+v", cfg)
		}
	}
	now := start.Add(16 * time.Minute)
	for i := 0; i < 2; i++ {
		svc.dispatchSpeedJobs(ctx, ctx, slots.speed, now)
		svc.jobWG.Wait()
	}
	if len(stub.reqs) != 2 {
		t.Fatalf("want two independent requests, got %d", len(stub.reqs))
	}
	for _, req := range stub.reqs {
		if req.Prompt != DefaultSpeedPrompt || !strings.Contains(req.Prompt, "280 to 300 English words") || req.MaxTokens != 2048 {
			t.Fatal("unexpected speed request")
		}
	}
	for _, id := range ids[:2] {
		cfg, err := svc.Configs.Find(id, DetectorKeyLiveness)
		if err != nil || cfg.LastRunAt != nil || cfg.NextSpeedAt == nil || !cfg.NextSpeedAt.Equal(now.Add(15*time.Minute)) {
			t.Fatalf("schedule %+v %v", cfg, err)
		}
		rows, err := svc.Liveness.ListRecentByTarget(id, 3)
		if err != nil || len(rows) != 1 || rows[0].ProbeKind != "speed" || rows[0].Trigger != "auto" || rows[0].MetricsVersion != 2 ||
			rows[0].VisibleSpanUS != 2_500_000 || rows[0].ReasoningTokens != 20 || rows[0].TPSQuality != "high" ||
			rows[0].Peak200Ratio != 0.12 || rows[0].DeliveryGroupCount != 23 || rows[0].SteadySpanUS != 1_600_000 {
			t.Fatalf("samples %+v %v", rows, err)
		}
		alerts, err := svc.Liveness.ListRecentLiveness(id, 1)
		if err != nil || len(alerts) != 0 {
			t.Fatalf("alert history %+v %v", alerts, err)
		}
	}
	sample, err := svc.RunSpeedNow(ctx, ids[2], "")
	if err != nil || sample.ProbeKind != "speed" || sample.Trigger != "manual" || len(stub.reqs) != 3 {
		t.Fatalf("manual %+v %v", sample, err)
	}
	cfgs, err := svc.SaveTargetDetectors(ids[2], []DetectorConfigInput{{
		DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "test", IntervalSeconds: 3600,
		ParamsJSON: `{"speed_interval_seconds":90}`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	next := cfgs[0].NextSpeedAt
	if next == nil || next.Before(start.Add(90*time.Second)) || next.After(time.Now().Add(90*time.Second)) {
		t.Fatalf("custom interval: %v", next)
	}
	svc.dispatchSpeedJobs(ctx, ctx, slots.speed, *next)
	svc.jobWG.Wait()
	if len(stub.reqs) != 4 {
		t.Fatalf("want a speed job after 90 seconds, got %d calls", len(stub.reqs))
	}
	if _, err := parseLivenessParams(`{"speed_interval_seconds":-1}`); err == nil {
		t.Fatal("accepted negative speed interval")
	}
}
