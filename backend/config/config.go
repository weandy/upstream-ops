// Package config 定义应用配置结构体与默认值（含 gateway 运行时参数）。
package config

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

type Config struct {
	App           AppConfig           `mapstructure:"app" yaml:"app" json:"app"`
	Server        ServerConfig        `mapstructure:"server" yaml:"server" json:"server"`
	Database      DatabaseConfig      `mapstructure:"database" yaml:"database" json:"database"`
	Security      SecurityConfig      `mapstructure:"security" yaml:"security" json:"security"`
	Auth          AuthConfig          `mapstructure:"auth" yaml:"auth" json:"auth"`
	Scheduler     SchedulerConfig     `mapstructure:"scheduler" yaml:"scheduler" json:"scheduler"`
	Notifications NotificationsConfig `mapstructure:"notifications" yaml:"notifications" json:"notifications"`
	Proxy         ProxyConfig         `mapstructure:"proxy" yaml:"proxy" json:"proxy"`
	Upstream      UpstreamConfig      `mapstructure:"upstream" yaml:"upstream" json:"upstream"`
	Gateway       GatewayConfig       `mapstructure:"gateway" yaml:"gateway" json:"gateway"`
	Pricing       PricingConfig       `mapstructure:"pricing" yaml:"pricing" json:"pricing"`
	Intelligence  IntelligenceConfig  `mapstructure:"intelligence" yaml:"intelligence" json:"intelligence"`
	Embed         EmbedConfig         `mapstructure:"embed" yaml:"embed" json:"embed"`
	SiteOps       SiteOpsConfig       `mapstructure:"siteOps" yaml:"siteOps" json:"siteOps"`
	GeoIP         GeoIPConfig         `mapstructure:"geoIP" yaml:"geoIP" json:"geoIP"`
	Log           LogConfig           `mapstructure:"log" yaml:"log" json:"log"`
}

// GeoIPConfig 配置离线 IP 归属地查询及本地数据库路径。
type GeoIPConfig struct {
	Enabled  bool   `mapstructure:"enabled" yaml:"enabled" json:"enabled"`
	IPv4Path string `mapstructure:"ipv4Path" yaml:"ipv4Path" json:"ipv4Path"`
	IPv6Path string `mapstructure:"ipv6Path" yaml:"ipv6Path" json:"ipv6Path"`
}

type AppConfig struct {
	Title              string `mapstructure:"title" yaml:"title" json:"title"`
	NotificationPrefix string `mapstructure:"notificationPrefix" yaml:"notificationPrefix" json:"notificationPrefix"`
}

type ServerConfig struct {
	Port              int      `mapstructure:"port" yaml:"port" json:"port"`
	Mode              string   `mapstructure:"mode" yaml:"mode" json:"mode"`
	TrustedProxies    []string `mapstructure:"trustedProxies" yaml:"trustedProxies,omitempty" json:"trustedProxies"`
	RequireSecureAuth bool     `mapstructure:"requireSecureAuth" yaml:"requireSecureAuth,omitempty" json:"requireSecureAuth"`
	BaseURL           string   `mapstructure:"baseURL" yaml:"baseURL" json:"baseURL"`
}

var ErrInsecureAuth = errors.New("insecure auth configuration")

// IsPlaceholderAppSecret 判断主密钥是否为空、过短或仍为示例占位值。
func IsPlaceholderAppSecret(secret string) bool {
	trimmed := strings.TrimSpace(secret)
	if len(trimmed) < 32 {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "please-change-me") ||
		strings.Contains(lower, "replace-with-") ||
		strings.Contains(lower, "change-me")
}

// ValidateSecureAuth 校验生产环境强制鉴权门槛（禁止关闭鉴权、弱密码、默认密码或占位主密钥）。
func ValidateSecureAuth(authCfg AuthConfig, appSecret string) error {
	if !authCfg.Enabled {
		return fmt.Errorf("%w: 生产环境禁止关闭后台登录鉴权（auth.enabled 必须为 true）", ErrInsecureAuth)
	}
	if strings.TrimSpace(authCfg.Username) == "" {
		return fmt.Errorf("%w: 管理员账号不能为空", ErrInsecureAuth)
	}
	if strings.TrimSpace(authCfg.Password) == "" {
		return fmt.Errorf("%w: 管理员密码不能为空", ErrInsecureAuth)
	}
	if authCfg.Password == DefaultAuthPassword {
		return fmt.Errorf("%w: 禁止在生产环境使用默认初始密码 %s", ErrInsecureAuth, DefaultAuthPassword)
	}
	if len(authCfg.Password) < 6 {
		return fmt.Errorf("%w: 管理员密码长度不能少于 6 位", ErrInsecureAuth)
	}
	if IsPlaceholderAppSecret(appSecret) {
		return fmt.Errorf("%w: APP_SECRET 不能为空、少于 32 字节或使用示例占位值", ErrInsecureAuth)
	}
	return nil
}

// ParseTrustedProxies 解析逗号分隔的受信代理 IP / CIDR 列表并执行严格校验。
func ParseTrustedProxies(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	list := make([]string, 0, len(parts))
	for _, part := range parts {
		s := strings.TrimSpace(part)
		if s != "" {
			list = append(list, s)
		}
	}
	if len(list) == 0 {
		return nil, errors.New("trusted proxies contains no valid entries")
	}
	return ValidateTrustedProxies(list)
}

// ValidateTrustedProxies 校验并规范化受信代理列表（支持 IPv4/IPv6 与 CIDR，拒绝非法项、zone 与全地址段）。
func ValidateTrustedProxies(list []string) ([]string, error) {
	if len(list) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, raw := range list {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		var norm string
		if strings.Contains(item, "/") {
			prefix, err := netip.ParsePrefix(item)
			if err != nil || prefix.Addr().Zone() != "" {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q", raw)
			}
			if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
			}
			prefix = prefix.Masked()
			if prefix.Bits() == 0 {
				return nil, fmt.Errorf("trusted proxy CIDR %q cannot match all addresses", raw)
			}
			norm = prefix.String()
		} else {
			addr, err := netip.ParseAddr(item)
			if err != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("invalid trusted proxy IP %q", raw)
			}
			addr = addr.Unmap()
			if addr.IsUnspecified() {
				return nil, fmt.Errorf("trusted proxy IP %q cannot be unspecified", raw)
			}
			norm = addr.String()
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

type DatabaseConfig struct {
	Driver       string `mapstructure:"driver" yaml:"driver" json:"driver"`
	Path         string `mapstructure:"path" yaml:"path" json:"path"`
	DSN          string `mapstructure:"dsn" yaml:"dsn" json:"dsn"`
	Host         string `mapstructure:"host" yaml:"host" json:"host"`
	Port         int    `mapstructure:"port" yaml:"port" json:"port"`
	User         string `mapstructure:"user" yaml:"user" json:"user"`
	Password     string `mapstructure:"password" yaml:"password" json:"password"`
	Name         string `mapstructure:"name" yaml:"name" json:"name"`
	SSLMode      string `mapstructure:"sslMode" yaml:"sslMode" json:"sslMode"`
	TimeZone     string `mapstructure:"timeZone" yaml:"timeZone" json:"timeZone"`
	MaxOpenConns int    `mapstructure:"maxOpenConns" yaml:"maxOpenConns" json:"maxOpenConns"`
	MaxIdleConns int    `mapstructure:"maxIdleConns" yaml:"maxIdleConns" json:"maxIdleConns"`
}

func (d DatabaseConfig) ToStorageConfig() storage.DBConfig {
	return storage.DBConfig{
		Driver:       storage.DBDriver(d.Driver),
		Path:         d.Path,
		DSN:          d.DSN,
		Host:         d.Host,
		Port:         d.Port,
		User:         d.User,
		Password:     d.Password,
		Name:         d.Name,
		SSLMode:      d.SSLMode,
		TimeZone:     d.TimeZone,
		MaxOpenConns: d.MaxOpenConns,
		MaxIdleConns: d.MaxIdleConns,
	}
}

type SecurityConfig struct {
	// AppSecret 主密钥，用于 AES-GCM。优先从 APP_SECRET 环境变量读取。
	AppSecret string `mapstructure:"appSecret" yaml:"appSecret" json:"appSecret"`
}

const (
	DefaultAuthUsername = "admin"
	DefaultAuthPassword = "admin_ops"
)

// AuthConfig 后台单用户登录配置。
//
// Enabled 默认开启（true），默认初始化账号密码为 admin / admin_ops。
// 首次使用默认密码登录后，前端与中间件会强制要求重新设置账号密码后方可使用。
// 如确需纯内网免鉴权运行，可显式设置 AUTH_ENABLED=false 或在 config.yaml 中将 auth.enabled 设为 false。
//
// TokenSecret 用于签发 HMAC token；为空时回退使用 Security.AppSecret。
type AuthConfig struct {
	Enabled         bool   `mapstructure:"enabled" yaml:"enabled" json:"enabled"`
	Username        string `mapstructure:"username" yaml:"username" json:"username"`
	Password        string `mapstructure:"password" yaml:"password" json:"password"`
	TokenSecret     string `mapstructure:"tokenSecret" yaml:"tokenSecret" json:"tokenSecret"`
	SessionTTLHours int    `mapstructure:"sessionTTLHours" yaml:"sessionTTLHours" json:"sessionTTLHours"`
}

// IsDefaultPassword 判断当前配置是否仍在使用默认初始密码 admin_ops。
func (a AuthConfig) IsDefaultPassword() bool {
	return a.Enabled && a.Password == DefaultAuthPassword
}

type SchedulerConfig struct {
	BalanceCron string          `mapstructure:"balanceCron" yaml:"balanceCron" json:"balanceCron"`
	RateCron    string          `mapstructure:"rateCron" yaml:"rateCron" json:"rateCron"`
	Concurrency int             `mapstructure:"concurrency" yaml:"concurrency" json:"concurrency"`
	Retention   RetentionConfig `mapstructure:"retention" yaml:"retention" json:"retention"`
}

// RetentionConfig 历史数据保留策略。
//
// 字段为 0 表示该表不清理，永久保留（默认 rate_change_logs 永远保留，是核心业务数据）。
// Cron 为空时不启动清理任务。
type RetentionConfig struct {
	Cron                            string `mapstructure:"cron" yaml:"cron" json:"cron"`
	MonitorLogsDays                 int    `mapstructure:"monitorLogsDays" yaml:"monitorLogsDays" json:"monitorLogsDays"`
	BalanceSnapshotsDays            int    `mapstructure:"balanceSnapshotsDays" yaml:"balanceSnapshotsDays" json:"balanceSnapshotsDays"`
	NotificationLogsDays            int    `mapstructure:"notificationLogsDays" yaml:"notificationLogsDays" json:"notificationLogsDays"`
	AnnouncementsDays               int    `mapstructure:"announcementsDays" yaml:"announcementsDays" json:"announcementsDays"`
	ProbeLivenessDays               int    `mapstructure:"probeLivenessDays" yaml:"probeLivenessDays" json:"probeLivenessDays"`
	ProbeIntelligenceRunsDays       int    `mapstructure:"probeIntelligenceRunsDays" yaml:"probeIntelligenceRunsDays" json:"probeIntelligenceRunsDays"`
	SiteOpsSnapshotsDays            int    `mapstructure:"siteOpsSnapshotsDays" yaml:"siteOpsSnapshotsDays" json:"siteOpsSnapshotsDays"`
	SiteOpsGroupSnapshotsDays       int    `mapstructure:"siteOpsGroupSnapshotsDays" yaml:"siteOpsGroupSnapshotsDays" json:"siteOpsGroupSnapshotsDays"`
	SiteOpsEventsDays               int    `mapstructure:"siteOpsEventsDays" yaml:"siteOpsEventsDays" json:"siteOpsEventsDays"`
	SiteOpsAlertDeliveriesDays      int    `mapstructure:"siteOpsAlertDeliveriesDays" yaml:"siteOpsAlertDeliveriesDays" json:"siteOpsAlertDeliveriesDays"`
	SiteOpsAccountWindowSamplesDays int    `mapstructure:"siteOpsAccountWindowSamplesDays" yaml:"siteOpsAccountWindowSamplesDays" json:"siteOpsAccountWindowSamplesDays"`
	SiteOpsMailBatchesDays          int    `mapstructure:"siteOpsMailBatchesDays" yaml:"siteOpsMailBatchesDays" json:"siteOpsMailBatchesDays"`
	SiteOpsUsageAuditDays           int    `mapstructure:"siteOpsUsageAuditDays" yaml:"siteOpsUsageAuditDays" json:"siteOpsUsageAuditDays"`
}

const DefaultSiteOpsUsageAuditDays = 90

// NotificationsConfig 通知去抖策略。所有字段都是"少烦我"取向，默认不丢消息只合并。
//
//   - MinChangePct：涨跌幅 < X% 的 rate_changed 跳过推送（仍会写入 rate_change_logs）。
//     0 = 全发，对应原始行为。
//   - BalanceLowCooldownMinutes：同一渠道的 balance_low 在 X 分钟内不重复推送。
//     0 = 不冷却（每次扫描发现仍 < 阈值都发）。冷却状态持久化在数据库的
//     notification_cooldowns 表，跨重启生效。
//   - SendMaxAttempts：单条通知发送失败时最多尝试次数（含首次）。
//     1 = 不重试。重试采用指数退避：1s / 2s / 4s …，上限 30s。
type NotificationsConfig struct {
	MinChangePct                             float64 `mapstructure:"minChangePct" yaml:"minChangePct" json:"minChangePct"`
	BalanceLowCooldownMinutes                int     `mapstructure:"balanceLowCooldownMinutes" yaml:"balanceLowCooldownMinutes" json:"balanceLowCooldownMinutes"`
	SubscriptionDailyRemainingThresholdPct   float64 `mapstructure:"subscriptionDailyRemainingThresholdPct" yaml:"subscriptionDailyRemainingThresholdPct" json:"subscriptionDailyRemainingThresholdPct"`
	SubscriptionWeeklyRemainingThresholdPct  float64 `mapstructure:"subscriptionWeeklyRemainingThresholdPct" yaml:"subscriptionWeeklyRemainingThresholdPct" json:"subscriptionWeeklyRemainingThresholdPct"`
	SubscriptionMonthlyRemainingThresholdPct float64 `mapstructure:"subscriptionMonthlyRemainingThresholdPct" yaml:"subscriptionMonthlyRemainingThresholdPct" json:"subscriptionMonthlyRemainingThresholdPct"`
	SubscriptionExpiryThresholdHours         int     `mapstructure:"subscriptionExpiryThresholdHours" yaml:"subscriptionExpiryThresholdHours" json:"subscriptionExpiryThresholdHours"`
	SubscriptionAlertCooldownMinutes         int     `mapstructure:"subscriptionAlertCooldownMinutes" yaml:"subscriptionAlertCooldownMinutes" json:"subscriptionAlertCooldownMinutes"`
	IntelligenceAlertCooldownMinutes         int     `mapstructure:"intelligenceAlertCooldownMinutes" yaml:"intelligenceAlertCooldownMinutes" json:"intelligenceAlertCooldownMinutes"`
	SendMaxAttempts                          int     `mapstructure:"sendMaxAttempts" yaml:"sendMaxAttempts" json:"sendMaxAttempts"`
}

type ProxyConfig struct {
	Enabled             bool   `mapstructure:"enabled" yaml:"enabled" json:"enabled"`
	VersionCheckEnabled bool   `mapstructure:"versionCheckEnabled" yaml:"versionCheckEnabled" json:"versionCheckEnabled"`
	Protocol            string `mapstructure:"protocol" yaml:"protocol" json:"protocol"`
	Host                string `mapstructure:"host" yaml:"host" json:"host"`
	Port                int    `mapstructure:"port" yaml:"port" json:"port"`
	Username            string `mapstructure:"username" yaml:"username" json:"username"`
	Password            string `mapstructure:"password" yaml:"password" json:"password"`
}

const (
	DefaultUpstreamTimeoutSeconds = 30
	DefaultUpstreamUserAgent      = "upstream-ops/0.1"

	// 网关默认值（设置页可改；0/空表示使用下列默认）。
	DefaultGatewayTempPauseSeconds           = 30
	DefaultGatewayForwardTimeoutSeconds      = 600 // 10 分钟
	DefaultGatewayModelsCacheTTLSeconds      = 60
	DefaultGatewayMaxFailoverSwitches        = 8
	DefaultGatewayRouteBatchConcurrency      = 8
	DefaultGatewayUsageErrorBodyBytes        = 32 * 1024
	DefaultGatewayUsageErrorMsgRunes         = 500
	DefaultGatewayUsageErrorHeaderValueRunes = 8 * 1024
	DefaultGatewayUsageErrorHeadersJSONBytes = 64 * 1024
	DefaultGatewayStreamKeepaliveSeconds     = 15
	DefaultGatewayStreamIdleTimeoutSeconds   = 120
	DefaultGatewayStreamMaxLineBytes         = 8 << 20
)

type UpstreamConfig struct {
	TimeoutSeconds int    `mapstructure:"timeoutSeconds" yaml:"timeoutSeconds" json:"timeoutSeconds"`
	UserAgent      string `mapstructure:"userAgent" yaml:"userAgent" json:"userAgent"`
}

// PricingConfig 是网关模型价目表的远程同步配置。
type PricingConfig struct {
	Enabled                  bool   `mapstructure:"enabled" yaml:"enabled" json:"enabled"`
	RemoteURL                string `mapstructure:"remoteURL" yaml:"remoteURL" json:"remoteURL"`
	HashURL                  string `mapstructure:"hashURL" yaml:"hashURL" json:"hashURL"`
	DataDir                  string `mapstructure:"dataDir" yaml:"dataDir" json:"dataDir"`
	FallbackFile             string `mapstructure:"fallbackFile" yaml:"fallbackFile" json:"fallbackFile"`
	UpdateIntervalHours      int    `mapstructure:"updateIntervalHours" yaml:"updateIntervalHours" json:"updateIntervalHours"`
	HashCheckIntervalMinutes int    `mapstructure:"hashCheckIntervalMinutes" yaml:"hashCheckIntervalMinutes" json:"hashCheckIntervalMinutes"`
}

const (
	DefaultPricingRemoteURL = "https://raw.githubusercontent.com/Wei-Shaw/model-price-repo/main/model_prices_and_context_window.json"
	DefaultPricingHashURL   = "https://raw.githubusercontent.com/Wei-Shaw/model-price-repo/main/model_prices_and_context_window.sha256"
)

func (p PricingConfig) WithDefaults() PricingConfig {
	if strings.TrimSpace(p.RemoteURL) == "" {
		p.RemoteURL = DefaultPricingRemoteURL
	}
	if strings.TrimSpace(p.HashURL) == "" {
		p.HashURL = DefaultPricingHashURL
	}
	if strings.TrimSpace(p.DataDir) == "" {
		p.DataDir = "./data"
	}
	if strings.TrimSpace(p.FallbackFile) == "" {
		p.FallbackFile = "./backend/gateway/pricing/default_prices.json"
	}
	if p.UpdateIntervalHours <= 0 {
		p.UpdateIntervalHours = 24
	}
	if p.HashCheckIntervalMinutes <= 0 {
		p.HashCheckIntervalMinutes = 10
	}
	return p
}

func (u UpstreamConfig) WithDefaults() UpstreamConfig {
	if u.TimeoutSeconds <= 0 {
		u.TimeoutSeconds = DefaultUpstreamTimeoutSeconds
	}
	if strings.TrimSpace(u.UserAgent) == "" {
		u.UserAgent = DefaultUpstreamUserAgent
	}
	return u
}

// GatewayConfig 网关运行时参数（转发超时、批量运维并发、用量错误落库截断等）。
// 可在设置页保存并「应用配置」后立即生效；字段 ≤0 时回退默认值。
type GatewayConfig struct {
	// TempPauseSeconds 新建组默认临时暂停时长（秒），对应路由冷却。
	TempPauseSeconds int `mapstructure:"tempPauseSeconds" yaml:"tempPauseSeconds" json:"tempPauseSeconds"`
	// ForwardTimeoutSeconds 单次上游转发/流式 drain 超时（秒）。
	ForwardTimeoutSeconds int `mapstructure:"forwardTimeoutSeconds" yaml:"forwardTimeoutSeconds" json:"forwardTimeoutSeconds"`
	// ModelsCacheTTLSeconds 公开 /v1/models 列表缓存 TTL（秒）。
	ModelsCacheTTLSeconds int `mapstructure:"modelsCacheTTLSeconds" yaml:"modelsCacheTTLSeconds" json:"modelsCacheTTLSeconds"`
	// MaxFailoverSwitches 新建组默认最大顺延切换次数。
	MaxFailoverSwitches int `mapstructure:"maxFailoverSwitches" yaml:"maxFailoverSwitches" json:"maxFailoverSwitches"`
	// RouteBatchConcurrency 批量运维并发（探测模型 / ensure 密钥 / 同步模型 / 拉源分组）。
	RouteBatchConcurrency int `mapstructure:"routeBatchConcurrency" yaml:"routeBatchConcurrency" json:"routeBatchConcurrency"`
	// UsageError* 用量错误明细落库截断上限（字节或 rune）。
	UsageErrorBodyBytes        int `mapstructure:"usageErrorBodyBytes" yaml:"usageErrorBodyBytes" json:"usageErrorBodyBytes"`
	UsageErrorMsgRunes         int `mapstructure:"usageErrorMsgRunes" yaml:"usageErrorMsgRunes" json:"usageErrorMsgRunes"`
	UsageErrorHeaderValueRunes int `mapstructure:"usageErrorHeaderValueRunes" yaml:"usageErrorHeaderValueRunes" json:"usageErrorHeaderValueRunes"`
	UsageErrorHeadersJSONBytes int `mapstructure:"usageErrorHeadersJSONBytes" yaml:"usageErrorHeadersJSONBytes" json:"usageErrorHeadersJSONBytes"`
	// StreamKeepaliveSeconds 已提交 SSE 流的下游保活间隔（秒）。
	StreamKeepaliveSeconds int `mapstructure:"streamKeepaliveSeconds" yaml:"streamKeepaliveSeconds" json:"streamKeepaliveSeconds"`
	// StreamIdleTimeoutSeconds 上游 SSE 收到有效数据后的最大空闲时长（秒）。
	StreamIdleTimeoutSeconds int `mapstructure:"streamIdleTimeoutSeconds" yaml:"streamIdleTimeoutSeconds" json:"streamIdleTimeoutSeconds"`
	// StreamMaxLineBytes 限制 SSE 单行及事件、WebSocket 单条消息和未知协议的整包缓冲字节数。
	StreamMaxLineBytes int `mapstructure:"streamMaxLineBytes" yaml:"streamMaxLineBytes" json:"streamMaxLineBytes"`
}

func (g GatewayConfig) WithDefaults() GatewayConfig {
	if g.TempPauseSeconds <= 0 {
		g.TempPauseSeconds = DefaultGatewayTempPauseSeconds
	}
	if g.ForwardTimeoutSeconds <= 0 {
		g.ForwardTimeoutSeconds = DefaultGatewayForwardTimeoutSeconds
	}
	if g.ModelsCacheTTLSeconds <= 0 {
		g.ModelsCacheTTLSeconds = DefaultGatewayModelsCacheTTLSeconds
	}
	if g.MaxFailoverSwitches <= 0 {
		g.MaxFailoverSwitches = DefaultGatewayMaxFailoverSwitches
	}
	if g.RouteBatchConcurrency <= 0 {
		g.RouteBatchConcurrency = DefaultGatewayRouteBatchConcurrency
	}
	if g.RouteBatchConcurrency > 64 {
		g.RouteBatchConcurrency = 64
	}
	if g.UsageErrorBodyBytes <= 0 {
		g.UsageErrorBodyBytes = DefaultGatewayUsageErrorBodyBytes
	}
	if g.UsageErrorMsgRunes <= 0 {
		g.UsageErrorMsgRunes = DefaultGatewayUsageErrorMsgRunes
	}
	if g.UsageErrorHeaderValueRunes <= 0 {
		g.UsageErrorHeaderValueRunes = DefaultGatewayUsageErrorHeaderValueRunes
	}
	if g.UsageErrorHeadersJSONBytes <= 0 {
		g.UsageErrorHeadersJSONBytes = DefaultGatewayUsageErrorHeadersJSONBytes
	}
	if g.StreamKeepaliveSeconds <= 0 {
		g.StreamKeepaliveSeconds = DefaultGatewayStreamKeepaliveSeconds
	}
	if g.StreamIdleTimeoutSeconds <= 0 {
		g.StreamIdleTimeoutSeconds = DefaultGatewayStreamIdleTimeoutSeconds
	}
	if g.StreamMaxLineBytes <= 0 {
		g.StreamMaxLineBytes = DefaultGatewayStreamMaxLineBytes
	}
	return g
}

func (g GatewayConfig) TempPause() time.Duration {
	g = g.WithDefaults()
	return time.Duration(g.TempPauseSeconds) * time.Second
}

func (g GatewayConfig) ForwardTimeout() time.Duration {
	g = g.WithDefaults()
	return time.Duration(g.ForwardTimeoutSeconds) * time.Second
}

func (g GatewayConfig) ModelsCacheTTL() time.Duration {
	g = g.WithDefaults()
	return time.Duration(g.ModelsCacheTTLSeconds) * time.Second
}

func (g GatewayConfig) StreamKeepalive() time.Duration {
	g = g.WithDefaults()
	return time.Duration(g.StreamKeepaliveSeconds) * time.Second
}

func (g GatewayConfig) StreamIdleTimeout() time.Duration {
	g = g.WithDefaults()
	return time.Duration(g.StreamIdleTimeoutSeconds) * time.Second
}

func (g GatewayConfig) StreamMaxLineSize() int {
	return g.WithDefaults().StreamMaxLineBytes
}

type LogConfig struct {
	Level  string `mapstructure:"level" yaml:"level" json:"level"`
	Format string `mapstructure:"format" yaml:"format" json:"format"`
}

// QuietHoursConfig 监测调度低谷降频时段配置（夜间降低探测频率与上游风控暴露）。
type QuietHoursConfig struct {
	Enabled             *bool              `mapstructure:"enabled" yaml:"enabled" json:"enabled"`
	Timezone            string             `mapstructure:"timezone" yaml:"timezone" json:"timezone"`
	Start               string             `mapstructure:"start" yaml:"start" json:"start"`
	End                 string             `mapstructure:"end" yaml:"end" json:"end"`
	LivenessMultiplier  float64            `mapstructure:"livenessMultiplier" yaml:"livenessMultiplier" json:"livenessMultiplier"`
	SpeedMultiplier     float64            `mapstructure:"speedMultiplier" yaml:"speedMultiplier" json:"speedMultiplier"`
	HeavyMultiplier     float64            `mapstructure:"heavyMultiplier" yaml:"heavyMultiplier" json:"heavyMultiplier"`
	DetectorMultipliers map[string]float64 `mapstructure:"detectorMultipliers" yaml:"detectorMultipliers,omitempty" json:"detectorMultipliers,omitempty"`
}

// IsEnabled 返回是否启用低谷降频（默认关闭，确保升级零行为变化）。
func (q QuietHoursConfig) IsEnabled() bool {
	return q.Enabled != nil && *q.Enabled
}

// ValidateQuietWindow 校验面板提交的本地时间，允许跨午夜。
func ValidateQuietWindow(start, end string) error {
	for _, clock := range []string{start, end} {
		if _, err := time.Parse("15:04", clock); len(clock) != 5 || err != nil {
			return errors.New("低谷时间须为 HH:MM（00:00 至 23:59）")
		}
	}
	if start == end {
		return errors.New("低谷开始与结束时间不能相同")
	}
	return nil
}

func ValidQuietMultiplier(v float64) bool {
	return v == 0 || (v >= 1 && !math.IsInf(v, 0))
}

// ValidateSchedule 在补默认值之前校验显式输入，避免将错误倍率静默改为暂停。
func (c IntelligenceConfig) ValidateSchedule() error {
	if c.JitterPct != nil && (*c.JitterPct < 0 || *c.JitterPct > MaxIntelligenceJitterPct) {
		return errors.New("随机抖动须为 0 至 30 的整数")
	}
	q := c.QuietHours
	if q.IsUnset() || !q.IsEnabled() {
		return nil
	}
	if _, err := time.LoadLocation(q.Timezone); q.Timezone == "" || q.Timezone == "Local" || err != nil {
		return errors.New("请填写有效的时区，例如 Asia/Shanghai 或 UTC")
	}
	if err := ValidateQuietWindow(q.Start, q.End); err != nil {
		return err
	}
	for _, v := range []float64{q.LivenessMultiplier, q.SpeedMultiplier, q.HeavyMultiplier} {
		if v == 0 || !ValidQuietMultiplier(v) {
			return errors.New("测活、测速和重型默认倍率须大于或等于 1")
		}
	}
	for key, v := range q.DetectorMultipliers {
		if key == "" || key != strings.ToLower(strings.TrimSpace(key)) || !ValidQuietMultiplier(v) {
			return errors.New("检测器名称须为非空小写标识，覆盖倍率须为 0 或大于等于 1")
		}
	}
	return nil
}

// IsUnset 判断输入是否完全未提供 quietHours 字段（供设置保存时保留既有配置）。
func (q QuietHoursConfig) IsUnset() bool {
	return q.Enabled == nil &&
		strings.TrimSpace(q.Timezone) == "" &&
		strings.TrimSpace(q.Start) == "" &&
		strings.TrimSpace(q.End) == "" &&
		q.LivenessMultiplier == 0 &&
		q.SpeedMultiplier == 0 &&
		q.HeavyMultiplier == 0 &&
		len(q.DetectorMultipliers) == 0
}

// WithDefaults 补全并规范化低谷时段默认值。
func (q QuietHoursConfig) WithDefaults() QuietHoursConfig {
	if q.Enabled == nil {
		q.Enabled = boolPtr(false)
	}
	if strings.TrimSpace(q.Timezone) == "" {
		q.Timezone = DefaultQuietHoursTimezone
	}
	if strings.TrimSpace(q.Start) == "" {
		q.Start = DefaultQuietHoursStart
	}
	if strings.TrimSpace(q.End) == "" {
		q.End = DefaultQuietHoursEnd
	}
	if q.LivenessMultiplier < 1 {
		q.LivenessMultiplier = DefaultQuietHoursLivenessMultiplier
	}
	if q.SpeedMultiplier <= 0 {
		q.SpeedMultiplier = DefaultQuietHoursSpeedMultiplier
	} else if q.SpeedMultiplier < 1 {
		q.SpeedMultiplier = 1
	}
	if q.HeavyMultiplier <= 0 {
		q.HeavyMultiplier = DefaultQuietHoursHeavyMultiplier
	} else if q.HeavyMultiplier < 1 {
		q.HeavyMultiplier = 1
	}
	if len(q.DetectorMultipliers) > 0 {
		cleaned := make(map[string]float64, len(q.DetectorMultipliers))
		for k, v := range q.DetectorMultipliers {
			key := strings.ToLower(strings.TrimSpace(k))
			if key == "" {
				continue
			}
			switch {
			case v <= 0:
				cleaned[key] = 0
			case v < 1:
				cleaned[key] = 1
			default:
				cleaned[key] = v
			}
		}
		q.DetectorMultipliers = cleaned
	}
	return q
}

// IntelligenceConfig 外挂式主动测活与模型智力监测运行时配置。
type IntelligenceConfig struct {
	LMFPDDataDir               string           `mapstructure:"lmfpdDataDir" yaml:"lmfpdDataDir" json:"lmfpdDataDir"`
	TickIntervalSeconds        int              `mapstructure:"tickIntervalSeconds" yaml:"tickIntervalSeconds" json:"tickIntervalSeconds"`
	Concurrency                int              `mapstructure:"concurrency" yaml:"concurrency" json:"concurrency"`
	BackoffEnabled             *bool            `mapstructure:"backoffEnabled" yaml:"backoffEnabled" json:"backoffEnabled"`
	BackoffTransientMaxSeconds int              `mapstructure:"backoffTransientMaxSeconds" yaml:"backoffTransientMaxSeconds" json:"backoffTransientMaxSeconds"`
	BackoffRateLimitMaxSeconds int              `mapstructure:"backoffRateLimitMaxSeconds" yaml:"backoffRateLimitMaxSeconds" json:"backoffRateLimitMaxSeconds"`
	BackoffAuthMaxSeconds      int              `mapstructure:"backoffAuthMaxSeconds" yaml:"backoffAuthMaxSeconds" json:"backoffAuthMaxSeconds"`
	QuietHours                 QuietHoursConfig `mapstructure:"quietHours" yaml:"quietHours" json:"quietHours"`
	JitterPct                  *int             `mapstructure:"jitterPct" yaml:"jitterPct" json:"jitterPct"`
}

const (
	DefaultBackoffTransientMaxSeconds = 3600  // 1 小时
	DefaultBackoffRateLimitMaxSeconds = 7200  // 2 小时
	DefaultBackoffAuthMaxSeconds      = 21600 // 6 小时

	DefaultQuietHoursTimezone           = "Asia/Shanghai"
	DefaultQuietHoursStart              = "01:00"
	DefaultQuietHoursEnd                = "09:00"
	DefaultQuietHoursLivenessMultiplier = 1.0
	DefaultQuietHoursSpeedMultiplier    = 2.0
	DefaultQuietHoursHeavyMultiplier    = 2.0
	MaxIntelligenceJitterPct            = 30

	DefaultEmbedCacheTTLSeconds = 5
	DefaultEmbedRateLimitRPS    = 5.0
	DefaultEmbedRateLimitBurst  = 30
)

func boolPtr(v bool) *bool { return &v }

// IsBackoffEnabled 返回是否开启异常目标指数退避（未显式配置时默认开启）。
func (c IntelligenceConfig) IsBackoffEnabled() bool {
	if c.BackoffEnabled == nil {
		return true
	}
	return *c.BackoffEnabled
}

// EffectiveJitterPct 返回合法范围 [0, 30] 内的正常调度抖动百分比。
func (c IntelligenceConfig) EffectiveJitterPct() int {
	if c.JitterPct == nil || *c.JitterPct <= 0 {
		return 0
	}
	if *c.JitterPct > MaxIntelligenceJitterPct {
		return MaxIntelligenceJitterPct
	}
	return *c.JitterPct
}

func (c IntelligenceConfig) WithDefaults() IntelligenceConfig {
	if strings.TrimSpace(c.LMFPDDataDir) == "" {
		c.LMFPDDataDir = "./data/lmfpd"
	}
	if c.TickIntervalSeconds <= 0 {
		c.TickIntervalSeconds = 5
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 3
	}
	if c.Concurrency > 32 {
		c.Concurrency = 32
	}
	if c.BackoffEnabled == nil {
		c.BackoffEnabled = boolPtr(true)
	}
	if c.BackoffTransientMaxSeconds <= 0 {
		c.BackoffTransientMaxSeconds = DefaultBackoffTransientMaxSeconds
	}
	if c.BackoffRateLimitMaxSeconds <= 0 {
		c.BackoffRateLimitMaxSeconds = DefaultBackoffRateLimitMaxSeconds
	}
	if c.BackoffAuthMaxSeconds <= 0 {
		c.BackoffAuthMaxSeconds = DefaultBackoffAuthMaxSeconds
	}
	c.QuietHours = c.QuietHours.WithDefaults()
	jitter := c.EffectiveJitterPct()
	c.JitterPct = intPtr(jitter)
	return c
}

// EmbedConfig 公开 /embed 与 /api/public/status 的微缓存与按 IP 限流配置。
type EmbedConfig struct {
	CacheTTLSeconds  *int    `mapstructure:"cacheTTLSeconds" yaml:"cacheTTLSeconds" json:"cacheTTLSeconds"`
	RateLimitEnabled *bool   `mapstructure:"rateLimitEnabled" yaml:"rateLimitEnabled" json:"rateLimitEnabled"`
	RateLimitRPS     float64 `mapstructure:"rateLimitRPS" yaml:"rateLimitRPS" json:"rateLimitRPS"`
	RateLimitBurst   int     `mapstructure:"rateLimitBurst" yaml:"rateLimitBurst" json:"rateLimitBurst"`
}

func intPtr(v int) *int { return &v }

func (c EmbedConfig) EffectiveCacheTTLSeconds() int {
	if c.CacheTTLSeconds == nil {
		return DefaultEmbedCacheTTLSeconds
	}
	if *c.CacheTTLSeconds < 0 {
		return 0
	}
	if *c.CacheTTLSeconds > 60 {
		return 60
	}
	return *c.CacheTTLSeconds
}

func (c EmbedConfig) IsRateLimitEnabled() bool {
	if c.RateLimitEnabled == nil {
		return true
	}
	return *c.RateLimitEnabled
}

func (c EmbedConfig) WithDefaults() EmbedConfig {
	if c.CacheTTLSeconds == nil {
		c.CacheTTLSeconds = intPtr(DefaultEmbedCacheTTLSeconds)
	} else {
		v := c.EffectiveCacheTTLSeconds()
		c.CacheTTLSeconds = intPtr(v)
	}
	if c.RateLimitEnabled == nil {
		c.RateLimitEnabled = boolPtr(true)
	}
	if c.RateLimitRPS <= 0 {
		c.RateLimitRPS = DefaultEmbedRateLimitRPS
	}
	if c.RateLimitBurst <= 0 {
		c.RateLimitBurst = DefaultEmbedRateLimitBurst
	}
	return c
}

const (
	DefaultSiteOpsPollIntervalSeconds        = 60
	MinSiteOpsPollIntervalSeconds            = 30
	DefaultSiteOpsGlobalMaxConcurrency       = 12
	DefaultSiteOpsPerInstanceMaxConcurrency  = 4
	DefaultSiteOpsPerInstanceQueueLimit      = 32
	DefaultSiteOpsQueueWaitTimeoutSeconds    = 3
	DefaultSiteOpsRequestTimeoutSeconds      = 8
	DefaultSiteOpsBatchTimeoutSeconds        = 15
	DefaultSiteOpsMaxResponseBytes           = 8 << 20
	DefaultSiteOpsGroupArchiveIntervalSecond = 300
)

// SiteOpsConfig 配置自有 Sub2API 站点运维模块（backend/siteops）的出站安全与并发策略。
// P0–P2 鉴权跟随全局 AuthMiddleware；出站默认放行公网地址并拦截内网/回环/保留与云元数据地址。
// 同机或内网直连可通过 allowLoopback、allowedOrigins、allowedCIDRs 显式配置例外（云元数据/链路本地/未指定地址永久硬拦截）。
type SiteOpsConfig struct {
	AllowUnauthenticatedLocalOnly bool     `mapstructure:"allowUnauthenticatedLocalOnly" yaml:"allowUnauthenticatedLocalOnly" json:"allowUnauthenticatedLocalOnly"`
	AllowLoopback                 bool     `mapstructure:"allowLoopback" yaml:"allowLoopback" json:"allowLoopback"`
	AllowedOrigins                []string `mapstructure:"allowedOrigins" yaml:"allowedOrigins" json:"allowedOrigins"`
	AllowedCIDRs                  []string `mapstructure:"allowedCIDRs" yaml:"allowedCIDRs" json:"allowedCIDRs"`
	DefaultPollIntervalSeconds    int      `mapstructure:"defaultPollIntervalSeconds" yaml:"defaultPollIntervalSeconds" json:"defaultPollIntervalSeconds"`
	GlobalMaxConcurrency          int      `mapstructure:"globalMaxConcurrency" yaml:"globalMaxConcurrency" json:"globalMaxConcurrency"`
	PerInstanceMaxConcurrency     int      `mapstructure:"perInstanceMaxConcurrency" yaml:"perInstanceMaxConcurrency" json:"perInstanceMaxConcurrency"`
	PerInstanceQueueLimit         int      `mapstructure:"perInstanceQueueLimit" yaml:"perInstanceQueueLimit" json:"perInstanceQueueLimit"`
	QueueWaitTimeoutSeconds       int      `mapstructure:"queueWaitTimeoutSeconds" yaml:"queueWaitTimeoutSeconds" json:"queueWaitTimeoutSeconds"`
	RequestTimeoutSeconds         int      `mapstructure:"requestTimeoutSeconds" yaml:"requestTimeoutSeconds" json:"requestTimeoutSeconds"`
	BatchTimeoutSeconds           int      `mapstructure:"batchTimeoutSeconds" yaml:"batchTimeoutSeconds" json:"batchTimeoutSeconds"`
	MaxResponseBytes              int64    `mapstructure:"maxResponseBytes" yaml:"maxResponseBytes" json:"maxResponseBytes"`
	GroupArchiveIntervalSeconds   int      `mapstructure:"groupArchiveIntervalSeconds" yaml:"groupArchiveIntervalSeconds" json:"groupArchiveIntervalSeconds"`
}

func (c SiteOpsConfig) WithDefaults() SiteOpsConfig {
	if c.DefaultPollIntervalSeconds <= 0 {
		c.DefaultPollIntervalSeconds = DefaultSiteOpsPollIntervalSeconds
	}
	if c.DefaultPollIntervalSeconds < MinSiteOpsPollIntervalSeconds {
		c.DefaultPollIntervalSeconds = MinSiteOpsPollIntervalSeconds
	}
	if c.GlobalMaxConcurrency <= 0 {
		c.GlobalMaxConcurrency = DefaultSiteOpsGlobalMaxConcurrency
	}
	if c.GlobalMaxConcurrency > 64 {
		c.GlobalMaxConcurrency = 64
	}
	if c.PerInstanceMaxConcurrency <= 0 {
		c.PerInstanceMaxConcurrency = DefaultSiteOpsPerInstanceMaxConcurrency
	}
	if c.PerInstanceMaxConcurrency > 16 {
		c.PerInstanceMaxConcurrency = 16
	}
	if c.PerInstanceQueueLimit <= 0 {
		c.PerInstanceQueueLimit = DefaultSiteOpsPerInstanceQueueLimit
	}
	if c.QueueWaitTimeoutSeconds <= 0 {
		c.QueueWaitTimeoutSeconds = DefaultSiteOpsQueueWaitTimeoutSeconds
	}
	if c.RequestTimeoutSeconds <= 0 {
		c.RequestTimeoutSeconds = DefaultSiteOpsRequestTimeoutSeconds
	}
	if c.BatchTimeoutSeconds <= 0 {
		c.BatchTimeoutSeconds = DefaultSiteOpsBatchTimeoutSeconds
	}
	if c.MaxResponseBytes <= 0 {
		c.MaxResponseBytes = DefaultSiteOpsMaxResponseBytes
	}
	if c.GroupArchiveIntervalSeconds <= 0 {
		c.GroupArchiveIntervalSeconds = DefaultSiteOpsGroupArchiveIntervalSecond
	}
	return c
}

// Load 读取配置文件并按两层规则合并环境变量：
//
//  1. 基础设施层（security.appSecret / database.* / server.* / log.* / geoIP.*）：
//     始终允许环境变量覆盖配置文件（适用于 Docker .env 与重启切换基础设施参数）。
//  2. 动态业务层（app / auth / scheduler / notifications / proxy / upstream / gateway / pricing / intelligence / embed / siteOps）：
//     - 首次启动（配置文件尚不存在）：允许使用环境变量作为一次性初始化种子（Bootstrap-Once）；
//     - 配置文件已存在后：严格以 config.yaml 为唯一真相源，不被环境变量反手覆盖，确保冷启动与热重载完全一致。
func Load(path string) (*Config, error) {
	cfg, _, err := load(path, true)
	return cfg, err
}

func LoadWithPath(path string) (*Config, string, error) {
	return load(path, true)
}

func LoadFile(path string) (*Config, error) {
	cfg, _, err := load(path, false)
	return cfg, err
}

// bindInfraEnv 仅绑定基础设施层环境变量（不覆盖动态业务配置）。
func bindInfraEnv(v *viper.Viper) {
	_ = v.BindEnv("security.appSecret", "APP_SECRET")
	_ = v.BindEnv("database.driver", "DATABASE_DRIVER")
	_ = v.BindEnv("database.path", "DATABASE_PATH")
	_ = v.BindEnv("database.dsn", "DATABASE_DSN")
	_ = v.BindEnv("database.host", "DATABASE_HOST")
	_ = v.BindEnv("database.port", "DATABASE_PORT")
	_ = v.BindEnv("database.user", "DATABASE_USER")
	_ = v.BindEnv("database.password", "DATABASE_PASSWORD")
	_ = v.BindEnv("database.name", "DATABASE_NAME")
	_ = v.BindEnv("database.sslMode", "DATABASE_SSLMODE")
	_ = v.BindEnv("database.timeZone", "DATABASE_TIMEZONE")
	_ = v.BindEnv("database.maxOpenConns", "DATABASE_MAXOPENCONNS")
	_ = v.BindEnv("database.maxIdleConns", "DATABASE_MAXIDLECONNS")
	_ = v.BindEnv("server.port", "SERVER_PORT")
	_ = v.BindEnv("server.mode", "SERVER_MODE")
	_ = v.BindEnv("server.requireSecureAuth", "SERVER_REQUIRE_SECURE_AUTH")
	_ = v.BindEnv("server.baseURL", "SERVER_BASEURL")
	_ = v.BindEnv("log.level", "LOG_LEVEL")
	_ = v.BindEnv("log.format", "LOG_FORMAT")
	_ = v.BindEnv("geoIP.enabled", "GEOIP_ENABLED")
	_ = v.BindEnv("geoIP.ipv4Path", "GEOIP_IPV4_PATH")
	_ = v.BindEnv("geoIP.ipv6Path", "GEOIP_IPV6_PATH")
}

// bindBootstrapDynamicEnv 仅在配置文件尚不存在时绑定动态业务层初始化环境变量。
func bindBootstrapDynamicEnv(v *viper.Viper) {
	_ = v.BindEnv("auth.enabled", "AUTH_ENABLED")
	_ = v.BindEnv("auth.username", "ADMIN_USERNAME")
	_ = v.BindEnv("auth.password", "ADMIN_PASSWORD")
	_ = v.BindEnv("auth.tokenSecret", "AUTH_TOKEN_SECRET")
	_ = v.BindEnv("siteOps.allowLoopback", "SITEOPS_ALLOW_LOOPBACK")
}

func load(path string, withEnv bool) (*Config, string, error) {
	v := viper.New()
	v.SetConfigType("yaml")

	if path != "" {
		v.SetConfigFile(path)
	} else {
		v.SetConfigName("config")
		for _, p := range configSearchPaths() {
			v.AddConfigPath(p)
		}
		v.AddConfigPath("/etc/upstream-ops")
	}

	setDefaults(v)

	fileLoaded := false
	if err := v.ReadInConfig(); err != nil {
		if path != "" {
			if !os.IsNotExist(err) {
				return nil, "", fmt.Errorf("read config: %w", err)
			}
		} else {
			if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
				return nil, "", fmt.Errorf("read config: %w", err)
			}
		}
	} else {
		fileLoaded = true
	}

	if withEnv {
		bindInfraEnv(v)
		if !fileLoaded {
			v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
			v.AutomaticEnv()
			bindBootstrapDynamicEnv(v)
		}
	}

	cfg := &Config{}
	if err := v.Unmarshal(cfg); err != nil {
		return nil, "", fmt.Errorf("unmarshal config: %w", err)
	}
	if withEnv {
		if rawProxies, ok := os.LookupEnv("SERVER_TRUSTED_PROXIES"); ok && strings.TrimSpace(rawProxies) != "" {
			proxies, err := ParseTrustedProxies(rawProxies)
			if err != nil {
				return nil, "", fmt.Errorf("parse SERVER_TRUSTED_PROXIES: %w", err)
			}
			cfg.Server.TrustedProxies = proxies
		}
	}
	if len(cfg.Server.TrustedProxies) > 0 {
		proxies, err := ValidateTrustedProxies(cfg.Server.TrustedProxies)
		if err != nil {
			return nil, "", fmt.Errorf("validate server.trustedProxies: %w", err)
		}
		cfg.Server.TrustedProxies = proxies
	}
	// 若旧 .env 将 ADMIN_USERNAME / ADMIN_PASSWORD 留空，首次引导且开启鉴权时回落默认初始凭据。
	if withEnv && !fileLoaded && cfg.Auth.Enabled {
		if strings.TrimSpace(cfg.Auth.Username) == "" {
			cfg.Auth.Username = DefaultAuthUsername
		}
		if cfg.Auth.Password == "" {
			cfg.Auth.Password = DefaultAuthPassword
		}
	}
	cfg.Upstream = cfg.Upstream.WithDefaults()
	cfg.Gateway = cfg.Gateway.WithDefaults()
	cfg.Pricing = cfg.Pricing.WithDefaults()
	cfg.Intelligence = cfg.Intelligence.WithDefaults()
	cfg.Embed = cfg.Embed.WithDefaults()
	cfg.SiteOps = cfg.SiteOps.WithDefaults()
	usedPath := ""
	if fileLoaded {
		usedPath = v.ConfigFileUsed()
	}
	return cfg, usedPath, nil
}

func Save(path string, cfg *Config) error {
	if path == "" {
		return fmt.Errorf("config path is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir config dir: %w", err)
	}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	// 先写入同目录临时文件（收紧权限 0600）再原子替换，避免写入中断损坏原配置文件或权限过宽。
	tmpFile, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmpFile.Chmod(0o600)
	if _, err := tmpFile.Write(body); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	cleanup = false
	return nil
}

func ResolvePath(requested, used string) string {
	if requested != "" {
		return requested
	}
	if used != "" {
		return used
	}
	for _, candidate := range configSearchPaths() {
		candidate = filepath.Join(candidate, "config.yaml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if wd, err := os.Getwd(); err == nil && filepath.Base(wd) == "backend" {
		return "../config.yaml"
	}
	return "config.yaml"
}

func configSearchPaths() []string {
	if wd, err := os.Getwd(); err == nil && filepath.Base(wd) == "backend" {
		return []string{"..", "."}
	}
	return []string{"."}
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("app.title", "UpstreamOps")
	v.SetDefault("app.notificationPrefix", "[AI 聚合监控] ")

	v.SetDefault("server.port", 8418)
	v.SetDefault("server.mode", "debug")
	v.SetDefault("server.requireSecureAuth", false)
	v.SetDefault("server.baseURL", "http://localhost:8418")

	v.SetDefault("database.driver", "sqlite")
	v.SetDefault("database.path", "./data/upstream-ops.db")
	v.SetDefault("database.host", "localhost")
	v.SetDefault("database.port", 0)
	v.SetDefault("database.name", "upstreamops")
	v.SetDefault("database.sslMode", "disable")
	v.SetDefault("database.timeZone", "Asia/Shanghai")
	v.SetDefault("database.maxOpenConns", 20)
	v.SetDefault("database.maxIdleConns", 5)

	// CLAUDE.md 默认建议：余额 15 分钟，倍率 30 分钟。
	v.SetDefault("scheduler.balanceCron", "37 */15 * * * *")
	v.SetDefault("scheduler.rateCron", "13 */30 * * * *")
	v.SetDefault("scheduler.concurrency", 4)

	// 历史清理：每天凌晨 3:17 跑一次（6 字段 cron 含秒），
	// monitor 30 天 / balance 90 天 / notify 90 天。rate_change_logs 不清理（业务核心数据）。
	v.SetDefault("scheduler.retention.cron", "0 17 3 * * *")
	v.SetDefault("scheduler.retention.monitorLogsDays", 30)
	v.SetDefault("scheduler.retention.balanceSnapshotsDays", 90)
	v.SetDefault("scheduler.retention.notificationLogsDays", 90)
	v.SetDefault("scheduler.retention.announcementsDays", 90)
	v.SetDefault("scheduler.retention.probeLivenessDays", 14)
	v.SetDefault("scheduler.retention.probeIntelligenceRunsDays", 90)
	v.SetDefault("scheduler.retention.siteOpsSnapshotsDays", 14)
	v.SetDefault("scheduler.retention.siteOpsGroupSnapshotsDays", 7)
	v.SetDefault("scheduler.retention.siteOpsEventsDays", 30)
	v.SetDefault("scheduler.retention.siteOpsAlertDeliveriesDays", 30)
	v.SetDefault("scheduler.retention.siteOpsAccountWindowSamplesDays", 7)
	v.SetDefault("scheduler.retention.siteOpsMailBatchesDays", 30)
	v.SetDefault("scheduler.retention.siteOpsUsageAuditDays", DefaultSiteOpsUsageAuditDays)

	v.SetDefault("auth.enabled", true)
	v.SetDefault("auth.username", DefaultAuthUsername)
	v.SetDefault("auth.password", DefaultAuthPassword)
	v.SetDefault("auth.sessionTTLHours", 168) // 7 天

	// 通知去抖：不过滤涨跌幅、balance_low 1h 内不重复、失败重试 3 次。
	// 全渠道倍率变化始终在一次扫描结束后合并发送。
	v.SetDefault("notifications.minChangePct", 0)
	v.SetDefault("notifications.balanceLowCooldownMinutes", 60)
	v.SetDefault("notifications.subscriptionDailyRemainingThresholdPct", 0)
	v.SetDefault("notifications.subscriptionWeeklyRemainingThresholdPct", 0)
	v.SetDefault("notifications.subscriptionMonthlyRemainingThresholdPct", 0)
	v.SetDefault("notifications.subscriptionExpiryThresholdHours", 0)
	v.SetDefault("notifications.subscriptionAlertCooldownMinutes", 1440)
	v.SetDefault("notifications.intelligenceAlertCooldownMinutes", 120)
	v.SetDefault("notifications.sendMaxAttempts", 3)

	v.SetDefault("proxy.protocol", "http")
	v.SetDefault("proxy.port", 0)
	v.SetDefault("proxy.enabled", false)
	v.SetDefault("proxy.versionCheckEnabled", false)

	v.SetDefault("upstream.timeoutSeconds", DefaultUpstreamTimeoutSeconds)
	v.SetDefault("upstream.userAgent", DefaultUpstreamUserAgent)
	v.SetDefault("pricing.enabled", true)
	v.SetDefault("pricing.remoteURL", DefaultPricingRemoteURL)
	v.SetDefault("pricing.hashURL", DefaultPricingHashURL)
	v.SetDefault("pricing.dataDir", "./data")
	v.SetDefault("pricing.fallbackFile", "./backend/gateway/pricing/default_prices.json")
	v.SetDefault("pricing.updateIntervalHours", 24)
	v.SetDefault("pricing.hashCheckIntervalMinutes", 10)

	v.SetDefault("gateway.tempPauseSeconds", DefaultGatewayTempPauseSeconds)
	v.SetDefault("gateway.forwardTimeoutSeconds", DefaultGatewayForwardTimeoutSeconds)
	v.SetDefault("gateway.modelsCacheTTLSeconds", DefaultGatewayModelsCacheTTLSeconds)
	v.SetDefault("gateway.maxFailoverSwitches", DefaultGatewayMaxFailoverSwitches)
	v.SetDefault("gateway.routeBatchConcurrency", DefaultGatewayRouteBatchConcurrency)
	v.SetDefault("gateway.usageErrorBodyBytes", DefaultGatewayUsageErrorBodyBytes)
	v.SetDefault("gateway.usageErrorMsgRunes", DefaultGatewayUsageErrorMsgRunes)
	v.SetDefault("gateway.usageErrorHeaderValueRunes", DefaultGatewayUsageErrorHeaderValueRunes)
	v.SetDefault("gateway.usageErrorHeadersJSONBytes", DefaultGatewayUsageErrorHeadersJSONBytes)
	v.SetDefault("gateway.streamKeepaliveSeconds", DefaultGatewayStreamKeepaliveSeconds)
	v.SetDefault("gateway.streamIdleTimeoutSeconds", DefaultGatewayStreamIdleTimeoutSeconds)
	v.SetDefault("gateway.streamMaxLineBytes", DefaultGatewayStreamMaxLineBytes)

	v.SetDefault("intelligence.lmfpdDataDir", "./data/lmfpd")
	v.SetDefault("intelligence.tickIntervalSeconds", 5)
	v.SetDefault("intelligence.concurrency", 3)
	v.SetDefault("intelligence.backoffEnabled", true)
	v.SetDefault("intelligence.backoffTransientMaxSeconds", DefaultBackoffTransientMaxSeconds)
	v.SetDefault("intelligence.backoffRateLimitMaxSeconds", DefaultBackoffRateLimitMaxSeconds)
	v.SetDefault("intelligence.backoffAuthMaxSeconds", DefaultBackoffAuthMaxSeconds)
	v.SetDefault("intelligence.quietHours.enabled", false)
	v.SetDefault("intelligence.quietHours.timezone", DefaultQuietHoursTimezone)
	v.SetDefault("intelligence.quietHours.start", DefaultQuietHoursStart)
	v.SetDefault("intelligence.quietHours.end", DefaultQuietHoursEnd)
	v.SetDefault("intelligence.quietHours.livenessMultiplier", DefaultQuietHoursLivenessMultiplier)
	v.SetDefault("intelligence.quietHours.speedMultiplier", DefaultQuietHoursSpeedMultiplier)
	v.SetDefault("intelligence.quietHours.heavyMultiplier", DefaultQuietHoursHeavyMultiplier)
	v.SetDefault("intelligence.jitterPct", 0)

	v.SetDefault("embed.cacheTTLSeconds", DefaultEmbedCacheTTLSeconds)
	v.SetDefault("embed.rateLimitEnabled", true)
	v.SetDefault("embed.rateLimitRPS", DefaultEmbedRateLimitRPS)
	v.SetDefault("embed.rateLimitBurst", DefaultEmbedRateLimitBurst)

	v.SetDefault("siteOps.allowUnauthenticatedLocalOnly", false)
	v.SetDefault("siteOps.allowLoopback", false)
	v.SetDefault("siteOps.defaultPollIntervalSeconds", DefaultSiteOpsPollIntervalSeconds)
	v.SetDefault("siteOps.globalMaxConcurrency", DefaultSiteOpsGlobalMaxConcurrency)
	v.SetDefault("siteOps.perInstanceMaxConcurrency", DefaultSiteOpsPerInstanceMaxConcurrency)
	v.SetDefault("siteOps.perInstanceQueueLimit", DefaultSiteOpsPerInstanceQueueLimit)
	v.SetDefault("siteOps.queueWaitTimeoutSeconds", DefaultSiteOpsQueueWaitTimeoutSeconds)
	v.SetDefault("siteOps.requestTimeoutSeconds", DefaultSiteOpsRequestTimeoutSeconds)
	v.SetDefault("siteOps.batchTimeoutSeconds", DefaultSiteOpsBatchTimeoutSeconds)
	v.SetDefault("siteOps.maxResponseBytes", DefaultSiteOpsMaxResponseBytes)
	v.SetDefault("siteOps.groupArchiveIntervalSeconds", DefaultSiteOpsGroupArchiveIntervalSecond)

	v.SetDefault("geoIP.enabled", true)
	v.SetDefault("geoIP.ipv4Path", "./data/geoip/ip2region_v4.xdb")
	v.SetDefault("geoIP.ipv6Path", "./data/geoip/ip2region_v6.xdb")

	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "text")
}
