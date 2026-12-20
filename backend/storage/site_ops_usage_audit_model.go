package storage

import "time"

const (
	AuditQueued    = "queued"
	AuditRunning   = "running"
	AuditBackoff   = "backoff"
	AuditRetryWait = "retry_wait"
	AuditIdle      = "idle"
	AuditBlocked   = "blocked"
	AuditPaused    = "paused"

	AuditDayScanning = "scanning"
	AuditDayVerified = "verified"

	AuditUserActive  = "active"
	AuditUserDeleted = "deleted"
	AuditUserMissing = "missing"
	AuditUserPending = "pending"

	UsageAuditDefaultLookback = 30 * 24 * time.Hour

	// Physical retention trails the visible cutoff so active snapshots keep their rows.
	UsageAuditSnapshotTTL = 5 * time.Minute
)

// Raw telemetry is stored in binary columns to preserve bytes independently of collation.
type SiteOpsUsageAuditLog struct {
	ID                  uint64 `gorm:"primaryKey;index:idx_audit_purge,priority:2"`
	InstanceID          uint   `gorm:"not null;uniqueIndex:uq_audit_log,priority:1;index:idx_audit_time,priority:1;index:idx_audit_uid,priority:1;index:idx_audit_key,priority:1;index:idx_audit_client,priority:1;index:idx_audit_ua,priority:1;index:idx_audit_ip,priority:1;index:idx_audit_uid_time_key,priority:1"`
	CacheID             string `gorm:"size:36;not null;uniqueIndex:uq_audit_log,priority:2;index:idx_audit_time,priority:2;index:idx_audit_uid,priority:2;index:idx_audit_key,priority:2;index:idx_audit_client,priority:2;index:idx_audit_ua,priority:2;index:idx_audit_ip,priority:2;index:idx_audit_uid_time_key,priority:2"`
	UpstreamLogID       int64  `gorm:"not null;uniqueIndex:uq_audit_log,priority:3;index:idx_audit_time,priority:4"`
	CreatedAtNS         int64  `gorm:"not null;index:idx_audit_time,priority:3;index:idx_audit_purge,priority:1;index:idx_audit_uid_time_key,priority:4"`
	IngestRevision      int64  `gorm:"not null"`
	UserID              int64  `gorm:"not null;index:idx_audit_uid,priority:3;index:idx_audit_uid_time_key,priority:3"`
	APIKeyID            int64  `gorm:"not null;index:idx_audit_key,priority:3;index:idx_audit_uid_time_key,priority:5"`
	AccountID           int64  `gorm:"not null"`
	GroupID             *int64
	Model               []byte
	UpstreamModel       []byte
	InboundEndpoint     []byte
	BillingType         int
	IPRaw               []byte `gorm:"not null"`
	IPAmbiguous         bool
	IPFamily            uint8  `gorm:"not null;index:idx_audit_ip,priority:3"`
	IPKey               string `gorm:"size:32;not null;index:idx_audit_ip,priority:4"`
	UARaw               []byte `gorm:"not null"`
	UAHash              []byte `gorm:"size:32;not null;index:idx_audit_ua,priority:3"`
	ClientFamily        string `gorm:"size:32;not null;index:idx_audit_client,priority:3"`
	ClientVersion       string `gorm:"size:40;not null"`
	InputTokens         int64
	OutputTokens        int64
	CacheCreationTokens int64
	CacheReadTokens     int64
	TotalTokens         int64
	ActualCost          float64
}

func (SiteOpsUsageAuditLog) TableName() string { return "site_ops_usage_audit_logs" }

type SiteOpsUsageAuditSync struct {
	InstanceID         uint   `gorm:"primaryKey;autoIncrement:false"`
	CacheID            string `gorm:"size:36;not null"`
	ProxyBinding       string `gorm:"size:64;not null;default:''"`
	Generation         int64
	CredGen            int64
	DataRevision       int64
	Status             string `gorm:"size:16;index:idx_audit_due,priority:1"`
	DesiredFromNS      int64
	DesiredToNS        int64
	NextRunAt          time.Time `gorm:"index:idx_audit_due,priority:2"`
	LastSuccessAt      *time.Time
	LastErrorCode      string `gorm:"size:64"`
	CurrentDate        string `gorm:"size:10"`
	LeaseOwner         string `gorm:"size:36"`
	LeaseUntil         *time.Time
	FenceToken         int64
	DirectoryPage      int
	DirectoryScanAt    *time.Time
	DirectoryReadyAt   *time.Time
	DirectoryNextAt    *time.Time
	DirectoryErrorCode string `gorm:"size:64"`
	APIKeyLookupAfter  *time.Time
}

func (SiteOpsUsageAuditSync) TableName() string { return "site_ops_usage_audit_sync" }

type SiteOpsUsageAuditDay struct {
	InstanceID         uint   `gorm:"primaryKey;autoIncrement:false"`
	CacheID            string `gorm:"size:36;primaryKey"`
	SourceDate         string `gorm:"size:10;primaryKey;index:idx_audit_date"`
	Phase              string `gorm:"size:16"`
	UpperID            int64
	NextPage           int
	PageSize           int
	BoundaryHash       string `gorm:"size:64"`
	BoundaryLastID     int64
	CommittedPages     int
	TotalPages         *int
	ScanFromNS         int64
	ScanToNS           int64
	ScanStartedAt      *time.Time
	RecheckRequestedAt *time.Time
	CoveredFromNS      int64
	CoveredToNS        int64
	VerifiedAt         *time.Time
}

func (SiteOpsUsageAuditDay) TableName() string { return "site_ops_usage_audit_days" }

type SiteOpsUsageAuditUser struct {
	InstanceID        uint   `gorm:"primaryKey;autoIncrement:false;index:idx_audit_email,priority:1;index:idx_audit_user_due,priority:1;index:idx_audit_key_cursor,priority:1"`
	CacheID           string `gorm:"size:36;primaryKey;index:idx_audit_email,priority:2;index:idx_audit_user_due,priority:2;index:idx_audit_key_cursor,priority:2"`
	UserID            int64  `gorm:"primaryKey;autoIncrement:false;index:idx_audit_email,priority:4;index:idx_audit_key_cursor,priority:4"`
	Email             []byte
	EmailFold         []byte `gorm:"size:1024;index:idx_audit_email,priority:3"`
	EmailFoldFull     []byte
	State             string `gorm:"size:16;not null;index:idx_audit_user_due,priority:3"`
	ObservedAt        *time.Time
	NextFetchAt       *time.Time `gorm:"index:idx_audit_user_due,priority:4"`
	APIKeyLookupPage  int        `gorm:"not null;default:0;index:idx_audit_key_cursor,priority:3,sort:desc"`
	APIKeyLookupAfter *time.Time
}

func (SiteOpsUsageAuditUser) TableName() string { return "site_ops_usage_audit_users" }

type SiteOpsUsageAuditAPIKey struct {
	InstanceID   uint   `gorm:"primaryKey;autoIncrement:false"`
	CacheID      string `gorm:"size:36;primaryKey"`
	APIKeyID     int64  `gorm:"primaryKey;autoIncrement:false"`
	UserID       int64  `gorm:"not null"`
	Name         []byte `gorm:"not null"`
	ObservedAtNS int64  `gorm:"not null"`
	LogID        int64  `gorm:"not null"`
}

func (SiteOpsUsageAuditAPIKey) TableName() string { return "site_ops_usage_audit_api_keys" }
