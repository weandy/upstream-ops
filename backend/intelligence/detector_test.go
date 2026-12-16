package intelligence

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
)

type mockCustomDetector struct {
	key string
}

func (m mockCustomDetector) Key() string { return m.key }
func (m mockCustomDetector) Meta() DetectorMeta {
	return DetectorMeta{
		Key:                m.key,
		Name:               "Mock Detector",
		Category:           DetectorCategoryIntelligence,
		DefaultIntervalSec: 3600,
		DefaultTimeoutSec:  60,
		DefaultAlertThresh: 3,
	}
}
func (m mockCustomDetector) ValidateParams(_ string) error { return nil }
func (m mockCustomDetector) Run(_ context.Context, _ LLMClient, _ DetectorRunRequest) (*DetectorRunResult, error) {
	return &DetectorRunResult{Status: "normal", Summary: "ok"}, nil
}

func TestRegistryRegisterLookupAndOrderedList(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(mockCustomDetector{key: "zeta"}); err != nil {
		t.Fatalf("register zeta: %v", err)
	}
	if err := reg.Register(mockCustomDetector{key: "alpha"}); err != nil {
		t.Fatalf("register alpha: %v", err)
	}
	// 重复注册同一 Key 必须报错。
	if err := reg.Register(mockCustomDetector{key: "alpha"}); err == nil {
		t.Fatal("expected duplicate detector registration to fail")
	}

	d, ok := reg.Get("alpha")
	if !ok || d.Key() != "alpha" {
		t.Fatalf("expected to lookup alpha, got ok=%v d=%v", ok, d)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatal("expected missing detector lookup to return false")
	}

	metas := reg.ListMeta()
	if len(metas) != 2 {
		t.Fatalf("expected 2 metas, got %d", len(metas))
	}
	// 保留注册顺序，便于前端稳定展示插件列表。
	if metas[0].Key != "zeta" || metas[1].Key != "alpha" {
		t.Fatalf("unexpected meta order: %+v", metas)
	}
}

func TestLivenessDetectorAdapter(t *testing.T) {
	d := NewLivenessDetector()
	if d.Key() != DetectorKeyLiveness {
		t.Fatalf("unexpected key: %s", d.Key())
	}
	meta := d.Meta()
	if meta.Category != DetectorCategoryLiveness || meta.DefaultIntervalSec != DefaultLivenessIntervalSec {
		t.Fatalf("unexpected liveness meta: %+v", meta)
	}
	if err := d.ValidateParams(""); err != nil {
		t.Fatalf("empty params should be valid: %v", err)
	}

	stub := &stubLLMClient{
		resp: &llmclient.Response{
			Content:      "A bright sunrise shines gently over the calm blue ocean.",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 300,
			LatencyMS:    900,
			OutputTokens: 15,
			TPS:          25,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}
	res, err := d.Run(context.Background(), stub, DetectorRunRequest{
		TargetID: 7,
		Request: llmclient.Request{
			BaseURL: "https://api.example.com",
			APIKey:  "sk-test",
			Model:   "gpt-6.2-sol",
		},
	})
	if err != nil {
		t.Fatalf("liveness detector run failed: %v", err)
	}
	if res.LivenessSample == nil || !res.LivenessSample.Success || res.Status != "normal" {
		t.Fatalf("unexpected liveness detector result: %+v", res)
	}
	if got := stub.reqs[0]; got.MaxTokens != 1024 || got.Timeout != 30*time.Second {
		t.Fatalf("unexpected default liveness limits: tokens=%d timeout=%v", got.MaxTokens, got.Timeout)
	}
	_, err = d.Run(context.Background(), stub, DetectorRunRequest{
		ParamsJSON: `{"max_tokens":32768,"prompt":"test"}`,
		Request:    llmclient.Request{Timeout: 180 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := stub.reqs[1]; got.MaxTokens != 32768 || got.Timeout != 180*time.Second || got.Prompt != "test" {
		t.Fatalf("unexpected liveness overrides: tokens=%d timeout=%v prompt=%q", got.MaxTokens, got.Timeout, got.Prompt)
	}
}

func TestBuiltInDetectorBudgetValidation(t *testing.T) {
	detectors := []Detector{NewLivenessDetector(), NewCandyDetector(), NewLMFPDDetector(nil), NewPelicanDetector(), NewCustomPromptDetector()}
	for _, detector := range detectors {
		t.Run(detector.Key(), func(t *testing.T) {
			for _, tc := range []struct {
				value, errorText string
			}{
				{"", ""}, {"null", ""}, {"0", ""}, {"1", ""}, {"1025", ""}, {"32768", ""}, {"65536", ""},
				{"-1", "1–65536"}, {"65537", "1–65536"}, {"1.5", "JSON 整数"}, {"1e2", "JSON 整数"},
				{`"100"`, "JSON 整数"}, {`""`, "JSON 整数"}, {"true", "JSON 整数"},
				{"[]", "JSON 整数"}, {"{}", "JSON 整数"}, {"9999999999999999999999", "JSON 整数"},
			} {
				t.Run(tc.value, func(t *testing.T) {
					fields := []string{}
					if detector.Key() == DetectorKeyCustomPrompt {
						fields = append(fields, `"prompt":"test","match_mode":"contains","expected":"21"`)
					}
					if tc.value != "" {
						fields = append(fields, fmt.Sprintf(`"max_tokens":%s`, tc.value))
					}
					raw := "{" + strings.Join(fields, ",") + "}"
					err := detector.ValidateParams(raw)
					if tc.errorText == "" {
						if err != nil {
							t.Fatalf("ValidateParams(%s): %v", raw, err)
						}
						return
					}
					if err == nil || !strings.Contains(err.Error(), tc.errorText) ||
						!strings.Contains(err.Error(), "max_tokens") || !strings.Contains(err.Error(), detector.Key()) {
						t.Fatalf("ValidateParams(%s) = %v, want %q budget error", raw, err, tc.errorText)
					}
					stub := &stubLLMClient{}
					if _, err := detector.Run(context.Background(), stub, DetectorRunRequest{ParamsJSON: raw}); err == nil || len(stub.reqs) != 0 {
						t.Fatalf("invalid budget reached detector transport: err=%v requests=%d", err, len(stub.reqs))
					}
				})
			}
		})
	}
}
