package intelligence

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

func TestSaveTargetDetectorsStaggersHeavyDetectorsDynamicallyAndKeepsLivenessImmediate(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("stagger-single-secret-32-bytes!!")
	svc := NewService(db, cipher, nil, nil, nil)

	target, err := svc.CreateTarget(TargetInput{
		Name:       "stagger-solo",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://solo-stagger.example.com",
		APIKey:     "sk-stagger-1",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	before := time.Now().UTC()
	_, err = svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 60},
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyLMFPD, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyPelican, Enabled: true, ModelName: "gpt-6.2-sol", IntervalSeconds: 3600},
	})
	if err != nil {
		t.Fatalf("save detectors: %v", err)
	}
	after := time.Now().UTC()

	livenessCfg, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil || livenessCfg.NextRunAt == nil {
		t.Fatalf("find liveness cfg: %+v err=%v", livenessCfg, err)
	}
	if livenessCfg.NextRunAt.Before(before.Add(-2*time.Second)) || livenessCfg.NextRunAt.After(after.Add(2*time.Second)) {
		t.Fatalf("expected liveness immediate at ~now, got %v (now=%v)", livenessCfg.NextRunAt, after)
	}

	wantOffsets := []struct {
		key    string
		offset time.Duration
	}{
		{DetectorKeyCandy, 30 * time.Second},
		{DetectorKeyLMFPD, 60 * time.Second},
		{DetectorKeyPelican, 90 * time.Second},
	}
	for _, want := range wantOffsets {
		cfg, err := svc.Configs.Find(target.ID, want.key)
		if err != nil || cfg.NextRunAt == nil {
			t.Fatalf("find %s cfg: %+v err=%v", want.key, cfg, err)
		}
		got := cfg.NextRunAt.UTC()
		minExpected := before.Add(want.offset).Add(-3 * time.Second)
		maxExpected := after.Add(want.offset).Add(3 * time.Second)
		if got.Before(minExpected) || got.After(maxExpected) {
			t.Fatalf("detector %s next_run_at = %v, want within [%v, %v]", want.key, got, minExpected, maxExpected)
		}
	}
}

func TestSaveTargetDetectorsStaggersAcrossSameSiteTargetsAndAllowsCrossSiteOverlap(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("stagger-site-secret-32-bytes!!!!")
	svc := NewService(db, cipher, nil, nil, nil)

	tA, err := svc.CreateTarget(TargetInput{
		Name: "site-a-1", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://same-upstream.example.com/v1", APIKey: "sk-a1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create tA: %v", err)
	}
	tB, err := svc.CreateTarget(TargetInput{
		Name: "site-a-2", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://SAME-UPSTREAM.EXAMPLE.COM/", APIKey: "sk-a2", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create tB: %v", err)
	}
	tC, err := svc.CreateTarget(TargetInput{
		Name: "site-b-1", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://other-upstream.example.com", APIKey: "sk-b1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create tC: %v", err)
	}

	before := time.Now().UTC()
	if _, err := svc.SaveTargetDetectors(tA.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "m1", IntervalSeconds: 60},
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyPelican, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save tA: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(tB.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "m2", IntervalSeconds: 60},
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m2", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyLMFPD, Enabled: true, ModelName: "m2", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save tB: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(tC.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m3", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save tC: %v", err)
	}
	after := time.Now().UTC()

	// 同站 tB 的 liveness 仍立即运行，重插件自动顺延到 +90s、+120s（避开 tA 的 +30s、+60s）。
	bLive, _ := svc.Configs.Find(tB.ID, DetectorKeyLiveness)
	if bLive.NextRunAt == nil || bLive.NextRunAt.After(after.Add(2*time.Second)) {
		t.Fatalf("expected tB liveness immediate, got %v", bLive.NextRunAt)
	}
	bCandy, _ := svc.Configs.Find(tB.ID, DetectorKeyCandy)
	bLMFPD, _ := svc.Configs.Find(tB.ID, DetectorKeyLMFPD)
	if bCandy.NextRunAt == nil || bCandy.NextRunAt.Before(before.Add(90*time.Second-3*time.Second)) {
		t.Fatalf("expected tB candy staggered after tA slots (>=+90s), got %v", bCandy.NextRunAt)
	}
	if bLMFPD.NextRunAt == nil || bLMFPD.NextRunAt.Before(before.Add(120*time.Second-3*time.Second)) {
		t.Fatalf("expected tB lmfpd staggered to +120s, got %v", bLMFPD.NextRunAt)
	}

	// 跨站 tC 不受 tA/tB 槽位占用影响，独立从 +30s 起排。
	cCandy, _ := svc.Configs.Find(tC.ID, DetectorKeyCandy)
	if cCandy.NextRunAt == nil || cCandy.NextRunAt.After(after.Add(5*time.Minute+3*time.Second)) || cCandy.NextRunAt.Before(before.Add(30*time.Second-3*time.Second)) {
		t.Fatalf("expected cross-site tC candy at +30s, got %v", cCandy.NextRunAt)
	}
}

func TestUpdateTargetResetBackoffStaggersHeavyDetectors(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("reset-stagger-secret-32-bytes!!!")
	svc := NewService(db, cipher, nil, nil, nil)

	target, err := svc.CreateTarget(TargetInput{
		Name: "reset-target", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://reset.example.com", APIKey: "sk-old", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "m1", IntervalSeconds: 60},
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyPelican, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save detectors: %v", err)
	}

	before := time.Now().UTC()
	if _, err := svc.UpdateTarget(target.ID, TargetInput{
		Name: target.Name, SourceKind: storage.ProbeSourceDirect,
		BaseURL: target.BaseURL, APIKey: "sk-new", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	}); err != nil {
		t.Fatalf("update target: %v", err)
	}
	after := time.Now().UTC()

	live, _ := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	candy, _ := svc.Configs.Find(target.ID, DetectorKeyCandy)
	pelican, _ := svc.Configs.Find(target.ID, DetectorKeyPelican)
	if live.NextRunAt == nil || live.NextRunAt.After(after.Add(2*time.Second)) {
		t.Fatalf("expected liveness immediate after UpdateTarget reset, got %v", live.NextRunAt)
	}
	if candy.NextRunAt == nil || candy.NextRunAt.Before(before.Add(30*time.Second-3*time.Second)) {
		t.Fatalf("expected candy staggered >= +30s after UpdateTarget reset, got %v", candy.NextRunAt)
	}
	if pelican.NextRunAt == nil || pelican.NextRunAt.Before(before.Add(60*time.Second-3*time.Second)) {
		t.Fatalf("expected pelican staggered >= +60s after UpdateTarget reset, got %v", pelican.NextRunAt)
	}
}

func TestRebalanceHeavySchedulesIdempotentAndRespectsBackoff(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("rebalance-secret-32-bytes!!!!!!!")
	svc := NewService(db, cipher, nil, nil, nil)

	tA, _ := svc.CreateTarget(TargetInput{
		Name: "legacy-a", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://legacy.example.com", APIKey: "sk-1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	tB, _ := svc.CreateTarget(TargetInput{
		Name: "legacy-b", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://legacy.example.com/v1", APIKey: "sk-2", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	_, _ = svc.SaveTargetDetectors(tA.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "m1", IntervalSeconds: 60},
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyLMFPD, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
	})
	_, _ = svc.SaveTargetDetectors(tB.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyPelican, Enabled: true, ModelName: "m2", IntervalSeconds: 3600},
		{DetectorKey: DetectorKeyPromptCache, Enabled: true, ModelName: "m2", IntervalSeconds: 3600},
	})

	now := time.Now().UTC().Truncate(time.Second)
	// 模拟老数据：3 个重插件全部挤在同一个时刻，1 个重插件正在退避至 +10m。
	aCandy, _ := svc.Configs.Find(tA.ID, DetectorKeyCandy)
	aLMFPD, _ := svc.Configs.Find(tA.ID, DetectorKeyLMFPD)
	bPelican, _ := svc.Configs.Find(tB.ID, DetectorKeyPelican)
	bCache, _ := svc.Configs.Find(tB.ID, DetectorKeyPromptCache)
	_ = svc.Configs.UpdateSchedule(aCandy.ID, now.Add(-time.Hour), now.Add(2*time.Minute))
	_ = svc.Configs.UpdateSchedule(aLMFPD.ID, now.Add(-time.Hour), now.Add(2*time.Minute+10*time.Second))
	_ = svc.Configs.UpdateSchedule(bPelican.ID, now.Add(-time.Hour), now.Add(-2*time.Minute))
	backoffAt := now.Add(10 * time.Minute)
	_ = svc.Configs.UpdateScheduleWithBackoff(bCache.ID, now.Add(-time.Minute), backoffAt, 2, llmclient.ErrorClassRateLimit, &backoffAt)

	moved, err := svc.RebalanceHeavySchedules(now)
	if err != nil {
		t.Fatalf("RebalanceHeavySchedules: %v", err)
	}
	if moved == 0 {
		t.Fatalf("expected bunched legacy heavy configs to be rebalanced, moved=0")
	}

	// 退避中的 prompt_cache 不应被修改。
	bCacheAfter, _ := svc.Configs.Find(tB.ID, DetectorKeyPromptCache)
	if bCacheAfter.NextRunAt == nil || !bCacheAfter.NextRunAt.UTC().Equal(backoffAt) || bCacheAfter.BackoffUntil == nil {
		t.Fatalf("backed-off config was altered: %+v", bCacheAfter)
	}

	// 校验同站全部 4 个重插件两两间距 >= 30 秒。
	var times []time.Time
	for _, pair := range []struct {
		tid uint
		key string
	}{
		{tA.ID, DetectorKeyCandy},
		{tA.ID, DetectorKeyLMFPD},
		{tB.ID, DetectorKeyPelican},
		{tB.ID, DetectorKeyPromptCache},
	} {
		cfg, _ := svc.Configs.Find(pair.tid, pair.key)
		if cfg.NextRunAt == nil || !cfg.NextRunAt.After(now) {
			t.Fatalf("expected future next_run_at for target %d %s, got %v", pair.tid, pair.key, cfg.NextRunAt)
		}
		times = append(times, cfg.NextRunAt.UTC())
	}
	for i := 0; i < len(times); i++ {
		for j := i + 1; j < len(times); j++ {
			diff := times[i].Sub(times[j])
			if diff < 0 {
				diff = -diff
			}
			if diff < DefaultHeavyStaggerStep-time.Second {
				t.Fatalf("heavy configs still too close (%v): %v vs %v", diff, times[i], times[j])
			}
		}
	}

	// 1 秒后重启再次重排应完全幂等（moved == 0）。
	movedAgain, err := svc.RebalanceHeavySchedules(now.Add(time.Second))
	if err != nil {
		t.Fatalf("second RebalanceHeavySchedules: %v", err)
	}
	if movedAgain != 0 {
		t.Fatalf("expected idempotent rebalance on restart, got moved=%d", movedAgain)
	}
}

func TestDispatchDueJobsSerializesHeavyPerSiteWhileAllowingLivenessAndCrossSite(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("site-serial-secret-32-bytes!!!!!")

	var (
		mu             sync.Mutex
		sameHeavyInUse int32
		sameHeavyPeak  int32
		callsByKey     = make(map[string]int)
	)
	sameHeavyStarted := make(chan struct{}, 2)
	releaseSameHeavy := make(chan struct{})
	livenessDone := make(chan struct{}, 2)
	crossHeavyDone := make(chan struct{}, 2)

	stub := probeLLMFunc(func(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
		isSameSite := strings.Contains(req.BaseURL, "same.example.com")
		isLiveness := req.Model == "model-live"
		mu.Lock()
		callsByKey[req.BaseURL+"|"+req.Model]++
		mu.Unlock()

		if isSameSite && !isLiveness {
			cur := atomic.AddInt32(&sameHeavyInUse, 1)
			defer atomic.AddInt32(&sameHeavyInUse, -1)
			for {
				p := atomic.LoadInt32(&sameHeavyPeak)
				if cur <= p || atomic.CompareAndSwapInt32(&sameHeavyPeak, p, cur) {
					break
				}
			}
			select {
			case sameHeavyStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseSameHeavy:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &llmclient.Response{Content: "21", Complete: true, HTTPStatus: 200, ErrorClass: llmclient.ErrorClassOK}, nil
		}
		if isSameSite && isLiveness {
			select {
			case livenessDone <- struct{}{}:
			default:
			}
			return &llmclient.Response{Content: "hello world", Complete: true, HTTPStatus: 200, ErrorClass: llmclient.ErrorClassOK}, nil
		}
		select {
		case crossHeavyDone <- struct{}{}:
		default:
		}
		return &llmclient.Response{Content: "21", Complete: true, HTTPStatus: 200, ErrorClass: llmclient.ErrorClassOK}, nil
	})

	svc := NewService(db, cipher, nil, stub, nil)
	svc.heavySiteCooldown = 120 * time.Millisecond

	tSame1, _ := svc.CreateTarget(TargetInput{
		Name: "same-1", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://same.example.com", APIKey: "sk-s1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	tSame2, _ := svc.CreateTarget(TargetInput{
		Name: "same-2", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://same.example.com/v1", APIKey: "sk-s2", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	tCross, _ := svc.CreateTarget(TargetInput{
		Name: "cross-1", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://cross.example.com", APIKey: "sk-c1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})

	_, _ = svc.SaveTargetDetectors(tSame1.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "model-live", IntervalSeconds: 60},
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "model-heavy-1", IntervalSeconds: 3600},
	})
	_, _ = svc.SaveTargetDetectors(tSame2.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyPelican, Enabled: true, ModelName: "model-heavy-2", IntervalSeconds: 3600},
	})
	_, _ = svc.SaveTargetDetectors(tCross.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "model-cross", IntervalSeconds: 3600},
	})

	// 模拟停机恢复：4 个任务全部同时过期。
	due := time.Now().UTC().Add(-time.Minute)
	for _, pair := range []struct {
		tid uint
		key string
	}{
		{tSame1.ID, DetectorKeyLiveness},
		{tSame1.ID, DetectorKeyCandy},
		{tSame2.ID, DetectorKeyPelican},
		{tCross.ID, DetectorKeyCandy},
	} {
		cfg, _ := svc.Configs.Find(pair.tid, pair.key)
		_ = svc.Configs.UpdateSchedule(cfg.ID, due.Add(-time.Hour), due)
	}

	sem := newRunnerSlots(4)
	sem.long <- struct{}{} // 长任务池满载时，测活与短探测仍能派发。
	svc.dispatchDueJobs(context.Background(), context.Background(), sem)

	// 1. 同站 liveness 与跨站重插件应立刻执行，不受同站重插件阻塞。
	select {
	case <-livenessDone:
	case <-time.After(time.Second):
		t.Fatal("same-site liveness was blocked by heavy detector")
	}
	select {
	case <-crossHeavyDone:
	case <-time.After(time.Second):
		t.Fatal("cross-site heavy detector was blocked by unrelated site")
	}
	select {
	case <-sameHeavyStarted:
	case <-time.After(time.Second):
		t.Fatal("first same-site heavy detector did not start")
	}

	// 等一小会儿，确认同站第 2 个重插件没有并发启动且仍保持到期状态。
	time.Sleep(80 * time.Millisecond)
	if peak := atomic.LoadInt32(&sameHeavyPeak); peak != 1 {
		t.Fatalf("expected same-site heavy peak concurrency=1, got %d", peak)
	}
	pelicanCfg, _ := svc.Configs.Find(tSame2.ID, DetectorKeyPelican)
	if pelicanCfg.NextRunAt == nil || pelicanCfg.NextRunAt.After(time.Now().UTC()) {
		t.Fatalf("expected deferred same-site heavy job to stay due, got next_run_at=%v", pelicanCfg.NextRunAt)
	}

	// 放行第 1 个重插件并等待其完成。
	<-sem.long
	close(releaseSameHeavy)
	svc.jobWG.Wait()

	// 冷却期内立刻派发不应触发第 2 个同站重插件。
	svc.dispatchDueJobs(context.Background(), context.Background(), sem)
	svc.jobWG.Wait()
	mu.Lock()
	secondBeforeCooldown := callsByKey["https://same.example.com/v1|model-heavy-2"]
	mu.Unlock()
	if secondBeforeCooldown != 0 {
		t.Fatalf("expected second same-site heavy job to wait for cooldown, got %d calls", secondBeforeCooldown)
	}

	// 冷却期结束后派发应顺利执行第 2 个同站重插件。
	time.Sleep(140 * time.Millisecond)
	svc.dispatchDueJobs(context.Background(), context.Background(), sem)
	svc.jobWG.Wait()
	mu.Lock()
	secondAfterCooldown := callsByKey["https://same.example.com/v1|model-heavy-2"]
	mu.Unlock()
	if secondAfterCooldown != 1 {
		t.Fatalf("expected second same-site heavy job to run after cooldown, got %d calls", secondAfterCooldown)
	}
}

func TestSaveTargetDetectorsStaggersSameChannelTargetsWithoutBaseURL(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("channel-stagger-secret-32-bytes!")
	ch := &storage.Channel{
		Name:           "ch-demo",
		SiteURL:        "https://channel-site.example.com",
		Type:           storage.ChannelTypeSub2API,
		Username:       "demo@example.com",
		PasswordCipher: "enc-demo",
	}
	if err := storage.NewChannels(db).Create(ch); err != nil {
		t.Fatalf("create channel: %v", err)
	}
	svc := NewService(db, cipher, nil, nil, nil)

	t1, err := svc.CreateTarget(TargetInput{
		Name: "ch-group-a", SourceKind: storage.ProbeSourceChannel,
		ChannelID: ch.ID, APIKey: "sk-ch-1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	t2, err := svc.CreateTarget(TargetInput{
		Name: "ch-group-b", SourceKind: storage.ProbeSourceChannel,
		ChannelID: ch.ID, APIKey: "sk-ch-2", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}

	before := time.Now().UTC()
	if _, err := svc.SaveTargetDetectors(t1.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m1", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save t1: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(t2.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyPelican, Enabled: true, ModelName: "m2", IntervalSeconds: 3600},
	}); err != nil {
		t.Fatalf("save t2: %v", err)
	}

	c1, _ := svc.Configs.Find(t1.ID, DetectorKeyCandy)
	c2, _ := svc.Configs.Find(t2.ID, DetectorKeyPelican)
	if c1.NextRunAt == nil || c2.NextRunAt == nil {
		t.Fatalf("expected non-nil next_run_at: c1=%v c2=%v", c1.NextRunAt, c2.NextRunAt)
	}
	if c1.NextRunAt.Before(before.Add(30*time.Second - 3*time.Second)) {
		t.Fatalf("expected t1 candy at +30s, got %v", c1.NextRunAt)
	}
	if c2.NextRunAt.Sub(c1.NextRunAt.UTC()) < DefaultHeavyStaggerStep-time.Second {
		t.Fatalf("expected same-channel t2 pelican staggered >=30s after t1 candy, got c1=%v c2=%v", c1.NextRunAt, c2.NextRunAt)
	}
}

func TestDispatchDueJobsSerializesSameSiteLivenessAcrossTicks(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("live-serial-secret-32-bytes!!!!!")

	var active, peak atomic.Int32
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	stub := probeLLMFunc(func(ctx context.Context, _ llmclient.Request) (*llmclient.Response, error) {
		cur := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); cur > p && !peak.CompareAndSwap(p, cur); p = peak.Load() {
		}
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return &llmclient.Response{Content: "hello", Complete: true, HTTPStatus: 200, ErrorClass: llmclient.ErrorClassOK}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	svc := NewService(db, cipher, nil, stub, nil)
	t1, _ := svc.CreateTarget(TargetInput{
		Name: "live-1", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://same-live.example.com", APIKey: "sk-1", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	t2, _ := svc.CreateTarget(TargetInput{
		Name: "live-2", SourceKind: storage.ProbeSourceDirect,
		BaseURL: "https://same-live.example.com/v1", APIKey: "sk-2", Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true,
	})
	_, _ = svc.SaveTargetDetectors(t1.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "m1", IntervalSeconds: 60},
	})
	_, _ = svc.SaveTargetDetectors(t2.ID, []DetectorConfigInput{
		{DetectorKey: DetectorKeyLiveness, Enabled: true, ModelName: "m2", IntervalSeconds: 60},
	})

	sem := newRunnerSlots(3)
	svc.dispatchDueJobs(context.Background(), context.Background(), sem)

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first same-site liveness did not start")
	}
	time.Sleep(60 * time.Millisecond)
	if peak.Load() != 1 {
		t.Fatalf("expected same-site liveness peak concurrency=1, got %d", peak.Load())
	}

	close(release)
	svc.jobWG.Wait()

	// 下一个 tick 应立刻补跑第 2 个 liveness。
	svc.dispatchDueJobs(context.Background(), context.Background(), sem)
	svc.jobWG.Wait()

	s1, _ := svc.Liveness.ListRecentByTarget(t1.ID, 5)
	s2, _ := svc.Liveness.ListRecentByTarget(t2.ID, 5)
	if len(s1) != 1 || len(s2) != 1 {
		t.Fatalf("expected both liveness targets to complete across consecutive ticks, got len(s1)=%d len(s2)=%d", len(s1), len(s2))
	}
}

func TestHeavyStaggerScalesWithInterval(t *testing.T) {
	for interval, seconds := range map[int]int{60: 6, 300: 30, 600: 30, 3600: 30} {
		if got := heavyStaggerStepForInterval(interval); got != time.Duration(seconds)*time.Second {
			t.Fatalf("interval=%d step=%s", interval, got)
		}
	}
}
