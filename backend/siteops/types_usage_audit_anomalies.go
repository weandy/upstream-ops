package siteops

import (
	"time"

	"github.com/bejix/upstream-ops/backend/ipgeo"
)

type UsageAuditAnomalyThresholds struct {
	MinUserRequests      int `json:"min_user_requests"`
	ConcurrentIPSubnets  int `json:"concurrent_ip_subnets"`
	ConcurrentWindows    int `json:"concurrent_windows"`
	WideIPSubnets        int `json:"wide_ip_subnets"`
	MultiClientFamilies  int `json:"multi_client_families"`
	MultiUACount         int `json:"multi_ua_count"`
	SharedIPUsers        int `json:"shared_ip_users"`
	ActiveHours24h       int `json:"active_hours_24h"`
	Peak10mRequests      int `json:"peak_10m_requests"`
	ScriptOrAmbiguousPct int `json:"script_or_ambiguous_pct"`
	ScriptMinRequests    int `json:"script_min_requests"`
	SubscriptionBoost    int `json:"subscription_boost"`
}

type UsageAuditAnomalyConfigInput struct {
	Preset     string                       `json:"preset"`
	Thresholds *UsageAuditAnomalyThresholds `json:"thresholds,omitempty"`
}

type UsageAuditAnomalyConfigUpdate struct {
	Generation int64 `json:"generation"`
	UsageAuditAnomalyConfigInput
}

type UsageAuditAnomalyConfig struct {
	Preset     string                      `json:"preset"`
	Thresholds UsageAuditAnomalyThresholds `json:"thresholds"`
}

type UsageAuditAnomalyConfigResult struct {
	InstanceID UsageAuditID `json:"instance_id"`
	UsageAuditEpoch
	UsageAuditAnomalyConfig
	UpdatedAt *time.Time                             `json:"updated_at"`
	Presets   map[string]UsageAuditAnomalyThresholds `json:"presets"`
}

type UsageAuditAnomalyRequest struct {
	UsageAuditStatusRequest
	ConfigOverride *UsageAuditAnomalyConfigInput `json:"config_override,omitempty"`
	Snapshot       string                        `json:"snapshot,omitempty"`
}

type UsageAuditAnomalyFilters struct {
	BillingType *int     `json:"billing_type,omitempty"`
	Severities  []string `json:"severities,omitempty"`
	RuleKinds   []string `json:"rule_kinds,omitempty"`
	Q           string   `json:"q,omitempty"`
}

type UsageAuditAnomalyAnalyzeRequest struct {
	UsageAuditAnomalyRequest
	UsageAuditPageRequest
	Filters UsageAuditAnomalyFilters `json:"filters"`
}

type UsageAuditAnomalyDetailRequest struct {
	UsageAuditAnomalyRequest
	UserID UsageAuditID `json:"user_id"`
}

type UsageAuditAnomalyResultMeta struct {
	InstanceID UsageAuditID `json:"instance_id"`
	UsageAuditEpoch
	Window          UsageAuditWindow        `json:"window"`
	DataRevision    string                  `json:"data_revision"`
	Snapshot        string                  `json:"snapshot"`
	Coverage        UsageAuditCoverage      `json:"coverage"`
	EffectiveConfig UsageAuditAnomalyConfig `json:"effective_config"`
}

type UsageAuditAnomalySummary struct {
	AnalyzedUsers   int            `json:"analyzed_users"`
	FlaggedUsers    int            `json:"flagged_users"`
	HighCount       int            `json:"high_count"`
	MediumCount     int            `json:"medium_count"`
	LowCount        int            `json:"low_count"`
	TotalRequests   int            `json:"total_requests"`
	TotalActualCost float64        `json:"total_actual_cost"`
	RuleCounts      map[string]int `json:"rule_counts"`
}

type UsageAuditAnomalyReason struct {
	Kind     string         `json:"kind"`
	Severity string         `json:"severity"`
	Score    int            `json:"score"`
	Title    string         `json:"title"`
	Summary  string         `json:"summary"`
	Metrics  map[string]any `json:"metrics"`
}

type UsageAuditAnomalyUser struct {
	UsageAuditUser
	UsageAuditCounts
	Severity             string                    `json:"severity"`
	RiskScore            int                       `json:"risk_score"`
	BillingTypes         []int                     `json:"billing_types"`
	UniqueIPs            int                       `json:"unique_ips"`
	UniqueSubnets        int                       `json:"unique_subnets"`
	UniqueUAs            int                       `json:"unique_uas"`
	UniqueClientFamilies int                       `json:"unique_client_families"`
	UniqueKeys           int                       `json:"unique_keys"`
	MaxActiveHours24h    int                       `json:"max_active_hours_24h"`
	MaxConsecutiveHours  int                       `json:"max_consecutive_hours"`
	Peak10mRequests      int                       `json:"peak_10m_requests"`
	FirstSeenAt          time.Time                 `json:"first_seen_at"`
	LastSeenAt           time.Time                 `json:"last_seen_at"`
	Reasons              []UsageAuditAnomalyReason `json:"reasons"`
}

type UsageAuditAnomalyAnalyzeResult struct {
	UsageAuditAnomalyResultMeta
	UsageAuditPageData[UsageAuditAnomalyUser]
	Summary UsageAuditAnomalySummary `json:"summary"`
}

type UsageAuditAnomalyCollisionIP struct {
	IP             string   `json:"ip"`
	IPRaw          string   `json:"ip_raw"`
	Subnet         string   `json:"subnet"`
	Requests       int      `json:"requests"`
	ClientFamilies []string `json:"client_families"`
	UASamples      []string `json:"ua_samples"`
}

type UsageAuditAnomalyCollisionWindow struct {
	StartAt     time.Time                      `json:"start_at"`
	EndAt       time.Time                      `json:"end_at"`
	APIKeyID    UsageAuditID                   `json:"api_key_id"`
	APIKeyName  string                         `json:"api_key_name"`
	SubnetCount int                            `json:"subnet_count"`
	IPCount     int                            `json:"ip_count"`
	Requests    int                            `json:"requests"`
	IPs         []UsageAuditAnomalyCollisionIP `json:"ips"`
}

type UsageAuditAnomalySharedUser struct {
	UsageAuditUser
	Requests    int       `json:"requests"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

type UsageAuditAnomalySharedIP struct {
	IP            string                        `json:"ip"`
	IPRaw         string                        `json:"ip_raw"`
	TotalRequests int                           `json:"total_requests"`
	UserRequests  int                           `json:"user_requests"`
	OtherUsers    []UsageAuditAnomalySharedUser `json:"other_users"`
}

type UsageAuditAnomalyHour struct {
	Hour       int     `json:"hour"`
	Requests   int     `json:"requests"`
	ActualCost float64 `json:"actual_cost"`
	ActiveDays int     `json:"active_days"`
}

type UsageAuditAnomalyDayHour struct {
	Hour       int     `json:"hour"`
	Requests   int     `json:"requests"`
	ActualCost float64 `json:"actual_cost"`
}

type UsageAuditAnomalyDay struct {
	Date        string                     `json:"date"`
	Requests    int                        `json:"requests"`
	ActualCost  float64                    `json:"actual_cost"`
	ActiveHours int                        `json:"active_hours"`
	Hours       []UsageAuditAnomalyDayHour `json:"hours"`
}

type UsageAuditAnomalyPeakWindow struct {
	StartAt    time.Time `json:"start_at"`
	EndAt      time.Time `json:"end_at"`
	Requests   int       `json:"requests"`
	ActualCost float64   `json:"actual_cost"`
}

type UsageAuditAnomalyKeyBreakdown struct {
	APIKeyID       UsageAuditID         `json:"api_key_id"`
	APIKeyName     string               `json:"api_key_name"`
	Requests       int                  `json:"requests"`
	ActualCost     float64              `json:"actual_cost"`
	UniqueIPs      int                  `json:"unique_ips"`
	UniqueSubnets  int                  `json:"unique_subnets"`
	UniqueUAs      int                  `json:"unique_uas"`
	ClientFamilies []string             `json:"client_families"`
	TopIPs         []UsageAuditIPBucket `json:"top_ips"`
	TopUAs         []UsageAuditUABucket `json:"top_uas"`
	TriggeredRules []string             `json:"triggered_rules"`
}

type UsageAuditAnomalyDetailResult struct {
	IPMeta map[string]ipgeo.Location `json:"ip_meta,omitempty"`
	UsageAuditAnomalyResultMeta
	UsageAuditAnomalyUser
	CollisionWindows []UsageAuditAnomalyCollisionWindow `json:"collision_windows"`
	SharedIPs        []UsageAuditAnomalySharedIP        `json:"shared_ips"`
	HourlyActivity   []UsageAuditAnomalyHour            `json:"hourly_activity"`
	DailyActivity    []UsageAuditAnomalyDay             `json:"daily_activity"`
	Peak10mWindow    *UsageAuditAnomalyPeakWindow       `json:"peak_10m_window"`
	KeyBreakdowns    []UsageAuditAnomalyKeyBreakdown    `json:"key_breakdowns"`
	TopIPs           []UsageAuditIPBucket               `json:"top_ips"`
	TopUAs           []UsageAuditUABucket               `json:"top_uas"`
	EvidenceSamples  []UsageAuditItem                   `json:"evidence_samples"`
}
