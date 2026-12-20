package intelligence

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/intelligence/lmfpd"
	"github.com/bejix/upstream-ops/backend/storage"
)

type sequenceStubLLM struct {
	mu      sync.Mutex
	replies []string
	idx     int
}

func (s *sequenceStubLLM) Complete(_ context.Context, _ llmclient.Request) (*llmclient.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := ""
	if s.idx < len(s.replies) {
		text = s.replies[s.idx]
		s.idx++
	}
	return &llmclient.Response{
		Content:      text,
		Complete:     true,
		HTTPStatus:   200,
		FirstTokenMS: 300,
		LatencyMS:    1200,
		OutputTokens: 320,
		ErrorClass:   llmclient.ErrorClassOK,
	}, nil
}

func (s *sequenceStubLLM) ListModels(_ context.Context, _ llmclient.Endpoint) ([]string, error) {
	return nil, nil
}

func TestLMFPDDetectorRunWithConformanceSample(t *testing.T) {
	// 读取官方一致性样本的第一条合法模型样本，验证 LMFPDDetector 全链路判定。
	raw, err := os.ReadFile("lmfpd/testdata/analyze.json")
	if err != nil {
		t.Fatalf("read analyze.json: %v", err)
	}
	var cases []struct {
		Name    string
		Outputs []struct {
			Text          string
			ExpectedCount int `json:"expected_count"`
		}
		Expected lmfpd.Attribution
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var sampleReplies []string
	var expectedModel string
	for _, tc := range cases {
		if tc.Expected.Prediction != "" && len(tc.Outputs) == lmfpd.ChallengeCount {
			for _, o := range tc.Outputs {
				sampleReplies = append(sampleReplies, o.Text)
			}
			expectedModel = tc.Expected.Prediction
			break
		}
	}
	if len(sampleReplies) != lmfpd.ChallengeCount {
		t.Fatal("failed to locate 3-output conformance sample")
	}

	mgr := lmfpd.NewManager("")
	det := NewLMFPDDetector(mgr)
	if det.Key() != DetectorKeyLMFPD {
		t.Fatalf("unexpected key: %s", det.Key())
	}

	// 1. 声称模型与预测第一一致 -> normal, ClaimedRank=1
	resOK, err := det.Run(context.Background(), &sequenceStubLLM{replies: sampleReplies}, DetectorRunRequest{
		TargetID: 1,
		Request:  llmclient.Request{BaseURL: "https://a.test", APIKey: "sk-1", Model: expectedModel},
	})
	if err != nil {
		t.Fatalf("lmfpd run ok failed: %v", err)
	}
	if resOK.Status != storage.IntelligenceStatusNormal || resOK.ClaimedRank != 1 || resOK.TopCandidate == "" {
		t.Fatalf("expected normal rank=1 for claimed=%s, got %+v", expectedModel, resOK)
	}
	if resOK.OutputTokens != 320*lmfpd.ChallengeCount {
		t.Fatalf("expected summed output tokens %d, got %d", 320*lmfpd.ChallengeCount, resOK.OutputTokens)
	}

	// 2. 声称模型与预测第一不一致（另一家族模型） -> suspected
	wrongClaim := "gpt-4o"
	if strings.EqualFold(expectedModel, wrongClaim) {
		wrongClaim = "claude-opus-4.6"
	}
	resMismatch, err := det.Run(context.Background(), &sequenceStubLLM{replies: sampleReplies}, DetectorRunRequest{
		TargetID: 1,
		Request:  llmclient.Request{BaseURL: "https://a.test", APIKey: "sk-1", Model: wrongClaim},
	})
	if err != nil {
		t.Fatalf("lmfpd run mismatch failed: %v", err)
	}
	if resMismatch.Status != storage.IntelligenceStatusSuspected {
		t.Fatalf("expected suspected when claimed=%s differs from top=%s, got %+v", wrongClaim, resMismatch.TopCandidate, resMismatch)
	}
}

func TestLiveLMFPDDetector(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("LIVE_TEST_BASE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("LIVE_TEST_API_KEY"))
	model := strings.TrimSpace(os.Getenv("LIVE_TEST_MODEL"))
	if baseURL == "" || apiKey == "" || model == "" {
		t.Skip("live test env vars not set")
	}

	det := NewLMFPDDetector(lmfpd.NewManager("./data/lmfpd"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := det.Run(ctx, llmclient.New(), DetectorRunRequest{
		TargetID: 1,
		Request: llmclient.Request{
			BaseURL:  baseURL,
			APIKey:   apiKey,
			Protocol: storage.ProbeProtocolOpenAIChat,
			Model:    model,
			Timeout:  90 * time.Second,
		},
	})
	if err != nil {
		t.Fatalf("live lmfpd err: %v", err)
	}
	t.Logf("live lmfpd: status=%s top=%q claimed_rank=%d summary=%q latency=%dms tokens=%d",
		res.Status, res.TopCandidate, res.ClaimedRank, res.Summary, res.LatencyMS, res.OutputTokens)
	if res.Status == storage.IntelligenceStatusError {
		t.Fatalf("live lmfpd errored: %s", res.ErrorMessage)
	}
	if res.TopCandidate == "" {
		t.Fatalf("expected non-empty top candidate, got %+v", res)
	}
}

type probeLLMFunc func(context.Context, llmclient.Request) (*llmclient.Response, error)

func (f probeLLMFunc) Complete(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
	return f(ctx, req)
}

func (f probeLLMFunc) ListModels(context.Context, llmclient.Endpoint) ([]string, error) {
	return nil, nil
}

func TestLMFPDRoundLimitsAndConcurrency(t *testing.T) {
	det := NewLMFPDDetector(nil)
	for _, limit := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("concurrency-%d", limit), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			requests := make(chan llmclient.Request, 3)
			release := make(chan struct{})
			var active, peak atomic.Int32
			stub := probeLLMFunc(func(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
				count := active.Add(1)
				defer active.Add(-1)
				for prev := peak.Load(); count > prev && !peak.CompareAndSwap(prev, count); prev = peak.Load() {
				}
				requests <- req
				select {
				case <-release:
					return &llmclient.Response{Content: "1", Complete: true}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			result := make(chan error, 1)
			go func() {
				_, err := det.Run(ctx, stub, DetectorRunRequest{
					ParamsJSON: fmt.Sprintf(`{"concurrency":%d,"max_tokens":29000}`, limit),
					Request:    llmclient.Request{Timeout: 7 * time.Second},
				})
				result <- err
			}()
			for round := 0; round < lmfpd.ChallengeCount; round++ {
				select {
				case req := <-requests:
					if req.MaxTokens != 29000 || req.Timeout != 7*time.Second {
						t.Fatalf("round limits = (%d, %v)", req.MaxTokens, req.Timeout)
					}
				case <-ctx.Done():
					t.Fatal("round did not reach the transport")
				}
				if round+1 >= limit {
					select {
					case release <- struct{}{}:
					case <-ctx.Done():
						t.Fatal("round did not hold a concurrency slot")
					}
				}
			}
			for range limit - 1 {
				select {
				case release <- struct{}{}:
				case <-ctx.Done():
					t.Fatal("round did not hold a concurrency slot")
				}
			}
			if err := <-result; err != nil || peak.Load() != int32(limit) {
				t.Fatalf("Run: %v, peak concurrency=%d, want %d", err, peak.Load(), limit)
			}
		})
	}
}

func TestLMFPDQueuedRoundsStopAfterParentCancellation(t *testing.T) {
	det := NewLMFPDDetector(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stub := probeLLMFunc(func(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
		if req.MaxTokens != 16384 || req.Timeout != 300*time.Second {
			t.Errorf("direct run defaults = (%d, %v)", req.MaxTokens, req.Timeout)
		}
		cancel()
		return nil, ctx.Err()
	})
	var calls atomic.Int32
	counting := probeLLMFunc(func(ctx context.Context, req llmclient.Request) (*llmclient.Response, error) {
		calls.Add(1)
		return stub(ctx, req)
	})
	if _, err := det.Run(ctx, counting, DetectorRunRequest{ParamsJSON: `{"concurrency":1}`}); err != nil || calls.Load() != 1 {
		t.Fatalf("expected only the active round to reach the transport: calls=%d err=%v", calls.Load(), err)
	}
}

func TestLMFPDDefaultsToSerialWithRoundInterval(t *testing.T) {
	det := NewLMFPDDetector(nil)
	meta := det.Meta()
	var concDefault, intervalDefault any
	for _, f := range meta.ParamsSchema {
		switch f.Key {
		case "concurrency":
			concDefault = f.Default
		case "round_interval_ms":
			intervalDefault = f.Default
		}
	}
	if concDefault != 1 {
		t.Fatalf("expected lmfpd default concurrency=1 in schema, got %v", concDefault)
	}
	if intervalDefault != 1500 {
		t.Fatalf("expected lmfpd default round_interval_ms=1500 in schema, got %v", intervalDefault)
	}

	// 不指定 concurrency 时，默认必须以单路串行执行（峰值=1），且遵守显式 round_interval_ms。
	var active, peak atomic.Int32
	stub := probeLLMFunc(func(ctx context.Context, _ llmclient.Request) (*llmclient.Response, error) {
		cur := active.Add(1)
		defer active.Add(-1)
		for prev := peak.Load(); cur > prev && !peak.CompareAndSwap(prev, cur); prev = peak.Load() {
		}
		time.Sleep(15 * time.Millisecond)
		return &llmclient.Response{Content: "1", Complete: true}, nil
	})
	start := time.Now()
	if _, err := det.Run(context.Background(), stub, DetectorRunRequest{
		ParamsJSON: `{"round_interval_ms":60}`,
	}); err != nil {
		t.Fatalf("lmfpd default serial run failed: %v", err)
	}
	elapsed := time.Since(start)
	if peak.Load() != 1 {
		t.Fatalf("expected default lmfpd peak concurrency=1, got %d", peak.Load())
	}
	// 3 轮之间有 2 次 60ms 间隔，总耗时至少 >= 120ms。
	if elapsed < 120*time.Millisecond {
		t.Fatalf("expected round_interval_ms pacing (>=120ms), got %v", elapsed)
	}
}

func TestLMFPDRoundIntervalStopsOnCancel(t *testing.T) {
	det := NewLMFPDDetector(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	stub := probeLLMFunc(func(ctx context.Context, _ llmclient.Request) (*llmclient.Response, error) {
		if calls.Add(1) == 1 {
			go func() {
				time.Sleep(25 * time.Millisecond)
				cancel()
			}()
		}
		return &llmclient.Response{Content: "1", Complete: true}, nil
	})
	start := time.Now()
	_, err := det.Run(ctx, stub, DetectorRunRequest{
		ParamsJSON: `{"concurrency":1,"round_interval_ms":5000}`,
	})
	if err != nil {
		t.Fatalf("unexpected run error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cancel during round interval to stop remaining rounds, calls=%d", calls.Load())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected prompt exit on cancel during round interval, took %v", elapsed)
	}
}
