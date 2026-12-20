package intelligence

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
)

func TestLocalReadLimitDiagnosis(t *testing.T) {
	resp := &llmclient.Response{
		HTTPStatus:   200,
		ErrorClass:   llmclient.ErrorClassLocalLimit,
		ErrorMessage: "本地读取保护上限：SSE 单行或单个事件超过 8 MiB",
	}
	err := errors.New(resp.ErrorMessage)
	summary, detail := formatProbeFailure(resp, err, llmclient.Request{})
	if summary != "探测端读取超限" || detail != resp.ErrorMessage {
		t.Fatalf("unexpected local limit diagnosis: %s / %s", summary, detail)
	}
	failure := promptCacheRoundFailure(resp, err)
	_, reason, _, hint := new(PromptCacheRunDetail).verdict(failure)
	if failure.class != resp.ErrorClass || reason != resp.ErrorClass || hint != summary {
		t.Fatalf("unexpected prompt cache diagnosis: %+v / %s / %s", failure, reason, hint)
	}
}

func TestFormatProbeFailure_TruncatedMaxTokens(t *testing.T) {
	req := llmclient.Request{
		Model:           "deepseek-v4.1-flash",
		MaxTokens:       12288,
		Timeout:         300 * time.Second,
		ReasoningEffort: "max",
	}
	resp := &llmclient.Response{
		Complete:     false,
		FinishReason: "length",
		HTTPStatus:   200,
		LatencyMS:    102200,
		OutputTokens: 12288,
		ErrorClass:   llmclient.ErrorClassTruncated,
		ErrorMessage: "response truncated: length",
	}

	summary, detail := formatProbeFailure(resp, nil, req)
	if summary != "输出达上限被截断" {
		t.Fatalf("summary = %q, want %q", summary, "输出达上限被截断")
	}
	for _, want := range []string{"总输出 12288 / 请求上限 12288 tokens", "102.2s", "max", "降低思考档位"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail = %q, want substring %q", detail, want)
		}
	}

	// 上游返回总输出和其中的思考 token 计数。
	respWithReasoning := &llmclient.Response{
		Complete:        false,
		FinishReason:    "max_tokens",
		HTTPStatus:      200,
		LatencyMS:       411900,
		OutputTokens:    32768,
		ReasoningTokens: 28894,
		ErrorClass:      llmclient.ErrorClassTruncated,
		ErrorMessage:    "response truncated: max_tokens",
	}
	summary2, detail2 := formatProbeFailure(respWithReasoning, nil, llmclient.Request{MaxTokens: 65536})
	if summary2 != "输出达上限被截断" {
		t.Fatalf("summary with reasoning = %q", summary2)
	}
	for _, want := range []string{"总输出 32768 / 请求上限 65536 tokens", "思考 28894 tokens", "非思考 3874 tokens", "411.9s"} {
		if !strings.Contains(detail2, want) {
			t.Fatalf("detail = %q, want substring %q", detail2, want)
		}
	}
}

func TestFormatProbeFailure_Timeout(t *testing.T) {
	req := llmclient.Request{
		Timeout:         120 * time.Second,
		ReasoningEffort: "high",
	}
	resp := &llmclient.Response{
		LatencyMS:    120100,
		FirstTokenMS: 3200,
		OutputTokens: 5400,
		ErrorClass:   llmclient.ErrorClassTimeout,
		ErrorMessage: "context deadline exceeded",
	}
	summary, detail := formatProbeFailure(resp, context.DeadlineExceeded, req)
	if summary != "请求超时" {
		t.Fatalf("summary = %q, want %q", summary, "请求超时")
	}
	for _, want := range []string{"120.1s", "120s", "首字 3.2s", "5400 tokens", "high", "放宽超时"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail = %q, want substring %q", detail, want)
		}
	}

	// 未收到任何首字的超时。
	respNoTTFT := &llmclient.Response{
		LatencyMS:    30020,
		ErrorClass:   llmclient.ErrorClassTimeout,
		ErrorMessage: "context deadline exceeded",
	}
	_, detailNoTTFT := formatProbeFailure(respNoTTFT, context.DeadlineExceeded, llmclient.Request{Timeout: 30 * time.Second})
	if !strings.Contains(detailNoTTFT, "未收到首字") {
		t.Fatalf("detail = %q, want 未收到首字", detailNoTTFT)
	}
}

func TestFormatProbeFailure_Canceled(t *testing.T) {
	resp := &llmclient.Response{
		LatencyMS:    125000,
		ErrorClass:   llmclient.ErrorClassNetwork,
		ErrorMessage: "context canceled",
	}
	summary, detail := formatProbeFailure(resp, context.Canceled, llmclient.Request{Timeout: 300 * time.Second})
	if summary != "请求被中途取消" {
		t.Fatalf("summary = %q, want %q", summary, "请求被中途取消")
	}
	for _, want := range []string{"125.0s", "中断"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail = %q, want substring %q", detail, want)
		}
	}
}

func TestFormatProbeFailure_StreamInterrupted(t *testing.T) {
	resp := &llmclient.Response{
		Complete:     false,
		HTTPStatus:   200,
		LatencyMS:    18300,
		OutputTokens: 681,
		ErrorClass:   llmclient.ErrorClassTruncated,
		ErrorMessage: "upstream stream closed before any chunk carried finish_reason",
	}
	summary, detail := formatProbeFailure(resp, nil, llmclient.Request{MaxTokens: 12288, Timeout: 300 * time.Second})
	if summary != "上游流中途断开" {
		t.Fatalf("summary = %q, want %q", summary, "上游流中途断开")
	}
	for _, want := range []string{"18.3s", "681 tokens", "upstream stream closed before any chunk carried finish_reason"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail = %q, want substring %q", detail, want)
		}
	}
}

func TestFormatProbeFailure_HTTPStatuses(t *testing.T) {
	cases := []struct {
		name        string
		resp        *llmclient.Response
		execErr     error
		wantSummary string
		wantDetail  []string
	}{
		{
			name: "rate_limit_429",
			resp: &llmclient.Response{
				HTTPStatus:    429,
				LatencyMS:     420,
				ErrorClass:    llmclient.ErrorClassRateLimit,
				ErrorMessage:  "rate limit exceeded",
				RetryAfterSec: 45,
			},
			execErr:     errors.New("HTTP 429: rate limit exceeded"),
			wantSummary: "上游触发限流 (HTTP 429)",
			wantDetail:  []string{"45s", "rate limit exceeded"},
		},
		{
			name: "auth_401",
			resp: &llmclient.Response{
				HTTPStatus:   401,
				LatencyMS:    210,
				ErrorClass:   llmclient.ErrorClassAuth,
				ErrorMessage: "invalid api key",
			},
			execErr:     errors.New("HTTP 401: invalid api key"),
			wantSummary: "鉴权失败 (HTTP 401)",
			wantDetail:  []string{"API Key", "invalid api key"},
		},
		{
			name: "not_found_404",
			resp: &llmclient.Response{
				HTTPStatus:   404,
				ErrorClass:   llmclient.ErrorClassConfig,
				ErrorMessage: "model not found",
			},
			execErr:     errors.New("HTTP 404: model not found"),
			wantSummary: "上游模型或接口不存在 (HTTP 404)",
			wantDetail:  []string{"model not found"},
		},
		{
			name: "bad_request_400_mentioning_max_tokens_must_not_be_truncated",
			resp: &llmclient.Response{
				HTTPStatus:   400,
				ErrorClass:   llmclient.ErrorClassConfig,
				ErrorMessage: "unsupported parameter: max_tokens is not allowed",
			},
			execErr:     errors.New("HTTP 400: unsupported parameter: max_tokens is not allowed"),
			wantSummary: "请求参数被上游拒绝 (HTTP 400)",
			wantDetail:  []string{"max_tokens is not allowed"},
		},
		{
			name: "overload_503",
			resp: &llmclient.Response{
				HTTPStatus:    503,
				LatencyMS:     1500,
				ErrorClass:    llmclient.ErrorClassUpstream,
				ErrorMessage:  "overloaded_error",
				RetryAfterSec: 15,
			},
			execErr:     errors.New("HTTP 503: overloaded_error"),
			wantSummary: "上游暂时过载 (HTTP 503)",
			wantDetail:  []string{"1.5s", "15s", "overloaded_error"},
		},
		{
			name: "cf_timeout_524",
			resp: &llmclient.Response{
				HTTPStatus:   524,
				LatencyMS:    100200,
				ErrorClass:   llmclient.ErrorClassUpstream,
				ErrorMessage: "A timeout occurred",
			},
			execErr:     errors.New("HTTP 524: A timeout occurred"),
			wantSummary: "上游响应超时 (HTTP 524)",
			wantDetail:  []string{"100.2s", "A timeout occurred"},
		},
		{
			name: "bad_gateway_502",
			resp: &llmclient.Response{
				HTTPStatus:   502,
				ErrorClass:   llmclient.ErrorClassUpstream,
				ErrorMessage: "bad gateway",
			},
			execErr:     errors.New("HTTP 502: bad gateway"),
			wantSummary: "上游网关错误 (HTTP 502)",
			wantDetail:  []string{"bad gateway"},
		},
		{
			name: "internal_500",
			resp: &llmclient.Response{
				HTTPStatus:   500,
				ErrorClass:   llmclient.ErrorClassUpstream,
				ErrorMessage: "internal error",
			},
			execErr:     errors.New("HTTP 500: internal error"),
			wantSummary: "上游服务异常 (HTTP 500)",
			wantDetail:  []string{"internal error"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			summary, detail := formatProbeFailure(tc.resp, tc.execErr, llmclient.Request{})
			if summary != tc.wantSummary {
				t.Fatalf("summary = %q, want %q", summary, tc.wantSummary)
			}
			for _, sub := range tc.wantDetail {
				if !strings.Contains(detail, sub) {
					t.Fatalf("detail = %q, want substring %q", detail, sub)
				}
			}
		})
	}
}

func TestFormatProbeFailure_NetworkAndConfig(t *testing.T) {
	netResp := &llmclient.Response{
		LatencyMS:    800,
		ErrorClass:   llmclient.ErrorClassNetwork,
		ErrorMessage: "dial tcp 1.2.3.4:443: connect: connection refused",
	}
	summary, detail := formatProbeFailure(netResp, errors.New("dial tcp 1.2.3.4:443: connect: connection refused"), llmclient.Request{})
	if summary != "网络连接异常" {
		t.Fatalf("network summary = %q", summary)
	}
	if !strings.Contains(detail, "connection refused") {
		t.Fatalf("network detail = %q", detail)
	}

	cfgResp := &llmclient.Response{
		ErrorClass:   llmclient.ErrorClassConfig,
		ErrorMessage: "base_url is required",
	}
	summaryCfg, detailCfg := formatProbeFailure(cfgResp, errors.New("base_url is required"), llmclient.Request{})
	if summaryCfg != "探测配置异常" {
		t.Fatalf("config summary = %q", summaryCfg)
	}
	if !strings.Contains(detailCfg, "base_url is required") {
		t.Fatalf("config detail = %q", detailCfg)
	}
}

func TestFormatLivenessFailure_EmptyContentOnlyReasoning(t *testing.T) {
	resp := &llmclient.Response{
		Complete:        true,
		Content:         "   ",
		Reasoning:       "thinking about sunrise...",
		HTTPStatus:      200,
		LatencyMS:       4500,
		OutputTokens:    1024,
		ReasoningTokens: 1024,
		ErrorClass:      llmclient.ErrorClassOK,
	}
	msg := formatLivenessFailure(resp, nil, llmclient.Request{MaxTokens: 1024})
	for _, want := range []string{"空正文", "思考链", "1024"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("liveness empty reasoning msg = %q, want %q", msg, want)
		}
	}
}
