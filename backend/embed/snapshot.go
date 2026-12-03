package embed

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

// PublicCandySummary 对外展示的 Candy 24h 检测摘要。
type PublicCandySummary struct {
	Enabled       bool       `json:"enabled"`
	ModelName     string     `json:"model_name,omitempty"`
	Passed24h     int        `json:"passed_24h"`
	Checked24h    int        `json:"checked_24h"`
	LatestStatus  string     `json:"latest_status,omitempty"`
	LatestSummary string     `json:"latest_summary,omitempty"`
	LatestAt      *time.Time `json:"latest_at,omitempty"`
}

// PublicFingerprintSummary 对外展示的 lmfpd 指纹排名摘要（仅供参考）。
type PublicFingerprintSummary struct {
	Enabled       bool       `json:"enabled"`
	ModelName     string     `json:"model_name,omitempty"`
	ClaimedRank   int        `json:"claimed_rank,omitempty"`
	TopCandidate  string     `json:"top_candidate,omitempty"`
	LatestStatus  string     `json:"latest_status,omitempty"`
	LatestSummary string     `json:"latest_summary,omitempty"`
	LatestAt      *time.Time `json:"latest_at,omitempty"`
}

// PublicPelicanSummary 对外展示的最新画鹈鹕缩略摘要。
type PublicPelicanSummary struct {
	Enabled            bool       `json:"enabled"`
	ModelName          string     `json:"model_name,omitempty"`
	LatestRunUUID      string     `json:"latest_run_uuid,omitempty"`
	LatestStatus       string     `json:"latest_status,omitempty"`
	LatestAt           *time.Time `json:"latest_at,omitempty"`
	LatestOutputTokens int        `json:"latest_output_tokens,omitempty"`
}

// PublicLivenessLatest is the public subset of the latest liveness sample.
type PublicLivenessLatest struct {
	Success      bool      `json:"success"`
	ErrorClass   string    `json:"error_class,omitempty"`
	HTTPStatus   int       `json:"http_status,omitempty"`
	FirstTokenMS int64     `json:"first_token_ms,omitempty"`
	LatencyMS    int64     `json:"latency_ms,omitempty"`
	OutputTokens int       `json:"output_tokens,omitempty"`
	TPS          float64   `json:"tps,omitempty"`
	ObservedAt   time.Time `json:"observed_at"`
}

// PublicTargetStatus 对外公开的单行渠道性能与智力检测视图（绝对不含密钥、BaseURL、内部笔记）。
type PublicTargetStatus struct {
	Slug               string                            `json:"slug"`
	Name               string                            `json:"name"`
	Family             string                            `json:"family"`
	Performance        *intelligence.PerformanceSummary  `json:"performance,omitempty"`
	Trend              []intelligence.AvailabilityBucket `json:"trend,omitempty"`
	TrendWindowMinutes int                               `json:"trend_window_minutes,omitempty"`
	LatestLiveness     *PublicLivenessLatest             `json:"latest_liveness,omitempty"`
	Candy              *PublicCandySummary               `json:"candy,omitempty"`
	Fingerprint        *PublicFingerprintSummary         `json:"fingerprint,omitempty"`
	Pelican            *PublicPelicanSummary             `json:"pelican,omitempty"`
	LastUpdatedAt      *time.Time                        `json:"last_updated_at,omitempty"`
}

// SiteSnapshot 站点完整对外快照（供 /embed SSR 与 /api/public/status JSON 共用）。
type SiteSnapshot struct {
	Site        SitePublicMeta       `json:"site"`
	GeneratedAt time.Time            `json:"generated_at"`
	LatestData  *time.Time           `json:"latest_data_at,omitempty"`
	Targets     []PublicTargetStatus `json:"targets"`
}

// SitePublicMeta 站点对外公开元信息（不含允许域名列表等管理侧配置）。
type SitePublicMeta struct {
	Slug               string `json:"slug"`
	Title              string `json:"title"`
	Eyebrow            string `json:"eyebrow"`
	Theme              string `json:"theme"`
	RefreshSeconds     int    `json:"refresh_seconds"`
	ShowIdentityColumn bool   `json:"show_identity_column"`
}

// CandyHistoryView Candy 钻取页数据模型。
type CandyHistoryView struct {
	Site        SitePublicMeta
	TargetName  string
	TargetSlug  string
	Family      string
	ModelName   string
	GeneratedAt time.Time
	PassedCount int
	TotalCount  int
	Runs        []CandyRunItem
}

// CandyRunItem 单次 Candy 历史记录（仅脱敏展示项）。
type CandyRunItem struct {
	RunUUID         string
	ModelName       string
	ReasoningEffort string
	Status          string
	Summary         string
	Answer          string
	LatencyMS       int64
	FirstTokenMS    int64
	OutputTokens    int
	ErrorMessage    string
	ObservedAt      time.Time
}

// FingerprintCandidate 单个指纹候选排名项。
type FingerprintCandidate struct {
	ID          string  `json:"id"`
	DisplayName string  `json:"display_name"`
	Family      string  `json:"family"`
	Probability float64 `json:"probability"`
	Rank        int     `json:"rank"`
}

// FingerprintRunItem 单次 lmfpd 指纹历史记录。
type FingerprintRunItem struct {
	RunUUID          string
	ModelName        string
	ReasoningEffort  string
	ClaimedModel     string
	ClaimedRank      int
	ClaimedInBank    bool
	TopCandidate     string
	Decision         string
	Probability      float64
	FamilyPrediction string
	Status           string
	Summary          string
	LatencyMS        int64
	OutputTokens     int
	ErrorMessage     string
	TopCandidates    []FingerprintCandidate
	ObservedAt       time.Time
}

// FingerprintHistoryView lmfpd 指纹钻取页数据模型。
type FingerprintHistoryView struct {
	Site        SitePublicMeta
	TargetName  string
	TargetSlug  string
	Family      string
	ModelName   string
	GeneratedAt time.Time
	Runs        []FingerprintRunItem
}

// PelicanGalleryItem Pelican 画廊单张卡片。
type PelicanGalleryItem struct {
	RunUUID         string
	ModelName       string
	ReasoningEffort string
	Status          string
	Summary         string
	LatencyMS       int64
	OutputTokens    int
	ObservedAt      time.Time
}

// PelicanDayGroup 按本地自然日分组的 Pelican 画廊分区。
type PelicanDayGroup struct {
	Date       string // YYYY-MM-DD（本地时区，与页面展示时间一致）
	Label      string // 如「今天」「昨天」或 YYYY-MM-DD
	ShortLabel string // 顶部快速跳转标签：如「今天」「昨天」或 MM-DD
	Weekday    string // 如「周二」
	Items      []PelicanGalleryItem
}

// PelicanGalleryView Pelican 画廊页数据模型。
type PelicanGalleryView struct {
	Site        SitePublicMeta
	TargetName  string
	TargetSlug  string
	Family      string
	ModelName   string
	GeneratedAt time.Time
	Items       []PelicanGalleryItem
	DayGroups   []PelicanDayGroup
}

// BuildSiteSnapshot 为指定嵌入站点聚合只读公开快照（使用批量查询消除 N+1 读放大）。
func (s *Service) BuildSiteSnapshot(site *SiteDTO) (*SiteSnapshot, error) {
	now := s.nowUTC()
	targets, err := s.resolveSiteTargets(site)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return &SiteSnapshot{
			Site:        sitePublicMeta(site),
			GeneratedAt: now,
			Targets:     []PublicTargetStatus{},
		}, nil
	}

	targetIDs := make([]uint, len(targets))
	for i := range targets {
		targetIDs[i] = targets[i].ID
	}

	cfgsByTarget, err := s.Configs.ListByTargets(targetIDs)
	if err != nil {
		return nil, err
	}

	maxLookback := 24 * time.Hour
	livenessTargetIDs := make([]uint, 0, len(targets))
	intervalByTarget := make(map[uint]int, len(targets))
	for _, tid := range targetIDs {
		for _, cfg := range cfgsByTarget[tid] {
			if cfg.DetectorKey == intelligence.DetectorKeyLiveness && isPublicDetector(&cfg) {
				livenessTargetIDs = append(livenessTargetIDs, tid)
				intervalByTarget[tid] = cfg.IntervalSeconds
				if lb := intelligence.TrendLookback(cfg.IntervalSeconds); lb > maxLookback {
					maxLookback = lb
				}
				break
			}
		}
	}

	samplesByTarget, err := s.Liveness.ListByTargetsSince(livenessTargetIDs, now.Add(-maxLookback))
	if err != nil {
		return nil, err
	}

	var (
		candy24hByTarget map[uint][]storage.ProbeIntelligenceRun
		latestCFByTarget map[uint]map[string][]storage.ProbeIntelligenceRun
		pelicansByTarget map[uint]map[string][]storage.ProbeIntelligenceRun
	)
	if site.ShowIdentityColumn {
		candy24hByTarget, err = s.Runs.ListByTargetsSince(targetIDs, intelligence.DetectorKeyCandy, now.Add(-24*time.Hour))
		if err != nil {
			return nil, err
		}
		latestCFByTarget, err = s.Runs.ListLatestByTargets(
			targetIDs,
			[]string{intelligence.DetectorKeyCandy, intelligence.DetectorKeyLMFPD},
			1,
		)
		if err != nil {
			return nil, err
		}
		pelicansByTarget, err = s.Runs.ListLatestByTargets(
			targetIDs,
			[]string{intelligence.DetectorKeyPelican},
			10,
		)
		if err != nil {
			return nil, err
		}
	}

	rows := make([]PublicTargetStatus, 0, len(targets))
	var latestData *time.Time

	for i := range targets {
		t := &targets[i]
		row := buildTargetRowFromBatch(
			t,
			site.ShowIdentityColumn,
			now,
			intervalByTarget[t.ID],
			cfgsByTarget[t.ID],
			samplesByTarget[t.ID],
			candy24hByTarget[t.ID],
			latestCFByTarget[t.ID],
			pelicansByTarget[t.ID][intelligence.DetectorKeyPelican],
		)
		if row.Performance == nil && row.Candy == nil && row.Fingerprint == nil && row.Pelican == nil {
			continue
		}
		if row.LastUpdatedAt != nil && (latestData == nil || row.LastUpdatedAt.After(*latestData)) {
			ts := *row.LastUpdatedAt
			latestData = &ts
		}
		rows = append(rows, row)
	}

	return &SiteSnapshot{
		Site:        sitePublicMeta(site),
		GeneratedAt: now,
		LatestData:  latestData,
		Targets:     rows,
	}, nil
}

// BuildCandyHistory 构建某公开目标的最近 Candy 钻取历史。
func (s *Service) BuildCandyHistory(site *SiteDTO, targetSlug string, limit int) (*CandyHistoryView, error) {
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	target, cfg, err := s.resolveVisibleTargetDetector(site, targetSlug, intelligence.DetectorKeyCandy)
	if err != nil {
		return nil, err
	}
	runs, err := s.Runs.ListByTargetAndDetector(target.ID, intelligence.DetectorKeyCandy, limit)
	if err != nil {
		return nil, err
	}

	items := make([]CandyRunItem, 0, len(runs))
	passed, total := 0, 0
	for _, r := range runs {
		if r.Status != storage.IntelligenceStatusError {
			total++
			if r.Status == storage.IntelligenceStatusNormal {
				passed++
			}
		}
		var detail struct {
			Answer string `json:"answer"`
		}
		if strings.TrimSpace(r.DetailJSON) != "" {
			_ = json.Unmarshal([]byte(r.DetailJSON), &detail)
		}
		items = append(items, CandyRunItem{
			RunUUID:         r.RunUUID,
			ModelName:       r.ModelName,
			ReasoningEffort: r.ReasoningEffort,
			Status:          r.Status,
			Summary:         r.Summary,
			Answer:          strings.TrimSpace(detail.Answer),
			LatencyMS:       r.LatencyMS,
			FirstTokenMS:    r.FirstTokenMS,
			OutputTokens:    r.OutputTokens,
			ErrorMessage:    r.ErrorMessage,
			ObservedAt:      r.ObservedAt.UTC(),
		})
	}

	modelName := ""
	if cfg != nil {
		modelName = cfg.ModelName
	}
	if modelName == "" && len(items) > 0 {
		modelName = items[0].ModelName
	}

	return &CandyHistoryView{
		Site:        sitePublicMeta(site),
		TargetName:  target.Name,
		TargetSlug:  target.Slug,
		Family:      target.Family,
		ModelName:   modelName,
		GeneratedAt: s.nowUTC(),
		PassedCount: passed,
		TotalCount:  total,
		Runs:        items,
	}, nil
}

// BuildFingerprintHistory 构建某公开目标的最近 lmfpd 指纹排名历史。
func (s *Service) BuildFingerprintHistory(site *SiteDTO, targetSlug string, limit int) (*FingerprintHistoryView, error) {
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	target, cfg, err := s.resolveVisibleTargetDetector(site, targetSlug, intelligence.DetectorKeyLMFPD)
	if err != nil {
		return nil, err
	}
	runs, err := s.Runs.ListByTargetAndDetector(target.ID, intelligence.DetectorKeyLMFPD, limit)
	if err != nil {
		return nil, err
	}

	items := make([]FingerprintRunItem, 0, len(runs))
	for _, r := range runs {
		var detail struct {
			ClaimedModel     string                 `json:"claimed_model"`
			ClaimedInBank    bool                   `json:"claimed_in_bank"`
			Decision         string                 `json:"decision"`
			Probability      float64                `json:"probability"`
			FamilyPrediction string                 `json:"family_prediction"`
			TopCandidates    []FingerprintCandidate `json:"top_candidates"`
		}
		if strings.TrimSpace(r.DetailJSON) != "" {
			_ = json.Unmarshal([]byte(r.DetailJSON), &detail)
		}
		for i := range detail.TopCandidates {
			if detail.TopCandidates[i].Rank <= 0 {
				detail.TopCandidates[i].Rank = i + 1
			}
			if detail.TopCandidates[i].DisplayName == "" {
				detail.TopCandidates[i].DisplayName = detail.TopCandidates[i].ID
			}
		}
		claimedModel := detail.ClaimedModel
		if claimedModel == "" {
			claimedModel = r.ModelName
		}
		items = append(items, FingerprintRunItem{
			RunUUID:          r.RunUUID,
			ModelName:        r.ModelName,
			ReasoningEffort:  r.ReasoningEffort,
			ClaimedModel:     claimedModel,
			ClaimedRank:      r.ClaimedRank,
			ClaimedInBank:    detail.ClaimedInBank,
			TopCandidate:     r.TopCandidate,
			Decision:         detail.Decision,
			Probability:      detail.Probability,
			FamilyPrediction: detail.FamilyPrediction,
			Status:           r.Status,
			Summary:          r.Summary,
			LatencyMS:        r.LatencyMS,
			OutputTokens:     r.OutputTokens,
			ErrorMessage:     r.ErrorMessage,
			TopCandidates:    detail.TopCandidates,
			ObservedAt:       r.ObservedAt.UTC(),
		})
	}

	modelName := ""
	if cfg != nil {
		modelName = cfg.ModelName
	}
	if modelName == "" && len(items) > 0 {
		modelName = items[0].ModelName
	}

	return &FingerprintHistoryView{
		Site:        sitePublicMeta(site),
		TargetName:  target.Name,
		TargetSlug:  target.Slug,
		Family:      target.Family,
		ModelName:   modelName,
		GeneratedAt: s.nowUTC(),
		Runs:        items,
	}, nil
}

// BuildPelicanGallery 构建某公开目标的最近 Pelican 沙箱画廊列表。
func (s *Service) BuildPelicanGallery(site *SiteDTO, targetSlug string, limit int) (*PelicanGalleryView, error) {
	if limit <= 0 {
		limit = DefaultPelicanLimit
	}
	target, cfg, err := s.resolveVisibleTargetDetector(site, targetSlug, intelligence.DetectorKeyPelican)
	if err != nil {
		return nil, err
	}
	// 多拉取一些记录以跳过失败运行，仅保留成功生成画面的 normal 记录。
	fetchLimit := limit * 3
	if fetchLimit < 36 {
		fetchLimit = 36
	}
	runs, err := s.Runs.ListByTargetAndDetector(target.ID, intelligence.DetectorKeyPelican, fetchLimit)
	if err != nil {
		return nil, err
	}

	items := make([]PelicanGalleryItem, 0, limit)
	for _, r := range runs {
		if r.Status != storage.IntelligenceStatusNormal {
			continue
		}
		// 缓存复用只是上一张原图的副本，画廊按「一次真实作画」计数。
		if r.ReusedFromRunID != nil {
			continue
		}
		items = append(items, PelicanGalleryItem{
			RunUUID:         r.RunUUID,
			ModelName:       r.ModelName,
			ReasoningEffort: r.ReasoningEffort,
			Status:          r.Status,
			Summary:         r.Summary,
			LatencyMS:       r.LatencyMS,
			OutputTokens:    r.OutputTokens,
			ObservedAt:      r.ObservedAt.UTC(),
		})
		if len(items) >= limit {
			break
		}
	}

	modelName := ""
	if cfg != nil {
		modelName = cfg.ModelName
	}
	if modelName == "" && len(items) > 0 {
		modelName = items[0].ModelName
	}

	now := s.nowUTC()
	return &PelicanGalleryView{
		Site:        sitePublicMeta(site),
		TargetName:  target.Name,
		TargetSlug:  target.Slug,
		Family:      target.Family,
		ModelName:   modelName,
		GeneratedAt: now,
		Items:       items,
		DayGroups:   groupPelicanItemsByDay(items, now),
	}, nil
}

var weekdayCN = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

func groupPelicanItemsByDay(items []PelicanGalleryItem, now time.Time) []PelicanDayGroup {
	if len(items) == 0 {
		return []PelicanDayGroup{}
	}
	nowLocal := now.Local()
	todayKey := nowLocal.Format("2006-01-02")
	yesterdayKey := nowLocal.AddDate(0, 0, -1).Format("2006-01-02")

	groups := make([]PelicanDayGroup, 0, 7)
	indexByDate := make(map[string]int, 7)
	for _, item := range items {
		localTime := item.ObservedAt.Local()
		dateKey := localTime.Format("2006-01-02")
		if idx, ok := indexByDate[dateKey]; ok {
			groups[idx].Items = append(groups[idx].Items, item)
			continue
		}
		label := dateKey
		shortLabel := localTime.Format("01-02")
		switch dateKey {
		case todayKey:
			label = "今天"
			shortLabel = "今天"
		case yesterdayKey:
			label = "昨天"
			shortLabel = "昨天"
		}
		indexByDate[dateKey] = len(groups)
		groups = append(groups, PelicanDayGroup{
			Date:       dateKey,
			Label:      label,
			ShortLabel: shortLabel,
			Weekday:    weekdayCN[localTime.Weekday()],
			Items:      []PelicanGalleryItem{item},
		})
	}
	return groups
}

// ResolvePelicanArtifact 校验访问边界并返回单张 Pelican HTML/SVG 文档。
// 防止越权访问未对外公开、被禁用或不属于该 site 的检测产物。
func (s *Service) ResolvePelicanArtifact(site *SiteDTO, runUUID string) (string, error) {
	if !site.ShowIdentityColumn {
		return "", ErrArtifactNotFound
	}
	run, err := s.Runs.FindByUUID(runUUID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrArtifactNotFound
		}
		return "", err
	}
	if run.DetectorKey != intelligence.DetectorKeyPelican || strings.TrimSpace(run.ArtifactSVG) == "" {
		return "", ErrArtifactNotFound
	}

	visibleTargets, err := s.resolveSiteTargets(site)
	if err != nil {
		return "", err
	}
	allowedTarget := false
	for _, t := range visibleTargets {
		if t.ID == run.TargetID {
			allowedTarget = true
			break
		}
	}
	if !allowedTarget {
		return "", ErrArtifactNotFound
	}

	cfg, err := s.Configs.Find(run.TargetID, intelligence.DetectorKeyPelican)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrArtifactNotFound
		}
		return "", err
	}
	if !isPublicDetector(cfg) {
		return "", ErrArtifactNotFound
	}
	return run.ArtifactSVG, nil
}

func (s *Service) resolveSiteTargets(site *SiteDTO) ([]storage.ProbeTarget, error) {
	visible, err := s.Targets.ListEmbedVisible()
	if err != nil {
		return nil, err
	}
	if len(site.TargetIDs) == 0 {
		return visible, nil
	}
	byID := make(map[uint]storage.ProbeTarget, len(visible))
	for _, t := range visible {
		byID[t.ID] = t
	}
	ordered := make([]storage.ProbeTarget, 0, len(site.TargetIDs))
	for _, id := range site.TargetIDs {
		if t, ok := byID[id]; ok {
			ordered = append(ordered, t)
		}
	}
	return ordered, nil
}

func (s *Service) resolveVisibleTargetDetector(site *SiteDTO, targetSlug, detectorKey string) (*storage.ProbeTarget, *storage.ProbeDetectorConfig, error) {
	if !site.ShowIdentityColumn {
		return nil, nil, ErrTargetNotVisible
	}
	slug := normalizeSlug(targetSlug)
	if slug == "" {
		return nil, nil, ErrTargetNotVisible
	}
	visible, err := s.resolveSiteTargets(site)
	if err != nil {
		return nil, nil, err
	}
	var target *storage.ProbeTarget
	for i := range visible {
		if visible[i].Slug == slug {
			t := visible[i]
			target = &t
			break
		}
	}
	if target == nil {
		return nil, nil, ErrTargetNotVisible
	}
	cfg, err := s.Configs.Find(target.ID, detectorKey)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrTargetNotVisible
		}
		return nil, nil, err
	}
	if !isPublicDetector(cfg) {
		return nil, nil, ErrTargetNotVisible
	}
	return target, cfg, nil
}

func isPublicDetector(cfg *storage.ProbeDetectorConfig) bool {
	return cfg != nil && cfg.Enabled && cfg.EmbedVisible
}

func buildTargetRowFromBatch(
	target *storage.ProbeTarget,
	includeIdentity bool,
	now time.Time,
	intervalSec int,
	cfgs []storage.ProbeDetectorConfig,
	samples []storage.ProbeLivenessSample,
	candy24h []storage.ProbeIntelligenceRun,
	latestCF map[string][]storage.ProbeIntelligenceRun,
	recentPelicans []storage.ProbeIntelligenceRun,
) PublicTargetStatus {
	row := PublicTargetStatus{Slug: target.Slug, Name: target.Name, Family: target.Family}
	updateTime := func(observedAt time.Time) *time.Time {
		ts := observedAt.UTC()
		if row.LastUpdatedAt == nil || ts.After(*row.LastUpdatedAt) {
			row.LastUpdatedAt = &ts
		}
		return &ts
	}

	cfgMap := make(map[string]*storage.ProbeDetectorConfig, len(cfgs))
	for i := range cfgs {
		cfgMap[cfgs[i].DetectorKey] = &cfgs[i]
	}

	if isPublicDetector(cfgMap[intelligence.DetectorKeyLiveness]) {
		bucket := intelligence.LivenessBucketDuration(intervalSec)
		perf, trend := intelligence.AggregateLiveness(samples, now, bucket)
		row.Performance = &perf
		row.Trend = trend
		row.TrendWindowMinutes = intelligence.TrendWindowMinutes(intervalSec)

		var latest *storage.ProbeLivenessSample
		cutoff := now.Add(-24 * time.Hour)
		trendStart, trendEnd := trend[0].Timestamp, trend[len(trend)-1].Timestamp.Add(bucket)
		for i := range samples {
			sample := &samples[i]
			if sample.ObservedAt.Before(cutoff) {
				if !sample.ObservedAt.Before(trendStart) && sample.ObservedAt.Before(trendEnd) {
					updateTime(sample.ObservedAt)
				}
				continue
			}
			if latest == nil || sample.ObservedAt.After(latest.ObservedAt) {
				latest = sample
			}
		}
		if latest != nil {
			updateTime(latest.ObservedAt)
			row.LatestLiveness = &PublicLivenessLatest{
				Success: latest.Success, HTTPStatus: latest.HTTPStatus,
				FirstTokenMS: latest.FirstTokenMS, LatencyMS: latest.LatencyMS,
				OutputTokens: latest.OutputTokens, TPS: latest.TPS, ObservedAt: latest.ObservedAt.UTC(),
			}
			if !latest.Success {
				row.LatestLiveness.ErrorClass = publicLivenessErrorClass(latest.ErrorClass)
			}
		}
	}

	if !includeIdentity {
		return row
	}

	if cfg := cfgMap[intelligence.DetectorKeyCandy]; isPublicDetector(cfg) {
		sum := &PublicCandySummary{Enabled: true, ModelName: cfg.ModelName}
		for _, r := range candy24h {
			if r.Status == storage.IntelligenceStatusError {
				continue
			}
			sum.Checked24h++
			if r.Status == storage.IntelligenceStatusNormal {
				sum.Passed24h++
			}
		}
		if runs := latestCF[intelligence.DetectorKeyCandy]; len(runs) > 0 {
			lr := runs[0]
			sum.LatestStatus = lr.Status
			sum.LatestSummary = lr.Summary
			sum.LatestAt = updateTime(lr.ObservedAt)
		}
		row.Candy = sum
	}

	if cfg := cfgMap[intelligence.DetectorKeyLMFPD]; isPublicDetector(cfg) {
		sum := &PublicFingerprintSummary{Enabled: true, ModelName: cfg.ModelName}
		if runs := latestCF[intelligence.DetectorKeyLMFPD]; len(runs) > 0 {
			lr := runs[0]
			sum.ClaimedRank = lr.ClaimedRank
			sum.TopCandidate = lr.TopCandidate
			sum.LatestStatus = lr.Status
			sum.LatestSummary = lr.Summary
			sum.LatestAt = updateTime(lr.ObservedAt)
		}
		row.Fingerprint = sum
	}

	if cfg := cfgMap[intelligence.DetectorKeyPelican]; isPublicDetector(cfg) {
		sum := &PublicPelicanSummary{Enabled: true, ModelName: cfg.ModelName}
		if len(recentPelicans) > 0 {
			latest := recentPelicans[0]
			for _, run := range recentPelicans {
				if run.Status == storage.IntelligenceStatusNormal {
					latest = run
					sum.LatestRunUUID = run.RunUUID
					break
				}
			}
			sum.LatestStatus = latest.Status
			sum.LatestAt = updateTime(latest.ObservedAt)
			if latest.OutputTokens > 0 {
				sum.LatestOutputTokens = latest.OutputTokens
			}
		}
		row.Pelican = sum
	}

	return row
}

func publicLivenessErrorClass(class string) string {
	switch class {
	case llmclient.ErrorClassTimeout, llmclient.ErrorClassRateLimit, llmclient.ErrorClassAuth,
		llmclient.ErrorClassConfig, llmclient.ErrorClassUpstream, llmclient.ErrorClassNetwork, llmclient.ErrorClassTruncated:
		return class
	default:
		return ""
	}
}

func sitePublicMeta(site *SiteDTO) SitePublicMeta {
	return SitePublicMeta{
		Slug:               site.Slug,
		Title:              site.Title,
		Eyebrow:            site.Eyebrow,
		Theme:              site.Theme,
		RefreshSeconds:     site.RefreshSeconds,
		ShowIdentityColumn: site.ShowIdentityColumn,
	}
}

// SortCandidatesDesc 确保指纹候选列表按概率降序稳定排序。
func SortCandidatesDesc(list []FingerprintCandidate) {
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].Probability > list[j].Probability
	})
}
