package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/lmfpd"
	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	defaultLMFPDConcurrency     = 1
	defaultLMFPDRoundIntervalMS = 1500
	minLMFPDRoundIntervalMS     = 500
	maxLMFPDRoundIntervalMS     = 10000
)

type lmfpdParams struct {
	ClaimedModel    string `json:"claimed_model,omitempty"`
	Concurrency     int    `json:"concurrency,omitempty"`
	RoundIntervalMS *int   `json:"round_interval_ms,omitempty"`
	MaxTokens       int    `json:"max_tokens,omitempty"`
}

// LMFPDDetector 基于 MIT 协议 Ikaleio/lm-detector 的纯 Go 数字指纹检测插件。
type LMFPDDetector struct {
	manager *lmfpd.Manager
}

func NewLMFPDDetector(mgr *lmfpd.Manager) Detector {
	if mgr == nil {
		mgr = lmfpd.NewManager("")
	}
	return &LMFPDDetector{manager: mgr}
}

func (*LMFPDDetector) Key() string { return DetectorKeyLMFPD }

func (*LMFPDDetector) Meta() DetectorMeta {
	minConc, maxConc, stepOne := 1, lmfpd.ChallengeCount, 1
	minInterval, maxInterval, stepInterval := minLMFPDRoundIntervalMS, maxLMFPDRoundIntervalMS, 100
	return DetectorMeta{
		Key:                DetectorKeyLMFPD,
		Name:               "数字指纹（lmfpd）",
		Category:           DetectorCategoryIntelligence,
		Description:        "随机抽取 3 轮 1-355 随机整数生成挑战，按数值分布与序列特征和 lm-detector 参考库比对，给出最像的模型候选排名（结果仅供参考，不作绝对身份证明）。",
		DefaultIntervalSec: 3600,
		DefaultTimeoutSec:  defaultLMFPDTimeoutSec,
		TimeoutRange:       detectorTimeoutRange("每轮取得并发槽后开始计时。"),
		DefaultAlertThresh: 2,
		SupportsEmbed:      true,
		SupportsReasoning:  true,
		ParamsSchema: []ParamField{
			detectorBudgetField("最大输出 Token（每轮）", defaultLMFPDMaxTokens, "三轮分别使用该上限。"),
			{
				Key:         "claimed_model",
				Label:       "声称对照模型名（可选）",
				Type:        "string",
				Description: "留空默认使用本检测项配置的模型名，用于核对在参考库中的排名。",
			},
			{
				Key:         "concurrency",
				Label:       "3 轮采样并发数",
				Type:        "number",
				Default:     defaultLMFPDConcurrency,
				Min:         &minConc,
				Max:         &maxConc,
				Step:        &stepOne,
				Description: "取值 1-3，默认为 1（串行采样）以避免触发上游并发风控。",
			},
			{
				Key:         "round_interval_ms",
				Label:       "轮间间隔",
				Type:        "number",
				Default:     defaultLMFPDRoundIntervalMS,
				Min:         &minInterval,
				Max:         &maxInterval,
				Step:        &stepInterval,
				Unit:        "ms",
				Description: "串行采样模式下相邻两轮之间的等待时间，默认 1500ms。",
			},
		},
	}
}

func (*LMFPDDetector) ValidateParams(rawJSON string) error {
	p, err := parseLMFPDParams(rawJSON)
	if err != nil {
		return err
	}
	if p.Concurrency < 0 || p.Concurrency > lmfpd.ChallengeCount {
		return fmt.Errorf("concurrency must be between 0 and %d", lmfpd.ChallengeCount)
	}
	if p.RoundIntervalMS != nil && (*p.RoundIntervalMS < 0 || *p.RoundIntervalMS > maxLMFPDRoundIntervalMS) {
		return fmt.Errorf("round_interval_ms must be between 0 and %d", maxLMFPDRoundIntervalMS)
	}
	return nil
}

func parseLMFPDParams(rawJSON string) (lmfpdParams, error) {
	var p lmfpdParams
	if err := decodeDetectorParams(DetectorKeyLMFPD, rawJSON, &p); err != nil {
		return p, err
	}
	return p, validateDetectorBudget(DetectorKeyLMFPD, p.MaxTokens)
}

func (d *LMFPDDetector) Run(ctx context.Context, client LLMClient, req DetectorRunRequest) (*DetectorRunResult, error) {
	p, err := parseLMFPDParams(req.ParamsJSON)
	if err != nil {
		return nil, err
	}
	eng, err := d.manager.Engine()
	if err != nil {
		return &DetectorRunResult{
			Status:       storage.IntelligenceStatusError,
			Summary:      "指纹参考库加载失败",
			ErrorMessage: err.Error(),
		}, nil
	}

	roundRequest := req.Request
	roundRequest.ExplicitMaxTokens = roundRequest.ExplicitMaxTokens || p.MaxTokens > 0
	roundRequest.MaxTokens = effectiveDetectorBudget(p.MaxTokens, roundRequest.MaxTokens, defaultLMFPDMaxTokens)
	if roundRequest.Timeout <= 0 {
		roundRequest.Timeout = defaultLMFPDTimeoutSec * time.Second
	}
	concurrency := p.Concurrency
	if concurrency <= 0 {
		concurrency = defaultLMFPDConcurrency
	} else if concurrency > lmfpd.ChallengeCount {
		concurrency = lmfpd.ChallengeCount
	}
	roundInterval := time.Duration(defaultLMFPDRoundIntervalMS) * time.Millisecond
	if p.RoundIntervalMS != nil {
		ms := *p.RoundIntervalMS
		if ms < 0 {
			ms = 0
		} else if ms > maxLMFPDRoundIntervalMS {
			ms = maxLMFPDRoundIntervalMS
		}
		roundInterval = time.Duration(ms) * time.Millisecond
	}
	claimed := strings.TrimSpace(p.ClaimedModel)
	if claimed == "" {
		claimed = strings.TrimSpace(req.Request.Model)
	}

	challenges := eng.Challenges()
	started := time.Now()

	type roundResult struct {
		reply           lmfpd.Reply
		firstToken      int64
		latency         int64
		outTokens       int
		reasoningTokens int
		errClass        string
		retryAfter      int
		errMsg          string
	}
	rounds := make([]roundResult, lmfpd.ChallengeCount)

	runSingleRound := func(i int) {
		ch := challenges[i]
		if err := ctx.Err(); err != nil {
			rounds[i].errMsg = err.Error()
			return
		}
		llmReq := roundRequest
		llmReq.SystemPrompt = ch.Instructions
		llmReq.Prompt = ch.Prompt

		resp, callErr := client.Complete(ctx, llmReq)
		if resp != nil {
			rounds[i].firstToken = resp.FirstTokenMS
			rounds[i].latency = resp.LatencyMS
			rounds[i].outTokens = resp.OutputTokens
			rounds[i].reasoningTokens = resp.ReasoningTokens
			rounds[i].errClass = resp.ErrorClass
			rounds[i].retryAfter = resp.RetryAfterSec
		}
		if callErr != nil {
			rounds[i].errMsg = formatLMFPDRoundFailure(resp, callErr, llmReq)
			rounds[i].reply = lmfpd.Prepare("", ch.ExpectedCount)
			return
		}
		if resp == nil {
			rounds[i].errMsg = formatLMFPDRoundFailure(nil, nil, llmReq)
			rounds[i].reply = lmfpd.Prepare("", ch.ExpectedCount)
			return
		}
		rounds[i].reply = lmfpd.Prepare(resp.Content, ch.ExpectedCount)
		if !rounds[i].reply.Valid() {
			if !resp.Complete {
				rounds[i].errMsg = formatLMFPDRoundFailure(resp, nil, llmReq)
			} else {
				rounds[i].errMsg = fmt.Sprintf("有效数字不足（解析 %d 个）", rounds[i].reply.Count())
			}
		}
	}

	if concurrency == 1 {
		for i := 0; i < lmfpd.ChallengeCount; i++ {
			if err := ctx.Err(); err != nil {
				rounds[i].errMsg = err.Error()
				continue
			}
			if i > 0 && roundInterval > 0 {
				timer := time.NewTimer(roundInterval)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					rounds[i].errMsg = ctx.Err().Error()
					continue
				}
			}
			runSingleRound(i)
		}
	} else {
		sem := make(chan struct{}, concurrency)
		var wg sync.WaitGroup
		for i := 0; i < lmfpd.ChallengeCount; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					rounds[i].errMsg = ctx.Err().Error()
					return
				}
				runSingleRound(i)
			}()
		}
		wg.Wait()
	}

	replies := make([]lmfpd.Reply, lmfpd.ChallengeCount)
	var (
		totalTokens          int
		totalReasoningTokens int
		minTTFT              int64
		roundErrs            []string
		firstErrClass        string
		maxRetryAfter        int
	)
	for i, rr := range rounds {
		replies[i] = rr.reply
		totalTokens += rr.outTokens
		totalReasoningTokens += rr.reasoningTokens
		if rr.firstToken > 0 && (minTTFT == 0 || rr.firstToken < minTTFT) {
			minTTFT = rr.firstToken
		}
		if rr.errClass != "" && rr.errClass != "ok" && firstErrClass == "" {
			firstErrClass = rr.errClass
		}
		if rr.retryAfter > maxRetryAfter {
			maxRetryAfter = rr.retryAfter
		}
		if rr.errMsg != "" {
			roundErrs = append(roundErrs, fmt.Sprintf("第%d轮: %s", i+1, rr.errMsg))
		}
	}

	out := &DetectorRunResult{
		FirstTokenMS:    minTTFT,
		LatencyMS:       time.Since(started).Milliseconds(),
		OutputTokens:    totalTokens,
		ReasoningTokens: totalReasoningTokens,
		ErrorClass:      firstErrClass,
		RetryAfterSec:   maxRetryAfter,
	}

	attr := eng.Analyze(replies)
	if attr == nil {
		out.Status = storage.IntelligenceStatusError
		out.Summary = "未采集到有效数字序列"
		if len(roundErrs) > 0 {
			out.ErrorMessage = strings.Join(roundErrs, "; ")
		} else {
			out.ErrorMessage = errors.New("no valid numeric replies collected").Error()
		}
		return out, nil
	}

	topK := attr.Results
	if len(topK) > 10 {
		topK = topK[:10]
	}
	claimedRank, matched := lmfpd.FindClaimedRank(attr.Results, claimed)

	detailPayload := map[string]any{
		"claimed_model":     claimed,
		"claimed_rank":      claimedRank,
		"claimed_in_bank":   matched != nil,
		"decision":          attr.Decision,
		"prediction":        attr.Prediction,
		"prediction_name":   attr.PredictionName,
		"probability":       attr.Probability,
		"family_prediction": attr.FamilyPrediction,
		"used_outputs":      attr.Used,
		"sequence":          attr.Sequence,
		"diagnostics":       attr.Diagnostics,
		"top_candidates":    topK,
		"detector_revision": eng.Revision(),
		"detector_source":   eng.Source(),
		"bank_built_at":     eng.BuiltAt(),
		"round_errors":      roundErrs,
	}
	detailRaw, _ := json.Marshal(detailPayload)
	out.DetailJSON = string(detailRaw)
	out.ClaimedRank = claimedRank
	out.TopCandidate = attr.PredictionName
	if out.TopCandidate == "" {
		out.TopCandidate = attr.Prediction
	}

	if attr.Decision == "not_model" {
		out.Status = storage.IntelligenceStatusSuspected
		out.Summary = "异常：数字序列疑似规律/非自然生成"
		return out, nil
	}

	if matched != nil && claimedRank > 1 {
		out.Status = storage.IntelligenceStatusSuspected
		out.Summary = fmt.Sprintf("最像 %s（声称模型排第 %d）", out.TopCandidate, claimedRank)
		return out, nil
	}

	out.Status = storage.IntelligenceStatusNormal
	if matched != nil {
		out.Summary = fmt.Sprintf("最像 %s（排第 1）", out.TopCandidate)
	} else {
		out.Summary = fmt.Sprintf("最像 %s（声称模型未入参考库）", out.TopCandidate)
	}
	return out, nil
}
