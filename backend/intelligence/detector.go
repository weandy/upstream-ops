package intelligence

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	DetectorCategoryLiveness     = "liveness"
	DetectorCategoryIntelligence = "intelligence"
)

// ParamField 描述插件可配置的参数元信息，供前端动态渲染配置表单。
type ParamField struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"` // string | textarea | select | number | boolean
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
	Description string   `json:"description,omitempty"`
	Min         *int     `json:"min,omitempty"`
	Max         *int     `json:"max,omitempty"`
	Step        *int     `json:"step,omitempty"`
	Unit        string   `json:"unit,omitempty"`
}

// DetectorMeta 描述检测插件的展示元信息与默认运行参数。
type DetectorMeta struct {
	Key                 string                `json:"key"`
	Name                string                `json:"name"`
	Category            string                `json:"category"` // liveness | intelligence
	Description         string                `json:"description"`
	DefaultIntervalSec  int                   `json:"default_interval_seconds"`
	DefaultTimeoutSec   int                   `json:"default_timeout_seconds"`
	TimeoutRange        *DetectorTimeoutRange `json:"timeout_range,omitempty"`
	DefaultAlertThresh  int                   `json:"default_alert_threshold"`
	DefaultAlertEnabled *bool                 `json:"default_alert_enabled,omitempty"`
	DisableSharedReuse  bool                  `json:"disable_shared_reuse,omitempty"`
	SupportsEmbed       bool                  `json:"supports_embed"`
	SupportsReasoning   bool                  `json:"supports_reasoning"`
	ParamsSchema        []ParamField          `json:"params_schema,omitempty"`
}

// DetectorRunRequest 单次插件执行上下文入参。
type DetectorRunRequest struct {
	TargetID            uint
	Request             llmclient.Request
	ParamsJSON          string
	Manual              bool
	PriorCacheHitSeen   bool
	PriorCacheFieldSeen bool
	allowLegacyBudget   bool
	userAgentInherited  bool
}

// DetectorRunResult 单次插件执行的统一输出。
//   - Category=liveness 时填充 LivenessSample；
//   - Category=intelligence 时填充 Status/Summary/DetailJSON/ArtifactSVG 等字段。
type DetectorRunResult struct {
	Status         string                       `json:"status"` // normal | suspected | abnormal | error | unobservable | unsupported
	Summary        string                       `json:"summary"`
	ClaimedRank    int                          `json:"claimed_rank,omitempty"`
	TopCandidate   string                       `json:"top_candidate,omitempty"`
	FirstTokenMS    int64                        `json:"first_token_ms"`
	LatencyMS       int64                        `json:"latency_ms"`
	OutputTokens    int                          `json:"output_tokens"`
	ReasoningTokens int                          `json:"reasoning_tokens,omitempty"`
	DetailJSON      string                       `json:"detail_json,omitempty"`
	ArtifactSVG    string                       `json:"artifact_svg,omitempty"`
	ErrorClass     string                       `json:"error_class,omitempty"`
	ErrorMessage   string                       `json:"error_message,omitempty"`
	RetryAfterSec  int                          `json:"retry_after_sec,omitempty"`
	LivenessSample *storage.ProbeLivenessSample `json:"liveness_sample,omitempty"`
}

// Detector 可插拔监测插件统一接口。
type Detector interface {
	Key() string
	Meta() DetectorMeta
	ValidateParams(rawJSON string) error
	Run(ctx context.Context, client LLMClient, req DetectorRunRequest) (*DetectorRunResult, error)
}

// Registry 线程安全的插件注册中心，保持注册顺序输出。
type Registry struct {
	mu    sync.RWMutex
	order []string
	items map[string]Detector
}

func NewRegistry() *Registry {
	return &Registry{
		items: make(map[string]Detector),
	}
}

func (r *Registry) Register(d Detector) error {
	if d == nil {
		return errors.New("nil detector")
	}
	key := strings.TrimSpace(d.Key())
	if key == "" {
		return errors.New("detector key is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.items[key]; exists {
		return fmt.Errorf("detector %q already registered", key)
	}
	r.order = append(r.order, key)
	r.items[key] = d
	return nil
}

func (r *Registry) Get(key string) (Detector, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.items[strings.TrimSpace(key)]
	return d, ok
}

func (r *Registry) ListMeta() []DetectorMeta {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]DetectorMeta, 0, len(r.order))
	for _, k := range r.order {
		out = append(out, r.items[k].Meta())
	}
	return out
}

// livenessParams 主动测活可选自定义参数。
type livenessParams struct {
	SpeedIntervalSeconds int    `json:"speed_interval_seconds"`
	Prompt               string `json:"prompt,omitempty"`
	MaxTokens            int    `json:"max_tokens,omitempty"`
}

// LivenessDetector 将主动测活包装为标准可插拔 Detector。
type LivenessDetector struct{}

func NewLivenessDetector() Detector { return LivenessDetector{} }

func (LivenessDetector) Key() string { return DetectorKeyLiveness }

func (LivenessDetector) Meta() DetectorMeta {
	return DetectorMeta{
		Key:                DetectorKeyLiveness,
		Name:               "主动测活与性能",
		Category:           DetectorCategoryLiveness,
		Description:        "轻量测活统计可用率、首字与总延迟，另用独立长输出请求测量正文生成速率。",
		DefaultIntervalSec: DefaultLivenessIntervalSec,
		DefaultTimeoutSec:  DefaultLivenessTimeoutSec,
		TimeoutRange:       detectorTimeoutRange("从请求发起到读取响应。"),
		DefaultAlertThresh: 3,
		SupportsEmbed:      true,
		SupportsReasoning:  false,
		ParamsSchema: []ParamField{
			{
				Key:         "prompt",
				Label:       "自定义测活提示词",
				Type:        "textarea",
				Description: "留空使用内置轻量英文短句提示词（约 20 词）。",
			},
			{
				Key:         "speed_interval_seconds",
				Label:       "标准测速间隔（秒）",
				Type:        "number",
				Default:     DefaultSpeedIntervalSec,
				Description: "留空每 900 秒单独请求一次 280–300 词英文段落，设为 0 关闭自动测速。",
			},
			detectorBudgetField("最大输出 Token", defaultLivenessMaxTokens, "限制单次测活输出。"),
		},
	}
}

func (LivenessDetector) ValidateParams(rawJSON string) error {
	_, err := parseLivenessParams(rawJSON)
	return err
}

func parseLivenessParams(rawJSON string) (livenessParams, error) {
	p := livenessParams{SpeedIntervalSeconds: DefaultSpeedIntervalSec}
	if err := decodeDetectorParams(DetectorKeyLiveness, rawJSON, &p); err != nil {
		return p, err
	}
	if p.SpeedIntervalSeconds < 0 || int64(p.SpeedIntervalSeconds) > maxDurationSeconds {
		return p, fmt.Errorf("speed_interval_seconds 须为可表示的非负整数秒")
	}
	return p, validateDetectorBudget(DetectorKeyLiveness, p.MaxTokens)
}

func (LivenessDetector) Run(ctx context.Context, client LLMClient, req DetectorRunRequest) (*DetectorRunResult, error) {
	llmReq := req.Request
	p, err := parseLivenessParams(req.ParamsJSON)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Prompt) != "" {
		llmReq.Prompt = p.Prompt
	}
	llmReq.ExplicitMaxTokens = llmReq.ExplicitMaxTokens || p.MaxTokens > 0
	llmReq.MaxTokens = effectiveDetectorBudget(p.MaxTokens, llmReq.MaxTokens, defaultLivenessMaxTokens)
	sample, retryAfter, err := runLivenessProbeDetailed(ctx, client, llmReq, req.TargetID, req.Manual)
	if err != nil {
		return nil, err
	}
	status := storage.IntelligenceStatusNormal
	summary := fmt.Sprintf("TTFT %dms · %.1f t/s", sample.FirstTokenMS, sample.TPS)
	if sample.TPSInvalidReason != "" {
		summary = fmt.Sprintf("TTFT %dms · TPS 缺测", sample.FirstTokenMS)
	}
	if !sample.Success {
		status = storage.IntelligenceStatusError
		summary = sample.ErrorClass
		if sample.ErrorMessage != "" {
			summary = sample.ErrorMessage
		}
	}
	return &DetectorRunResult{
		Status:         status,
		Summary:        summary,
		FirstTokenMS:   sample.FirstTokenMS,
		LatencyMS:      sample.LatencyMS,
		OutputTokens:   sample.OutputTokens,
		ErrorClass:     sample.ErrorClass,
		ErrorMessage:   sample.ErrorMessage,
		RetryAfterSec:  retryAfter,
		LivenessSample: sample,
	}, nil
}
