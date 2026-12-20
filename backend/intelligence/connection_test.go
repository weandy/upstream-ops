package intelligence

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

func newConnectionService(t *testing.T) *Service {
	t.Helper()
	cipher, err := crypto.NewCipher("connection-test-secret-32-bytes!!!")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(openIntelTestDB(t), cipher, &stubChannelKeyAPI{}, &countingStubLLM{}, nil)
	t.Cleanup(svc.Stop)
	return svc
}

func TestConnectionBatchRollbackReplayAndRotation(t *testing.T) {
	svc := newConnectionService(t)
	input := ConnectionInput{TargetInput: TargetInput{Name: "演示站", BaseURL: "https://one.example.com/v1", APIKey: "first-test-key", UserAgent: "probe", ExtraHeadersJSON: `{"X-Test":"test"}`}}
	conn, err := svc.SaveConnection(0, input)
	if err != nil {
		t.Fatal(err)
	}
	batch := BatchCreateTargetsInput{
		Models: []string{"a.b", "a-b", "c", "d", "e", " e "}, IdempotencyKey: "batch-1", Family: "claude", Protocol: "anthropic",
		PriceMultiplier: 0.5, RechargeRateMode: "manual", RechargeRate: 7, Tags: []string{"标签"},
		Detectors: []DetectorConfigInput{{DetectorKey: DetectorKeyCandy, Enabled: true}, {DetectorKey: DetectorKeyLiveness, Enabled: true}},
	}
	if err := svc.db.Exec(`CREATE TRIGGER fail_third BEFORE INSERT ON probe_detector_configs WHEN NEW.model_name='c' BEGIN SELECT RAISE(ABORT,'第三个模型保存失败'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BatchCreateTargetsFromConnection(conn.ID, batch); err == nil {
		t.Fatal("应回滚整批")
	}
	for _, model := range []any{&storage.ProbeTarget{}, &storage.ProbeDetectorConfig{}, &storage.ProbeConnectionBatch{}} {
		var n int64
		if err := svc.db.Model(model).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("回滚不完整：%T %d %v", model, n, err)
		}
	}
	if err := svc.db.Exec("DROP TRIGGER fail_third").Error; err != nil {
		t.Fatal(err)
	}
	type result struct {
		targets []storage.ProbeTarget
		err     error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			targets, err := svc.BatchCreateTargetsFromConnection(conn.ID, batch)
			results <- result{targets, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || len(first.targets) != 5 || len(second.targets) != 5 || first.targets[0].ID != second.targets[0].ID {
		t.Fatalf("批量创建或幂等重试失败：%v %v", first.err, second.err)
	}
	raw, err := svc.Targets.List()
	if err != nil || len(raw) != 5 || raw[0].Slug == raw[1].Slug {
		t.Fatalf("数量或标识错误：%v", err)
	}
	var occupied []time.Time
	for i, target := range raw {
		if target.EmbedVisible || !target.Enabled || target.APIKeyCipher != "" || target.ConnectionID == nil || *target.ConnectionID != conn.ID || target.RechargeRate != 7 || target.PriceMultiplier != 0.5 || !slices.Equal(target.Tags, batch.Tags) {
			t.Fatal("模型独立设置错误")
		}
		site, err := svc.siteKeyForTarget(&target, nil)
		if err != nil || site != "site:https://one.example.com" {
			t.Fatalf("站点解析失败：%s %v", site, err)
		}
		cfg, err := svc.Configs.Find(target.ID, DetectorKeyCandy)
		if err != nil || cfg.NextRunAt == nil || cfg.ModelName != batch.Models[i] || !hasMinSpacing(*cfg.NextRunAt, occupied, DefaultHeavyStaggerStep) {
			t.Fatalf("错峰排期失败：%d %v", i, err)
		}
		occupied = append(occupied, *cfg.NextRunAt)
	}
	input.APIKey = ""
	saved, err := svc.SaveConnection(conn.ID, input)
	if err != nil || saved.APIKeyCipher != conn.APIKeyCipher {
		t.Fatal("空密钥覆盖了原密钥")
	}
	input.APIKey = "updated-test-key"
	input.BaseURL = "https://two.example.com"
	saved, err = svc.SaveConnection(conn.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		ep, err := svc.resolveEndpoint(&raw[i])
		if err != nil || ep.APIKey != input.APIKey || ep.BaseURL != input.BaseURL || ep.AuthStyle != "x-api-key" || ep.UserAgent != "probe" || ep.ExtraHeaders["X-Test"] != "test" {
			t.Fatalf("密钥轮换未生效：%v", err)
		}
	}
	detached, err := svc.DetachTargetConnection(raw[0].ID)
	if err != nil || detached.ConnectionID != nil || detached.APIKeyCipher != saved.APIKeyCipher || detached.Slug != raw[0].Slug {
		t.Fatalf("解绑失败：%v", err)
	}
	ep, err := svc.resolveEndpoint(detached)
	if err != nil || ep.APIKey != input.APIKey {
		t.Fatal("解绑后凭据不可用")
	}
	missing := conn.ID + 99
	detached.ConnectionID = &missing
	if _, err := svc.resolveEndpoint(detached); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("连接缺失时使用了旧凭据")
	}
	if _, err := svc.siteKeyForTarget(detached, nil); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("连接缺失时使用了旧站点")
	}
}

func TestConnectionChannelAndRecharge(t *testing.T) {
	svc := newConnectionService(t)
	var rate atomic.Int32
	rate.Store(6)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" || r.Header.Get("Authorization") != "" {
			t.Error("汇率请求包含凭据或路径有误")
		}
		fmt.Fprintf(w, `{"data":{"payment_fx_rate_cny_per_usd":%d}}`, rate.Load())
	}))
	defer server.Close()
	ch := &storage.Channel{Name: "测试渠道", SiteURL: server.URL, Type: storage.ChannelTypeNewAPI}
	if err := svc.Channels.Create(ch); err != nil {
		t.Fatal(err)
	}
	c, err := svc.SaveConnection(0, ConnectionInput{TargetInput: TargetInput{Name: "渠道连接", SourceKind: "channel", ChannelID: ch.ID, APIKeySource: "auto_channel_key"}})
	if err != nil {
		t.Fatal(err)
	}
	targets, err := svc.BatchCreateTargetsFromConnection(c.ID, BatchCreateTargetsInput{Models: []string{"a", "b"}})
	if err != nil || len(targets) != 2 || targets[1].RechargeRate != 6 {
		t.Fatalf("自动汇率失败：%v", err)
	}
	ctx := context.Background()
	first, err := svc.EnsureChannelKey(ctx, targets[0].ID)
	if err != nil || first.APIKeyCipher == "" {
		t.Fatalf("渠道密钥保存失败：%v", err)
	}
	if _, err := svc.FetchTargetModels(ctx, targets[1].ID); err != nil {
		t.Fatal(err)
	}
	rate.Store(7)
	detected, err := svc.DetectRechargeRate(ctx, targets[0].ID, "", false)
	if err != nil || detected.Rate != 7 {
		t.Fatalf("汇率获取失败：%v", err)
	}
	svc.syncRechargeRates(ctx)
	second, err := svc.GetTarget(targets[1].ID)
	if err != nil || second.APIKeyCipher != first.APIKeyCipher || second.RechargeRate != 7 {
		t.Fatalf("共享连接同步失败：%v", err)
	}
}

func TestExtractConnectionPreservesLegacyHistory(t *testing.T) {
	svc := newConnectionService(t)
	input := TargetInput{Name: "旧目标", BaseURL: "https://legacy.example.com", APIKey: "same-test-secret", Enabled: true, EmbedVisible: true, RechargeRateMode: "manual", RechargeRate: 2, Tags: []string{"原标签"}}
	first, err := svc.CreateTarget(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Protocol = "anthropic"
	second, err := svc.CreateTarget(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveTargetDetectors(first.ID, []DetectorConfigInput{{DetectorKey: DetectorKeyCandy, Enabled: true, ModelName: "m"}}); err != nil {
		t.Fatal(err)
	}
	sample := &storage.ProbeLivenessSample{TargetID: first.ID, Success: true}
	if err := svc.Liveness.Append(sample); err != nil {
		t.Fatal(err)
	}
	run := &storage.ProbeIntelligenceRun{TargetID: first.ID, DetectorKey: DetectorKeyCandy, ModelName: "m", Status: storage.IntelligenceStatusAbnormal}
	if err := svc.Runs.Append(run); err != nil {
		t.Fatal(err)
	}
	retry := &storage.ProbeIntelligenceRun{TargetID: first.ID, ModelName: "m", Status: storage.IntelligenceStatusNormal}
	if err := svc.Runs.AppendRetest(run.RunUUID, retry); err != nil {
		t.Fatal(err)
	}
	c, err := svc.ExtractTargetsToConnection("旧站", []uint{first.ID, second.ID})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := svc.Targets.FindBySlug(first.Slug)
	if err != nil || raw.ID != first.ID || raw.ConnectionID == nil || *raw.ConnectionID != c.ID || raw.APIKeyCipher != "" || !raw.EmbedVisible {
		t.Fatalf("提取后目标异常：%v", err)
	}
	other, err := svc.GetTarget(second.ID)
	if err != nil || other.Protocol != second.Protocol || other.AuthStyle != second.AuthStyle {
		t.Fatalf("提取覆盖了目标协议：%v", err)
	}
	detached, err := svc.DetachTargetConnection(first.ID)
	if err != nil || detached.Slug != first.Slug || !slices.Equal(detached.Tags, first.Tags) || detached.APIKeyCipher != first.APIKeyCipher {
		t.Fatalf("解绑后目标异常：%v", err)
	}
	samples, err := svc.Liveness.ListRecentByTarget(first.ID, 1)
	if err != nil || len(samples) != 1 || samples[0].ID != sample.ID {
		t.Fatalf("测活历史异常：%v", err)
	}
	history, err := svc.ListTargetRuns(first.ID, DetectorKeyCandy, 1)
	if err != nil || len(history) != 1 || history[0].RunUUID != run.RunUUID || len(history[0].Retests) != 1 || history[0].Retests[0].RunUUID != retry.RunUUID {
		t.Fatalf("智力检测或复测历史异常：%v", err)
	}
}
