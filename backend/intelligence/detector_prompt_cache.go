package intelligence

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

const (
	promptCacheRoundTimeout = 45 * time.Second
	promptCacheMaxRetry     = 10
	promptCacheCold         = "cold"
	promptCacheWarm         = "warm"
	promptCacheControl      = "control"
	promptCacheColdEcho     = "OK_0"
	promptCacheControlEcho  = "OK_CTRL"
	promptCacheSystem       = "Follow the user instructions concisely."
)

type promptCacheParams struct {
	WarmRounds       int    `json:"warm_rounds"`
	ControlRound     string `json:"control_round"`
	PrefixTokensMode string `json:"prefix_tokens_mode"`
	SessionMode      string `json:"session_mode"`
	RoundIntervalMS  int    `json:"round_interval_ms"`
	MaxTokens        int    `json:"max_tokens"`
	ExpectCache      bool   `json:"expect_cache"` // Legacy input, ignored by the verdict.
}

const (
	promptCacheDefaultWarmRounds = 3
	promptCacheMinAlertThreshold = 3
	promptCacheMaxWarmRounds     = 4
	promptCacheDefaultIntervalMS = 1500
	promptCacheMinIntervalMS     = 500
	promptCacheMaxIntervalMS     = 10000
	promptCacheDefaultMaxTokens  = 512
	promptCacheMinMaxTokens      = 16
	promptCacheMaxMaxTokens      = 1024
)

type PromptCacheDetector struct{}

func NewPromptCacheDetector() Detector { return PromptCacheDetector{} }

func (PromptCacheDetector) Key() string { return DetectorKeyPromptCache }

func (PromptCacheDetector) Meta() DetectorMeta {
	alertEnabled := false
	one := 1
	maxWarm := promptCacheMaxWarmRounds
	minTokens, maxTokens := promptCacheMinMaxTokens, promptCacheMaxMaxTokens
	minInterval, maxInterval := promptCacheMinIntervalMS, promptCacheMaxIntervalMS
	return DetectorMeta{
		Key:                 DetectorKeyPromptCache,
		Name:                "提示词缓存",
		Category:            DetectorCategoryIntelligence,
		Description:         "检测上游提示词缓存命中率、连续请求稳定性与首次响应耗时。每次检测包含较长输入，会产生一定上游用量。",
		DefaultIntervalSec:  3600,
		DefaultTimeoutSec:   defaultPromptCacheTimeoutSec,
		TimeoutRange:        &DetectorTimeoutRange{Min: 30, Max: 300, Description: "单次完整检测的最长等待时间（含请求间隔与重试）。"},
		DefaultAlertThresh:  promptCacheMinAlertThreshold,
		DefaultAlertEnabled: &alertEnabled,
		DisableSharedReuse:  true,
		SupportsEmbed:       false,
		SupportsReasoning:   false,
		ParamsSchema: []ParamField{
			{Key: "max_tokens", Label: "每轮最大输出", Type: "number", Default: promptCacheDefaultMaxTokens,
				Min: &minTokens, Max: &maxTokens, Step: &one, Unit: "Token", Description: "每次请求独立使用该输出上限。"},
			{Key: "warm_rounds", Label: "重复测试次数", Type: "number", Default: promptCacheDefaultWarmRounds,
				Min: &one, Max: &maxWarm, Step: &one, Description: "首次请求后连续发出的重复请求次数。"},
			{Key: "control_round", Label: "对照请求策略", Type: "select", Default: "auto",
				Options: []string{"auto", "always", "off"}, Description: "默认按需在手动检测或发现数据异常时追加一轮独立输入作对照。"},
			{Key: "prefix_tokens_mode", Label: "测试内容长度", Type: "select", Default: "auto",
				Options: []string{"auto", "1500", "2600", "4800"}, Description: "用于触发缓存的输入长度（约 Token 数），默认按协议和模型选择，OpenAI Responses 默认使用 4800 档。"},
			{Key: "session_mode", Label: "会话标识", Type: "select", Default: "sticky",
				Options: []string{"sticky", "bare"}, Description: "默认发送同一会话标识以测试缓存复用；也可关闭用于排查路由影响。"},
			{Key: "round_interval_ms", Label: "两次请求间隔", Type: "number", Default: promptCacheDefaultIntervalMS,
				Min: &minInterval, Max: &maxInterval, Step: &one, Unit: "ms", Description: "相邻两次测试请求之间的等待时间。"},
		},
	}
}

func (PromptCacheDetector) ValidateParams(rawJSON string) error {
	_, err := parsePromptCacheParams(rawJSON)
	return err
}

func parsePromptCacheParams(raw string) (promptCacheParams, error) {
	p := promptCacheParams{
		WarmRounds: promptCacheDefaultWarmRounds, ControlRound: "auto", PrefixTokensMode: "auto", SessionMode: "sticky",
		RoundIntervalMS: promptCacheDefaultIntervalMS, MaxTokens: promptCacheDefaultMaxTokens,
	}
	if err := decodeDetectorParams(DetectorKeyPromptCache, raw, &p); err != nil {
		return p, err
	}
	switch {
	case p.WarmRounds < 1 || p.WarmRounds > promptCacheMaxWarmRounds:
		return p, fmt.Errorf("warm_rounds 必须为 1–%d 的整数", promptCacheMaxWarmRounds)
	case p.ControlRound != "auto" && p.ControlRound != "always" && p.ControlRound != "off":
		return p, fmt.Errorf("control_round 必须为 auto、always 或 off")
	case !slices.Contains([]string{"auto", "1500", "2600", "4800"}, p.PrefixTokensMode):
		return p, fmt.Errorf("prefix_tokens_mode 必须为 auto、1500、2600 或 4800")
	case p.SessionMode != "sticky" && p.SessionMode != "bare":
		return p, fmt.Errorf("session_mode 必须为 sticky 或 bare")
	case p.RoundIntervalMS < promptCacheMinIntervalMS || p.RoundIntervalMS > promptCacheMaxIntervalMS:
		return p, fmt.Errorf("round_interval_ms 必须为 %d–%d 的整数", promptCacheMinIntervalMS, promptCacheMaxIntervalMS)
	case p.MaxTokens == 0:
		p.MaxTokens = promptCacheDefaultMaxTokens
	case p.MaxTokens < promptCacheMinMaxTokens || p.MaxTokens > promptCacheMaxMaxTokens:
		return p, fmt.Errorf("max_tokens 必须为 0（默认）或 %d–%d 的整数", promptCacheMinMaxTokens, promptCacheMaxMaxTokens)
	}
	return p, nil
}

type promptCacheIdentity struct {
	prefix  string
	session string
}

func newPromptCacheIdentity(corpus string) (promptCacheIdentity, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return promptCacheIdentity{}, err
	}
	session, err := uuid.NewRandom()
	if err != nil {
		return promptCacheIdentity{}, err
	}
	return promptCacheIdentity{prefix: hex.EncodeToString(nonce[:]) + "\n" + corpus, session: session.String()}, nil
}

var promptCacheSessionHeaders = []string{
	"conversation_id", "session-id", "session_id", "x-claude-code-session-id", "x-codex-turn-state",
	"x-conversation-id", "x-grok-conv-id", "x-session-affinity", "x-session-id",
}

type promptCacheChatOptions struct {
	omitKey                bool
	disableStreamOptions   bool
	useMaxCompletionTokens bool
}

func promptCacheRoundRequest(base llmclient.Request, identity promptCacheIdentity, params promptCacheParams, chat promptCacheChatOptions, step, expectedEcho string) llmclient.Request {
	req := base
	req.ExtraHeaders = llmclient.CloneExtraHeaders(base.ExtraHeaders)
	req.PromptCacheKey, req.AnthropicMetadataUserID = "", ""
	req.DisableStreamOptions = chat.disableStreamOptions
	req.UseMaxCompletionTokens = chat.useMaxCompletionTokens
	req.Store = nil
	req.SystemBlocks = []llmclient.ContentBlock{{Text: promptCacheSystem}}
	req.SystemPrompt, req.Prompt, req.ReasoningEffort = "", "", ""
	req.MaxTokens, req.ExplicitMaxTokens, req.Temperature = params.MaxTokens, true, nil

	prefix := llmclient.ContentBlock{Text: identity.prefix}
	if req.Protocol == storage.ProbeProtocolAnthropic {
		prefix.CacheControl = &llmclient.CacheControl{Type: "ephemeral"}
	}
	req.Turns = []llmclient.Turn{{
		Role: "user", Blocks: []llmclient.ContentBlock{prefix, {Text: "\n\nReply ONLY: " + promptCacheColdEcho}},
	}}
	if step != "" {
		req.Turns = append(req.Turns,
			llmclient.Turn{Role: "assistant", Blocks: []llmclient.ContentBlock{{Text: promptCacheColdEcho}}},
			llmclient.Turn{Role: "user", Blocks: []llmclient.ContentBlock{{Text: "Verification step " + step + ". Reply ONLY: " + expectedEcho}}})
	}
	if req.Protocol == storage.ProbeProtocolOpenAIResponses {
		store := false
		req.Store = &store
	}
	if params.SessionMode == "sticky" {
		if req.Protocol == storage.ProbeProtocolAnthropic {
			user := sha256.Sum256([]byte(identity.session))
			req.AnthropicMetadataUserID = fmt.Sprintf("user_%x_account__session_%s", user, identity.session)
			req.ExtraHeaders["x-claude-code-session-id"] = identity.session
		} else {
			if !chat.omitKey {
				req.PromptCacheKey = identity.session
			}
			req.ExtraHeaders["session_id"] = identity.session
		}
	}
	return req
}

// A probe uses a transport scope when the production client (or a compatible
// wrapper) supplies one. Existing LLMClient implementations need only Complete.
type promptCacheScopedClient interface {
	NewScopedSession(proxyURL string) (*llmclient.Client, error)
}

func (PromptCacheDetector) Run(ctx context.Context, client LLMClient, input DetectorRunRequest) (*DetectorRunResult, error) {
	started := time.Now()
	p, err := parsePromptCacheParams(input.ParamsJSON)
	if err != nil {
		return nil, err
	}
	base := input.Request
	base.Protocol = normalizeTargetProtocol(base.Protocol)
	corpus, threshold := promptCachePrefix(p.PrefixTokensMode, base.Protocol, base.Model)
	result := newPromptCacheRunDetail(input, p, base.Protocol, threshold)

	timeout := base.Timeout
	if timeout <= 0 {
		timeout = defaultPromptCacheTimeoutSec * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if factory, ok := client.(promptCacheScopedClient); ok {
		session, err := factory.NewScopedSession(base.ProxyURL)
		if err != nil {
			return result.finish(started, base.Model, promptCacheFailure{class: llmclient.ErrorClassConfig}), nil
		}
		defer session.CloseIdleConnections()
		client = session
	}

	base.ExtraHeaders = llmclient.CloneExtraHeaders(base.ExtraHeaders)
	for _, header := range promptCacheSessionHeaders {
		if _, exists := base.ExtraHeaders[header]; exists {
			delete(base.ExtraHeaders, header)
			result.CompatNotes = append(result.CompatNotes, "removed_header:"+header)
		}
	}
	identity, err := newPromptCacheIdentity(corpus)
	if err != nil {
		return nil, fmt.Errorf("生成缓存探测标识: %w", err)
	}

	chat := promptCacheChatOptions{}
	req := promptCacheRoundRequest(base, identity, p, chat, "", promptCacheColdEcho)
	res, callErr := completePromptCacheRound(ctx, client, req)
	if req.Protocol == storage.ProbeProtocolOpenAIChat {
		if notes := chat.downgrade(req, res); len(notes) > 0 {
			result.CompatNotes = append(result.CompatNotes, notes...)
			req = promptCacheRoundRequest(base, identity, p, chat, "", promptCacheColdEcho)
			res, callErr = completePromptCacheRound(ctx, client, req)
		}
	}
	failure := result.addRound(promptCacheCold, promptCacheColdEcho, res, callErr)
	if failure.class != "" || (chat.disableStreamOptions && !result.Rounds[0].UsageReported) {
		return result.finish(started, base.Model, failure), nil
	}

	interval := time.Duration(p.RoundIntervalMS) * time.Millisecond
	for i := 1; i <= p.WarmRounds; i++ {
		step := fmt.Sprint(i)
		echo := "OK_" + step
		req = promptCacheRoundRequest(base, identity, p, chat, step, echo)
		res, callErr = runPromptCacheRound(ctx, client, req, interval, true)
		if failure = result.addRound(promptCacheWarm, echo, res, callErr); failure.class != "" {
			return result.finish(started, base.Model, failure), nil
		}
	}
	if reason := result.controlReason(input.Manual); reason != "" {
		result.ControlTriggeredReason = reason
		controlIdentity, err := newPromptCacheIdentity(corpus)
		if err != nil {
			return nil, fmt.Errorf("生成冷对照标识: %w", err)
		}
		req = promptCacheRoundRequest(base, controlIdentity, p, chat, "ctrl", promptCacheControlEcho)
		res, callErr = runPromptCacheRound(ctx, client, req, interval, false)
		failure = result.addRound(promptCacheControl, promptCacheControlEcho, res, callErr)
	}
	return result.finish(started, base.Model, failure), nil
}

func completePromptCacheRound(ctx context.Context, client LLMClient, req llmclient.Request) (*llmclient.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	req.Timeout = min(promptCacheRoundTimeout, time.Until(deadline))
	roundCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	return client.Complete(roundCtx, req)
}

func runPromptCacheRound(ctx context.Context, client LLMClient, req llmclient.Request, interval time.Duration, allowRetry bool) (*llmclient.Response, error) {
	if err := waitPromptCache(ctx, interval); err != nil {
		return nil, err
	}
	res, err := completePromptCacheRound(ctx, client, req)
	if !allowRetry || res == nil || (res.HTTPStatus != http.StatusTooManyRequests && res.ErrorClass != llmclient.ErrorClassRateLimit) ||
		res.RetryAfterSec <= 0 || res.RetryAfterSec > promptCacheMaxRetry {
		return res, err
	}
	delay := time.Duration(res.RetryAfterSec) * time.Second
	// Leave time for the retry itself inside the overall run deadline.
	deadline, _ := ctx.Deadline()
	if time.Until(deadline) <= delay+time.Second || waitPromptCache(ctx, delay) != nil {
		return res, err
	}
	return completePromptCacheRound(ctx, client, req)
}

func waitPromptCache(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var (
	rejectedCacheKey       = rejectedChatField("prompt_cache_key")
	rejectedUsageOption    = rejectedChatField("stream_options")
	exactMaxTokens         = regexp.MustCompile(`\bmax_tokens\b`)
	useMaxCompletionTokens = regexp.MustCompile(
		`\b(?:use|requires?|specify|send|include)[ '"\x60]+max_completion_tokens\b|\bmax_completion_tokens\b['"\x60]? (?:is )?(?:required|must be provided)\b`)
)

func rejectedChatField(field string) *regexp.Regexp {
	name := `\b` + field + `\b`
	return regexp.MustCompile(
		`\b(?:(?:unknown|unrecognized|unsupported|unexpected|invalid)(?: request)?(?: (?:parameter|field|argument)s?(?: supplied)?)?|does not support)[ :'"\x60]+` + name +
			`|` + name + `(?:\.[a-z_]+)?['"\x60]?:? (?:is |are )?(?:not supported|unsupported|not allowed|not permitted|an unknown field)\b`)
}

func (opts *promptCacheChatOptions) downgrade(req llmclient.Request, res *llmclient.Response) []string {
	if res == nil || (res.HTTPStatus != http.StatusBadRequest && res.HTTPStatus != http.StatusUnprocessableEntity) {
		return nil
	}
	param := strings.ToLower(strings.TrimSpace(res.ErrorParam))
	msg := strings.ToLower(res.ErrorMessage)
	var notes []string
	if req.PromptCacheKey != "" && (param == "prompt_cache_key" || (param == "" && rejectedCacheKey.MatchString(msg))) {
		opts.omitKey = true
		notes = append(notes, "chat_drop_prompt_cache_key")
	}
	if !req.DisableStreamOptions && (param == "stream_options" || strings.HasPrefix(param, "stream_options.") ||
		(param == "" && rejectedUsageOption.MatchString(msg))) {
		opts.disableStreamOptions = true
		notes = append(notes, "chat_disable_stream_options")
	}
	missingCompletionLimit := param == "max_completion_tokens" &&
		slices.Contains([]string{"missing", "value_error.missing", "missing_required_parameter"}, res.ErrorCode)
	requestsNewLimit := (param == "max_tokens" || param == "max_completion_tokens" ||
		(param == "" && exactMaxTokens.MatchString(msg))) && useMaxCompletionTokens.MatchString(msg)
	if !req.UseMaxCompletionTokens && (missingCompletionLimit || requestsNewLimit) {
		opts.useMaxCompletionTokens = true
		notes = append(notes, "chat_use_max_completion_tokens")
	}
	return notes
}
