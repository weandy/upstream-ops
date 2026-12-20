// Package llmclient 提供面向外挂主动测活与模型智力监测的独立三协议流式客户端。
// 支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 三种上游协议。
package llmclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	// MaxCaptureBytes 限制提取后的正文与思考内容之和，不计入 SSE 协议开销。
	MaxCaptureBytes = 2 << 20
	// 非流式 JSON 需要整包解码。SSE 逐事件解析，只限制单行和单个事件。
	maxJSONBytes     = 2 << 20
	maxSSEEventBytes = 8 << 20
	// DefaultTimeout 默认单次请求超时时间。
	DefaultTimeout = 60 * time.Second
	// DefaultUserAgent 缺省 User-Agent。
	DefaultUserAgent = "upstream-ops-probe/1.0"
	// DefaultAnthropicVersion Anthropic 协议默认版本头。
	DefaultAnthropicVersion = "2023-06-01"
)

// 错误分类常量，供测活统计与告警策略消费。
const (
	ErrorClassOK         = "ok"
	ErrorClassTimeout    = "timeout"
	ErrorClassRateLimit  = "rate_limit"
	ErrorClassAuth       = "auth"
	ErrorClassConfig     = "config"
	ErrorClassUpstream   = "upstream"
	ErrorClassNetwork    = "network"
	ErrorClassTruncated  = "truncated"
	ErrorClassLocalLimit = "local_limit"
)

var (
	errLocalLimit   = errors.New("本地读取保护上限")
	errJSONLimit    = fmt.Errorf("%w：JSON 响应超过 %d MiB", errLocalLimit, maxJSONBytes>>20)
	errSSELimit     = fmt.Errorf("%w：SSE 单行或单个事件超过 %d MiB", errLocalLimit, maxSSEEventBytes>>20)
	errCaptureLimit = fmt.Errorf("%w：正文和思考内容合计超过 %d MiB", errLocalLimit, MaxCaptureBytes>>20)
)

// Endpoint 通用上游连接信息（用于拉取模型等非推理调用）。
type Endpoint struct {
	BaseURL      string
	APIKey       string
	AuthStyle    string
	UserAgent    string
	ExtraHeaders map[string]string
	ProxyURL     string
	Timeout      time.Duration
}

// Request 一次流式模型探测请求参数。
type Request struct {
	BaseURL                 string
	APIKey                  string
	Protocol                string
	AuthStyle               string
	Model                   string
	SystemPrompt            string
	Prompt                  string
	ReasoningEffort         string
	MaxTokens               int
	ExplicitMaxTokens       bool // Keep a configured probe budget as the total output limit.
	Temperature             *float64
	UserAgent               string
	ExtraHeaders            map[string]string
	ProxyURL                string
	Timeout                 time.Duration
	SystemBlocks            []ContentBlock
	Turns                   []Turn
	PromptCacheKey          string
	Store                   *bool
	AnthropicMetadataUserID string
	DisableStreamOptions    bool
	UseMaxCompletionTokens  bool
}

// ContentBlock is text with an optional Anthropic cache breakpoint.
type ContentBlock struct {
	Text         string
	CacheControl *CacheControl
}

type CacheControl struct {
	Type string `json:"type"`
}

type Turn struct {
	Role   string
	Blocks []ContentBlock
}

// Response 一次探测的结构化结果（含延迟、首字、速率与思考分离文本）。
type Response struct {
	HeadersMS              int64     `json:"headers_ms,omitempty"`
	ServiceTier            string    `json:"service_tier,omitempty"`
	RequestIDShape         string    `json:"request_id_shape,omitempty"`
	Content                string    `json:"content"`
	Reasoning              string    `json:"reasoning,omitempty"`
	Complete               bool      `json:"complete"`
	FinishReason           string    `json:"finish_reason,omitempty"`
	HTTPStatus             int       `json:"http_status"`
	FirstTokenMS           int64     `json:"first_token_ms"`
	FirstVisibleTextMS     int64     `json:"first_visible_text_ms,omitempty"`
	LatencyMS              int64     `json:"latency_ms"`
	FirstVisibleAt         time.Time `json:"-"`
	LastVisibleAt          time.Time `json:"-"`
	VisibleChunkCount      int       `json:"visible_chunk_count"`
	VisibleBytes           int       `json:"visible_bytes"`
	VisibleTokens          int       `json:"visible_tokens"`
	VisibleSpanUS          int64     `json:"visible_span_us"`
	Peak200Ratio           float64   `json:"peak200_ratio"`
	DeliveryGroupCount     int       `json:"delivery_group_count"`
	SteadySpanUS           int64     `json:"steady_span_us"`
	SteadyActiveBuckets    int       `json:"steady_active_buckets"`
	Sub5msBurstRatio       float64   `json:"sub5ms_burst_ratio"`
	MaxGapUS               int64     `json:"max_gap_us"`
	ITLP50MS               float64   `json:"itl_p50_ms"`
	StreamVerdict          string    `json:"stream_verdict,omitempty"`
	TPSQuality             string    `json:"tps_quality,omitempty"`
	FirstVisibleBytes      int       `json:"-"`
	MaxVisibleChunkBytes   int       `json:"-"`
	TPSInvalidReason       string    `json:"tps_invalid_reason,omitempty"`
	GenerationMS           int64     `json:"generation_ms"`
	InputTokens            int       `json:"input_tokens"`
	OutputTokens           int       `json:"output_tokens"`
	UsageEstimated         bool      `json:"usage_estimated,omitempty"`
	UsageReported          bool      `json:"usage_reported"`
	CacheReadFieldPresent  bool      `json:"cache_read_field_present"`
	CacheWriteFieldPresent bool      `json:"cache_write_field_present"`
	CacheReadTokens        int       `json:"cache_read_tokens"`
	CacheCreationTokens    int       `json:"cache_creation_tokens"`
	CacheCreation5mTokens  int       `json:"cache_creation_5m_tokens"`
	CacheCreation1hTokens  int       `json:"cache_creation_1h_tokens"`
	ReasoningTokens        int       `json:"reasoning_tokens"`
	StreamBuffered         bool      `json:"stream_buffered"`
	TPS                    float64   `json:"tps"`
	ErrorClass             string    `json:"error_class"`
	ErrorMessage           string    `json:"error_message,omitempty"`
	ErrorParam             string    `json:"-"`
	ErrorCode              string    `json:"-"`
	RetryAfterSec          int       `json:"retry_after_sec,omitempty"`

	visibleReads     []visibleRead
	steadyInnerRatio float64
}

// Client 三协议流式客户端。
type Client struct {
	baseTransport *http.Transport
	scoped        bool
}

// New 创建客户端实例。
func New() *Client {
	return &Client{
		baseTransport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:          64,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ExpectContinueTimeout: 2 * time.Second,
		},
	}
}

func (c *Client) newTransport(proxyURL string) (*http.Transport, error) {
	tr := c.baseTransport.Clone()
	if raw := strings.TrimSpace(proxyURL); raw != "" {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy url: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return tr, nil
}

// NewScopedSession shares a transport at a fixed proxy URL for one probe run.
// Each request still has its own context and timeout.
func (c *Client) NewScopedSession(proxyURL string) (*Client, error) {
	tr, err := c.newTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	return &Client{baseTransport: tr, scoped: true}, nil
}

func (c *Client) CloseIdleConnections() {
	c.baseTransport.CloseIdleConnections()
}

// HTTPClient 复用监测请求的代理与连接配置，由调用方负责关闭空闲连接。
func (c *Client) HTTPClient(proxyURL string, timeout time.Duration) (*http.Client, error) {
	tr := c.baseTransport
	if !c.scoped {
		var err error
		tr, err = c.newTransport(proxyURL)
		if err != nil {
			return nil, err
		}
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

// ListModels 调用 GET /v1/models 拉取上游可用模型 ID 列表。
func (c *Client) ListModels(ctx context.Context, ep Endpoint) ([]string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	if baseURL == "" {
		return nil, errors.New("base_url is required")
	}
	targetURL := joinEndpointPath(baseURL, "/v1/models")
	timeout := ep.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	hc, err := c.HTTPClient(ep.ProxyURL, timeout)
	if err != nil {
		return nil, err
	}
	if !c.scoped {
		defer hc.CloseIdleConnections()
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	applyAuthHeaders(httpReq, ep.APIKey, ep.AuthStyle, storage.ProbeProtocolOpenAIChat)
	applyCommonHeaders(httpReq, ep.UserAgent, ep.ExtraHeaders)

	resp, err := hc.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	rawBody, err := readJSONBody(resp.Body, 0)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, extractErrorMessage(rawBody, resp.Status))
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}
	out := make([]string, 0, len(parsed.Data))
	seen := make(map[string]struct{}, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// Complete 向目标模型发送流式推理请求并采集完整性能与文本结果。
func (c *Client) Complete(ctx context.Context, req Request) (response *Response, requestErr error) {
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if baseURL == "" {
		return &Response{ErrorClass: ErrorClassConfig, ErrorMessage: "base_url is required"}, errors.New("base_url is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return &Response{ErrorClass: ErrorClassConfig, ErrorMessage: "model is required"}, errors.New("model is required")
	}

	proto := normalizeProtocol(req.Protocol)
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	hc, err := c.HTTPClient(req.ProxyURL, timeout)
	if err != nil {
		return &Response{ErrorClass: ErrorClassConfig, ErrorMessage: err.Error()}, err
	}
	if !c.scoped {
		defer hc.CloseIdleConnections()
	}

	endpointPath, payload, err := buildRequestBody(proto, req)
	if err != nil {
		return &Response{ErrorClass: ErrorClassConfig, ErrorMessage: err.Error()}, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	targetURL := joinEndpointPath(baseURL, endpointPath)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return &Response{ErrorClass: ErrorClassConfig, ErrorMessage: err.Error()}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json")
	httpReq.Header.Set("Accept-Encoding", "identity")
	applyAuthHeaders(httpReq, req.APIKey, req.AuthStyle, proto)
	applyCommonHeaders(httpReq, req.UserAgent, req.ExtraHeaders)
	if proto == storage.ProbeProtocolAnthropic && httpReq.Header.Get("anthropic-version") == "" {
		httpReq.Header.Set("anthropic-version", DefaultAnthropicVersion)
	}

	if meter, ok := ctx.Value(meterKey{}).(RequestMeter); ok {
		if err := reqCtx.Err(); err != nil {
			return nil, err
		}
		after, err := meter.BeforeRequest(requestInfo(req, proto, payload))
		if err != nil {
			return nil, err
		}
		defer func() { after(response, requestErr) }()
	}
	started := time.Now()
	httpResp, err := hc.Do(httpReq)
	if err != nil {
		latency := time.Since(started).Milliseconds()
		errClass := classifyTransportError(err)
		return &Response{
			LatencyMS:    latency,
			ErrorClass:   errClass,
			ErrorMessage: truncateString(err.Error(), 500),
		}, err
	}
	headersMS := max(1, time.Since(started).Milliseconds())
	defer httpResp.Body.Close()
	shape := requestIDShape(httpResp.Header)

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(httpResp.Body, 64*1024))
		latency := time.Since(started).Milliseconds()
		errClass := classifyHTTPStatus(httpResp.StatusCode)
		msg := redactEchoedValues(extractErrorMessage(errBody, httpResp.Status), httpResp.Header, req.APIKey)
		param, code := extractHTTPErrorFields(errBody)
		res := &Response{
			HeadersMS:      headersMS,
			RequestIDShape: shape,
			HTTPStatus:     httpResp.StatusCode,
			LatencyMS:      latency,
			ErrorClass:     errClass,
			ErrorMessage:   msg,
			ErrorParam:     param,
			ErrorCode:      code,
			RetryAfterSec:  parseRetryAfterSeconds(httpResp.Header.Get("Retry-After"), time.Now()),
		}
		return res, fmt.Errorf("HTTP %d: %s", httpResp.StatusCode, msg)
	}

	contentType := strings.ToLower(httpResp.Header.Get("Content-Type"))
	var res *Response
	if strings.Contains(contentType, "text/event-stream") {
		res, err = readSSEStream(httpResp.Body, proto, started, false)
	} else {
		res, err = readFallbackResponse(httpResp.Body, proto, started)
	}
	if res == nil {
		res = &Response{LatencyMS: time.Since(started).Milliseconds()}
	}
	res.HeadersMS = headersMS
	res.RequestIDShape = shape
	res.ErrorMessage = redactEchoedValues(res.ErrorMessage, httpResp.Header, req.APIKey)
	if redactEchoedValues(res.ServiceTier, httpResp.Header, req.APIKey) != res.ServiceTier {
		res.ServiceTier = ""
	}
	res.HTTPStatus = httpResp.StatusCode
	if err != nil {
		if res.ErrorClass == "" {
			res.ErrorClass = classifyTransportError(err)
		}
		if res.ErrorMessage == "" {
			res.ErrorMessage = truncateString(err.Error(), 500)
		}
		return res, err
	}

	finalizeResponseMetrics(res)
	return res, nil
}

var (
	uuidPattern  = regexp.MustCompile("^[[:xdigit:]]{8}(-[[:xdigit:]]{4}){3}-[[:xdigit:]]{12}$")
	hex32Pattern = regexp.MustCompile("^[[:xdigit:]]{32}$")
)

// 部分网关在错误正文中回显请求标识或凭证。
func redactEchoedValues(value string, header http.Header, apiKey string) string {
	if value == "" {
		return ""
	}
	for _, raw := range []string{apiKey, header.Get("X-Request-ID"), header.Get("X-OneAPI-Request-ID")} {
		if raw != "" {
			value = strings.ReplaceAll(value, raw, "[redacted]")
		}
	}
	return value
}

func requestIDShape(header http.Header) string {
	id := strings.TrimSpace(header.Get("X-Request-ID"))
	if id == "" {
		id = strings.TrimSpace(header.Get("X-OneAPI-Request-ID"))
	}
	switch {
	case id == "":
		return ""
	case uuidPattern.MatchString(id):
		return "uuid"
	case strings.HasPrefix(id, "req_"):
		return "req_ts"
	case hex32Pattern.MatchString(id):
		return "hex32"
	default:
		return "other"
	}
}

// 未声明 SSE 的上游也可能返回事件流。在整包读取前识别，保留原有的保守测速口径。
func readFallbackResponse(body io.Reader, proto string, started time.Time) (*Response, error) {
	r := bufio.NewReader(body)
	skipped := 0
	for {
		prefix, err := r.Peek(len("event:"))
		if err != nil && err != io.EOF {
			return nil, err
		}
		space := len(prefix) - len(bytes.TrimLeft(prefix, " \t\r\n"))
		if space == 0 {
			if looksLikeSSE(prefix) {
				return readSSEStream(r, proto, started, true)
			}
			break
		}
		skipped += space
		if skipped > maxJSONBytes {
			return nil, errJSONLimit
		}
		r.Discard(space)
	}
	raw, err := readJSONBody(r, skipped)
	if err != nil {
		return nil, err
	}
	return parseNonStreamJSON(raw, proto, started), nil
}

func readJSONBody(r io.Reader, skipped int) ([]byte, error) {
	remaining := maxJSONBytes - skipped
	raw, err := io.ReadAll(io.LimitReader(r, int64(remaining)+1))
	if len(raw) > remaining {
		return nil, errJSONLimit
	}
	return raw, err
}

func normalizeProtocol(proto string) string {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case storage.ProbeProtocolOpenAIResponses, "responses":
		return storage.ProbeProtocolOpenAIResponses
	case storage.ProbeProtocolAnthropic, "claude":
		return storage.ProbeProtocolAnthropic
	default:
		return storage.ProbeProtocolOpenAIChat
	}
}

func normalizeReasoningEffort(effort string) string {
	e := strings.ToLower(strings.TrimSpace(effort))
	switch e {
	case "", "omit":
		return ""
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return e
	default:
		return e
	}
}

// anthropicUsesManualThinking 判断目标 Claude 模型是否属于旧代手动 budget_tokens 架构（3.7 / 4.0–4.5）。
// Claude 4.6+ / 5.x 起改为 Adaptive Thinking + output_config.effort，传入 budget_tokens 会触发 400。
func anthropicUsesManualThinking(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, token := range []string{
		"3-7", "3.7",
		"4-0", "4.0",
		"4-1", "4.1",
		"4-2", "4.2",
		"4-5", "4.5",
		"-4-2025",
	} {
		if strings.Contains(m, token) {
			return true
		}
	}
	return false
}

// applyAnthropicReasoning 将统一的 reasoning_effort 映射为 Anthropic /v1/messages 参数。
// 返回值表示是否启用了 thinking（启用时 Anthropic 要求不传非 1.0 的 temperature）。
func applyAnthropicReasoning(body map[string]any, model, effort string, maxTokens int, explicitMaxTokens bool) (bool, error) {
	if effort == "" {
		return false, nil
	}
	if effort == "none" {
		body["thinking"] = map[string]any{"type": "disabled"}
		return false, nil
	}

	if anthropicUsesManualThinking(model) {
		const minThinkingBudget = 1024
		budget := 4096
		switch effort {
		case "minimal":
			budget = minThinkingBudget
		case "low":
			budget = 2048
		case "medium":
			budget = 4096
		case "high":
			budget = 8192
		case "xhigh":
			budget = 16384
		case "max":
			budget = 24576
		}
		// Anthropic 严格要求 max_tokens > thinking.budget_tokens。
		if maxTokens <= budget {
			if !explicitMaxTokens {
				body["max_tokens"] = budget + minThinkingBudget
			} else {
				if maxTokens <= minThinkingBudget {
					return false, fmt.Errorf("Anthropic manual thinking requires max_tokens greater than %d", minThinkingBudget)
				}
				budget = max(minThinkingBudget, maxTokens-minThinkingBudget)
			}
		}
		body["thinking"] = map[string]any{
			"type":          "enabled",
			"budget_tokens": budget,
		}
		return true, nil
	}

	// Claude 4.6+ / 5.x：Adaptive Thinking + output_config.effort。
	mappedEffort := effort
	if mappedEffort == "minimal" {
		mappedEffort = "low"
	}
	body["thinking"] = map[string]any{"type": "adaptive"}
	body["output_config"] = map[string]any{"effort": mappedEffort}
	return true, nil
}

func buildRequestBody(proto string, req Request) (string, []byte, error) {
	effort := normalizeReasoningEffort(req.ReasoningEffort)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1024
	}

	switch proto {
	case storage.ProbeProtocolOpenAIResponses:
		body := map[string]any{
			"model":             strings.TrimSpace(req.Model),
			"stream":            true,
			"input":             req.Prompt,
			"max_output_tokens": maxTokens,
		}
		if len(req.Turns) > 0 {
			body["input"] = requestTurns(proto, req.Turns)
		}
		if instructions := requestSystemText(req); strings.TrimSpace(instructions) != "" {
			body["instructions"] = instructions
		}
		if req.PromptCacheKey != "" {
			body["prompt_cache_key"] = req.PromptCacheKey
		}
		if req.Store != nil {
			body["store"] = *req.Store
		}
		if effort != "" {
			body["reasoning"] = map[string]any{"effort": effort}
		}
		if req.Temperature != nil {
			body["temperature"] = *req.Temperature
		}
		raw, err := json.Marshal(body)
		return "/v1/responses", raw, err

	case storage.ProbeProtocolAnthropic:
		body := map[string]any{
			"model":      strings.TrimSpace(req.Model),
			"stream":     true,
			"max_tokens": maxTokens,
			"messages": []map[string]any{
				{"role": "user", "content": req.Prompt},
			},
		}
		if len(req.Turns) > 0 {
			body["messages"] = requestTurns(proto, req.Turns)
		}
		if len(req.SystemBlocks) > 0 {
			body["system"] = requestTextBlocks(req.SystemBlocks, "text", true)
		} else if strings.TrimSpace(req.SystemPrompt) != "" {
			body["system"] = req.SystemPrompt
		}
		if req.AnthropicMetadataUserID != "" {
			body["metadata"] = map[string]string{"user_id": req.AnthropicMetadataUserID}
		}
		thinkingEnabled, err := applyAnthropicReasoning(body, req.Model, effort, maxTokens, req.ExplicitMaxTokens)
		if err != nil {
			return "", nil, err
		}
		if req.Temperature != nil && !thinkingEnabled {
			body["temperature"] = *req.Temperature
		}
		raw, err := json.Marshal(body)
		return "/v1/messages", raw, err

	default:
		messages := make([]map[string]any, 0, 2)
		if system := requestSystemText(req); strings.TrimSpace(system) != "" {
			messages = append(messages, map[string]any{"role": "system", "content": system})
		}
		if len(req.Turns) > 0 {
			messages = append(messages, requestTurns(proto, req.Turns)...)
		} else {
			messages = append(messages, map[string]any{"role": "user", "content": req.Prompt})
		}
		body := map[string]any{
			"model":    strings.TrimSpace(req.Model),
			"stream":   true,
			"messages": messages,
		}
		if !req.DisableStreamOptions {
			body["stream_options"] = map[string]any{"include_usage": true}
		}
		if req.UseMaxCompletionTokens {
			body["max_completion_tokens"] = maxTokens
		} else {
			body["max_tokens"] = maxTokens
		}
		if req.PromptCacheKey != "" {
			body["prompt_cache_key"] = req.PromptCacheKey
		}
		if req.Store != nil {
			body["store"] = *req.Store
		}
		if effort != "" {
			body["reasoning_effort"] = effort
		}
		if req.Temperature != nil {
			body["temperature"] = *req.Temperature
		}
		raw, err := json.Marshal(body)
		return "/v1/chat/completions", raw, err
	}
}

func requestSystemText(req Request) string {
	if len(req.SystemBlocks) == 0 {
		return req.SystemPrompt
	}
	return joinBlockText(req.SystemBlocks)
}

func joinBlockText(blocks []ContentBlock) string {
	var text strings.Builder
	for _, block := range blocks {
		text.WriteString(block.Text)
	}
	return text.String()
}

type requestTextBlock struct {
	Type         string        `json:"type"`
	Text         string        `json:"text"`
	CacheControl *CacheControl `json:"cache_control,omitempty"`
}

func requestTextBlocks(blocks []ContentBlock, textType string, useCacheControl bool) []requestTextBlock {
	out := make([]requestTextBlock, 0, len(blocks))
	for _, block := range blocks {
		part := requestTextBlock{Type: textType, Text: block.Text}
		if useCacheControl {
			part.CacheControl = block.CacheControl
		}
		out = append(out, part)
	}
	return out
}

func requestTurns(proto string, turns []Turn) []map[string]any {
	out := make([]map[string]any, 0, len(turns))
	for _, turn := range turns {
		message := map[string]any{"role": turn.Role}
		switch proto {
		case storage.ProbeProtocolAnthropic:
			message["content"] = requestTextBlocks(turn.Blocks, "text", true)
		case storage.ProbeProtocolOpenAIResponses:
			textType := "input_text"
			if turn.Role == "assistant" {
				textType = "output_text"
			}
			message["type"] = "message"
			message["content"] = requestTextBlocks(turn.Blocks, textType, false)
		default:
			message["content"] = joinBlockText(turn.Blocks)
		}
		out = append(out, message)
	}
	return out
}

func joinEndpointPath(baseURL, path string) string {
	base := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(base, "/v1") && strings.HasPrefix(path, "/v1/") {
		return base + strings.TrimPrefix(path, "/v1")
	}
	return base + path
}

func applyAuthHeaders(req *http.Request, apiKey, authStyle, proto string) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return
	}
	style := strings.ToLower(strings.TrimSpace(authStyle))
	if style == "" {
		if proto == storage.ProbeProtocolAnthropic {
			style = storage.GatewayProviderAuthXAPIKey
		} else {
			style = storage.GatewayProviderAuthBearer
		}
	}
	switch style {
	case storage.GatewayProviderAuthXAPIKey:
		req.Header.Set("x-api-key", key)
	case storage.GatewayProviderAuthBoth:
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("x-api-key", key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
}

func applyCommonHeaders(req *http.Request, ua string, extra map[string]string) {
	agent := strings.TrimSpace(ua)
	if agent == "" {
		agent = DefaultUserAgent
	}
	req.Header.Set("User-Agent", agent)
	for k, v := range CloneExtraHeaders(extra) {
		if k == "authorization" || k == "x-api-key" || k == "content-length" || k == "host" {
			continue
		}
		req.Header.Set(k, v)
	}
}

// CloneExtraHeaders copies and folds header names for case-insensitive edits.
func CloneExtraHeaders(extra map[string]string) map[string]string {
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if name := strings.ToLower(strings.TrimSpace(key)); name != "" {
			out[name] = extra[key]
		}
	}
	return out
}

func parseRetryAfterSeconds(raw string, now time.Time) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs > 86400 {
			return 86400
		}
		return secs
	}
	if t, err := http.ParseTime(s); err == nil {
		delay := t.Sub(now)
		if delay <= 0 {
			return 0
		}
		if delay >= 24*time.Hour {
			return 86400
		}
		return int((delay + time.Second - 1) / time.Second)
	}
	return 0
}
