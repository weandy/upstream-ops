package intelligence

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

func TestBudgetStopsWithoutHealthEffects(t *testing.T) {
	svc, target, calls := meteredService(t)
	if err := svc.SaveBudgetSettings(BudgetSettings{Mode: "enforce", Timezone: "Asia/Shanghai", DailyLimitUSD: 0.000001}); err != nil {
		t.Fatal(err)
	}
	var hooks atomic.Int32
	svc.SetResultHook(func(context.Context, *storage.ProbeTarget, *storage.ProbeDetectorConfig, *DetectorRunResult) {
		hooks.Add(1)
	})
	ctx := context.Background()
	if _, err := svc.RunLivenessNow(ctx, target.ID, "test"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("手动测活未拦截 %v", err)
	}
	if _, err := svc.StartManualRunJob(target.ID, DetectorKeyCandy, RunOptions{ModelOverride: "test"}); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("手动任务未拦截 %v", err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	for _, key := range []string{DetectorKeyLiveness, DetectorKeyCandy} {
		cfg := storage.ProbeDetectorConfig{TargetID: target.ID, DetectorKey: key, Enabled: true, ModelName: "test", IntervalSeconds: 60, NextRunAt: &past, ConsecutiveErrors: 2, LastErrorClass: "timeout"}
		if err := svc.Configs.Upsert(&cfg); err != nil {
			t.Fatal(err)
		}
	}
	svc.dispatchDueJobs(ctx, ctx, newRunnerSlots(3))
	svc.jobWG.Wait()
	for _, key := range []string{DetectorKeyLiveness, DetectorKeyCandy} {
		cfg, err := svc.Configs.Find(target.ID, key)
		if err != nil || cfg.NextRunAt == nil || !cfg.NextRunAt.After(time.Now()) || cfg.ConsecutiveErrors != 2 || cfg.LastErrorClass != "timeout" || cfg.BackoffUntil != nil {
			t.Fatalf("排期或退避状态错误 %+v %v", cfg, err)
		}
	}
	if hooks.Load() != 0 || calls.Load() != 0 {
		t.Fatal("预算拦截触发了告警或上游调用")
	}
	for _, model := range []any{&storage.ProbeLivenessSample{}, &storage.ProbeIntelligenceRun{}, &storage.ProbeCostEntry{}} {
		var count int64
		if err := svc.db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("预算拦截写入了 %T %v", model, err)
		}
	}
}

func TestBudgetInFlightManualJob(t *testing.T) {
	svc, target, calls := meteredService(t)
	svc.SetPricingCatalog(testPrice{OutputPricePerToken: 1e-6})
	if err := svc.SaveBudgetSettings(BudgetSettings{Mode: "enforce", Timezone: "UTC", RunLimitUSD: 0.000006}); err != nil {
		t.Fatal(err)
	}
	// 首轮实际输出超过声明的上限，第二轮应在发出前被阻断。
	job, err := svc.StartManualRunJob(target.ID, DetectorKeyLMFPD, RunOptions{ModelOverride: "test", ParamsOverride: `{"max_tokens":1,"concurrency":1,"round_interval_ms":0}`})
	if err != nil {
		t.Fatal(err)
	}
	svc.jobWG.Wait()
	done, ok := svc.GetManualRunJob(job.JobID)
	if !ok || done.Status != ManualJobStatusBudgetExceeded || done.Error == "" || done.FinishedAt == nil || calls.Load() != 1 {
		t.Fatalf("异步熔断状态错误 %+v 请求次数 %d", done, calls.Load())
	}
	overviews, err := svc.ListTargetOverviews()
	if err != nil || len(overviews) != 1 || overviews[0].ManualJob == nil || overviews[0].ManualJob.Status != ManualJobStatusBudgetExceeded {
		t.Fatalf("目标总览未展示预算暂停：%+v %v", overviews, err)
	}
	var count int64
	if err := svc.db.Model(&storage.ProbeIntelligenceRun{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("写入了失败判定 %d %v", count, err)
	}
	settings, err := svc.BudgetSettings()
	if err != nil || settings.SpentUSD != 0.00001 || settings.ReservedUSD != 0 {
		t.Fatalf("已完成请求费用错误 %+v %v", settings, err)
	}
}

func TestManualJobProgressPriority(t *testing.T) {
	now := time.Now().UTC()
	previous := now.Add(-time.Minute)
	expired := now.Add(-manualJobRetention - time.Second)
	svc := Service{manualJobs: map[string]*ManualRunJob{
		"active":  {TargetID: 1, Status: ManualJobStatusRunning, StartedAt: previous, Completed: 1, Total: 3},
		"blocked": {TargetID: 1, Status: ManualJobStatusBudgetExceeded, FinishedAt: &now},
		"old":     {TargetID: 2, Status: ManualJobStatusBudgetExceeded, FinishedAt: &previous},
		"done":    {TargetID: 2, Status: ManualJobStatusDone, FinishedAt: &now},
		"expired": {TargetID: 3, Status: ManualJobStatusBudgetExceeded, FinishedAt: &expired},
	}}
	jobs := svc.manualJobProgress(now)
	if jobs[1] == nil || jobs[1].Status != ManualJobStatusRunning || jobs[1].Completed != 1 || jobs[1].Total != 3 {
		t.Fatalf("执行中的任务进度错误：%+v", jobs[1])
	}
	if jobs[2] == nil || jobs[2].Status != ManualJobStatusDone || jobs[3] != nil {
		t.Fatalf("仍在展示已被覆盖或过期的预算暂停状态：%+v", jobs)
	}
}

func TestBudgetObserveAndCancellation(t *testing.T) {
	svc, target, calls := meteredService(t)
	if err := svc.SaveBudgetSettings(BudgetSettings{Mode: "observe", Timezone: "UTC", DailyLimitUSD: 0.000001}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := svc.RunLivenessNow(ctx, target.ID, "test"); err != nil || calls.Load() != 1 {
		t.Fatalf("观测模式阻断了请求 %v", err)
	}
	_, meter := svc.meterContext(ctx, target, DetectorKeyLiveness, RunOptions{})
	after, err := meter.BeforeRequest(llmclient.RequestInfo{Model: "test", Protocol: target.Protocol, InputTokens: 100, OutputLimit: 20})
	if err != nil {
		t.Fatal(err)
	}
	after(nil, context.Canceled)
	settings, err := svc.BudgetSettings()
	if err != nil || settings.ReservedUSD != 0 || settings.SpentUSD != 0.00004 {
		t.Fatalf("取消未释放额度 %+v %v", settings, err)
	}
}
