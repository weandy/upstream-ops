package intelligence

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/gateway"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

type testPrice gateway.ModelPricing

func (price testPrice) Resolve(string) gateway.ModelPricing { return gateway.ModelPricing(price) }

func TestProbeCostBuckets(t *testing.T) {
	price := gateway.ModelPricing{InputPricePerToken: 2e-6, OutputPricePerToken: 4e-6, CacheReadPricePerToken: 1e-6, CacheCreationPricePerToken: 3e-6}
	for _, proto := range []string{storage.ProbeProtocolOpenAIChat, storage.ProbeProtocolOpenAIResponses, storage.ProbeProtocolAnthropic} {
		usage := gateway.UsageTokens{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 20, CacheCreationTokens: 5, ReasoningTokens: 4}
		if proto == storage.ProbeProtocolAnthropic {
			usage.InputTokens = 75
		}
		entry := storage.ProbeCostEntry{Protocol: proto, PriceMultiplier: 2, RechargeRate: 7}
		priceEntry(&entry, price, usage)
		if entry.ReferenceMicroUSD != 225 || entry.ChargedMicroUSD != 450 || entry.CashCNYMicro != 3150 {
			t.Fatalf("费用拆桶错误 %s %+v", proto, entry)
		}
	}
	if effectiveRate(0) != 1 || effectiveRate(-1) != 1 {
		t.Fatal("无效倍率应回退为一")
	}
}

func meteredService(t *testing.T) (*Service, *storage.ProbeTarget, *atomic.Int32) {
	t.Helper()
	calls := new(atomic.Int32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"21"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	t.Cleanup(upstream.Close)
	cipher, _ := crypto.NewCipher("runner-test-secret-32-bytes!!!!!!")
	svc := NewService(openIntelTestDB(t), cipher, nil, llmclient.New(), nil)
	svc.SetPricingCatalog(testPrice{InputPricePerToken: 1e-6, OutputPricePerToken: 2e-6})
	target, err := svc.CreateTarget(TargetInput{Name: "测试目标", BaseURL: upstream.URL, APIKey: "test-only", SourceKind: storage.ProbeSourceDirect, Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true, PriceMultiplier: 2, RechargeRate: 7, RechargeRateMode: storage.RechargeRateManual})
	if err != nil {
		t.Fatal(err)
	}
	return svc, target, calls
}

func TestProbeCostRequestsAndReuse(t *testing.T) {
	svc, target, calls := meteredService(t)
	ctx := context.Background()
	opts := RunOptions{ModelOverride: "test-model"}
	second, err := svc.CreateTarget(TargetInput{Name: "同源目标", BaseURL: target.BaseURL, APIKey: "test-only", SourceKind: storage.ProbeSourceDirect, Protocol: target.Protocol, Enabled: true, RechargeRateMode: storage.RechargeRateManual, RechargeRate: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{target.ID, second.ID} {
		if _, err := svc.ExecuteDetector(ctx, id, DetectorKeyCandy, opts); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("共享缓存重复调用 %d", calls.Load())
	}
	preview, err := svc.Estimate(target.ID, DetectorKeyCandy, opts)
	if err != nil || !preview.History || preview.ChargedUSD != 0.00004 || preview.CashCNY != 0.00028 {
		t.Fatalf("历史预览错误 %+v %v", preview, err)
	}
	opts.ParamsOverride = `{"round_interval_ms":0,"concurrency":3}`
	if _, err := svc.ExecuteDetector(ctx, target.ID, DetectorKeyLMFPD, opts); err != nil {
		t.Fatal(err)
	}
	sample, err := svc.RunLivenessNow(ctx, target.ID, "test-model")
	if err != nil || sample.TPS != 0 || sample.TPSInvalidReason == "" {
		t.Fatalf("测活质量闸门异常 %+v %v", sample, err)
	}
	var entries []storage.ProbeCostEntry
	if err := svc.db.Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 || calls.Load() != 5 {
		t.Fatalf("应记录五次请求，账本 %d，上游 %d", len(entries), calls.Load())
	}
	attempts := map[int]bool{}
	for _, e := range entries {
		if e.DetectorKey == DetectorKeyLMFPD {
			attempts[e.AttemptIndex] = true
		}
		if e.TargetID != target.ID || e.State != storage.CostSettled || e.ChargedMicroUSD != 40 {
			t.Fatalf("账目错误 %+v", e)
		}
	}
	if len(attempts) != 3 {
		t.Fatalf("指纹请求序号错误 %v", attempts)
	}
	svc.SetPricingCatalog(testPrice{})
	if _, err := svc.RunLivenessNow(ctx, target.ID, "unknown"); err != nil {
		t.Fatal(err)
	}
	summary, err := svc.CostSummary(7)
	if err != nil || summary.Today.Calls != 6 || summary.Period.ChargedUSD != 0.0002 || len(summary.Targets) != 1 || len(summary.UnpricedModels) != 1 || summary.UnpricedModels[0] != "unknown" {
		t.Fatalf("汇总错误 %+v %v", summary, err)
	}
	if summary.Last24h != summary.Period || summary.Total != summary.Period || len(summary.TargetTotals) != 1 ||
		summary.TargetTotals[0] != (TargetCostTotals{TargetID: target.ID, Last24h: summary.Last24h, Total: summary.Total}) {
		t.Fatalf("全站与目标汇总不一致：%+v", summary)
	}
}

func TestCostSummaryIndependentWindows(t *testing.T) {
	svc, target, _ := meteredService(t)
	now := time.Now().UTC()
	entries := []storage.ProbeCostEntry{
		{RequestUUID: "recent", TargetID: target.ID, ObservedAt: now.Add(-time.Hour), State: storage.CostSettled, ChargedMicroUSD: 25},
		{RequestUUID: "historical", TargetID: target.ID, ObservedAt: now.Add(-30 * 24 * time.Hour), State: storage.CostSettled, ChargedMicroUSD: 50},
		{RequestUUID: "another", TargetID: target.ID + 1, ObservedAt: now.Add(-time.Hour), State: storage.CostSettled, ChargedMicroUSD: 15},
		{RequestUUID: "released", TargetID: target.ID + 1, ObservedAt: now.Add(-time.Hour), State: storage.CostReleased},
	}
	if err := svc.db.Create(&entries).Error; err != nil {
		t.Fatal(err)
	}
	summary, err := svc.CostSummary(7)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Period.Calls != 3 || len(summary.Targets) != 2 || summary.Last24h.Calls != 2 || summary.Total.Calls != 3 ||
		summary.Last24h.ChargedUSD != 0.00004 || summary.Total.ChargedUSD != 0.00009 {
		t.Fatalf("周期、滚动及累计费用口径错误：%+v", summary)
	}
	if len(summary.TargetTotals) != 2 || summary.TargetTotals[0].Total.ChargedUSD != 0.000075 || summary.TargetTotals[1].Last24h.ChargedUSD != 0.000015 {
		t.Fatalf("分目标费用错误：%+v", summary.TargetTotals)
	}
}

func TestProbeCostScopedSessionRetries(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"param":"stream_options","message":"参数不支持"}}`)
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"content":"OK_0"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2000,"completion_tokens":5}}`)
		case 3:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"content":"OK_1"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2010,"completion_tokens":5}}`)
		}
	}))
	defer upstream.Close()
	cipher, _ := crypto.NewCipher("runner-test-secret-32-bytes!!!!!!")
	svc := NewService(openIntelTestDB(t), cipher, nil, llmclient.New(), nil)
	svc.SetPricingCatalog(testPrice{InputPricePerToken: 1e-6})
	target, err := svc.CreateTarget(TargetInput{Name: "缓存重试", BaseURL: upstream.URL, APIKey: "test-only", SourceKind: storage.ProbeSourceDirect, Protocol: storage.ProbeProtocolOpenAIChat, Enabled: true, RechargeRate: 1, RechargeRateMode: storage.RechargeRateManual})
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{Manual: true, ModelOverride: "test", ParamsOverride: `{"warm_rounds":1,"control_round":"off","round_interval_ms":500}`}
	if _, err := svc.ExecuteDetector(context.Background(), target.ID, DetectorKeyPromptCache, opts); err != nil {
		t.Fatal(err)
	}
	var entries []storage.ProbeCostEntry
	if err := svc.db.Order("id").Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || calls.Load() != 4 {
		t.Fatalf("缓存探测请求数错误 %d %d", len(entries), calls.Load())
	}
	for i, state := range []string{storage.CostReleased, storage.CostSettled, storage.CostReleased, storage.CostSettled} {
		if entries[i].State != state || entries[i].AttemptIndex != i+1 || entries[i].RunUUID != entries[0].RunUUID {
			t.Fatalf("缓存探测账目错误 %+v", entries[i])
		}
	}
}
