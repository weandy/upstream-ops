package siteops

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	EndpointOpsUpstreamErrors      = "ops_upstream_errors"
	EndpointOpsUpstreamErrorDetail = "ops_upstream_error_detail"
	EndpointOpsRequestErrors       = "ops_request_errors"
	EndpointOpsRequestErrorDetail  = "ops_request_error_detail"

	OpsErrorScopeUpstream = "upstream"
	OpsErrorScopeRequest  = "request"

	opsErrorsMaxPageSize   = 100
	opsErrorsMaxDetailBody = 32 * 1024
)

// OpsErrorsClient 读取目标 Sub2API 实例的上游错误 / 请求错误明细（按需实时代理，不落本地全量库）。
type OpsErrorsClient interface {
	FetchOpsErrors(ctx context.Context, inst TargetEndpoint, q OpsErrorsQuery) (*OpsErrorsPage, UpstreamFetchMeta, error)
	FetchOpsErrorDetail(ctx context.Context, inst TargetEndpoint, scope string, errorID int64) (*OpsErrorDetail, UpstreamFetchMeta, error)
}

// OpsErrorsQuery 上游错误 / 请求错误列表查询条件。
type OpsErrorsQuery struct {
	Scope       string
	TimeRange   string
	StartTime   string
	EndTime     string
	View        string
	Platform    string
	GroupID     *int64
	AccountID   *int64
	StatusCodes string
	Resolved    string
	Query       string
	Page        int
	PageSize    int
}

// OpsErrorItem 单条上游错误 / 请求错误列表项。
type OpsErrorItem struct {
	ID                 int64      `json:"id"`
	CreatedAt          time.Time  `json:"created_at"`
	Phase              string     `json:"phase"`
	Type               string     `json:"type"`
	Owner              string     `json:"error_owner"`
	Source             string     `json:"error_source"`
	Severity           string     `json:"severity"`
	StatusCode         int        `json:"status_code"`
	Platform           string     `json:"platform"`
	Model              string     `json:"model"`
	RequestedModel     string     `json:"requested_model"`
	UpstreamModel      string     `json:"upstream_model"`
	Resolved           bool       `json:"resolved"`
	ResolvedAt         *time.Time `json:"resolved_at,omitempty"`
	ResolvedByUserName string     `json:"resolved_by_user_name,omitempty"`
	ClientRequestID    string     `json:"client_request_id,omitempty"`
	RequestID          string     `json:"request_id,omitempty"`
	Message            string     `json:"message"`
	UserID             *int64     `json:"user_id,omitempty"`
	UserEmail          string     `json:"user_email,omitempty"`
	APIKeyID           *int64     `json:"api_key_id,omitempty"`
	APIKeyName         string     `json:"api_key_name,omitempty"`
	APIKeyDeleted      bool       `json:"api_key_deleted,omitempty"`
	AccountID          *int64     `json:"account_id,omitempty"`
	AccountName        string     `json:"account_name,omitempty"`
	GroupID            *int64     `json:"group_id,omitempty"`
	GroupName          string     `json:"group_name,omitempty"`
	ClientIP           *string    `json:"client_ip,omitempty"`
	RequestPath        string     `json:"request_path,omitempty"`
	InboundEndpoint    string     `json:"inbound_endpoint,omitempty"`
	UpstreamEndpoint   string     `json:"upstream_endpoint,omitempty"`
	Stream             bool       `json:"stream"`
	UserAgent          string     `json:"user_agent,omitempty"`
}

// OpsErrorsPage 上游错误 / 请求错误分页响应。
type OpsErrorsPage struct {
	Scope      string         `json:"scope"`
	Items      []OpsErrorItem `json:"items"`
	Total      int64          `json:"total"`
	Page       int            `json:"page"`
	PageSize   int            `json:"page_size"`
	Pages      int            `json:"pages"`
	ObservedAt string         `json:"observed_at,omitempty"`
}

// OpsErrorDetail 单条上游错误 / 请求错误完整详情。
type OpsErrorDetail struct {
	OpsErrorItem
	ErrorBody            string `json:"error_body,omitempty"`
	UpstreamStatusCode   *int   `json:"upstream_status_code,omitempty"`
	UpstreamErrorMessage string `json:"upstream_error_message,omitempty"`
	UpstreamErrorDetail  string `json:"upstream_error_detail,omitempty"`
	UpstreamErrors       string `json:"upstream_errors,omitempty"`
	AuthLatencyMs        *int64 `json:"auth_latency_ms,omitempty"`
	RoutingLatencyMs     *int64 `json:"routing_latency_ms,omitempty"`
	UpstreamLatencyMs    *int64 `json:"upstream_latency_ms,omitempty"`
	ResponseLatencyMs    *int64 `json:"response_latency_ms,omitempty"`
	TimeToFirstTokenMs   *int64 `json:"time_to_first_token_ms,omitempty"`
	IsBusinessLimited    bool   `json:"is_business_limited,omitempty"`
	APIKeyPrefix         string `json:"api_key_prefix,omitempty"`
}

// AttributionCount 告警归因中的高频计数项。
type AttributionCount struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

// UpstreamErrorAttribution 站点 SLA/上游错误率告警时的轻量归因结果。
type UpstreamErrorAttribution struct {
	SampleCount int                `json:"sample_count"`
	TopStatuses []AttributionCount `json:"top_statuses,omitempty"`
	TopAccounts []AttributionCount `json:"top_accounts,omitempty"`
	TopModels   []AttributionCount `json:"top_models,omitempty"`
	TopMessage  string             `json:"top_message,omitempty"`
	SummaryLine string             `json:"summary_line"`
}

func normalizeOpsErrorScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", OpsErrorScopeUpstream:
		return OpsErrorScopeUpstream, nil
	case OpsErrorScopeRequest:
		return OpsErrorScopeRequest, nil
	default:
		return "", fmt.Errorf("%w: scope", ErrInvalidInput)
	}
}

func normalizeStatusCodesParam(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parts := strings.Split(trimmed, ",")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 999 {
			return "", fmt.Errorf("%w: status_codes", ErrInvalidInput)
		}
		cleaned = append(cleaned, strconv.Itoa(n))
	}
	return strings.Join(cleaned, ","), nil
}

func normalizeOpsTimeRangeParam(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "1h", nil
	case "5m", "30m", "1h", "6h", "24h", "7d", "30d", "today":
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("%w: time_range", ErrInvalidInput)
	}
}

func normalizeOpsViewFilter(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "errors":
		return "errors", nil
	case "excluded", "all":
		return strings.ToLower(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("%w: view", ErrInvalidInput)
	}
}

func normalizeOpsResolvedFilter(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case "1", "true", "yes":
		return "true", nil
	case "0", "false", "no":
		return "false", nil
	default:
		return "", fmt.Errorf("%w: resolved", ErrInvalidInput)
	}
}

func ParseOpsErrorsPage(body []byte) (*OpsErrorsPage, error) {
	var page OpsErrorsPage
	if err := decodeProjection(body, &page); err != nil {
		return nil, err
	}
	if page.Items == nil {
		page.Items = []OpsErrorItem{}
	}
	for i := range page.Items {
		page.Items[i].Message = SanitizeErrorText(page.Items[i].Message, 500)
	}
	if page.Page <= 0 {
		page.Page = 1
	}
	if page.PageSize <= 0 {
		page.PageSize = len(page.Items)
	}
	if page.Pages <= 0 && page.PageSize > 0 && page.Total > 0 {
		page.Pages = int((page.Total + int64(page.PageSize) - 1) / int64(page.PageSize))
	}
	return &page, nil
}

func ParseOpsErrorDetail(body []byte) (*OpsErrorDetail, error) {
	var detail OpsErrorDetail
	if err := decodeProjection(body, &detail); err != nil {
		return nil, err
	}
	detail.Message = SanitizeErrorText(detail.Message, 800)
	detail.ErrorBody = clampTextBytes(detail.ErrorBody, opsErrorsMaxDetailBody)
	detail.UpstreamErrorMessage = SanitizeErrorText(detail.UpstreamErrorMessage, 2000)
	detail.UpstreamErrorDetail = clampTextBytes(detail.UpstreamErrorDetail, opsErrorsMaxDetailBody)
	detail.UpstreamErrors = clampTextBytes(detail.UpstreamErrors, opsErrorsMaxDetailBody)
	return &detail, nil
}

func clampTextBytes(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "...(truncated)"
}

// BuildUpstreamErrorAttribution 将最近采样的上游错误列表归因聚合为高可读的中文摘要，供告警通知与时间线展示。
func BuildUpstreamErrorAttribution(items []OpsErrorItem) *UpstreamErrorAttribution {
	if len(items) == 0 {
		return nil
	}
	statusCounts := make(map[string]int)
	accountCounts := make(map[string]int)
	modelCounts := make(map[string]int)
	msgCounts := make(map[string]int)

	for _, item := range items {
		if item.StatusCode > 0 {
			statusCounts[strconv.Itoa(item.StatusCode)]++
		} else {
			statusCounts["网络/超时"]++
		}
		if item.AccountID != nil && *item.AccountID > 0 {
			label := fmt.Sprintf("账号#%d", *item.AccountID)
			if name := strings.TrimSpace(item.AccountName); name != "" {
				label = fmt.Sprintf("%s(#%d)", SanitizeErrorText(name, 32), *item.AccountID)
			}
			accountCounts[label]++
		}
		model := strings.TrimSpace(item.UpstreamModel)
		if model == "" {
			model = strings.TrimSpace(item.Model)
		}
		if model == "" {
			model = strings.TrimSpace(item.RequestedModel)
		}
		if model != "" {
			modelCounts[SanitizeErrorText(model, 48)]++
		}
		if msg := strings.TrimSpace(SanitizeErrorText(item.Message, 140)); msg != "" {
			msgCounts[msg]++
		}
	}

	topStatuses := topAttributionCounts(statusCounts, 3)
	topAccounts := topAttributionCounts(accountCounts, 3)
	topModels := topAttributionCounts(modelCounts, 2)
	topMsgs := topAttributionCounts(msgCounts, 1)
	topMsg := ""
	if len(topMsgs) > 0 {
		topMsg = topMsgs[0].Label
	}

	var parts []string
	if len(topStatuses) > 0 {
		parts = append(parts, "主因状态码 "+formatAttributionCounts(topStatuses))
	}
	if len(topAccounts) > 0 {
		parts = append(parts, "集中账号 "+formatAttributionCounts(topAccounts))
	}
	if len(topModels) > 0 {
		parts = append(parts, "涉及模型 "+formatAttributionCounts(topModels))
	}
	if topMsg != "" {
		parts = append(parts, "典型报错："+topMsg)
	}
	summary := strings.Join(parts, "；")
	if summary == "" {
		return nil
	}

	return &UpstreamErrorAttribution{
		SampleCount: len(items),
		TopStatuses: topStatuses,
		TopAccounts: topAccounts,
		TopModels:   topModels,
		TopMessage:  topMsg,
		SummaryLine: summary,
	}
}

func topAttributionCounts(counts map[string]int, limit int) []AttributionCount {
	if len(counts) == 0 || limit <= 0 {
		return nil
	}
	out := make([]AttributionCount, 0, len(counts))
	for k, v := range counts {
		out = append(out, AttributionCount{Label: k, Count: v})
	}
	slices.SortFunc(out, func(a, b AttributionCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label))
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func formatAttributionCounts(items []AttributionCount) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf("%s×%d", it.Label, it.Count))
	}
	return strings.Join(parts, "、")
}

func extractAttributionSummary(detailJSON string) string {
	raw := strings.TrimSpace(detailJSON)
	if raw == "" {
		return ""
	}
	var payload struct {
		AttributionSummary string `json:"attribution_summary"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(SanitizeErrorText(payload.AttributionSummary, 320))
}
