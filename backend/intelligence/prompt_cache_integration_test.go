package intelligence

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/notify"
	"github.com/bejix/upstream-ops/backend/storage"
)

func TestPromptCacheRunnerUsesSameTargetBaselineAndIndependentProbe(t *testing.T) {
	cipher, err := crypto.NewCipher("cache-probe-fixture-key-for-tests")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	coldPrefixes := map[string]bool{}
	calls := 0
	var noHit bool
	client := promptCacheTestClient{complete: func(_ context.Context, req llmclient.Request) (*llmclient.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if req.ReasoningEffort != "" {
			t.Error("unexpected reasoning effort")
		}
		if req.MaxTokens != 48 || req.PromptCacheKey != "" || len(req.ExtraHeaders) != 0 {
			t.Error("legacy output limit or stored bare session mode lost")
		}
		if len(req.Turns) == 1 {
			prefix := req.Turns[0].Blocks[0].Text
			if coldPrefixes[prefix] {
				t.Error("reused a cold prefix across runs")
			}
			coldPrefixes[prefix] = true
			return cacheReply("OK_0", 1800, 0, 0), nil
		}
		tail := req.Turns[2].Blocks[0].Text
		for _, echo := range []string{"OK_1", "OK_2", "OK_3"} {
			if strings.HasSuffix(tail, echo) {
				read := 0
				if !noHit && echo == "OK_1" {
					read = 1600
				}
				return cacheReply(echo, 1820, read, 0), nil
			}
		}
		return nil, fmt.Errorf("unexpected test round")
	}}
	svc := NewService(openIntelTestDB(t), cipher, nil, client, nil)
	det, ok := svc.Registry.Get(DetectorKeyPromptCache)
	if !ok {
		t.Fatal("prompt_cache was not registered")
	}
	meta := det.Meta()
	if meta.DefaultTimeoutSec != 120 || meta.DefaultIntervalSec != 3600 || meta.DefaultAlertThresh != 3 ||
		meta.SupportsEmbed || meta.SupportsReasoning || !meta.DisableSharedReuse || meta.DefaultAlertEnabled == nil ||
		*meta.DefaultAlertEnabled || meta.TimeoutRange.Min != 30 || meta.TimeoutRange.Max != 300 {
		t.Fatalf("wrong metadata: %+v", meta)
	}
	hasBudget := false
	for _, field := range meta.ParamsSchema {
		if field.Key == "max_tokens" {
			hasBudget = field.Type == "number" && field.Default == 512 && field.Min != nil && *field.Min == 16 && field.Max != nil && *field.Max == 1024
		}
		if field.Key == "expect_cache" {
			t.Fatalf("legacy field exposed in metadata: %+v", field)
		}
	}
	if !hasBudget {
		t.Fatal("missing prompt cache output limit")
	}
	const savedParams = `{"warm_rounds":3,"round_interval_ms":500,"control_round":"off","session_mode":"bare","max_tokens":48,"expect_cache":false}`

	newTarget := func(name string) uint {
		t.Helper()
		target := createLimitTestTarget(t, svc, name)
		cfgs, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{{
			DetectorKey: DetectorKeyPromptCache, ModelName: "fixture-model", Enabled: true,
			ReasoningEffort: "high", EmbedVisible: true, AlertThreshold: 2, ParamsJSON: savedParams,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if len(cfgs) != 1 || cfgs[0].AlertEnabled || cfgs[0].EmbedVisible || cfgs[0].ReasoningEffort != "omit" ||
			cfgs[0].IntervalSeconds != 3600 || cfgs[0].TimeoutSeconds != 120 || cfgs[0].AlertThreshold != 3 || cfgs[0].ParamsJSON != savedParams {
			t.Fatalf("wrong configuration: %+v", cfgs)
		}
		return target.ID
	}

	ctx := context.Background()
	a, b, c := newTarget("cache-a"), newTarget("cache-b"), newTarget("cache-c")
	errs := make(chan error, 2)
	for _, id := range []uint{a, b} {
		go func() {
			res, err := svc.ExecuteDetector(ctx, id, DetectorKeyPromptCache, RunOptions{})
			if err == nil && res.Status != storage.IntelligenceStatusSuspected {
				err = fmt.Errorf("target %d got %s", id, res.Status)
			}
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	res, err := svc.ExecuteDetector(ctx, c, DetectorKeyPromptCache, RunOptions{})
	if err != nil || res.Status != storage.IntelligenceStatusSuspected {
		t.Fatalf("third target result=%+v err=%v", res, err)
	}
	third := decodePromptCacheDetail(t, res)
	if third.PriorCacheHitSeen || third.PriorCacheFieldSeen || third.ReasonCode != "degraded_sticky" || third.Metrics.WarmRoundsHit != 1 {
		t.Fatalf("wrong partial-hit run or history leaked across targets: %+v", third)
	}
	if calls != 12 || len(coldPrefixes) != 3 {
		t.Fatalf("unexpected probe sharing: calls=%d cold=%d", calls, len(coldPrefixes))
	}

	noHit = true
	var hookTrigger string
	svc.SetResultHook(func(_ context.Context, _ *storage.ProbeTarget, _ *storage.ProbeDetectorConfig, res *DetectorRunResult) {
		hookTrigger = decodePromptCacheDetail(t, res).Trigger
	})
	res, err = svc.ExecuteDetector(ctx, a, DetectorKeyPromptCache, RunOptions{Manual: true})
	if err != nil {
		t.Fatal(err)
	}
	detail := decodePromptCacheDetail(t, res)
	if res.Status != storage.IntelligenceStatusSuspected || detail.ReasonCode != "zero_hit" ||
		!detail.PriorCacheHitSeen || !detail.PriorCacheFieldSeen || hookTrigger != "manual" || !strings.Contains(detail.RootCauseHint, "此前检测到") {
		t.Fatalf("same-target partial-hit history or trigger lost: %+v", detail)
	}
	records, err := svc.Runs.ListByTargetAndDetector(a, DetectorKeyPromptCache, 2)
	if err != nil || len(records) != 2 || records[0].SharedCacheKey != "" || records[1].SharedCacheKey != "" ||
		records[0].ReusedFromRunID != nil || records[1].ReusedFromRunID != nil {
		t.Fatalf("unexpected history: %+v, %v", records, err)
	}

	if _, err := svc.SaveTargetDetectors(a, []DetectorConfigInput{{DetectorKey: DetectorKeyPromptCache, ParamsJSON: `{"max_tokens":0}`}}); err != nil {
		t.Fatalf("disabled config rejected the zero/default output limit: %v", err)
	}
	if _, err := svc.SaveTargetDetectors(a, []DetectorConfigInput{{DetectorKey: DetectorKeyPromptCache, ParamsJSON: `{"max_tokens":1025}`}}); err == nil {
		t.Fatal("disabled config accepted an out-of-range output limit")
	}
}

func TestPromptCacheRunnerUsesEffectiveDefaultUserAgent(t *testing.T) {
	cipher, err := crypto.NewCipher("cache-probe-fixture-key-for-tests")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(openIntelTestDB(t), cipher, nil, llmclient.New(), nil)
	for _, tc := range []struct {
		name, globalUA, targetUA, headers, wantUA string
		wantDefault                               bool
	}{
		{name: "global fallback", wantUA: config.DefaultUpstreamUserAgent, wantDefault: true},
		{name: "inherited configured UA", globalUA: llmclient.DefaultUserAgent, wantUA: llmclient.DefaultUserAgent, wantDefault: true},
		{name: "target UA equal to global default", targetUA: config.DefaultUpstreamUserAgent, wantUA: config.DefaultUpstreamUserAgent},
		{name: "explicit header override", headers: `{" UsEr-AgEnT ":"override-client/1.0"}`, wantUA: "override-client/1.0"},
		{name: "explicit empty header override", headers: `{"User-Agent":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc.UpdateUpstreamConfig(config.UpstreamConfig{UserAgent: tc.globalUA})
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/status" {
					http.NotFound(w, r)
					return
				}
				if got := r.UserAgent(); got != tc.wantUA {
					t.Errorf("wire User-Agent %q, want %q", got, tc.wantUA)
				}
				echo := fmt.Sprintf("OK_%d", calls.Add(1)-1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"status":"completed","output_text":%q,"usage":{"input_tokens":4853,"output_tokens":4,"input_tokens_details":{"cached_tokens":0}}}`, echo)
			}))
			defer srv.Close()
			target, err := svc.CreateTarget(TargetInput{
				Name: tc.name, SourceKind: storage.ProbeSourceDirect, Protocol: storage.ProbeProtocolOpenAIResponses,
				BaseURL: srv.URL, APIKey: "test-key", Enabled: true, UserAgent: tc.targetUA, ExtraHeadersJSON: tc.headers,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{{
				DetectorKey: DetectorKeyPromptCache, ModelName: "gpt-6.2-sol", Enabled: true, ParamsJSON: promptCacheFastParams,
			}}); err != nil {
				t.Fatal(err)
			}
			res, err := svc.ExecuteDetector(context.Background(), target.ID, DetectorKeyPromptCache, RunOptions{})
			if err != nil || res.Status != storage.IntelligenceStatusSuspected || calls.Load() != 2 {
				t.Fatalf("unexpected run: %+v, %v", res, err)
			}
			detail := decodePromptCacheDetail(t, res)
			if detail.ReasonCode != "zero_hit" || detail.DefaultUserAgentUsed != tc.wantDefault ||
				strings.Contains(detail.RootCauseHint, "User-Agent") != tc.wantDefault {
				t.Fatalf("unexpected User-Agent diagnostic: %+v", detail)
			}
			if tc.wantDefault && !strings.Contains(detail.RootCauseHint, "（"+tc.wantUA+"）") {
				t.Fatalf("hint does not name the wire User-Agent: %q", detail.RootCauseHint)
			}
		})
	}
}

func TestPromptCacheAlertsIgnoreManualAndPreserveNeutralCooldown(t *testing.T) {
	runs := storage.NewProbeIntelligenceRuns(openIntelTestDB(t))
	dispatcher := &captureAlertDispatcher{policy: notify.Policy{IntelligenceAlertCooldown: time.Hour}}
	a := NewAlerter(nil, runs, dispatcher, nil)
	target := &storage.ProbeTarget{ID: 1, Name: "cache-target"}
	cfg := &storage.ProbeDetectorConfig{DetectorKey: DetectorKeyPromptCache, AlertEnabled: true, AlertThreshold: 2}
	at := time.Now().UTC()

	record := func(status, trigger string) {
		t.Helper()
		at = at.Add(time.Second)
		detailJSON := fmt.Sprintf(`{"trigger":%q}`, trigger)
		if err := runs.Append(&storage.ProbeIntelligenceRun{
			TargetID: target.ID, DetectorKey: cfg.DetectorKey, Status: status, DetailJSON: detailJSON, ObservedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
		a.HandleResult(context.Background(), target, cfg, &DetectorRunResult{Status: status, DetailJSON: detailJSON})
	}
	normal, suspected, failure := storage.IntelligenceStatusNormal, storage.IntelligenceStatusSuspected, storage.IntelligenceStatusError
	record(storage.IntelligenceStatusAbnormal, "scheduled")
	if got := dispatcher.list(); len(got) != 0 {
		t.Fatalf("alerted before three scheduled anomalies: %+v", got)
	}
	record(suspected, "scheduled")
	for range 20 {
		record(suspected, "manual")
		record(normal, "manual")
	}
	if got := dispatcher.list(); len(got) != 0 {
		t.Fatalf("manual samples notified: %+v", got)
	}
	record(suspected, "scheduled")
	if got := dispatcher.list(); len(got) != 1 || !strings.HasPrefix(got[0].Subject, "【提示词缓存异常】") {
		t.Fatalf("missing cache-specific alert through manual samples: %+v", got)
	}
	key := cooldownKey(target.ID, cfg.DetectorKey, storage.EventIntelligenceSuspected)
	for _, status := range []string{storage.IntelligenceStatusUnobservable, storage.IntelligenceStatusUnsupported} {
		record(status, "scheduled")
		if a.cooldown[key].IsZero() {
			t.Fatalf("%s reset cooldown", status)
		}
		if a.hasConsecutiveIntelligenceStatus(target.ID, cfg.DetectorKey, suspected, 2) {
			t.Fatalf("%s did not break the suspected streak", status)
		}
	}
	record(normal, "manual")
	record(suspected, "scheduled")
	record(suspected, "scheduled")
	record(suspected, "scheduled")
	if got := dispatcher.list(); len(got) != 1 {
		t.Fatalf("cooldown was reset too early: %+v", got)
	}
	record(normal, "scheduled")
	if !a.cooldown[key].IsZero() {
		t.Fatal("scheduled normal result did not reset cooldown")
	}
	record(failure, "scheduled")
	record(normal, "manual")
	record(failure, "scheduled")
	record(failure, "scheduled")
	if got := dispatcher.list(); len(got) != 2 || !strings.HasPrefix(got[1].Subject, "【提示词缓存探测连续报错】") {
		t.Fatalf("missing cache-specific error alert: %+v", got)
	}
}

func TestPromptCacheNeutralScheduleAndRetryAfterFloor(t *testing.T) {
	now := time.Now().UTC()
	cfg := &storage.ProbeDetectorConfig{IntervalSeconds: 60, AlertThreshold: 3, ConsecutiveErrors: 2}
	policy := BackoffPolicy{Enabled: true, RateLimitMax: 200 * time.Second}
	lowJitter := func() float64 { return 0.9 }
	for _, status := range []string{storage.IntelligenceStatusUnobservable, storage.IntelligenceStatusUnsupported} {
		d := ComputeNextSchedule(policy, cfg, &DetectorRunResult{Status: status, RetryAfterSec: 300}, nil, now, lowJitter)
		if d.BackoffUntil != nil || d.ConsecutiveErrors != 0 || d.LastErrorClass != "" || d.NextRunAt.Sub(now) != time.Minute {
			t.Fatalf("neutral result triggered backoff: %+v", d)
		}
	}
	cfg.ConsecutiveErrors = 0
	for _, tc := range []struct{ retry, seconds int }{{121, 121}, {300, 200}} {
		d := ComputeNextSchedule(policy, cfg, &DetectorRunResult{
			Status: storage.IntelligenceStatusError, ErrorClass: llmclient.ErrorClassRateLimit, RetryAfterSec: tc.retry,
		}, nil, now, lowJitter)
		if d.NextRunAt.Sub(now) != time.Duration(tc.seconds)*time.Second {
			t.Fatalf("Retry-After %ds got %s", tc.retry, d.NextRunAt.Sub(now))
		}
	}
}
