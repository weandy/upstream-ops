package intelligence

import (
	"context"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	// DefaultLivenessPrompt 轻量级主动测活提示词：控制输出在 ~20 个词，用于可用率与延迟采样。
	DefaultLivenessPrompt = "Write one short sentence of 16 to 24 words describing a calm sunrise over the ocean. Output plain text only."
	// DefaultLivenessIntervalSec 主动测活默认周期：1 分钟（60 秒），与近 60 分钟逐分钟热力条 1:1 对齐。
	DefaultLivenessIntervalSec = 60
	DefaultSpeedIntervalSec    = 900
	DefaultSpeedPrompt         = "Write one continuous paragraph of 250 to 270 English words describing a calm sunrise over the ocean. Describe how the light, waves, clouds, and shoreline change from dawn to morning. Use simple declarative sentences in the present tense. Return only the paragraph in plain text, without a title, headings, markdown, or lists."
	// DefaultLivenessTimeoutSec 主动测活默认超时：30 秒。
	DefaultLivenessTimeoutSec = 30
)

// RunLivenessProbe 执行一次主动流式测活，返回可直接落库的采样记录与上游建议退避秒数（如 429 Retry-After）。
func RunLivenessProbe(ctx context.Context, client LLMClient, req llmclient.Request, targetID uint) *storage.ProbeLivenessSample {
	sample, _, _ := runLivenessProbeDetailed(ctx, client, req, targetID, true)
	return sample
}

func runLivenessProbeDetailed(ctx context.Context, client LLMClient, req llmclient.Request, targetID uint, manual bool) (*storage.ProbeLivenessSample, int, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		req.Prompt = DefaultLivenessPrompt
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = defaultLivenessMaxTokens
	}
	if req.Timeout <= 0 {
		req.Timeout = DefaultLivenessTimeoutSec * time.Second
	}

	now := time.Now().UTC()
	resp, err := client.Complete(ctx, req)
	if budgetStopped(err) {
		return nil, 0, err
	}
	retryAfter := 0
	sample := &storage.ProbeLivenessSample{
		TargetID:       targetID,
		ProbeKind:      storage.ProbeKindLiveness,
		MetricsVersion: 2,
		ModelName:      req.Model,
		ObservedAt:     now,
	}
	sample.Trigger = "auto"
	if manual {
		sample.Trigger = "manual"
	}
	if resp != nil {
		sample.HeadersMS = resp.HeadersMS
		sample.FirstVisibleTextMS = resp.FirstVisibleTextMS
		sample.ServiceTier = resp.ServiceTier
		sample.RequestIDShape = resp.RequestIDShape
		sample.UsageEstimated = resp.UsageEstimated
		sample.HTTPStatus = resp.HTTPStatus
		sample.ErrorClass = resp.ErrorClass
		sample.ErrorMessage = resp.ErrorMessage
		sample.FirstTokenMS = resp.FirstTokenMS
		sample.LatencyMS = resp.LatencyMS
		sample.GenerationMS = resp.GenerationMS
		sample.OutputTokens = resp.OutputTokens
		sample.TPS = resp.TPS
		sample.VisibleSpanUS = resp.VisibleSpanUS
		sample.Peak200Ratio = resp.Peak200Ratio
		sample.DeliveryGroupCount = resp.DeliveryGroupCount
		sample.SteadySpanUS = resp.SteadySpanUS
		sample.VisibleChunkCount = resp.VisibleChunkCount
		sample.ReasoningTokens = resp.ReasoningTokens
		sample.VisibleTokens = resp.VisibleTokens
		sample.Sub5msBurstRatio = resp.Sub5msBurstRatio
		sample.ITLP50MS = resp.ITLP50MS
		sample.MaxGapUS = resp.MaxGapUS
		sample.StreamVerdict = resp.StreamVerdict
		sample.TPSQuality = resp.TPSQuality
		sample.TPSInvalidReason = resp.TPSInvalidReason
		retryAfter = resp.RetryAfterSec
	}
	if err != nil {
		sample.Success = false
		if sample.ErrorClass == "" || sample.ErrorClass == llmclient.ErrorClassOK {
			sample.ErrorClass = llmclient.ErrorClassNetwork
		}
		sample.ErrorMessage = formatLivenessFailure(resp, err, req)
		return sample, retryAfter, nil
	}
	if resp == nil || !resp.Complete || strings.TrimSpace(resp.Content) == "" {
		sample.Success = false
		if sample.ErrorClass == "" || sample.ErrorClass == llmclient.ErrorClassOK {
			sample.ErrorClass = llmclient.ErrorClassTruncated
		}
		sample.ErrorMessage = formatLivenessFailure(resp, nil, req)
		return sample, retryAfter, nil
	}

	sample.Success = true
	sample.ErrorClass = llmclient.ErrorClassOK
	sample.ErrorMessage = ""
	return sample, 0, nil
}
