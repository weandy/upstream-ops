package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/gateway"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	promptCacheHighColdRatio  = 0.30
	promptCacheHitRatio       = 0.50
	promptCacheHealthyRatio   = 0.65
	promptCacheStrongHitRatio = 0.90
)

type PromptCacheRunDetail struct {
	SchemaVersion          int                      `json:"schema_version"`
	Trigger                string                   `json:"trigger"`
	ReasonCode             string                   `json:"reason_code"`
	Verdict                string                   `json:"verdict"` // Legacy alias for ReasonCode.
	RootCauseHint          string                   `json:"root_cause_hint"`
	SessionMode            string                   `json:"session_mode"`
	ControlMode            string                   `json:"control_mode"`
	ControlTriggeredReason string                   `json:"control_triggered_reason"`
	Protocol               string                   `json:"protocol"`
	UsageSemantic          string                   `json:"usage_semantic"`
	PrefixTokensMode       string                   `json:"prefix_tokens_mode"`
	ExpectedMinThreshold   int                      `json:"expected_min_threshold"`
	PriorCacheHitSeen      bool                     `json:"prior_cache_hit_seen"`
	PriorCacheFieldSeen    bool                     `json:"prior_cache_field_seen"`
	DefaultUserAgentUsed   bool                     `json:"default_user_agent_used"`
	CompatNotes            []string                 `json:"compat_notes"`
	Anomalies              []string                 `json:"anomalies"`
	Metrics                PromptCacheMetrics       `json:"metrics"`
	Rounds                 []PromptCacheRoundDetail `json:"rounds"`

	defaultUserAgent string
}

type PromptCacheMetrics struct {
	CacheAvailable              bool     `json:"cache_available"`
	ColdWriteConfirmed          bool     `json:"cold_write_confirmed"`
	WarmRoundsPlanned           int      `json:"warm_rounds_planned"`
	WarmRoundsCompleted         int      `json:"warm_rounds_completed"`
	WarmRoundsHit               int      `json:"warm_rounds_hit"`
	WarmRoundsCacheReadReported int      `json:"warm_rounds_cache_read_reported"`
	StickyHitRate               float64  `json:"sticky_hit_rate"`
	StickyFlaps                 int      `json:"sticky_flaps"`
	WarmTokenHitRate            float64  `json:"warm_token_hit_rate"`
	WarmTokenHitRateAvailable   bool     `json:"warm_token_hit_rate_available"`
	HitRoundTokenHitRate        *float64 `json:"hit_round_token_hit_rate"`
	ColdBaselineReadTokens      int      `json:"cold_baseline_read_tokens"`
	ColdTTFTMS                  int64    `json:"cold_ttft_ms"`
	WarmTTFTMedianMS            int64    `json:"warm_ttft_median_ms"`
	TTFTSpeedupRatio            float64  `json:"ttft_speedup_ratio"`
	TotalInputTokens            int      `json:"total_input_tokens"`
	TotalCacheReadTokens        int      `json:"total_cache_read_tokens"`
	TotalCacheCreationTokens    int      `json:"total_cache_creation_tokens"`
	TotalOutputTokens           int      `json:"total_output_tokens"`
	EstimatedCostUSD            *float64 `json:"estimated_cost_usd"`
}

type PromptCacheRoundDetail struct {
	Index                  int     `json:"index"`
	Kind                   string  `json:"kind"`
	HTTPStatus             int     `json:"http_status"`
	StreamBuffered         bool    `json:"stream_buffered"`
	FirstTokenMS           int64   `json:"first_token_ms"`
	LatencyMS              int64   `json:"latency_ms"`
	FinishReason           string  `json:"finish_reason"`
	EchoOK                 bool    `json:"echo_ok"`
	UsageReported          bool    `json:"usage_reported"`
	CacheReadFieldPresent  bool    `json:"cache_read_field_present"`
	CacheWriteFieldPresent bool    `json:"cache_write_field_present"`
	RawInputTokens         int     `json:"raw_input_tokens"`
	NormalizedTotalInput   int     `json:"normalized_total_input"`
	CacheReadTokens        int     `json:"cache_read_tokens"`
	NetCacheReadTokens     int     `json:"net_cache_read_tokens"`
	CacheCreationTokens    int     `json:"cache_creation_tokens"`
	CacheCreation5mTokens  int     `json:"cache_creation_5m_tokens"`
	CacheCreation1hTokens  int     `json:"cache_creation_1h_tokens"`
	OutputTokens           int     `json:"output_tokens"`
	HitRatio               float64 `json:"hit_ratio"`
	Hit                    bool    `json:"hit"`
	ErrorClass             string  `json:"error_class"`
	ErrorMessage           string  `json:"error_message"`

	completed     bool
	usageConflict bool
	cacheReadOnly bool
	uncachedInput int
	echo          string
}

type promptCacheFailure struct {
	class       string
	message     string
	retryAfter  int
	unsupported bool
}

func newPromptCacheRunDetail(input DetectorRunRequest, p promptCacheParams, proto string, threshold int) PromptCacheRunDetail {
	agent := strings.TrimSpace(input.Request.UserAgent)
	_, agentOverridden := llmclient.CloneExtraHeaders(input.Request.ExtraHeaders)["user-agent"]
	defaultAgentUsed := (input.userAgentInherited || agent == "") && !agentOverridden
	if agent == "" {
		agent = llmclient.DefaultUserAgent
	}
	d := PromptCacheRunDetail{
		SchemaVersion: 2, Trigger: "scheduled", Protocol: proto, UsageSemantic: "inclusive",
		SessionMode: p.SessionMode, ControlMode: p.ControlRound, PrefixTokensMode: p.PrefixTokensMode,
		ExpectedMinThreshold: threshold, PriorCacheHitSeen: input.PriorCacheHitSeen, PriorCacheFieldSeen: input.PriorCacheFieldSeen,
		DefaultUserAgentUsed: defaultAgentUsed,
		Metrics:              PromptCacheMetrics{WarmRoundsPlanned: p.WarmRounds}, CompatNotes: []string{}, Anomalies: []string{},
		Rounds: make([]PromptCacheRoundDetail, 0, p.WarmRounds+2),
	}
	if defaultAgentUsed {
		d.defaultUserAgent = agent
	}
	if input.Manual {
		d.Trigger = "manual"
	}
	if proto == storage.ProbeProtocolAnthropic {
		d.UsageSemantic = "exclusive"
	}
	return d
}

func (d *PromptCacheRunDetail) addAnomaly(tag string) {
	if !slices.Contains(d.Anomalies, tag) {
		d.Anomalies = append(d.Anomalies, tag)
	}
}

func (d *PromptCacheRunDetail) addRound(kind, expectedEcho string, res *llmclient.Response, err error) promptCacheFailure {
	failure := promptCacheRoundFailure(res, err)
	r := PromptCacheRoundDetail{
		Index: len(d.Rounds), Kind: kind, ErrorClass: llmclient.ErrorClassOK, completed: failure.class == "",
	}
	if failure.class != "" {
		r.ErrorClass, r.ErrorMessage = failure.class, failure.message
	}
	if res != nil {
		r.HTTPStatus, r.StreamBuffered = res.HTTPStatus, res.StreamBuffered
		r.FirstTokenMS, r.LatencyMS, r.FinishReason = res.FirstTokenMS, res.LatencyMS, safePromptCacheFinishReason(res.FinishReason)
		r.UsageReported = res.UsageReported
		r.CacheReadFieldPresent, r.CacheWriteFieldPresent = res.CacheReadFieldPresent, res.CacheWriteFieldPresent
		r.RawInputTokens, r.OutputTokens = res.InputTokens, res.OutputTokens
		r.CacheReadTokens, r.CacheCreationTokens = res.CacheReadTokens, res.CacheCreationTokens
		r.CacheCreation5mTokens, r.CacheCreation1hTokens = res.CacheCreation5mTokens, res.CacheCreation1hTokens

		echo := strings.TrimSpace(res.Content)
		r.EchoOK = r.completed && echo == expectedEcho
		if len(echo) <= len(promptCacheControlEcho) {
			r.echo = echo
		}
	}
	if r.UsageReported {
		coldTotal := 0
		if len(d.Rounds) > 0 {
			coldTotal = d.Rounds[0].NormalizedTotalInput
		}
		d.normalizeUsage(&r, coldTotal)
	}
	if r.completed && !r.EchoOK {
		d.addAnomaly("echo_mismatch")
	}
	if r.usageConflict {
		d.addAnomaly("usage_conflict")
	}
	if r.cacheReadOnly {
		d.addAnomaly("cache_read_only_with_new_input")
	}
	if kind == promptCacheCold && r.completed && r.rawReadRatio() >= promptCacheHighColdRatio {
		d.addAnomaly("cold_read_high")
	}
	d.Rounds = append(d.Rounds, r)
	return failure
}

func (d *PromptCacheRunDetail) normalizeUsage(r *PromptCacheRoundDetail, coldTotal int) {
	// Leave enough headroom to sum every reported bucket over at most six rounds.
	for _, tokens := range []int{r.RawInputTokens, r.CacheReadTokens, r.CacheCreationTokens,
		r.CacheCreation5mTokens, r.CacheCreation1hTokens, r.OutputTokens} {
		if tokens < 0 || tokens > math.MaxInt/32 {
			r.usageConflict = true
			return
		}
	}
	writeBuckets := r.CacheCreation5mTokens + r.CacheCreation1hTokens
	if r.CacheCreationTokens == 0 {
		r.CacheCreationTokens = writeBuckets
	}
	if writeBuckets > r.CacheCreationTokens {
		r.usageConflict = true
		return
	}
	cached := r.CacheReadTokens + r.CacheCreationTokens
	if d.Protocol == storage.ProbeProtocolAnthropic {
		r.uncachedInput = r.RawInputTokens
		r.NormalizedTotalInput = r.RawInputTokens + cached
		r.cacheReadOnly = r.completed && r.Kind == promptCacheWarm && r.RawInputTokens == 0 &&
			r.CacheCreationTokens == 0 && r.CacheReadTokens > 0
		if coldTotal <= 0 || r.RawInputTokens < r.CacheReadTokens || float64(r.NormalizedTotalInput) <= 1.75*float64(coldTotal) {
			return
		}
		d.UsageSemantic = "inclusive_detected"
		d.addAnomaly("anthropic_inclusive_detected")
	}
	r.NormalizedTotalInput = r.RawInputTokens
	r.uncachedInput = r.RawInputTokens - cached
	r.usageConflict = r.uncachedInput < 0
}

func (r PromptCacheRoundDetail) rawReadRatio() float64 {
	if r.usageConflict || r.NormalizedTotalInput <= 0 {
		return 0
	}
	return float64(r.CacheReadTokens) / float64(r.NormalizedTotalInput)
}

func (d *PromptCacheRunDetail) controlReason(manual bool) string {
	switch d.ControlMode {
	case "off":
		return ""
	case "always":
		return "always"
	}
	switch {
	case manual:
		return "manual"
	case slices.Contains(d.Anomalies, "cold_read_high"):
		return "cold_read_high"
	case slices.Contains(d.Anomalies, "usage_conflict"), slices.Contains(d.Anomalies, "cache_read_only_with_new_input"):
		return "usage_conflict"
	default:
		return ""
	}
}

var defaultPromptCachePricing = sync.OnceValue(func() *gateway.PricingCatalog {
	return gateway.NewPricingCatalog(nil)
})

func (d *PromptCacheRunDetail) measure(model string) {
	m := &d.Metrics
	for _, r := range d.Rounds {
		if r.completed && r.Kind != promptCacheWarm && r.UsageReported && !r.usageConflict {
			m.ColdBaselineReadTokens = max(m.ColdBaselineReadTokens, r.CacheReadTokens)
		}
	}
	if len(d.Rounds) > 0 {
		cold := d.Rounds[0]
		m.ColdWriteConfirmed = cold.completed && cold.UsageReported && !cold.usageConflict && cold.CacheCreationTokens > 0
		if cold.completed && !cold.StreamBuffered {
			m.ColdTTFTMS = cold.FirstTokenMS
		}
	}
	price := defaultPromptCachePricing().ResolveDefault(model)
	canEstimate := price.HasTokenPrice()
	var (
		netRead, warmInput, warmInputsMeasured int
		hitRoundRead, hitRoundInput            int
		hasUsage                               bool
		cost                                   float64
		lastHit, haveHit                       bool
		warmTimings                            []int64
	)
	for i := range d.Rounds {
		r := &d.Rounds[i]
		if !r.completed {
			continue
		}
		if !r.usageConflict {
			m.TotalOutputTokens += r.OutputTokens
		}
		if r.Kind == promptCacheWarm {
			m.WarmRoundsCompleted++
			if r.CacheReadFieldPresent {
				m.WarmRoundsCacheReadReported++
			}
		}
		if !r.UsageReported || r.usageConflict {
			canEstimate = false
			haveHit = false
			continue
		}
		hasUsage = hasUsage || r.NormalizedTotalInput > 0 || r.OutputTokens > 0
		m.TotalInputTokens += r.NormalizedTotalInput
		m.TotalCacheReadTokens += r.CacheReadTokens
		m.TotalCacheCreationTokens += r.CacheCreationTokens
		if canEstimate {
			cost += price.Cost(gateway.UsageTokens{
				InputTokens: r.uncachedInput, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens,
				CacheCreationTokens:   r.CacheCreationTokens,
				CacheCreation5mTokens: r.CacheCreation5mTokens, CacheCreation1hTokens: r.CacheCreation1hTokens,
			}, 1, 1).TotalCost
		}
		if r.Kind != promptCacheWarm {
			continue
		}
		if r.NormalizedTotalInput == 0 {
			haveHit = false
			continue
		}
		warmInputsMeasured++
		warmInput += r.NormalizedTotalInput
		if !r.CacheReadFieldPresent {
			haveHit = false
			continue
		}
		r.NetCacheReadTokens = max(0, r.CacheReadTokens-m.ColdBaselineReadTokens)
		r.HitRatio = float64(r.NetCacheReadTokens) / float64(r.NormalizedTotalInput)
		r.Hit = r.NetCacheReadTokens > 0 && r.HitRatio >= promptCacheHitRatio
		netRead += r.NetCacheReadTokens
		if r.Hit {
			m.WarmRoundsHit++
			hitRoundRead += r.NetCacheReadTokens
			hitRoundInput += r.NormalizedTotalInput
			if !r.StreamBuffered && r.FirstTokenMS > 0 {
				warmTimings = append(warmTimings, r.FirstTokenMS)
			}
		}
		if haveHit && lastHit != r.Hit {
			m.StickyFlaps++
		}
		lastHit, haveHit = r.Hit, true
	}
	m.CacheAvailable = netRead > 0
	if canEstimate && hasUsage && !math.IsNaN(cost) && !math.IsInf(cost, 0) {
		m.EstimatedCostUSD = &cost
	}
	if m.WarmRoundsCompleted > 0 {
		m.StickyHitRate = float64(m.WarmRoundsHit) / float64(m.WarmRoundsCompleted)
	}
	if warmInput > 0 {
		m.WarmTokenHitRate = float64(netRead) / float64(warmInput)
		m.WarmTokenHitRateAvailable = warmInputsMeasured == m.WarmRoundsPlanned &&
			(netRead > 0 || m.WarmRoundsCacheReadReported == m.WarmRoundsPlanned)
	}
	if hitRoundInput > 0 {
		rate := float64(hitRoundRead) / float64(hitRoundInput)
		m.HitRoundTokenHitRate = &rate
	}
	if n := len(warmTimings); n > 0 {
		slices.Sort(warmTimings)
		low, high := warmTimings[(n-1)/2], warmTimings[n/2]
		m.WarmTTFTMedianMS = low + (high-low)/2
		if m.ColdTTFTMS > 0 {
			m.TTFTSpeedupRatio = float64(m.ColdTTFTMS) / float64(m.WarmTTFTMedianMS)
		}
	}
}

func (d *PromptCacheRunDetail) verdict(failure promptCacheFailure) (status, reason, summary, hint string) {
	normal, suspected := storage.IntelligenceStatusNormal, storage.IntelligenceStatusSuspected
	abnormal, unobservable := storage.IntelligenceStatusAbnormal, storage.IntelligenceStatusUnobservable
	if failure.unsupported {
		return storage.IntelligenceStatusUnsupported, "unsupported_protocol", "上游不支持提示词缓存", "上游明确返回不支持当前协议的缓存功能或缓存参数。"
	}
	if failure.class == llmclient.ErrorClassLocalLimit {
		return storage.IntelligenceStatusError, failure.class, "提示词缓存检测失败", failure.message
	}
	if failure.class != "" {
		return storage.IntelligenceStatusError, "upstream_error", "提示词缓存检测失败", failure.message
	}
	m := d.Metrics
	cold := d.Rounds[0]
	var (
		replay                             bool
		warmInputs, warmFullyRead          int
		strongWarmHits, zeroReadWarmRounds int
		control                            *PromptCacheRoundDetail
	)
	previousEchoes := map[string]bool{}
	for i := range d.Rounds {
		r := &d.Rounds[i]
		if !r.EchoOK && previousEchoes[r.echo] {
			replay = true
		}
		if r.EchoOK {
			previousEchoes[r.echo] = true
		}
		if r.Kind == promptCacheControl {
			control = r
		}
		if r.Kind == promptCacheWarm {
			if r.UsageReported && r.NormalizedTotalInput > 0 {
				warmInputs++
			}
			if cold.rawReadRatio() == 1 && r.rawReadRatio() == 1 && r.NormalizedTotalInput == cold.NormalizedTotalInput {
				warmFullyRead++
			}
			switch {
			case r.HitRatio >= promptCacheStrongHitRatio:
				strongWarmHits++
			case r.CacheReadFieldPresent && r.NetCacheReadTokens == 0:
				zeroReadWarmRounds++
			}
		}
	}
	switch {
	case slices.Contains(d.Anomalies, "usage_conflict"):
		return abnormal, "usage_conflict", "缓存数据可疑", "上游返回的输入与缓存 Token 数量前后矛盾，无法按当前协议对齐。"
	case control != nil && control.rawReadRatio() >= promptCacheHighColdRatio:
		d.addAnomaly("control_read_high")
		return abnormal, "control_invalidated", "缓存数据可疑", "改用全新输入和独立会话作对照后，上游仍报告至少 30% 来自缓存。"
	case control != nil && m.WarmRoundsCompleted >= 2 && !m.CacheAvailable && replay:
		d.addAnomaly("echo_replay")
		return abnormal, "echo_replay", "缓存数据可疑", "重复请求未检测到缓存命中，且回复内容与前面轮次重复。"
	case slices.Contains(d.Anomalies, "cache_read_only_with_new_input"):
		return abnormal, "cache_count_mismatch", "缓存数据可疑", "带有新内容的重复请求只报告了缓存读取，未计入新增输入。"
	case warmFullyRead > 0 && warmFullyRead == m.WarmRoundsCompleted:
		d.addAnomaly("fully_cached_fresh_suffix")
		return abnormal, "cache_count_mismatch", "缓存数据可疑", "首次与重复请求均报告 100% 命中缓存，且追加新内容后输入总量没有变化。"
	case cold.NormalizedTotalInput == 0 || (control != nil && control.NormalizedTotalInput == 0) || warmInputs == 0:
		return unobservable, "no_usage", "未返回输入用量", "上游未返回完整的输入 Token 统计，请确认中转已开启用量透传。"
	case cold.NormalizedTotalInput < d.ExpectedMinThreshold && m.TotalCacheReadTokens == 0 && m.TotalCacheCreationTokens == 0:
		return unobservable, "threshold_unmet", "输入未达缓存门槛", "首次请求的输入量低于该模型缓存生效门槛，可在高级参数中调大测试内容长度。"
	}
	missingRead := m.WarmRoundsCompleted - m.WarmRoundsCacheReadReported
	if !m.CacheAvailable && m.TotalCacheCreationTokens == 0 {
		switch {
		case m.WarmRoundsCacheReadReported == 0:
			hint = "上游未返回缓存读取字段，可能是转发时丢失，也可能是未命中时省略了该字段。"
			if d.PriorCacheFieldSeen {
				hint = "此前返回过缓存读取字段，本次重复请求均未返回缓存读取字段。"
			}
			return unobservable, "no_cache_field", "无缓存字段", hint
		case missingRead > 0:
			return unobservable, "incomplete_cache_field", "缓存数据不全", "仅部分重复请求返回了缓存读取字段，已返回的轮次均未命中。"
		}
	}
	switch {
	case slices.Contains(d.Anomalies, "echo_mismatch"):
		return abnormal, "echo_mismatch", "缓存数据可疑", "至少一次请求的回复内容与约定文本不一致。"
	case d.Protocol == storage.ProbeProtocolOpenAIResponses && m.WarmRoundsCompleted >= 3 &&
		m.WarmTokenHitRateAvailable && missingRead == 0 && len(d.Anomalies) == 0 &&
		strongWarmHits == m.WarmRoundsCompleted-1 && zeroReadWarmRounds == 1:
		return normal, "healthy_with_single_miss", fmt.Sprintf("命中轮复用 %.0f%%（%d/%d 轮命中）",
				*m.HitRoundTokenHitRate*100, m.WarmRoundsHit, m.WarmRoundsCompleted),
			fmt.Sprintf("全部复用轮的缓存率为 %.0f%%，其中 1 轮的净缓存读取为 0。", m.WarmTokenHitRate*100)
	case m.CacheAvailable && (m.WarmRoundsHit < m.WarmRoundsCompleted || m.WarmTokenHitRate < promptCacheHealthyRatio):
		hint = "部分请求未命中或命中比例偏低，可能与会话路由切换或上游缓存淘汰有关。"
		if missingRead > 0 {
			hint = fmt.Sprintf("已检测到缓存命中，另有 %d 次重复请求未返回缓存读取字段。", missingRead)
		}
		summaryText := fmt.Sprintf("缓存不稳定（%d/%d 轮命中）", m.WarmRoundsHit, m.WarmRoundsCompleted)
		if m.WarmTokenHitRateAvailable {
			if m.WarmRoundsHit == m.WarmRoundsCompleted {
				summaryText = fmt.Sprintf("缓存率偏低 %.0f%%（%d/%d 轮命中）", m.WarmTokenHitRate*100, m.WarmRoundsHit, m.WarmRoundsCompleted)
			} else {
				summaryText = fmt.Sprintf("缓存率 %.0f%%（%d/%d 轮命中）", m.WarmTokenHitRate*100, m.WarmRoundsHit, m.WarmRoundsCompleted)
			}
		}
		return suspected, "degraded_sticky", summaryText, hint
	case !m.CacheAvailable && missingRead > 0:
		return suspected, "no_read_after_write", "已写入缓存，未检测到命中", "上游报告了缓存写入，但后续重复请求缺少缓存读取字段，无法确认是否命中。"
	case !m.CacheAvailable && warmInputs < m.WarmRoundsCompleted:
		return unobservable, "no_usage", "未返回输入用量", "上游未返回完整的输入 Token 统计，请确认中转已开启用量透传。"
	case !m.CacheAvailable:
		hint = "重复请求均明确返回 0 命中。"
		if d.PriorCacheHitSeen {
			hint = "此前检测到过缓存命中，本次重复请求均明确返回 0 命中。"
		}
		return suspected, "zero_hit", "未检测到缓存命中", hint
	default:
		return normal, "healthy", fmt.Sprintf("缓存率 %.0f%%（%d/%d 轮命中）",
			m.WarmTokenHitRate*100, m.WarmRoundsHit, m.WarmRoundsCompleted), ""
	}
}

func (d *PromptCacheRunDetail) finish(started time.Time, model string, failure promptCacheFailure) *DetectorRunResult {
	d.measure(model)
	status, reason, summary, hint := d.verdict(failure)
	if d.DefaultUserAgentUsed && d.Metrics.WarmRoundsCompleted > 0 && !d.Metrics.CacheAvailable &&
		(status == storage.IntelligenceStatusSuspected || status == storage.IntelligenceStatusUnobservable) {
		hint += " 本次使用默认探测 User-Agent（" + d.defaultUserAgent + "），部分上游或中转仅对特定客户端开启缓存路由，可在目标编辑页调整后重试。"
	}
	if status != storage.IntelligenceStatusNormal && status != storage.IntelligenceStatusSuspected {
		d.Metrics.CacheAvailable = false
		d.Metrics.WarmTokenHitRateAvailable = false
		d.Metrics.HitRoundTokenHitRate = nil
	}
	d.ReasonCode, d.Verdict, d.RootCauseHint = reason, reason, hint
	if failure.class != "" && failure.message == "" {
		failure.message = safePromptCacheError(failure.class, 0)
		d.RootCauseHint = failure.message
	}
	// The detail contains finite numeric fields, strings and slices only.
	raw, _ := json.Marshal(d)
	return &DetectorRunResult{
		Status: status, Summary: summary, DetailJSON: string(raw),
		FirstTokenMS: d.Metrics.ColdTTFTMS, LatencyMS: time.Since(started).Milliseconds(), OutputTokens: d.Metrics.TotalOutputTokens,
		ErrorClass: failure.class, ErrorMessage: failure.message, RetryAfterSec: failure.retryAfter,
	}
}

var cacheUnsupportedMessage = regexp.MustCompile(
	`(?:\b(?:prompt[ _-]cach(?:e|ing)|cache[ _-]control|prompt_cache_key)\b.{0,65}\b(?:not supported|unsupported|not implemented|not allowed)\b)|` +
		`(?:\b(?:does not support|unsupported (?:parameter|field|feature)|unknown (?:parameter|field)|unrecognized (?:parameter|field))\b.{0,40}\b(?:prompt[ _-]cach(?:e|ing)|cache[ _-]control|prompt_cache_key)\b)`)

func promptCacheUnsupported(res *llmclient.Response) bool {
	switch res.HTTPStatus {
	case http.StatusOK, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusUnprocessableEntity, http.StatusNotImplemented:
	default:
		return false
	}
	code := strings.ToLower(strings.TrimSpace(res.ErrorCode))
	switch code {
	case "prompt_cache_unsupported", "prompt_caching_unsupported", "unsupported_prompt_cache", "unsupported_cache_control", "cache_control_not_supported":
		return true
	}
	param := strings.ToLower(strings.TrimSpace(res.ErrorParam))
	switch param {
	case "prompt_cache_key", "cache_control", "prompt_caching":
		switch code {
		case "unsupported_parameter", "unknown_parameter", "unrecognized_parameter", "unsupported_feature":
			return true
		}
	}
	return cacheUnsupportedMessage.MatchString(strings.ToLower(res.ErrorMessage))
}

func promptCacheRoundFailure(res *llmclient.Response, err error) promptCacheFailure {
	if res != nil && err == nil && res.Complete && (res.ErrorClass == "" || res.ErrorClass == llmclient.ErrorClassOK) &&
		(res.HTTPStatus == 0 || res.HTTPStatus >= 200 && res.HTTPStatus < 300) {
		return promptCacheFailure{}
	}
	failure := promptCacheFailure{}
	status := 0
	if res != nil {
		status, failure.class, failure.retryAfter = res.HTTPStatus, res.ErrorClass, res.RetryAfterSec
		failure.unsupported = promptCacheUnsupported(res)
	}
	switch failure.class {
	case llmclient.ErrorClassTimeout, llmclient.ErrorClassRateLimit, llmclient.ErrorClassAuth, llmclient.ErrorClassConfig,
		llmclient.ErrorClassUpstream, llmclient.ErrorClassNetwork, llmclient.ErrorClassTruncated, llmclient.ErrorClassLocalLimit:
	default:
		switch {
		case status == http.StatusTooManyRequests:
			failure.class = llmclient.ErrorClassRateLimit
		case errors.Is(err, context.DeadlineExceeded):
			failure.class = llmclient.ErrorClassTimeout
		case status >= 400:
			failure.class = llmclient.ErrorClassUpstream
		case err != nil:
			failure.class = llmclient.ErrorClassNetwork
		default:
			failure.class = llmclient.ErrorClassTruncated
		}
	}
	failure.message = safePromptCacheError(failure.class, status)
	return failure
}

// Store a classified diagnostic without upstream text that could echo a
// credential, a request header or the generated prompt.
func safePromptCacheError(class string, status int) string {
	message := map[string]string{
		llmclient.ErrorClassTimeout: "探测请求超时", llmclient.ErrorClassRateLimit: "上游请求被限流",
		llmclient.ErrorClassAuth: "上游鉴权失败", llmclient.ErrorClassConfig: "上游请求或连接配置无效",
		llmclient.ErrorClassUpstream: "上游返回错误", llmclient.ErrorClassNetwork: "上游连接失败",
		llmclient.ErrorClassTruncated:  "上游响应不完整",
		llmclient.ErrorClassLocalLimit: "探测端读取超限",
	}[class]
	if status >= 400 {
		return fmt.Sprintf("%s（HTTP %d）", message, status)
	}
	return message
}

func safePromptCacheFinishReason(raw string) string {
	switch raw {
	case "", "stop", "end_turn", "completed", "length", "max_tokens", "incomplete", "tool_use", "tool_calls",
		"function_call", "stop_sequence", "content_filter", "pause_turn", "refusal",
		"failed", "cancelled", "canceled", "error", "response.failed", "response.cancelled", "response.canceled":
		return raw
	default:
		return "unknown"
	}
}
