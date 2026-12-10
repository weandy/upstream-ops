package siteops

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/bejix/upstream-ops/backend/ipgeo"
)

const (
	EndpointUsageLogs    = "admin.usage-logs"
	endpointAuditUsers   = "admin.usage-audit.users"
	endpointAuditUser    = "admin.usage-audit.user"
	endpointAuditAPIKeys = "admin.usage-audit.user-api-keys"
)

var (
	ErrUsageAuditSnapshot = errors.New("usage audit snapshot expired or does not match")
	errAuditUserMissing   = errors.New("usage audit user missing")
)

type UsageAuditClient interface {
	FetchUsageLogsPage(context.Context, TargetEndpoint, UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error)
	FetchUsageAuditUsers(context.Context, TargetEndpoint, int) (MailDirectoryPage[usageAuditUserRecord], UpstreamFetchMeta, error)
	FetchUsageAuditUser(context.Context, TargetEndpoint, int64) (usageAuditUserRecord, UpstreamFetchMeta, error)
}

type UsageAuditPageQuery struct {
	Range          AnalyticsDateRange
	Page, PageSize int
	Descending     bool
	ExactTotal     bool
}

type UsageAuditPage struct {
	Items []UsageAuditRecord `json:"items"`
	Total *int64             `json:"total"`
	Pages *int               `json:"pages"`
}

// The upstream projection contains only the fields consumed by the audit store.
type UsageAuditRecord struct {
	ID                  int64     `json:"id"`
	UserID              int64     `json:"user_id"`
	APIKeyID            int64     `json:"api_key_id"`
	APIKeyName          string    `json:"api_key_name"`
	AccountID           int64     `json:"account_id"`
	GroupID             *int64    `json:"group_id"`
	CreatedAt           time.Time `json:"created_at"`
	Model               string    `json:"model"`
	UpstreamModel       string    `json:"upstream_model"`
	InboundEndpoint     string    `json:"inbound_endpoint"`
	BillingType         int       `json:"billing_type"`
	IPAddress           string    `json:"ip_address"`
	UserAgent           string    `json:"user_agent"`
	InputTokens         int64     `json:"input_tokens"`
	OutputTokens        int64     `json:"output_tokens"`
	CacheCreationTokens int64     `json:"cache_creation_tokens"`
	CacheReadTokens     int64     `json:"cache_read_tokens"`
	ActualCost          float64   `json:"actual_cost"`
}

type usageAuditUserRecord struct {
	ID    int64
	Email string
	State string
}

type UsageAuditEpoch struct {
	Generation int64 `json:"generation"`
	CredGen    int64 `json:"cred_gen"`
}

// UsageAuditID accepts exact base-10 integers and always emits decimal strings.
type UsageAuditID int64

func (id *UsageAuditID) UnmarshalJSON(raw []byte) error {
	value := string(raw)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	if value == "" {
		return ErrInvalidInput
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return ErrInvalidInput
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return ErrInvalidInput
	}
	*id = UsageAuditID(n)
	return nil
}

func (id UsageAuditID) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, strconv.FormatInt(int64(id), 10)), nil
}

type UsageAuditWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type UsageAuditStatusRequest struct {
	UsageAuditEpoch
	Window UsageAuditWindow `json:"window"`
}

type UsageAuditEnsureRequest struct {
	UsageAuditStatusRequest
	Recheck bool `json:"recheck"`
}

type UsageAuditPageRequest struct {
	Page     *int `json:"page"`
	PageSize *int `json:"page_size"`
}

type UsageAuditFilters struct {
	UserIDs         []UsageAuditID `json:"user_ids"`
	APIKeyID        *UsageAuditID  `json:"api_key_id"`
	GroupID         *UsageAuditID  `json:"group_id"`
	Model           string         `json:"model"`
	UpstreamModel   string         `json:"upstream_model"`
	InboundEndpoint string         `json:"inbound_endpoint"`
	IPAmbiguous     *bool          `json:"ip_ambiguous"`
	BillingType     *int           `json:"billing_type"`
	IP              string         `json:"ip"`
	IPRawExact      *string        `json:"ip_raw_exact"`
	UA              *string        `json:"ua"`
	UAExact         *string        `json:"ua_exact"`
	UAExclude       bool           `json:"ua_exclude"`
	ClientFamily    string         `json:"client_family"`
}

type UsageAuditFilterOptionsRequest struct {
	UsageAuditEpoch
	Window UsageAuditWindow `json:"window"`
	Field  string           `json:"field"`
	Query  string           `json:"q"`
	Limit  *int             `json:"limit"`
}

type UsageAuditFilterOptionsResult struct {
	Items     []string `json:"items"`
	Total     int64    `json:"total"`
	Truncated bool     `json:"truncated"`
}

type UsageAuditQueryRequest struct {
	UsageAuditStatusRequest
	UsageAuditPageRequest
	Filters  UsageAuditFilters `json:"filters"`
	Snapshot string            `json:"snapshot"`
	Scope    string            `json:"scope"`
}

type UsageAuditBreakdownRequest struct {
	UsageAuditEpoch
	UsageAuditPageRequest
	Snapshot  string `json:"snapshot"`
	Dimension string `json:"dimension"`
}

type UsageAuditUserRequest struct {
	UsageAuditEpoch
	UsageAuditPageRequest
	Q       string         `json:"q"`
	UserIDs []UsageAuditID `json:"user_ids"`
}

type UsageAuditCoverage struct {
	Complete      bool               `json:"complete"`
	CoveredRanges []UsageAuditWindow `json:"covered_ranges"`
	MissingRanges []UsageAuditWindow `json:"missing_ranges"`
	ExpiredRanges []UsageAuditWindow `json:"expired_ranges"`
}

type UsageAuditDirectoryStatus struct {
	State         string     `json:"state"`
	PendingUsers  int64      `json:"pending_users"`
	LastSuccessAt *time.Time `json:"last_success_at"`
	ReasonCode    string     `json:"reason_code"`
}

type UsageAuditProgress struct {
	VerifiedDays   int    `json:"verified_days"`
	CommittedPages int    `json:"committed_pages"`
	CurrentDate    string `json:"current_date,omitempty"`
	TotalPages     *int   `json:"total_pages,omitempty"`
}

type UsageAuditStatus struct {
	UsageAuditEpoch
	UsageAuditCoverage
	InstanceID   UsageAuditID              `json:"instance_id"`
	Window       UsageAuditWindow          `json:"window"`
	Status       string                    `json:"status"`
	DataRevision string                    `json:"data_revision"`
	LastSuccess  *time.Time                `json:"last_success_at"`
	BackoffUntil *time.Time                `json:"backoff_until"`
	ReasonCode   string                    `json:"reason_code"`
	Progress     UsageAuditProgress        `json:"progress"`
	Directory    UsageAuditDirectoryStatus `json:"directory"`
}

type UsageAuditItem struct {
	ID                  UsageAuditID  `json:"id"`
	UserID              UsageAuditID  `json:"user_id"`
	APIKeyID            UsageAuditID  `json:"api_key_id"`
	APIKeyName          string        `json:"api_key_name"`
	AccountID           UsageAuditID  `json:"account_id"`
	GroupID             *UsageAuditID `json:"group_id"`
	CreatedAt           time.Time     `json:"created_at"`
	Model               string        `json:"model"`
	UpstreamModel       string        `json:"upstream_model"`
	InboundEndpoint     string        `json:"inbound_endpoint"`
	BillingType         int           `json:"billing_type"`
	IP                  string        `json:"ip,omitempty"`
	IPRaw               string        `json:"ip_raw"`
	IPAmbiguous         bool          `json:"ip_ambiguous"`
	IPFamily            uint8         `json:"ip_family"`
	UARaw               string        `json:"ua_raw"`
	ClientFamily        string        `json:"client_family"`
	ClientVersion       string        `json:"client_version"`
	InputTokens         int64         `json:"input_tokens"`
	OutputTokens        int64         `json:"output_tokens"`
	CacheCreationTokens int64         `json:"cache_creation_tokens"`
	CacheReadTokens     int64         `json:"cache_read_tokens"`
	TotalTokens         int64         `json:"total_tokens"`
	ActualCost          float64       `json:"actual_cost"`
}

type UsageAuditCounts struct {
	Requests    int     `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	ActualCost  float64 `json:"actual_cost"`
}

type UsageAuditSummary struct {
	UsageAuditCounts
	UniqueIPs               int `json:"unique_ips"`
	UniqueUserAgents        int `json:"unique_user_agents"`
	UniqueClientFamilies    int `json:"unique_client_families"`
	UniqueUsers             int `json:"unique_users"`
	MissingIPRecords        int `json:"missing_ip_records"`
	MissingUARecords        int `json:"missing_ua_records"`
	MissingTelemetryRecords int `json:"missing_telemetry_records"`
	AmbiguousIPRecords      int `json:"ambiguous_ip_records"`
}

type UsageAuditIPBucket struct {
	IP    string `json:"ip"`
	IPRaw string `json:"ip_raw"`
	UsageAuditCounts
}

type UsageAuditUABucket struct {
	UARaw         string `json:"ua_raw"`
	ClientFamily  string `json:"client_family"`
	ClientVersion string `json:"client_version"`
	UsageAuditCounts
}

type UsageAuditClientBucket struct {
	ClientFamily string `json:"client_family"`
	UsageAuditCounts
}

type UsageAuditUser struct {
	UserID UsageAuditID `json:"user_id"`
	Email  string       `json:"email"`
	State  string       `json:"state"`
}

type UsageAuditUserBucket struct {
	UsageAuditUser
	UsageAuditCounts
}

type UsageAuditClue struct {
	Kind           string           `json:"kind"`
	APIKeyID       UsageAuditID     `json:"api_key_id,omitempty"`
	APIKeyName     string           `json:"api_key_name"`
	IPAddresses    []string         `json:"ip_addresses,omitempty"`
	ClientFamilies []string         `json:"client_families,omitempty"`
	Users          []UsageAuditUser `json:"users,omitempty"`
	Requests       int              `json:"requests"`
}

type UsageAuditPageData[T any] struct {
	Items      []T `json:"items"`
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	Total      int `json:"total"`
	TotalPages int `json:"total_pages"`
}

type UsageAuditIPPageData[T any] struct {
	UsageAuditPageData[T]
	IPMeta map[string]ipgeo.Location `json:"ip_meta,omitempty"`
}

type UsageAuditQueryResult struct {
	UsageAuditPageData[UsageAuditItem]
	InstanceID UsageAuditID `json:"instance_id"`
	UsageAuditEpoch
	Window        UsageAuditWindow                           `json:"window"`
	DataRevision  string                                     `json:"data_revision"`
	Snapshot      string                                     `json:"snapshot"`
	IPMeta        map[string]ipgeo.Location                  `json:"ip_meta,omitempty"`
	Coverage      UsageAuditCoverage                         `json:"coverage"`
	Summary       UsageAuditSummary                          `json:"summary"`
	IPBuckets     UsageAuditPageData[UsageAuditIPBucket]     `json:"ip_buckets"`
	UABuckets     UsageAuditPageData[UsageAuditUABucket]     `json:"ua_buckets"`
	ClientBuckets UsageAuditPageData[UsageAuditClientBucket] `json:"client_buckets"`
	UserBuckets   UsageAuditPageData[UsageAuditUserBucket]   `json:"user_buckets"`
	Clues         UsageAuditPageData[UsageAuditClue]         `json:"clues"`
}

type UsageAuditUserResult struct {
	UsageAuditPageData[UsageAuditUser]
	Directory UsageAuditDirectoryStatus `json:"directory"`
}
