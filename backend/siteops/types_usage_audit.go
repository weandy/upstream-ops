package siteops

import (
	"context"
	"errors"
	"time"
)

const (
	EndpointUsageLogs = "admin.usage-logs"
	usageAuditMaxPage = 50
)

var (
	ErrUsageAuditBusy             = errors.New("another usage audit is running for this instance")
	ErrUsageAuditInstanceDisabled = errors.New("site-ops instance is disabled")
	ErrUsageAuditUpstream         = errors.New("site-ops usage audit upstream error")
)

type UsageAuditRequest struct {
	Generation   int64  `json:"generation"`
	CredGen      int64  `json:"cred_gen"`
	UserID       *int64 `json:"user_id"`
	APIKeyID     *int64 `json:"api_key_id"`
	GroupID      *int64 `json:"group_id"`
	Model        string `json:"model"`
	BillingType  *int   `json:"billing_type"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	IP           string `json:"ip"`
	UA           string `json:"ua"`
	UAExact      string `json:"ua_exact"`
	ClientFamily string `json:"client_family"`
	Page         *int   `json:"page"`
	PageSize     *int   `json:"page_size"`
	ScanPages    *int   `json:"scan_pages"`
	Limit        *int   `json:"limit"`
}

type UsageAuditClient interface {
	FetchUsageLogsPage(context.Context, TargetEndpoint, UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error)
}

type UsageAuditPageQuery struct {
	UserID, APIKeyID, GroupID *int64
	Model                     string
	BillingType               *int
	Range                     AnalyticsDateRange
	Page, PageSize            int
}

type UsageAuditPage struct {
	Items []UsageAuditRecord `json:"items"`
	Total *int64             `json:"total"`
	Pages *int64             `json:"pages"`
}

// UsageAuditRecord is a flat projection of the upstream record.
type UsageAuditRecord struct {
	ID                  int64     `json:"id"`
	UserID              int64     `json:"user_id"`
	APIKeyID            int64     `json:"api_key_id"`
	AccountID           int64     `json:"account_id"`
	GroupID             *int64    `json:"group_id"`
	CreatedAt           time.Time `json:"created_at"`
	Model               string    `json:"model"`
	UpstreamModel       string    `json:"upstream_model"`
	InboundEndpoint     string    `json:"inbound_endpoint"`
	BillingType         int       `json:"billing_type"`
	IPAddress           string    `json:"ip_address"`
	IPAmbiguous         bool      `json:"ip_ambiguous"`
	UserAgent           string    `json:"user_agent"`
	ClientFamily        string    `json:"client_family"`
	ClientVersion       string    `json:"client_version"`
	InputTokens         int64     `json:"input_tokens"`
	OutputTokens        int64     `json:"output_tokens"`
	CacheCreationTokens int64     `json:"cache_creation_tokens"`
	CacheReadTokens     int64     `json:"cache_read_tokens"`
	TotalTokens         int64     `json:"total_tokens"`
	ActualCost          float64   `json:"actual_cost"`
}

type UsageAuditSummary struct {
	Requests             int     `json:"requests"`
	TotalTokens          int64   `json:"total_tokens"`
	ActualCost           float64 `json:"actual_cost"`
	UniqueIPs            int     `json:"unique_ips"`
	UniqueUserAgents     int     `json:"unique_user_agents"`
	UniqueClientFamilies int     `json:"unique_client_families"`
	UniqueUsers          int     `json:"unique_users"`
	MissingIPRecords     int     `json:"missing_ip_records"`
	MissingUARecords     int     `json:"missing_ua_records"`
	AmbiguousIPRecords   int     `json:"ambiguous_ip_records"`
}

type UsageAuditCounts struct {
	Requests    int     `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	ActualCost  float64 `json:"actual_cost"`
}

type UsageAuditIPBucket struct {
	IPAddress string `json:"ip_address"`
	UsageAuditCounts
}

type UsageAuditUABucket struct {
	UserAgent     string `json:"user_agent"`
	ClientFamily  string `json:"client_family"`
	ClientVersion string `json:"client_version"`
	UsageAuditCounts
}

type UsageAuditClientBucket struct {
	ClientFamily string `json:"client_family"`
	UsageAuditCounts
}

type UsageAuditUserBucket struct {
	UserID int64 `json:"user_id"`
	UsageAuditCounts
}

type UsageAuditClue struct {
	Kind           string   `json:"kind"`
	APIKeyID       int64    `json:"api_key_id,omitempty"`
	IPAddresses    []string `json:"ip_addresses,omitempty"`
	ClientFamilies []string `json:"client_families,omitempty"`
	UserIDs        []int64  `json:"user_ids,omitempty"`
	Requests       int      `json:"requests"`
}

type UsageAuditResponse struct {
	InstanceID         uint                     `json:"instance_id"`
	Generation         int64                    `json:"generation"`
	CredGen            int64                    `json:"cred_gen"`
	StartDate          string                   `json:"start_date"`
	EndDate            string                   `json:"end_date"`
	Page               int                      `json:"page"`
	PageSize           int                      `json:"page_size"`
	ScannedPages       int                      `json:"scanned_pages"`
	ScannedRecords     int                      `json:"scanned_records"`
	MatchedRecords     int                      `json:"matched_records"`
	CoveredFrom        *time.Time               `json:"covered_from"`
	CoveredTo          *time.Time               `json:"covered_to"`
	UpstreamTotal      *int64                   `json:"upstream_total"`
	UpstreamTotalExact bool                     `json:"upstream_total_exact"`
	HasMore            bool                     `json:"has_more"`
	NextPage           *int                     `json:"next_page"`
	ScanTruncated      bool                     `json:"scan_truncated"`
	StopReason         string                   `json:"stop_reason"`
	BackoffUntil       *time.Time               `json:"backoff_until"`
	RecordsTruncated   bool                     `json:"records_truncated"`
	Summary            UsageAuditSummary        `json:"summary"`
	IPBuckets          []UsageAuditIPBucket     `json:"ip_buckets"`
	UABuckets          []UsageAuditUABucket     `json:"ua_buckets"`
	ClientBuckets      []UsageAuditClientBucket `json:"client_buckets"`
	UserBuckets        []UsageAuditUserBucket   `json:"user_buckets"`
	Clues              []UsageAuditClue         `json:"clues"`
	Records            []UsageAuditRecord       `json:"records"`
}
