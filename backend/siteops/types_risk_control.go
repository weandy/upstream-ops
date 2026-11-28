package siteops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

const (
	EndpointRiskControlConfig     = "risk_control.config"
	EndpointRiskControlLogs       = "risk_control.logs"
	EndpointRiskControlKeyTest    = "risk_control.api_keys.test"
	EndpointRiskControlUnban      = "risk_control.users.unban"
	EndpointRiskControlHashDelete = "risk_control.hashes.delete"
	EndpointRiskControlHashClear  = "risk_control.hashes.clear"

	ErrCodeInstanceDisabled = "SITE_OPS_INSTANCE_DISABLED"
)

var ErrRiskControlInstanceDisabled = errors.New("site-ops instance is disabled")

// RiskControlUpstreamError carries a sanitized upstream HTTP status and message for risk-control operations.
type RiskControlUpstreamError struct {
	HTTPStatus int
	Message    string
}

func (e *RiskControlUpstreamError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.HTTPStatus > 0 {
		return fmt.Sprintf("upstream returned HTTP %d", e.HTTPStatus)
	}
	return errUpstreamStatus.Error()
}

func (e *RiskControlUpstreamError) Unwrap() error { return errUpstreamStatus }

type RiskControlEngineMeta struct {
	Engine        string `json:"engine"`
	Model         string `json:"model"`
	RulesVersion  string `json:"rules_version"`
	SkippedImages int    `json:"skipped_images"`
}

type RiskControlAPIKeyStatus struct {
	Index          int    `json:"index"`
	KeyHash        string `json:"key_hash"`
	Masked         string `json:"masked"`
	Status         string `json:"status"`
	FailureCount   int64  `json:"failure_count"`
	SuccessCount   int64  `json:"success_count"`
	LastError      string `json:"last_error"`
	LastCheckedAt  string `json:"last_checked_at,omitempty"`
	FrozenUntil    string `json:"frozen_until,omitempty"`
	LastLatencyMS  int64  `json:"last_latency_ms"`
	LastHTTPStatus int    `json:"last_http_status"`
	LastTested     bool   `json:"last_tested"`
	Configured     bool   `json:"configured"`
}

type RiskControlAPIKeyLoad struct {
	Index          int    `json:"index"`
	KeyHash        string `json:"key_hash"`
	Masked         string `json:"masked"`
	Status         string `json:"status"`
	Active         int64  `json:"active"`
	Total          int64  `json:"total"`
	Success        int64  `json:"success"`
	Errors         int64  `json:"errors"`
	AvgLatencyMS   int64  `json:"avg_latency_ms"`
	LastLatencyMS  int    `json:"last_latency_ms"`
	LastHTTPStatus int    `json:"last_http_status"`
}

type RiskControlStatus struct {
	Engine                   string                    `json:"engine,omitempty"`
	Enabled                  bool                      `json:"enabled"`
	RiskControlEnabled       bool                      `json:"risk_control_enabled"`
	Mode                     string                    `json:"mode"`
	WorkerCount              int                       `json:"worker_count"`
	MaxWorkers               int                       `json:"max_workers"`
	ActiveWorkers            int                       `json:"active_workers"`
	IdleWorkers              int                       `json:"idle_workers"`
	QueueSize                int64                     `json:"queue_size"`
	QueueLength              int64                     `json:"queue_length"`
	QueueUsagePercent        float64                   `json:"queue_usage_percent"`
	Enqueued                 int64                     `json:"enqueued"`
	Dropped                  int64                     `json:"dropped"`
	Processed                int64                     `json:"processed"`
	Errors                   int64                     `json:"errors"`
	PreBlockActive           int64                     `json:"pre_block_active"`
	PreBlockChecked          int64                     `json:"pre_block_checked"`
	PreBlockAllowed          int64                     `json:"pre_block_allowed"`
	PreBlockBlocked          int64                     `json:"pre_block_blocked"`
	PreBlockErrors           int64                     `json:"pre_block_errors"`
	PreBlockAvgLatencyMS     float64                   `json:"pre_block_avg_latency_ms"`
	PreBlockAPIKeyActive     int64                     `json:"pre_block_api_key_active"`
	PreBlockAPIKeyAvailCount int                       `json:"pre_block_api_key_available_count"`
	PreBlockAPIKeyTotalCalls int64                     `json:"pre_block_api_key_total_calls"`
	PreBlockAPIKeyLoads      []RiskControlAPIKeyLoad   `json:"pre_block_api_key_loads"`
	APIKeyStatuses           []RiskControlAPIKeyStatus `json:"api_key_statuses"`
	FlaggedHashCount         int64                     `json:"flagged_hash_count"`
	LastCleanupAt            string                    `json:"last_cleanup_at,omitempty"`
	LastCleanupDeletedHit    int64                     `json:"last_cleanup_deleted_hit"`
	LastCleanupDeletedNonHit int64                     `json:"last_cleanup_deleted_non_hit"`
	ObservedAt               string                    `json:"observed_at,omitempty"`
}

type RiskControlModelFilter struct {
	Type   string   `json:"type"`
	Models []string `json:"models"`
}

type RiskControlConfig struct {
	Engine                         string                        `json:"engine,omitempty"`
	EngineConfigs                  map[string]*RiskControlConfig `json:"engine_configs,omitempty"`
	Enabled                        bool                          `json:"enabled"`
	Mode                           string                        `json:"mode"`
	BaseURL                        string                        `json:"base_url"`
	Model                          string                        `json:"model"`
	ProxyID                        *int64                        `json:"proxy_id"`
	APIKeyConfigured               bool                          `json:"api_key_configured"`
	APIKeyMasked                   string                        `json:"api_key_masked"`
	APIKeyCount                    int                           `json:"api_key_count"`
	APIKeyMasks                    []string                      `json:"api_key_masks"`
	APIKeyStatuses                 []RiskControlAPIKeyStatus     `json:"api_key_statuses"`
	TimeoutMS                      int                           `json:"timeout_ms"`
	SampleRate                     int                           `json:"sample_rate"`
	AllGroups                      bool                          `json:"all_groups"`
	GroupIDs                       []int64                       `json:"group_ids"`
	RecordNonHits                  bool                          `json:"record_non_hits"`
	Thresholds                     map[string]float64            `json:"thresholds"`
	WorkerCount                    int                           `json:"worker_count"`
	QueueSize                      int                           `json:"queue_size"`
	BlockStatus                    int                           `json:"block_status"`
	BlockMessage                   string                        `json:"block_message"`
	EmailOnHit                     bool                          `json:"email_on_hit"`
	AutoBanEnabled                 bool                          `json:"auto_ban_enabled"`
	BanThreshold                   int                           `json:"ban_threshold"`
	ViolationWindowHours           int                           `json:"violation_window_hours"`
	RetryCount                     int                           `json:"retry_count"`
	HitRetentionDays               int                           `json:"hit_retention_days"`
	NonHitRetentionDays            int                           `json:"non_hit_retention_days"`
	PreHashCheckEnabled            bool                          `json:"pre_hash_check_enabled"`
	BlockedKeywords                []string                      `json:"blocked_keywords"`
	KeywordBlockingMode            string                        `json:"keyword_blocking_mode"`
	ModelFilter                    RiskControlModelFilter        `json:"model_filter"`
	CyberPolicyExcludeFromBanCount bool                          `json:"cyber_policy_exclude_from_ban_count"`
}

type UpdateRiskControlEngineConfigInput struct {
	BaseURL            *string             `json:"base_url,omitempty"`
	Model              *string             `json:"model,omitempty"`
	ProxyID            *int64              `json:"proxy_id,omitempty"`
	APIKeys            *[]string           `json:"api_keys,omitempty"`
	APIKeysMode        string              `json:"api_keys_mode,omitempty"`
	DeleteAPIKeyHashes *[]string           `json:"delete_api_key_hashes,omitempty"`
	ClearAPIKey        bool                `json:"clear_api_key,omitempty"`
	TimeoutMS          *int                `json:"timeout_ms,omitempty"`
	RetryCount         *int                `json:"retry_count,omitempty"`
	Thresholds         *map[string]float64 `json:"thresholds,omitempty"`
}

type UpdateRiskControlConfigInput struct {
	Engine                         *string                                      `json:"engine,omitempty"`
	EngineConfigs                  map[string]UpdateRiskControlEngineConfigInput `json:"engine_configs,omitempty"`
	Enabled                        *bool                                        `json:"enabled,omitempty"`
	Mode                           *string                                      `json:"mode,omitempty"`
	BaseURL                        *string                                      `json:"base_url,omitempty"`
	Model                          *string                                      `json:"model,omitempty"`
	ProxyID                        *int64                                       `json:"proxy_id,omitempty"`
	APIKey                         *string                                      `json:"api_key,omitempty"`
	APIKeys                        *[]string                                    `json:"api_keys,omitempty"`
	APIKeysMode                    string                                       `json:"api_keys_mode,omitempty"`
	DeleteAPIKeyHashes             *[]string                                    `json:"delete_api_key_hashes,omitempty"`
	ClearAPIKey                    bool                                         `json:"clear_api_key,omitempty"`
	TimeoutMS                      *int                                         `json:"timeout_ms,omitempty"`
	SampleRate                     *int                                         `json:"sample_rate,omitempty"`
	AllGroups                      *bool                                        `json:"all_groups,omitempty"`
	GroupIDs                       *[]int64                                     `json:"group_ids,omitempty"`
	RecordNonHits                  *bool                                        `json:"record_non_hits,omitempty"`
	Thresholds                     *map[string]float64                          `json:"thresholds,omitempty"`
	WorkerCount                    *int                                         `json:"worker_count,omitempty"`
	QueueSize                      *int                                         `json:"queue_size,omitempty"`
	BlockStatus                    *int                                         `json:"block_status,omitempty"`
	BlockMessage                   *string                                      `json:"block_message,omitempty"`
	EmailOnHit                     *bool                                        `json:"email_on_hit,omitempty"`
	AutoBanEnabled                 *bool                                        `json:"auto_ban_enabled,omitempty"`
	BanThreshold                   *int                                         `json:"ban_threshold,omitempty"`
	ViolationWindowHours           *int                                         `json:"violation_window_hours,omitempty"`
	RetryCount                     *int                                         `json:"retry_count,omitempty"`
	HitRetentionDays               *int                                         `json:"hit_retention_days,omitempty"`
	NonHitRetentionDays            *int                                         `json:"non_hit_retention_days,omitempty"`
	PreHashCheckEnabled            *bool                                        `json:"pre_hash_check_enabled,omitempty"`
	BlockedKeywords                *[]string                                    `json:"blocked_keywords,omitempty"`
	KeywordBlockingMode            *string                                      `json:"keyword_blocking_mode,omitempty"`
	ModelFilter                    *RiskControlModelFilter                      `json:"model_filter,omitempty"`
	CyberPolicyExcludeFromBanCount *bool                                        `json:"cyber_policy_exclude_from_ban_count,omitempty"`
}

type RiskControlAPIKeyTestInput struct {
	Engine     string              `json:"engine,omitempty"`
	Thresholds *map[string]float64 `json:"thresholds,omitempty"`
	APIKeys    []string            `json:"api_keys,omitempty"`
	BaseURL    string              `json:"base_url,omitempty"`
	Model      string              `json:"model,omitempty"`
	TimeoutMS  int                 `json:"timeout_ms,omitempty"`
	ProxyID    *int64              `json:"proxy_id,omitempty"`
	Prompt     string              `json:"prompt,omitempty"`
	Images     []string            `json:"images,omitempty"`
}

type RiskControlTestAuditResult struct {
	EngineMeta      *RiskControlEngineMeta `json:"engine_meta,omitempty"`
	Flagged         bool                   `json:"flagged"`
	HighestCategory string                 `json:"highest_category"`
	HighestScore    float64                `json:"highest_score"`
	CompositeScore  float64                `json:"composite_score"`
	CategoryScores  map[string]float64     `json:"category_scores"`
	Thresholds      map[string]float64     `json:"thresholds"`
}

type RiskControlAPIKeyTestResult struct {
	Items       []RiskControlAPIKeyStatus   `json:"items"`
	AuditResult *RiskControlTestAuditResult `json:"audit_result,omitempty"`
	ImageCount  int                         `json:"image_count"`
}

type RiskControlLog struct {
	EngineMeta        *RiskControlEngineMeta `json:"engine_meta,omitempty"`
	ID                int64                  `json:"id"`
	RequestID         string                 `json:"request_id"`
	UserID            *int64                 `json:"user_id"`
	UserEmail         string                 `json:"user_email"`
	APIKeyID          *int64                 `json:"api_key_id"`
	APIKeyName        string                 `json:"api_key_name"`
	GroupID           *int64                 `json:"group_id"`
	GroupName         string                 `json:"group_name"`
	Endpoint          string                 `json:"endpoint"`
	Provider          string                 `json:"provider"`
	Model             string                 `json:"model"`
	Mode              string                 `json:"mode"`
	Action            string                 `json:"action"`
	Flagged           bool                   `json:"flagged"`
	HighestCategory   string                 `json:"highest_category"`
	HighestScore      float64                `json:"highest_score"`
	MatchedKeyword    string                 `json:"matched_keyword"`
	CategoryScores    map[string]float64     `json:"category_scores"`
	ThresholdSnapshot map[string]float64     `json:"threshold_snapshot"`
	InputExcerpt      string                 `json:"input_excerpt"`
	InputHash         string                 `json:"input_hash,omitempty"`
	UpstreamLatencyMS *int64                 `json:"upstream_latency_ms"`
	Error             string                 `json:"error"`
	ViolationCount    int64                  `json:"violation_count"`
	AutoBanned        bool                   `json:"auto_banned"`
	EmailSent         bool                   `json:"email_sent"`
	UserStatus        string                 `json:"user_status"`
	QueueDelayMS      *int64                 `json:"queue_delay_ms"`
	CreatedAt         string                 `json:"created_at"`
}

type RiskControlLogsQuery struct {
	Page     int
	PageSize int
	Result   string
	GroupID  *int64
	Endpoint string
	Search   string
	From     string
	To       string
}

type RiskControlLogsPage struct {
	Items    []RiskControlLog `json:"items"`
	Total    int64            `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"page_size"`
	Pages    int64            `json:"pages"`
}

type RiskControlUnbanResult struct {
	UserID int64  `json:"user_id"`
	Status string `json:"status"`
}

type RiskControlDeleteHashInput struct {
	InputHash string `json:"input_hash"`
}

type RiskControlDeleteHashResult struct {
	InputHash string `json:"input_hash"`
	Deleted   bool   `json:"deleted"`
}

type RiskControlClearHashesResult struct {
	Deleted int64 `json:"deleted"`
}

type RiskControlClient interface {
	FetchRiskControlRuntimeStatus(ctx context.Context, inst TargetEndpoint) (*RiskControlStatus, UpstreamFetchMeta, error)
	FetchRiskControlConfig(ctx context.Context, inst TargetEndpoint) (*RiskControlConfig, UpstreamFetchMeta, error)
	UpdateRiskControlConfig(ctx context.Context, inst TargetEndpoint, in UpdateRiskControlConfigInput) (*RiskControlConfig, UpstreamFetchMeta, error)
	TestRiskControlAPIKeys(ctx context.Context, inst TargetEndpoint, in RiskControlAPIKeyTestInput) (*RiskControlAPIKeyTestResult, UpstreamFetchMeta, error)
	FetchRiskControlLogs(ctx context.Context, inst TargetEndpoint, q RiskControlLogsQuery) (*RiskControlLogsPage, UpstreamFetchMeta, error)
	UnbanRiskControlUser(ctx context.Context, inst TargetEndpoint, userID int64) (*RiskControlUnbanResult, UpstreamFetchMeta, error)
	DeleteRiskControlHash(ctx context.Context, inst TargetEndpoint, inputHash string) (*RiskControlDeleteHashResult, UpstreamFetchMeta, error)
	ClearRiskControlHashes(ctx context.Context, inst TargetEndpoint) (*RiskControlClearHashesResult, UpstreamFetchMeta, error)
}

func sanitizeRiskControlObject(raw []byte) ([]byte, error) {
	data, err := decodeEnvelopeData(raw)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return nil, errInvalidPayload
	}
	return data, nil
}

func normalizeRiskControlAPIKeyStatuses(items []RiskControlAPIKeyStatus) []RiskControlAPIKeyStatus {
	if items == nil {
		return []RiskControlAPIKeyStatus{}
	}
	out := make([]RiskControlAPIKeyStatus, len(items))
	copy(out, items)
	for i := range out {
		out[i].LastError = SanitizeErrorText(out[i].LastError, 240)
	}
	return out
}

func normalizeRiskControlConfig(cfg *RiskControlConfig) {
	if cfg == nil {
		return
	}
	cfg.APIKeyStatuses = normalizeRiskControlAPIKeyStatuses(cfg.APIKeyStatuses)
	if cfg.APIKeyMasks == nil {
		cfg.APIKeyMasks = []string{}
	}
	if cfg.GroupIDs == nil {
		cfg.GroupIDs = []int64{}
	}
	if cfg.BlockedKeywords == nil {
		cfg.BlockedKeywords = []string{}
	}
	if cfg.ModelFilter.Models == nil {
		cfg.ModelFilter.Models = []string{}
	}
	if cfg.Thresholds == nil {
		cfg.Thresholds = map[string]float64{}
	} else {
		cfg.Thresholds = maps.Clone(cfg.Thresholds)
	}
	for _, sub := range cfg.EngineConfigs {
		normalizeRiskControlConfig(sub)
	}
}

func ParseRiskControlRuntimeStatus(raw []byte) (*RiskControlStatus, error) {
	data, err := sanitizeRiskControlObject(raw)
	if err != nil {
		return nil, err
	}
	var out RiskControlStatus
	if json.Unmarshal(data, &out) != nil {
		return nil, errInvalidPayload
	}
	if out.PreBlockAPIKeyLoads == nil {
		out.PreBlockAPIKeyLoads = []RiskControlAPIKeyLoad{}
	}
	out.APIKeyStatuses = normalizeRiskControlAPIKeyStatuses(out.APIKeyStatuses)
	return &out, nil
}

func ParseRiskControlConfig(raw []byte) (*RiskControlConfig, error) {
	data, err := sanitizeRiskControlObject(raw)
	if err != nil {
		return nil, err
	}
	var out RiskControlConfig
	if json.Unmarshal(data, &out) != nil {
		return nil, errInvalidPayload
	}
	normalizeRiskControlConfig(&out)
	return &out, nil
}

func ParseRiskControlAPIKeyTestResult(raw []byte) (*RiskControlAPIKeyTestResult, error) {
	data, err := sanitizeRiskControlObject(raw)
	if err != nil {
		return nil, err
	}
	var out RiskControlAPIKeyTestResult
	if json.Unmarshal(data, &out) != nil {
		return nil, errInvalidPayload
	}
	out.Items = normalizeRiskControlAPIKeyStatuses(out.Items)
	if out.AuditResult != nil {
		if out.AuditResult.CategoryScores == nil {
			out.AuditResult.CategoryScores = map[string]float64{}
		}
		if out.AuditResult.Thresholds == nil {
			out.AuditResult.Thresholds = map[string]float64{}
		}
	}
	return &out, nil
}

func ParseRiskControlLogsPage(raw []byte) (*RiskControlLogsPage, error) {
	data, err := decodeEnvelopeData(raw)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(data)
	out := &RiskControlLogsPage{Items: []RiskControlLog{}, Page: 1, PageSize: 20}
	if len(data) == 0 {
		return nil, errInvalidPayload
	}
	if data[0] == '[' {
		var items []RiskControlLog
		if json.Unmarshal(data, &items) != nil {
			return nil, errInvalidPayload
		}
		if items != nil {
			out.Items = items
		}
		out.Total = int64(len(out.Items))
	} else if data[0] == '{' {
		if json.Unmarshal(data, out) != nil {
			return nil, errInvalidPayload
		}
		if out.Items == nil {
			out.Items = []RiskControlLog{}
		}
	} else {
		return nil, errInvalidPayload
	}
	if out.Page <= 0 {
		out.Page = 1
	}
	if out.PageSize <= 0 {
		out.PageSize = 20
	}
	if out.Pages == 0 && out.Total > 0 {
		out.Pages = (out.Total + int64(out.PageSize) - 1) / int64(out.PageSize)
	}
	for i := range out.Items {
		item := &out.Items[i]
		item.Error = SanitizeErrorText(item.Error, 240)
		if item.CategoryScores == nil {
			item.CategoryScores = map[string]float64{}
		}
		if item.ThresholdSnapshot == nil {
			item.ThresholdSnapshot = map[string]float64{}
		}
	}
	return out, nil
}

func ParseRiskControlUnbanResult(raw []byte) (*RiskControlUnbanResult, error) {
	data, err := sanitizeRiskControlObject(raw)
	if err != nil {
		return nil, err
	}
	var out RiskControlUnbanResult
	if json.Unmarshal(data, &out) != nil {
		return nil, errInvalidPayload
	}
	if out.UserID <= 0 {
		return nil, errInvalidPayload
	}
	return &out, nil
}

func ParseRiskControlDeleteHashResult(raw []byte) (*RiskControlDeleteHashResult, error) {
	data, err := sanitizeRiskControlObject(raw)
	if err != nil {
		return nil, err
	}
	var out RiskControlDeleteHashResult
	if json.Unmarshal(data, &out) != nil {
		return nil, errInvalidPayload
	}
	return &out, nil
}

func ParseRiskControlClearHashesResult(raw []byte) (*RiskControlClearHashesResult, error) {
	data, err := sanitizeRiskControlObject(raw)
	if err != nil {
		return nil, err
	}
	var out RiskControlClearHashesResult
	if json.Unmarshal(data, &out) != nil {
		return nil, errInvalidPayload
	}
	return &out, nil
}
