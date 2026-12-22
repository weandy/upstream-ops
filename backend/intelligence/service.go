package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/connector"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/intelligence/lmfpd"
	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

// ChannelKeyManager 上游渠道 API Key 管理子集（由 *channel.Service 原生实现）。
type ChannelKeyManager interface {
	ListAPIKeys(ctx context.Context, channelID uint, query connector.APIKeyQuery) (*connector.APIKeyPage, error)
	CreateAPIKey(ctx context.Context, channelID uint, req connector.APIKeyCreateRequest) (*connector.APIKey, error)
	UpdateAPIKey(ctx context.Context, channelID uint, keyID int64, req connector.APIKeyUpdateRequest) (*connector.APIKey, error)
	RevealAPIKey(ctx context.Context, channelID uint, keyID int64) (string, error)
}

// TargetInput 创建/更新监测目标的输入载荷。
type TargetInput struct {
	Name             string `json:"name"`
	Slug             string `json:"slug"`
	Family           string `json:"family"`
	SourceKind       string `json:"source_kind"`
	ChannelID        uint   `json:"channel_id"`
	SourceGroupID    *int64 `json:"source_group_id,omitempty"`
	SourceGroupName  string `json:"source_group_name"`
	BaseURL          string `json:"base_url"`
	APIKeySource     string `json:"api_key_source"`
	APIKey           string `json:"api_key"`
	Protocol         string `json:"protocol"`
	AuthStyle        string `json:"auth_style"`
	ProxyEnabled     bool   `json:"proxy_enabled"`
	UserAgent        string `json:"user_agent"`
	ExtraHeadersJSON string `json:"extra_headers_json"`
	SortOrder        int    `json:"sort_order"`
	Enabled          bool   `json:"enabled"`
	EmbedVisible     bool   `json:"embed_visible"`
	Notes            string `json:"notes"`

	PriceMultiplier  float64  `json:"price_multiplier"`
	RechargeRate     float64  `json:"recharge_rate"`
	RechargeRateMode string   `json:"recharge_rate_mode"`
	Tags             []string `json:"tags"`
}

// TargetOverview 单目标实时总览（24h 性能 + 60 分钟趋势 + 最近采样 + 检测器配置与最新智力检测结果）。
type TargetOverview struct {
	Target             *storage.ProbeTarget                    `json:"target"`
	ManualJob          *ManualJobProgress                      `json:"manual_job,omitempty"`
	Performance        PerformanceSummary                      `json:"performance"`
	Trend              []AvailabilityBucket                    `json:"trend"`
	TrendWindowMinutes int                                     `json:"trend_window_minutes"`
	RecentSamples      []storage.ProbeLivenessSample           `json:"recent_samples"`
	DetectorConfig     []storage.ProbeDetectorConfig           `json:"detector_configs"`
	LatestRuns         map[string]storage.ProbeIntelligenceRun `json:"latest_runs"`
	CandyPassed24h     int                                     `json:"candy_passed_24h"`
	CandyChecked24h    int                                     `json:"candy_checked_24h"`
}

// ResultHook 单次检测完成并落库后的扩展回调（Phase 3 告警状态机由此挂载）。
type ResultHook func(ctx context.Context, target *storage.ProbeTarget, cfg *storage.ProbeDetectorConfig, res *DetectorRunResult)

// Service 外挂式监测核心领域服务。
type Service struct {
	db          *gorm.DB
	Costs       *storage.ProbeCosts
	pricing     ModelPricer
	Targets     *storage.ProbeTargets
	Connections *storage.ProbeConnections
	Configs     *storage.ProbeDetectorConfigs
	Liveness    *storage.ProbeLivenessSamples
	Runs        *storage.ProbeIntelligenceRuns
	Channels    *storage.Channels
	ChannelAPI  ChannelKeyManager
	Cipher      *crypto.Cipher
	Client      LLMClient
	Registry    *Registry
	LMFPD       *lmfpd.Manager
	Log         *slog.Logger

	mu                  sync.RWMutex
	proxyConfig         config.ProxyConfig
	upstreamConfig      config.UpstreamConfig
	backoffPolicy       BackoffPolicy
	keyLocks            sync.Map
	targetDetectorLocks sync.Map
	siteScheduleLocks   sync.Map
	siteHeavyLocks      sync.Map
	siteLivenessLocks   sync.Map
	siteHeavyLastFinish sync.Map
	heavySiteCooldown   time.Duration
	manualJobsMu        sync.Mutex
	manualJobs          map[string]*ManualRunJob
	inflight            inflightGroup
	resultHook          ResultHook
	onPublicDataChanged func()

	runnerMu          sync.Mutex
	runnerRunning     bool
	runnerTick        time.Duration
	runnerConcurrency int
	runnerGen         uint64
	shutdownCtx       context.Context
	shutdownCancel    context.CancelFunc
	tickCancel        context.CancelFunc
	tickWG            sync.WaitGroup
	jobWG             sync.WaitGroup
}

// NewService 构造监测核心服务，并自动注册全部内置监测插件。
func NewService(
	db *gorm.DB,
	cipher *crypto.Cipher,
	channelAPI ChannelKeyManager,
	client LLMClient,
	log *slog.Logger,
) *Service {
	if client == nil {
		client = llmclient.New()
	}
	lmfpdMgr := lmfpd.NewManager("./data/lmfpd")
	reg := NewRegistry()
	_ = reg.Register(NewLivenessDetector())
	_ = reg.Register(NewCandyDetector())
	_ = reg.Register(NewLMFPDDetector(lmfpdMgr))
	_ = reg.Register(NewPelicanDetector())
	_ = reg.Register(NewCustomPromptDetector())
	_ = reg.Register(NewPromptCacheDetector())

	return &Service{
		db:             db,
		Costs:          storage.NewProbeCosts(db),
		Targets:        storage.NewProbeTargets(db),
		Connections:    storage.NewProbeConnections(db),
		Configs:        storage.NewProbeDetectorConfigs(db),
		Liveness:       storage.NewProbeLivenessSamples(db),
		Runs:           storage.NewProbeIntelligenceRuns(db),
		Channels:       storage.NewChannels(db),
		ChannelAPI:     channelAPI,
		Cipher:         cipher,
		Client:         client,
		Registry:       reg,
		LMFPD:          lmfpdMgr,
		Log:            log,
		upstreamConfig: config.UpstreamConfig{}.WithDefaults(),
		backoffPolicy:  DefaultBackoffPolicy(),
	}
}

// UpdateBackoffConfig 热更新异常目标分级指数退避及高低谷/抖动调度策略。
func (s *Service) UpdateBackoffConfig(cfg config.IntelligenceConfig) error {
	old := s.currentBackoffPolicy().Schedule
	policy := BackoffPolicyFromConfig(cfg)
	if s.db != nil && old.QuietEnabled && !reflect.DeepEqual(old.QuietHoursConfig, policy.Schedule.QuietHoursConfig) {
		if err := s.refreshQuietSchedules(old, policy.Schedule, time.Now().UTC()); err != nil {
			return fmt.Errorf("更新低谷排期失败：%w", err)
		}
	}
	s.mu.Lock()
	s.backoffPolicy = policy
	s.mu.Unlock()
	s.notifyPublicDataChanged()
	return nil
}

func (s *Service) refreshQuietSchedules(old, current SchedulePolicy, now time.Time) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var rows []storage.ProbeDetectorConfig
		if err := tx.Where("enabled = ? AND (next_run_at > ? OR next_speed_at > ?)", true, now, now).
			Where("backoff_until IS NULL OR backoff_until <= ?", now).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			changes := map[string]any{}
			key := row.DetectorKey
			if next := earlierQuietRun(old.forDetector(key, row.QuietHours), current.forDetector(key, row.QuietHours),
				key, row.IntervalSeconds, row.NextRunAt, row.LastRunAt, now); next != nil {
				changes["next_run_at"] = *next
			}
			if key == DetectorKeyLiveness && row.NextSpeedAt != nil {
				speed := storage.ProbeKindSpeed
				params, _ := parseLivenessParams(row.ParamsJSON)
				if next := earlierQuietRun(old.forDetector(speed, row.SpeedQuietHours), current.forDetector(speed, row.SpeedQuietHours),
					speed, params.SpeedIntervalSeconds, row.NextSpeedAt, nil, now); next != nil {
					changes["next_speed_at"] = *next
				}
			}
			if len(changes) > 0 {
				q := tx.Model(&storage.ProbeDetectorConfig{}).Where("id = ?", row.ID).
					Where("backoff_until IS NULL OR backoff_until <= ?", now)
				if row.UpdatedAt.IsZero() {
					q = q.Where("updated_at IS NULL OR updated_at = ?", row.UpdatedAt)
				} else {
					q = q.Where("updated_at = ?", row.UpdatedAt)
				}
				if err := q.Updates(changes).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// CurrentQuietHours 返回调度器已应用的全局配置，供插件面板预览。
func (s *Service) CurrentQuietHours() config.QuietHoursConfig {
	p := s.currentBackoffPolicy().Schedule
	q := p.QuietHoursConfig.WithDefaults()
	q.Enabled = &p.QuietEnabled
	return q
}

// EffectiveTrendIntervalSeconds 返回该目标应用低谷规则后的趋势条单格间隔（秒）。
func (s *Service) EffectiveTrendIntervalSeconds(cfg storage.ProbeDetectorConfig, now time.Time) int {
	if s == nil {
		return cfg.IntervalSeconds
	}
	p := s.currentBackoffPolicy().Schedule.forDetector(DetectorKeyLiveness, cfg.QuietHours)
	return p.EffectiveTrendIntervalSeconds(cfg.IntervalSeconds, now)
}

func (s *Service) currentBackoffPolicy() BackoffPolicy {
	s.mu.RLock()
	p := s.backoffPolicy
	s.mu.RUnlock()
	return p
}

// SetOnPublicDataChanged 注册公开快照失效回调（供 embed 微缓存写穿透主动失效）。
func (s *Service) SetOnPublicDataChanged(fn func()) {
	s.mu.Lock()
	s.onPublicDataChanged = fn
	s.mu.Unlock()
}

func (s *Service) notifyPublicDataChanged() {
	s.mu.RLock()
	fn := s.onPublicDataChanged
	s.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetLMFPDDataDir 更新外挂指纹库目录（优先加载外挂目录，缺失时自动回退内置默认库）。
func (s *Service) SetLMFPDDataDir(dir string) {
	if s.LMFPD != nil {
		s.LMFPD.SetDataDir(dir)
	}
}

// ReloadLMFPD 强制重新加载当前目录的指纹参考库（支持同目录替换文件后免重启热生效）。
func (s *Service) ReloadLMFPD() error {
	if s.LMFPD == nil {
		return nil
	}
	_, err := s.LMFPD.Reload()
	return err
}

func (s *Service) UpdateProxyConfig(cfg config.ProxyConfig) {
	s.mu.Lock()
	s.proxyConfig = cfg
	s.mu.Unlock()
}

func (s *Service) UpdateUpstreamConfig(cfg config.UpstreamConfig) {
	s.mu.Lock()
	s.upstreamConfig = cfg.WithDefaults()
	s.mu.Unlock()
}

func (s *Service) currentProxyURL(enabled bool) (string, error) {
	if !enabled {
		return "", nil
	}
	s.mu.RLock()
	cfg := s.proxyConfig
	s.mu.RUnlock()
	return cfg.ActiveURL()
}

func (s *Service) currentUpstreamConfig() config.UpstreamConfig {
	s.mu.RLock()
	cfg := s.upstreamConfig
	s.mu.RUnlock()
	return cfg.WithDefaults()
}

// CreateTarget 新建监测目标。按既定决策，新建目标不自动开启任何定时监测，由用户显式勾选开启。
func (s *Service) CreateTarget(in TargetInput) (*storage.ProbeTarget, error) {
	target, err := s.normalizeTargetInput(nil, in)
	if err != nil {
		return nil, err
	}
	s.refreshTargetRate(target)
	if err := s.Targets.Create(target); err != nil {
		return nil, friendlyTargetSaveError(err, target.Slug)
	}
	s.notifyPublicDataChanged()
	return target, nil
}

// UpdateTarget 更新监测目标。APIKey 留空时保留原有加密密钥；启用状态下更新后自动清零该目标下插件退避状态。
func (s *Service) UpdateTarget(id uint, in TargetInput) (*storage.ProbeTarget, error) {
	existing, err := s.Targets.FindByID(id)
	if err != nil {
		return nil, err
	}
	updated, err := s.normalizeTargetInput(existing, in)
	if err != nil {
		return nil, err
	}
	effective, err := s.resolveEffectiveTarget(updated)
	if err != nil {
		return nil, err
	}
	s.refreshTargetRate(effective)
	updated.RechargeRate, updated.RechargeRateSyncedAt = effective.RechargeRate, effective.RechargeRateSyncedAt
	if err := s.Targets.Update(updated); err != nil {
		return nil, friendlyTargetSaveError(err, updated.Slug)
	}
	if updated.Enabled {
		_ = s.resetTargetBackoffStaggered(updated.ID, time.Now().UTC())
	}
	s.notifyPublicDataChanged()
	return s.resolveEffectiveTarget(updated)
}

// SetTargetEnabled 单独切换监测目标启用状态（保留密钥、插件配置与历史采样）。
// 停用时不改动插件退避与计划时间；重新启用时清零退避，安排已启用插件尽快恢复调度。
func (s *Service) SetTargetEnabled(id uint, enabled bool) (*storage.ProbeTarget, error) {
	existing, err := s.Targets.FindByID(id)
	if err != nil {
		return nil, err
	}
	if existing.Enabled != enabled {
		if err := s.Targets.SetEnabled(id, enabled); err != nil {
			return nil, err
		}
		if enabled {
			_ = s.resetTargetBackoffStaggered(id, time.Now().UTC())
		}
		s.notifyPublicDataChanged()
	}
	return s.GetTarget(id)
}

func (s *Service) DeleteTarget(id uint) error {
	if err := s.Targets.Delete(id); err != nil {
		return err
	}
	s.notifyPublicDataChanged()
	return nil
}

func (s *Service) ListTargets() ([]storage.ProbeTarget, error) {
	targets, err := s.Targets.List()
	if err != nil {
		return nil, err
	}
	return s.resolveEffectiveTargets(targets)
}

func (s *Service) GetTarget(id uint) (*storage.ProbeTarget, error) {
	target, err := s.Targets.FindByID(id)
	if err != nil {
		return nil, err
	}
	return s.resolveEffectiveTarget(target)
}

func (s *Service) normalizeTargetInput(existing *storage.ProbeTarget, in TargetInput) (*storage.ProbeTarget, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("请填写监测目标名称")
	}

	var target storage.ProbeTarget
	if existing != nil {
		target = *existing
	}
	var channelHint string
	if target.ConnectionID == nil {
		conn := connectionFromTarget(&target)
		if in.ExtraHeadersJSON == "" && target.PrivateHeaders() {
			in.ExtraHeadersJSON = target.ExtraHeadersJSON
		}
		var err error
		channelHint, err = s.applyConnectionInput(&conn, in)
		if err != nil {
			return nil, err
		}
		applyConnection(&target, &conn)
	}
	slug, err := s.resolveUniqueTargetSlug(existing, name, in.Slug, target.BaseURL, channelHint)
	if err != nil {
		return nil, err
	}
	target.Name = name
	target.Slug = slug
	target.SortOrder = in.SortOrder
	target.Enabled = in.Enabled
	target.EmbedVisible = in.EmbedVisible
	target.Notes = strings.TrimSpace(in.Notes)
	if err := applyTargetSettings(&target, in); err != nil {
		return nil, err
	}
	return &target, nil
}

func applyTargetSettings(target *storage.ProbeTarget, in TargetInput) error {
	target.Family = normalizeFamily(in.Family)
	target.Protocol = normalizeTargetProtocol(in.Protocol)
	target.AuthStyle = normalizeAuthStyle(in.AuthStyle, target.Protocol)
	if in.PriceMultiplier < 0 {
		return errors.New("站内倍率不能为负数")
	}
	target.PriceMultiplier = in.PriceMultiplier
	target.Tags = in.Tags
	switch strings.TrimSpace(in.RechargeRateMode) {
	case "", storage.RechargeRateAuto:
		target.RechargeRateMode = storage.RechargeRateAuto
		if target.RechargeRate <= 0 {
			target.RechargeRate = 1
		}
	case storage.RechargeRateManual:
		if in.RechargeRate <= 0 {
			return errors.New("手动充值汇率必须大于 0")
		}
		target.RechargeRateMode = storage.RechargeRateManual
		target.RechargeRate = in.RechargeRate
	default:
		return errors.New("充值汇率模式必须为 auto 或 manual")
	}

	return nil
}

// EnsureChannelKey 为绑定监控渠道的目标自动创建或复用专用上游 API Key 并加密落库。
func (s *Service) EnsureChannelKey(ctx context.Context, targetID uint) (*storage.ProbeTarget, error) {
	target, err := s.Targets.FindByID(targetID)
	if err != nil {
		return nil, err
	}
	if target.ConnectionID != nil {
		if _, err := s.EnsureConnectionKey(ctx, *target.ConnectionID); err != nil {
			return nil, err
		}
	} else {
		conn := connectionFromTarget(target)
		if err := s.ensureChannelKey(ctx, &conn); err != nil {
			return nil, err
		}
		if err := s.Targets.UpdateKey(targetID, conn.APIKeyID, conn.APIKeyName, conn.APIKeyCipher, conn.APIKeyHint); err != nil {
			return nil, err
		}
	}
	_ = s.resetTargetBackoffStaggered(targetID, time.Now().UTC())
	return s.GetTarget(targetID)
}

func (s *Service) ensureChannelKey(ctx context.Context, target *storage.ProbeConnection) error {
	if s.ChannelAPI == nil || s.Channels == nil || s.Cipher == nil {
		return errors.New("渠道密钥管理未配置")
	}
	if target.SourceKind != storage.ProbeSourceChannel || target.ChannelID == 0 {
		return errors.New("请先绑定监控渠道")
	}
	ch, err := s.Channels.FindByID(target.ChannelID)
	if err != nil {
		return err
	}

	keyName := stableProbeKeyName(target.ChannelID, target.SourceGroupID, target.SourceGroupName)
	unlock := s.lockKeyName(keyName)
	defer unlock()

	listKeys := func(ctx context.Context, query connector.APIKeyQuery) (*connector.APIKeyPage, error) {
		return s.ChannelAPI.ListAPIKeys(ctx, target.ChannelID, query)
	}
	existingKey, err := connector.FindAPIKeyPage(ctx, connector.DefaultAPIKeyPageSize, connector.MaxAPIKeyListPages, listKeys, connector.APIKeyQuery{Search: keyName}, func(item connector.APIKey) bool {
		return strings.EqualFold(strings.TrimSpace(item.Name), keyName)
	})
	if err != nil {
		return err
	}
	if existingKey == nil && target.APIKeyID > 0 {
		existingKey, err = connector.FindAPIKeyPage(ctx, connector.DefaultAPIKeyPageSize, connector.MaxAPIKeyListPages, listKeys, connector.APIKeyQuery{}, func(item connector.APIKey) bool {
			return item.ID == target.APIKeyID || strings.EqualFold(strings.TrimSpace(item.Name), keyName)
		})
		if err != nil {
			return err
		}
	}

	var unlimitedQuota *bool
	var neverExpire *int64
	if ch.Type == storage.ChannelTypeNewAPI {
		t := true
		neg := int64(-1)
		unlimitedQuota = &t
		neverExpire = &neg
	}
	groupName := strings.TrimSpace(target.SourceGroupName)

	var finalKey *connector.APIKey
	if existingKey != nil {
		name := keyName
		var grpPtr *string
		if groupName != "" {
			grpPtr = &groupName
		}
		finalKey, err = s.ChannelAPI.UpdateAPIKey(ctx, target.ChannelID, existingKey.ID, connector.APIKeyUpdateRequest{
			Name:           &name,
			Group:          grpPtr,
			GroupID:        target.SourceGroupID,
			UnlimitedQuota: unlimitedQuota,
			ExpiredTime:    neverExpire,
		})
		if err != nil {
			return err
		}
	} else {
		finalKey, err = s.ChannelAPI.CreateAPIKey(ctx, target.ChannelID, connector.APIKeyCreateRequest{
			Name:           keyName,
			Group:          groupName,
			GroupID:        target.SourceGroupID,
			UnlimitedQuota: unlimitedQuota,
			ExpiredTime:    neverExpire,
		})
		if err != nil {
			return err
		}
	}

	secret, err := s.ChannelAPI.RevealAPIKey(ctx, target.ChannelID, finalKey.ID)
	if err != nil {
		return err
	}
	cipherText, err := s.Cipher.Encrypt(secret)
	if err != nil {
		return err
	}
	target.APIKeyID, target.APIKeyName = finalKey.ID, keyName
	target.APIKeyCipher, target.APIKeyHint = cipherText, maskSecret(secret)
	return nil
}

type resolvedEndpoint struct {
	BaseURL      string
	APIKey       string
	Protocol     string
	AuthStyle    string
	UserAgent    string
	ExtraHeaders map[string]string
	ProxyURL     string

	userAgentInherited bool
}

func (s *Service) targetBaseURL(target *storage.ProbeTarget) (string, error) {
	if target == nil {
		return "", errors.New("nil probe target")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(target.BaseURL), "/")
	if baseURL == "" && target.SourceKind == storage.ProbeSourceChannel && target.ChannelID > 0 && s.Channels != nil {
		ch, err := s.Channels.FindByID(target.ChannelID)
		if err != nil {
			return "", fmt.Errorf("load channel %d: %w", target.ChannelID, err)
		}
		baseURL = strings.TrimRight(strings.TrimSpace(ch.SiteURL), "/")
	}
	if baseURL == "" {
		return "", errors.New("target base_url is empty")
	}
	return baseURL, nil
}

func (s *Service) resolveEndpoint(target *storage.ProbeTarget) (*resolvedEndpoint, error) {
	target, err := s.resolveEffectiveTarget(target)
	if err != nil {
		return nil, err
	}
	return s.endpointFromEffectiveTarget(target)
}

func (s *Service) endpointFromEffectiveTarget(target *storage.ProbeTarget) (*resolvedEndpoint, error) {
	baseURL, err := s.targetBaseURL(target)
	if err != nil {
		return nil, err
	}

	var apiKey string
	if strings.TrimSpace(target.APIKeyCipher) != "" {
		if s.Cipher == nil {
			return nil, errors.New("cipher not initialized")
		}
		plain, err := s.Cipher.Decrypt(target.APIKeyCipher)
		if err != nil {
			return nil, fmt.Errorf("decrypt target api key: %w", err)
		}
		apiKey = strings.TrimSpace(plain)
	}
	if apiKey == "" {
		return nil, errors.New("target api_key is empty (fill manually or run ensure-key)")
	}

	proxyURL, err := s.currentProxyURL(target.ProxyEnabled)
	if err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(target.UserAgent)
	userAgentInherited := ua == ""
	if userAgentInherited {
		ua = s.currentUpstreamConfig().UserAgent
	}
	var extra map[string]string
	if strings.TrimSpace(target.ExtraHeadersJSON) != "" {
		_ = json.Unmarshal([]byte(target.ExtraHeadersJSON), &extra)
	}

	return &resolvedEndpoint{
		BaseURL:      baseURL,
		APIKey:       apiKey,
		Protocol:     normalizeTargetProtocol(target.Protocol),
		AuthStyle:    normalizeAuthStyle(target.AuthStyle, target.Protocol),
		UserAgent:    ua,
		ExtraHeaders: extra,
		ProxyURL:     proxyURL,

		userAgentInherited: userAgentInherited,
	}, nil
}

// FetchTargetModels 拉取该监测目标的上游可用模型列表。
func (s *Service) FetchTargetModels(ctx context.Context, targetID uint) ([]string, error) {
	target, err := s.Targets.FindByID(targetID)
	if err != nil {
		return nil, err
	}
	return s.fetchModels(ctx, target)
}

func (s *Service) fetchModels(ctx context.Context, target *storage.ProbeTarget) ([]string, error) {
	ep, err := s.resolveEndpoint(target)
	if err != nil {
		return nil, err
	}
	models, err := s.Client.ListModels(ctx, llmclient.Endpoint{
		BaseURL:      ep.BaseURL,
		APIKey:       ep.APIKey,
		AuthStyle:    ep.AuthStyle,
		UserAgent:    ep.UserAgent,
		ExtraHeaders: ep.ExtraHeaders,
		ProxyURL:     ep.ProxyURL,
		Timeout:      time.Duration(s.currentUpstreamConfig().TimeoutSeconds) * time.Second,
	})
	if err != nil {
		// 上游可能在报错中回显请求凭据。
		if strings.Contains(err.Error(), ep.APIKey) {
			return nil, errors.New("上游拒绝了模型列表请求，请检查密钥和鉴权方式")
		}
		return nil, err
	}
	return models, nil
}

// RunLivenessNow 立即对指定目标执行一次主动测活并将结果落库。
func (s *Service) RunLivenessNow(ctx context.Context, targetID uint, modelOverride string) (*storage.ProbeLivenessSample, error) {
	return s.runProbeNow(ctx, targetID, modelOverride, storage.ProbeKindLiveness, true)
}

func (s *Service) RunSpeedNow(ctx context.Context, targetID uint, modelOverride string) (*storage.ProbeLivenessSample, error) {
	lock := s.targetDetectorMutex(targetID, storage.ProbeKindSpeed)
	if !lock.TryLock() {
		return nil, errors.New("该目标正在测速")
	}
	defer lock.Unlock()
	return s.runProbeNow(ctx, targetID, modelOverride, storage.ProbeKindSpeed, true)
}

func (s *Service) runProbeNow(ctx context.Context, targetID uint, modelOverride, kind string, manual bool) (*storage.ProbeLivenessSample, error) {
	target, err := s.GetTarget(targetID)
	if err != nil {
		return nil, err
	}
	ep, err := s.endpointFromEffectiveTarget(target)
	if err != nil {
		return nil, err
	}

	model := strings.TrimSpace(modelOverride)
	timeoutSec := DefaultLivenessTimeoutSec
	maxTokens := defaultLivenessMaxTokens
	cfg, err := s.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if cfg != nil {
		if model == "" {
			model = strings.TrimSpace(cfg.ModelName)
		}
		timeoutSec, err = effectiveDetectorTimeout(LivenessDetector{}.Meta(), cfg.TimeoutSeconds, true)
		if err != nil {
			return nil, err
		}
		budget, err := readDetectorBudget(DetectorKeyLiveness, cfg.ParamsJSON)
		if err != nil {
			return nil, err
		}
		if err := validateDetectorBudget(DetectorKeyLiveness, budget); err != nil {
			return nil, err
		}
		maxTokens = effectiveDetectorBudget(budget, 0, defaultLivenessMaxTokens)
	}
	if model == "" {
		return nil, errors.New("model_name is required for liveness probe")
	}

	prompt := DefaultLivenessPrompt
	if kind == storage.ProbeKindSpeed {
		if !manual {
			if !target.Enabled || cfg == nil || !cfg.Enabled {
				return nil, nil
			}
			params, err := parseLivenessParams(cfg.ParamsJSON)
			if err != nil || params.SpeedIntervalSeconds == 0 {
				return nil, err
			}
		}
		prompt = DefaultSpeedPrompt
		maxTokens = defaultSpeedMaxTokens
	}
	opts := RunOptions{Manual: manual, ModelOverride: model}
	if err := s.preflight(target.ID, []string{kind}, opts); err != nil {
		return nil, err
	}
	ctx, _ = s.meterContext(ctx, target, kind, opts)
	sample, _, err := runLivenessProbeDetailed(ctx, s.Client, llmclient.Request{
		Prompt:       prompt,
		BaseURL:      ep.BaseURL,
		APIKey:       ep.APIKey,
		Protocol:     ep.Protocol,
		AuthStyle:    ep.AuthStyle,
		Model:        model,
		UserAgent:    ep.UserAgent,
		ExtraHeaders: ep.ExtraHeaders,
		ProxyURL:     ep.ProxyURL,
		Timeout:      time.Duration(timeoutSec) * time.Second,
		MaxTokens:    maxTokens,
	}, target.ID, manual)

	if err != nil {
		return nil, err
	}
	sample.ProbeKind = kind
	if err := s.Liveness.Append(sample); err != nil {
		return sample, err
	}
	s.notifyPublicDataChanged()
	return sample, nil
}

// ListTargetOverviews 批量汇总所有监测目标的 24h 性能、趋势与最新检测状态（常量次 SQL，消除前后端 N+1）。
func (s *Service) ListTargetOverviews() ([]TargetOverview, error) {
	targets, err := s.ListTargets()
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return []TargetOverview{}, nil
	}
	now := time.Now().UTC()
	targetIDs := make([]uint, len(targets))
	for i := range targets {
		targetIDs[i] = targets[i].ID
	}

	cfgsByTarget, err := s.Configs.ListByTargets(targetIDs)
	if err != nil {
		return nil, err
	}

	maxLookback := 24 * time.Hour
	intervalByTarget := make(map[uint]int, len(targets))
	for _, tid := range targetIDs {
		for _, cfg := range cfgsByTarget[tid] {
			if cfg.DetectorKey == DetectorKeyLiveness && cfg.IntervalSeconds > 0 {
				effInterval := s.EffectiveTrendIntervalSeconds(cfg, now)
				intervalByTarget[tid] = effInterval
				if lb := TrendLookback(effInterval); lb > maxLookback {
					maxLookback = lb
				}
				break
			}
		}
	}

	samplesByTarget, err := s.Liveness.ListByTargetsSince(targetIDs, now.Add(-maxLookback))
	if err != nil {
		return nil, err
	}

	intelKeys := s.nonLivenessDetectorKeys()
	latestByTarget, err := s.Runs.ListLatestByTargets(targetIDs, intelKeys, 1)
	if err != nil {
		return nil, err
	}

	candy24hByTarget, err := s.Runs.ListByTargetsSince(targetIDs, DetectorKeyCandy, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}

	jobs := s.manualJobProgress(now)
	out := make([]TargetOverview, 0, len(targets))
	for i := range targets {
		t := targets[i]
		ov, err := s.assembleTargetOverview(
			&t,
			now,
			jobs[t.ID],
			cfgsByTarget[t.ID],
			intervalByTarget[t.ID],
			samplesByTarget[t.ID],
			latestByTarget[t.ID],
			candy24hByTarget[t.ID],
		)
		if err != nil {
			return nil, err
		}
		out = append(out, *ov)
	}
	return out, nil
}

// TargetCompareItem 多目标横向对比视图中的单个目标摘要与性能曲线。
type TargetCompareItem struct {
	Target          *storage.ProbeTarget                    `json:"target"`
	Performance     PerformanceSummary                      `json:"performance"`
	CandyPassed24h  int                                     `json:"candy_passed_24h"`
	CandyChecked24h int                                     `json:"candy_checked_24h"`
	LMFPDRank1Count int                                     `json:"lmfpd_rank1_count"`
	LMFPDChecked    int                                     `json:"lmfpd_checked"`
	LatestRuns      map[string]storage.ProbeIntelligenceRun `json:"latest_runs"`
	Trend           []PerformanceTrendPoint                 `json:"trend"`
}

// TargetCompareResult 多目标横向对比响应。
type TargetCompareResult struct {
	Window        string              `json:"window"`
	BucketMinutes int                 `json:"bucket_minutes"`
	Items         []TargetCompareItem `json:"items"`
}

// 指纹分布仅供后台样本查询使用，公共性能汇总不持有这些字段。
type SampleRangeSummary struct {
	SpeedSummary
	ServiceTierCounts    map[string]int `json:"service_tier_counts"`
	RequestIDShapeCounts map[string]int `json:"request_id_shape_counts"`
}

type ProbeSamplePage struct {
	Items        []storage.ProbeLivenessSample `json:"items"`
	HasMore      bool                          `json:"has_more"`
	NextBeforeID uint                          `json:"next_before_id"`
	Summary      SampleRangeSummary            `json:"summary"`
}

func (s *Service) GetTargetSamples(targetID uint, q storage.ProbeSampleQuery) (*ProbeSamplePage, error) {
	if _, err := s.Targets.FindByID(targetID); err != nil {
		return nil, err
	}
	items, more, err := s.Liveness.ListSamplePage(targetID, q)
	if err != nil {
		return nil, err
	}
	rows, err := s.Liveness.ListSpeedMetrics(targetID, q)
	if err != nil {
		return nil, err
	}
	var acc speedAccumulator
	summary := SampleRangeSummary{ServiceTierCounts: map[string]int{}, RequestIDShapeCounts: map[string]int{}}
	for _, row := range rows {
		acc.add(row)
		if row.ServiceTier != "" {
			summary.ServiceTierCounts[row.ServiceTier]++
		}
		if row.RequestIDShape != "" {
			summary.RequestIDShapeCounts[row.RequestIDShape]++
		}
	}
	summary.SpeedSummary = acc.summary()
	page := &ProbeSamplePage{Items: items, HasMore: more, Summary: summary}
	if more {
		page.NextBeforeID = items[len(items)-1].ID
	}
	return page, nil
}

// GetTargetPerformanceTrend 查询单个目标在 6h / 24h / 7d 窗口下的分桶性能趋势。
func (s *Service) GetTargetPerformanceTrend(targetID uint, windowRaw string) (*PerformanceTrendSeries, error) {
	if _, err := s.Targets.FindByID(targetID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	_, span, bucketDur, _ := NormalizeTrendWindow(windowRaw)
	samples, err := s.Liveness.ListByTargetSince(targetID, now.Add(-span-bucketDur))
	if err != nil {
		return nil, err
	}
	win, bucketMin, points := AggregatePerformanceTrend(samples, windowRaw, now)
	return &PerformanceTrendSeries{
		TargetID:      targetID,
		Window:        win,
		BucketMinutes: bucketMin,
		Points:        points,
	}, nil
}

// CompareTargets 横向对比指定目标集合（为空时默认取前 6 个启用目标）在同时间轴下的性能与智力表现。
func (s *Service) CompareTargets(targetIDs []uint, windowRaw string) (*TargetCompareResult, error) {
	now := time.Now().UTC()
	win, span, bucketDur, _ := NormalizeTrendWindow(windowRaw)
	bucketMin := int(bucketDur / time.Minute)

	allTargets, err := s.ListTargets()
	if err != nil {
		return nil, err
	}
	selected := make([]storage.ProbeTarget, 0, len(allTargets))
	if len(targetIDs) > 0 {
		byID := make(map[uint]storage.ProbeTarget, len(allTargets))
		for _, t := range allTargets {
			byID[t.ID] = t
		}
		seen := make(map[uint]struct{}, len(targetIDs))
		for _, id := range targetIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			if t, ok := byID[id]; ok {
				seen[id] = struct{}{}
				selected = append(selected, t)
			}
		}
	} else {
		for _, t := range allTargets {
			if !t.Enabled {
				continue
			}
			selected = append(selected, t)
			if len(selected) >= 6 {
				break
			}
		}
	}

	sinceLiveness := now.Add(-span - bucketDur)
	if span < 24*time.Hour {
		sinceLiveness = now.Add(-24 * time.Hour)
	}
	sinceRuns := now.Add(-span)
	if span < 24*time.Hour {
		sinceRuns = now.Add(-24 * time.Hour)
	}

	items := make([]TargetCompareItem, 0, len(selected))
	for i := range selected {
		t := selected[i]
		samples, err := s.Liveness.ListByTargetSince(t.ID, sinceLiveness)
		if err != nil {
			return nil, err
		}
		perf, _ := AggregateLiveness(samples, now, LivenessBucketDuration(0))
		_, _, points := AggregatePerformanceTrend(samples, win, now)

		latestRuns := make(map[string]storage.ProbeIntelligenceRun)
		for _, meta := range s.Registry.ListMeta() {
			if meta.Category == DetectorCategoryLiveness {
				continue
			}
			runs, err := s.Runs.ListByTargetAndDetector(t.ID, meta.Key, 1)
			if err == nil && len(runs) > 0 {
				latestRuns[meta.Key] = runs[0]
			}
		}

		candyRuns, err := s.Runs.ListByTargetAndDetectorSince(t.ID, DetectorKeyCandy, sinceRuns)
		var candyPassed, candyChecked int
		if err == nil {
			for _, r := range candyRuns {
				if r.Status == storage.IntelligenceStatusError {
					continue
				}
				candyChecked++
				if r.Status == storage.IntelligenceStatusNormal {
					candyPassed++
				}
			}
		}

		fpRuns, err := s.Runs.ListByTargetAndDetectorSince(t.ID, DetectorKeyLMFPD, sinceRuns)
		var fpRank1, fpChecked int
		if err == nil {
			for _, r := range fpRuns {
				if r.Status == storage.IntelligenceStatusError {
					continue
				}
				fpChecked++
				if r.ClaimedRank == 1 || (r.ClaimedRank == 0 && r.Status == storage.IntelligenceStatusNormal) {
					fpRank1++
				}
			}
		}

		targetCopy := t
		items = append(items, TargetCompareItem{
			Target:          &targetCopy,
			Performance:     perf,
			CandyPassed24h:  candyPassed,
			CandyChecked24h: candyChecked,
			LMFPDRank1Count: fpRank1,
			LMFPDChecked:    fpChecked,
			LatestRuns:      latestRuns,
			Trend:           points,
		})
	}

	return &TargetCompareResult{
		Window:        win,
		BucketMinutes: bucketMin,
		Items:         items,
	}, nil
}

// GetTargetOverview 获取单目标的 24h 性能汇总、60 分钟趋势、最近采样及检测器配置。
func (s *Service) GetTargetOverview(targetID uint) (*TargetOverview, error) {
	target, err := s.GetTarget(targetID)
	if err != nil {
		return nil, err
	}
	return s.buildTargetOverview(target, time.Now().UTC())
}

func (s *Service) nonLivenessDetectorKeys() []string {
	metas := s.Registry.ListMeta()
	keys := make([]string, 0, len(metas))
	for _, meta := range metas {
		if meta.Category == DetectorCategoryLiveness {
			continue
		}
		keys = append(keys, meta.Key)
	}
	return keys
}

func (s *Service) buildTargetOverview(target *storage.ProbeTarget, now time.Time) (*TargetOverview, error) {
	cfgs, err := s.Configs.ListByTarget(target.ID)
	if err != nil {
		return nil, err
	}
	intervalSec := 0
	for _, cfg := range cfgs {
		if cfg.DetectorKey == DetectorKeyLiveness && cfg.IntervalSeconds > 0 {
			intervalSec = s.EffectiveTrendIntervalSeconds(cfg, now)
			break
		}
	}
	since := now.Add(-24 * time.Hour)
	if lookback := TrendLookback(intervalSec); lookback > 24*time.Hour {
		since = now.Add(-lookback)
	}
	samples, err := s.Liveness.ListByTargetSince(target.ID, since)
	if err != nil {
		return nil, err
	}
	latestByTarget, err := s.Runs.ListLatestByTargets([]uint{target.ID}, s.nonLivenessDetectorKeys(), 1)
	if err != nil {
		return nil, err
	}
	candy24h, err := s.Runs.ListByTargetAndDetectorSince(target.ID, DetectorKeyCandy, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	return s.assembleTargetOverview(target, now, s.manualJobProgress(now)[target.ID], cfgs, intervalSec, samples, latestByTarget[target.ID], candy24h)
}

func (s *Service) assembleTargetOverview(
	target *storage.ProbeTarget,
	now time.Time,
	job *ManualJobProgress,
	cfgs []storage.ProbeDetectorConfig,
	intervalSec int,
	samples []storage.ProbeLivenessSample,
	latestByDet map[string][]storage.ProbeIntelligenceRun,
	candy24h []storage.ProbeIntelligenceRun,
) (*TargetOverview, error) {
	perf, trend := AggregateLiveness(samples, now, LivenessBucketDuration(intervalSec))

	// 优先直接从已拉取的 samples 切片尾部倒序取最近 20 条，避免重复查库；不足 20 条时再按需回退查历史。
	var recent []storage.ProbeLivenessSample
	if len(samples) >= 20 {
		recent = make([]storage.ProbeLivenessSample, 0, 20)
		for i := len(samples) - 1; i >= len(samples)-20; i-- {
			recent = append(recent, samples[i])
		}
	} else {
		var err error
		recent, err = s.Liveness.ListRecentByTarget(target.ID, 20)
		if err != nil {
			return nil, err
		}
	}

	for i := range recent {
		if recent[i].LegacyShortSpan() && recent[i].TPSInvalidReason == "" {
			recent[i].TPS = 0
			recent[i].TPSInvalidReason = "span_too_short"
		}
	}
	latestRuns := make(map[string]storage.ProbeIntelligenceRun, len(latestByDet))
	for detKey, runs := range latestByDet {
		if len(runs) > 0 {
			latestRuns[detKey] = runs[0]
		}
	}

	var candyPassed, candyChecked int
	for _, r := range candy24h {
		if r.Status == storage.IntelligenceStatusError {
			continue
		}
		candyChecked++
		if r.Status == storage.IntelligenceStatusNormal {
			candyPassed++
		}
	}

	if cfgs == nil {
		cfgs = []storage.ProbeDetectorConfig{}
	}
	return &TargetOverview{
		Target:             target,
		ManualJob:          job,
		Performance:        perf,
		Trend:              trend,
		TrendWindowMinutes: TrendWindowMinutes(intervalSec),
		RecentSamples:      recent,
		DetectorConfig:     cfgs,
		LatestRuns:         latestRuns,
		CandyPassed24h:     candyPassed,
		CandyChecked24h:    candyChecked,
	}, nil
}

func (s *Service) lockKeyName(name string) func() {
	v, _ := s.keyLocks.LoadOrStore(name, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

var nonSlugCharsRe = regexp.MustCompile(`[^a-z0-9-]+`)

func normalizeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, " ", "-")
	s = nonSlugCharsRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

func slugFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return ""
	}
	return normalizeSlug(u.Hostname())
}

func (s *Service) resolveUniqueTargetSlug(existing *storage.ProbeTarget, name, rawSlug, baseURL, channelHint string) (string, error) {
	all, err := s.Targets.List()
	if err != nil {
		return "", err
	}
	used := make(map[string]storage.ProbeTarget, len(all))
	for _, item := range all {
		if existing != nil && item.ID == existing.ID {
			continue
		}
		used[item.Slug] = item
	}

	trimmedRaw := strings.TrimSpace(rawSlug)
	if trimmedRaw != "" {
		slug := normalizeSlug(trimmedRaw)
		if slug == "" {
			return "", errors.New("URL 标识 Slug 仅支持英文字母、数字和连字符（-）")
		}
		if other, exists := used[slug]; exists {
			return "", fmt.Errorf("URL 标识 Slug %q 已被监测目标 #%d（%s）占用，请更换或留空自动生成", slug, other.ID, other.Name)
		}
		return slug, nil
	}

	if existing != nil && strings.TrimSpace(existing.Slug) != "" {
		if _, exists := used[existing.Slug]; !exists {
			return existing.Slug, nil
		}
	}

	return unusedTargetSlug(used, name, baseURL, channelHint), nil
}

func unusedTargetSlug[T any](used map[string]T, name, baseURL, channelHint string) string {
	base := normalizeSlug(name)
	if base == "" {
		base = slugFromURL(baseURL)
	}
	if base == "" {
		base = slugFromURL(channelHint)
	}
	if base == "" {
		base = normalizeSlug(channelHint)
	}
	if base == "" {
		base = "target"
	}

	candidate := base
	for n := 2; ; n++ {
		if _, exists := used[candidate]; !exists {
			return candidate
		}
		suffix := "-" + strconv.Itoa(n)
		prefix := base
		if len(prefix) > 64-len(suffix) {
			prefix = strings.TrimRight(prefix[:64-len(suffix)], "-")
		}
		if prefix == "" {
			prefix = "target"
		}
		candidate = prefix + suffix
	}
}

func friendlyTargetSaveError(err error, slug string) error {
	if err == nil {
		return nil
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "unique") || strings.Contains(low, "duplicate") {
		if strings.Contains(low, "slug") {
			return fmt.Errorf("URL 标识 Slug %q 已被其他监测目标占用，请更换或留空自动生成", slug)
		}
		return errors.New("监测目标保存发生唯一标识冲突，请重试或修改 Slug")
	}
	return err
}

func stableProbeKeyName(channelID uint, groupID *int64, groupName string) string {
	if groupID != nil && *groupID > 0 {
		return fmt.Sprintf("uops-probe-ch%d-sg%d", channelID, *groupID)
	}
	if slug := normalizeSlug(groupName); slug != "" {
		return fmt.Sprintf("uops-probe-ch%d-sgn-%s", channelID, slug)
	}
	return fmt.Sprintf("uops-probe-ch%d-default", channelID)
}

func normalizeSourceKind(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), storage.ProbeSourceChannel) {
		return storage.ProbeSourceChannel
	}
	return storage.ProbeSourceDirect
}

func normalizeAPIKeySource(raw, sourceKind string) string {
	if sourceKind == storage.ProbeSourceChannel && strings.EqualFold(strings.TrimSpace(raw), storage.ProbeAPIKeyAutoChannelKey) {
		return storage.ProbeAPIKeyAutoChannelKey
	}
	return storage.ProbeAPIKeyManual
}

func normalizeFamily(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case storage.ProbeFamilyClaude, storage.ProbeFamilyCodex, storage.ProbeFamilyGrok, storage.ProbeFamilyDomestic:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return storage.ProbeFamilyOther
	}
}

func normalizeTargetProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case storage.ProbeProtocolOpenAIResponses, "responses":
		return storage.ProbeProtocolOpenAIResponses
	case storage.ProbeProtocolAnthropic, "claude":
		return storage.ProbeProtocolAnthropic
	default:
		return storage.ProbeProtocolOpenAIChat
	}
}

func normalizeAuthStyle(raw, proto string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case storage.GatewayProviderAuthBearer, storage.GatewayProviderAuthXAPIKey, storage.GatewayProviderAuthBoth:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		if normalizeTargetProtocol(proto) == storage.ProbeProtocolAnthropic {
			return storage.GatewayProviderAuthXAPIKey
		}
		return storage.GatewayProviderAuthBearer
	}
}

func maskSecret(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 8 {
		if len(s) <= 2 {
			return "***"
		}
		return s[:2] + "***"
	}
	return s[:4] + "..." + s[len(s)-4:]
}
