package intelligence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	DefaultRunnerTickInterval = 5 * time.Second
	DefaultRunnerConcurrency  = 3
	MinDetectorIntervalSec    = 60
)

// DetectorConfigInput 目标单个监测插件的保存输入。
type DetectorConfigInput struct {
	DetectorKey     string `json:"detector_key"`
	Enabled         bool   `json:"enabled"`
	ModelName       string `json:"model_name"`
	ReasoningEffort string `json:"reasoning_effort"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	AlertEnabled    bool   `json:"alert_enabled"`
	AlertThreshold  int    `json:"alert_threshold"`
	ParamsJSON      string `json:"params_json"`
	EmbedVisible    bool   `json:"embed_visible"`

	// 旧客户端省略字段时保留原值，传空对象表示恢复继承。
	QuietHours      *storage.QuietHoursOverride `json:"quiet_hours"`
	SpeedQuietHours *storage.QuietHoursOverride `json:"speed_quiet_hours"`
}

// RunOptions 执行单次检测的可选控制参数。
type RunOptions struct {
	Manual            bool
	ModelOverride     string
	ReasoningOverride string
	ParamsOverride    string
	retestOf          string
	executionUUID     string
	runUUID           string
}

// SetResultHook 注册检测完成后的回调钩子（如告警状态机）。
func (s *Service) SetResultHook(hook ResultHook) {
	s.mu.Lock()
	s.resultHook = hook
	s.mu.Unlock()
}

func (s *Service) currentResultHook() ResultHook {
	s.mu.RLock()
	h := s.resultHook
	s.mu.RUnlock()
	return h
}

// RegisterDetector 向服务动态注册外部或扩展检测插件。
func (s *Service) RegisterDetector(d Detector) error {
	return s.Registry.Register(d)
}

// ListDetectorMetas 返回后台已注册的全部插件元信息列表（供前端动态渲染开关矩阵）。
func (s *Service) ListDetectorMetas() []DetectorMeta {
	return s.Registry.ListMeta()
}

// GetTargetDetectors 查询某目标已保存的全部插件配置。
func (s *Service) GetTargetDetectors(targetID uint) ([]storage.ProbeDetectorConfig, error) {
	if _, err := s.GetTarget(targetID); err != nil {
		return nil, err
	}
	return s.Configs.ListByTarget(targetID)
}

// SaveTargetDetectors 校验并批量保存某目标的插拔式插件配置。
func (s *Service) SaveTargetDetectors(targetID uint, items []DetectorConfigInput) ([]storage.ProbeDetectorConfig, error) {
	target, err := s.Targets.FindByID(targetID)
	if err != nil {
		return nil, err
	}
	siteKey, err := s.siteKeyForTarget(target, nil)
	if err != nil {
		return nil, err
	}
	siteMu := s.siteScheduleMutex(siteKey)
	siteMu.Lock()
	defer siteMu.Unlock()

	// 空键用于串行保存同一目标的全部配置。
	unlock := s.lockTargetDetector(targetID, "")
	defer unlock()

	now := time.Now().UTC()
	touchedKeys := make(map[string]bool, len(items))
	for _, in := range items {
		touchedKeys[strings.TrimSpace(in.DetectorKey)] = true
	}
	occupiedHeavy, err := s.collectSameSiteOccupiedHeavyTimes(siteKey, targetID, touchedKeys, now)
	if err != nil {
		return nil, err
	}

	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return s.saveTargetDetectors(tx, targetID, items, now, occupiedHeavy)
	}); err != nil {
		return nil, err
	}
	s.notifyPublicDataChanged()
	return s.Configs.ListByTarget(targetID)
}

func (s *Service) saveTargetDetectors(tx *gorm.DB, targetID uint, items []DetectorConfigInput, now time.Time, occupiedHeavy []time.Time) error {
	existingList, err := storage.NewProbeDetectorConfigs(tx).ListByTarget(targetID)
	if err != nil {
		return err
	}
	existingMap := make(map[string]storage.ProbeDetectorConfig, len(existingList))
	for _, c := range existingList {
		existingMap[c.DetectorKey] = c
	}

	type pendingHeavySchedule struct {
		cfg  *storage.ProbeDetectorConfig
		base time.Time
		step time.Duration
	}
	var pendingHeavy []pendingHeavySchedule

	configs := make([]*storage.ProbeDetectorConfig, 0, len(items))
	schedule := s.currentBackoffPolicy().Schedule
	for _, in := range items {
		key := strings.TrimSpace(in.DetectorKey)
		det, ok := s.Registry.Get(key)
		if !ok {
			return fmt.Errorf("未知探测器 %q", key)
		}
		meta := det.Meta()
		isHeavy := meta.Category != DetectorCategoryLiveness

		modelName := strings.TrimSpace(in.ModelName)
		if in.Enabled && modelName == "" {
			return fmt.Errorf("启用探测器 %q 时请填写模型名称", key)
		}
		prev, hasPrev := existingMap[key]
		quiet, speedQuiet := prev.QuietHours, prev.SpeedQuietHours
		if in.QuietHours != nil {
			quiet, err = normalizeQuietOverride(*in.QuietHours)
			if err != nil {
				return fmt.Errorf("探测器 %q：%w", key, err)
			}
		}
		if in.SpeedQuietHours != nil {
			if key != DetectorKeyLiveness {
				return errors.New("只有测活插件支持独立测速策略")
			}
			speedQuiet, err = normalizeQuietOverride(*in.SpeedQuietHours)
			if err != nil {
				return fmt.Errorf("测速：%w", err)
			}
		}
		params := strings.TrimSpace(in.ParamsJSON)
		validationParams := params
		if hasPrev && params == strings.TrimSpace(prev.ParamsJSON) {
			validationParams = storedDetectorParams(key, params)
		}
		allowLegacyBudget := false
		if key == DetectorKeyCustomPrompt && hasPrev {
			previousBudget, priorErr := readDetectorBudget(key, prev.ParamsJSON)
			if priorErr == nil && validateDetectorBudget(key, previousBudget) != nil {
				newBudget, newErr := readDetectorBudget(key, in.ParamsJSON)
				allowLegacyBudget = newErr == nil && newBudget == previousBudget
			}
		}
		if err := validateDetectorConfigParams(det, meta, validationParams, in.Enabled, allowLegacyBudget); err != nil {
			return fmt.Errorf("探测器 %q 参数无效：%w", key, err)
		}

		interval := in.IntervalSeconds
		if interval <= 0 {
			interval = meta.DefaultIntervalSec
		}
		if interval < MinDetectorIntervalSec {
			interval = MinDetectorIntervalSec
		}
		allowLegacyTimeout := hasPrev && prev.TimeoutSeconds == in.TimeoutSeconds
		timeout, err := effectiveDetectorTimeout(meta, in.TimeoutSeconds, allowLegacyTimeout)
		if err != nil {
			return err
		}
		if allowLegacyTimeout && in.TimeoutSeconds < 0 {
			timeout = in.TimeoutSeconds
		}
		threshold := in.AlertThreshold
		if threshold <= 0 {
			threshold = meta.DefaultAlertThresh
		}
		effort := strings.ToLower(strings.TrimSpace(in.ReasoningEffort))
		if effort == "" || key == DetectorKeyPromptCache {
			effort = "omit"
		}
		if key == DetectorKeyPromptCache {
			in.EmbedVisible = false
			threshold = max(threshold, promptCacheMinAlertThreshold)
		}

		var nextRunAt *time.Time
		needHeavySlot := false
		var heavyBase time.Time
		heavyStep := heavyStaggerStepForInterval(interval)

		if hasPrev {
			nextRunAt = prev.NextRunAt
			// 从禁用切换为启用、或缺少计划时间时，安排下一轮执行：
			// liveness 立即执行；重型插件按同站动态步长错峰排期。
			if in.Enabled && (!prev.Enabled || nextRunAt == nil) {
				if isHeavy {
					needHeavySlot = true
					heavyBase = now.Add(heavyStep)
				} else {
					t := now
					nextRunAt = &t
				}
			} else if in.Enabled && interval != prev.IntervalSeconds && nextRunAt != nil {
				newDur := time.Duration(interval) * time.Second
				if prev.LastRunAt != nil {
					// 间隔变化时基于最近一次运行锚点重算下一次执行时间；已到期则立即执行。
					anchored := prev.LastRunAt.UTC().Add(newDur)
					candidate := now
					if anchored.After(now) {
						candidate = anchored
					}
					if interval < prev.IntervalSeconds {
						if capNext := now.Add(newDur); candidate.After(capNext) {
							candidate = capNext
						}
					}
					if isHeavy {
						needHeavySlot = true
						heavyBase = candidate
					} else {
						nextRunAt = &candidate
					}
				} else if interval < prev.IntervalSeconds {
					candidate := *nextRunAt
					if capNext := now.Add(newDur); candidate.After(capNext) {
						candidate = capNext
					}
					if isHeavy {
						needHeavySlot = true
						heavyBase = candidate
					} else {
						nextRunAt = &candidate
					}
				}
			}
		} else if in.Enabled {
			if isHeavy {
				needHeavySlot = true
				heavyBase = now.Add(heavyStep)
			} else {
				t := now
				nextRunAt = &t
			}
		}
		probeChanged := !hasPrev ||
			prev.ModelName != modelName ||
			prev.ReasoningEffort != effort ||
			prev.IntervalSeconds != interval ||
			prev.TimeoutSeconds != timeout ||
			strings.TrimSpace(prev.ParamsJSON) != params
		backingOff := prev.Enabled && in.Enabled && !probeChanged && prev.BackoffUntil != nil && prev.BackoffUntil.After(now)
		if backingOff {
			nextRunAt = prev.NextRunAt
			needHeavySlot = false
		} else if !in.Enabled {
			nextRunAt = nil
			needHeavySlot = false
		} else if prev.Enabled && !needHeavySlot && in.QuietHours != nil {
			earlier := earlierQuietRun(schedule.forDetector(key, prev.QuietHours), schedule.forDetector(key, quiet),
				key, interval, nextRunAt, prev.LastRunAt, now)
			if earlier != nil {
				nextRunAt = earlier
				needHeavySlot = isHeavy
				heavyBase = *earlier
			}
		}

		cfg := &storage.ProbeDetectorConfig{
			TargetID:        targetID,
			DetectorKey:     key,
			Enabled:         in.Enabled,
			ModelName:       modelName,
			ReasoningEffort: effort,
			IntervalSeconds: interval,
			TimeoutSeconds:  timeout,
			AlertEnabled:    in.AlertEnabled,
			AlertThreshold:  threshold,
			ParamsJSON:      params,
			QuietHours:      quiet,
			SpeedQuietHours: speedQuiet,
			EmbedVisible:    in.EmbedVisible,
			NextRunAt:       nextRunAt,
		}
		if backingOff {
			cfg.ConsecutiveErrors = prev.ConsecutiveErrors
			cfg.LastErrorClass = prev.LastErrorClass
			cfg.BackoffUntil = prev.BackoffUntil
		}
		if in.Enabled && isHeavy {
			if needHeavySlot {
				pendingHeavy = append(pendingHeavy, pendingHeavySchedule{
					cfg:  cfg,
					base: heavyBase,
					step: heavyStep,
				})
			} else if cfg.NextRunAt != nil {
				occupiedHeavy = append(occupiedHeavy, cfg.NextRunAt.UTC())
			}
		}
		configs = append(configs, cfg)
	}

	for _, p := range pendingHeavy {
		slot := allocateHeavySlot(p.base, occupiedHeavy, p.step)
		occupiedHeavy = append(occupiedHeavy, slot)
		ts := slot
		p.cfg.NextRunAt = &ts
	}

	repo := storage.NewProbeDetectorConfigs(tx)
	for _, cfg := range configs {
		alertEnabled, embedVisible := cfg.AlertEnabled, cfg.EmbedVisible
		if err := repo.Upsert(cfg); err != nil {
			return err
		}
		// 恢复显式关闭的开关，避免结构体写入时被列默认值覆盖。
		if cfg.AlertEnabled != alertEnabled || cfg.EmbedVisible != embedVisible {
			if err := tx.Model(&storage.ProbeDetectorConfig{}).
				Where("target_id = ? AND detector_key = ?", targetID, cfg.DetectorKey).
				UpdateColumns(map[string]any{"alert_enabled": alertEnabled, "embed_visible": embedVisible}).Error; err != nil {
				return err
			}
		}
		if cfg.DetectorKey == DetectorKeyLiveness && cfg.BackoffUntil == nil {
			prev := existingMap[cfg.DetectorKey]
			previous, _ := parseLivenessParams(prev.ParamsJSON)
			current, _ := parseLivenessParams(cfg.ParamsJSON)
			speed := storage.ProbeKindSpeed
			next := earlierQuietRun(schedule.forDetector(speed, prev.SpeedQuietHours), schedule.forDetector(speed, cfg.SpeedQuietHours),
				speed, current.SpeedIntervalSeconds, prev.NextSpeedAt, nil, now)
			reset := prev.Enabled != cfg.Enabled || previous.SpeedIntervalSeconds != current.SpeedIntervalSeconds
			if reset {
				next = nil
				if cfg.Enabled && current.SpeedIntervalSeconds > 0 {
					at := schedule.forDetector(speed, cfg.SpeedQuietHours).NextSpeedRunAt(time.Duration(current.SpeedIntervalSeconds)*time.Second, now, nil)
					next = &at
				}
			}
			if reset || next != nil {
				if err := tx.Model(&storage.ProbeDetectorConfig{}).
					Where("target_id = ? AND detector_key = ?", targetID, cfg.DetectorKey).
					UpdateColumns(map[string]any{"next_speed_at": next}).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ExecuteDetector 对指定目标运行指定监测插件（含单目标互斥、同源共享去重、落库与告警钩子）。
func (s *Service) ExecuteDetector(ctx context.Context, targetID uint, detectorKey string, opts RunOptions) (*DetectorRunResult, error) {
	return s.executeDetector(ctx, targetID, strings.TrimSpace(detectorKey), opts, false)
}

func (s *Service) executeDetector(ctx context.Context, targetID uint, key string, opts RunOptions, lockedByScheduler bool) (*DetectorRunResult, error) {
	det, ok := s.Registry.Get(key)
	if !ok {
		return nil, fmt.Errorf("unknown detector_key %q", key)
	}
	target, err := s.GetTarget(targetID)
	if err != nil {
		return nil, err
	}
	ep, err := s.endpointFromEffectiveTarget(target)
	if err != nil {
		return nil, err
	}

	cfg, cfgErr := s.Configs.Find(target.ID, key)
	if cfgErr != nil && !errors.Is(cfgErr, gorm.ErrRecordNotFound) {
		return nil, cfgErr
	}
	meta := det.Meta()
	if cfg == nil {
		cfg = &storage.ProbeDetectorConfig{
			TargetID:        target.ID,
			DetectorKey:     key,
			IntervalSeconds: meta.DefaultIntervalSec,
			TimeoutSeconds:  meta.DefaultTimeoutSec,
			AlertThreshold:  meta.DefaultAlertThresh,
			ReasoningEffort: "omit",
		}
	}

	model := strings.TrimSpace(opts.ModelOverride)
	if model == "" {
		model = strings.TrimSpace(cfg.ModelName)
	}
	if model == "" {
		return nil, fmt.Errorf("model_name is required for detector %q", key)
	}
	effort := strings.TrimSpace(opts.ReasoningOverride)
	if effort == "" {
		effort = cfg.ReasoningEffort
	}
	if key == DetectorKeyPromptCache {
		effort = "omit"
	}
	params := strings.TrimSpace(opts.ParamsOverride)
	fromConfig := params == ""
	if fromConfig {
		params = storedDetectorParams(key, cfg.ParamsJSON)
	}
	if err := validateDetectorConfigParams(det, meta, params, true, fromConfig); err != nil {
		return nil, err
	}
	timeoutSec, err := effectiveDetectorTimeout(meta, cfg.TimeoutSeconds, true)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(timeoutSec) * time.Second
	interval := time.Duration(cfg.IntervalSeconds) * time.Second
	if interval <= 0 {
		interval = time.Duration(meta.DefaultIntervalSec) * time.Second
	}

	// 同目标同插件串行互斥，防止慢请求叠加重入。
	if !lockedByScheduler {
		unlock := s.lockTargetDetector(target.ID, key)
		defer unlock()
	}

	ctx, meter := s.meterContext(ctx, target, key, opts)
	// 主动测活不做跨目标缓存复用，需要如实采集本目标实时延迟。
	if meta.Category == DetectorCategoryLiveness {
		if err := s.preflight(targetID, []string{key}, opts); err != nil {
			return nil, err
		}
		res, runErr := det.Run(ctx, s.Client, DetectorRunRequest{
			TargetID:   target.ID,
			ParamsJSON: params,
			Manual:     opts.Manual,
			Request: llmclient.Request{
				BaseURL:      ep.BaseURL,
				APIKey:       ep.APIKey,
				Protocol:     ep.Protocol,
				AuthStyle:    ep.AuthStyle,
				Model:        model,
				UserAgent:    ep.UserAgent,
				ExtraHeaders: ep.ExtraHeaders,
				ProxyURL:     ep.ProxyURL,
				Timeout:      timeout,
			},
		})
		if runErr != nil {
			return nil, runErr
		}
		if res != nil && res.LivenessSample != nil {
			if err := s.Liveness.Append(res.LivenessSample); err != nil {
				return res, err
			}
			if opts.Manual && res.LivenessSample.Success {
				_ = s.Configs.ResetConfigBackoff(target.ID, key)
			}
		}
		if opts.Manual {
			s.notifyPublicDataChanged()
		}
		if hook := s.currentResultHook(); hook != nil && res != nil {
			hook(ctx, target, cfg, res)
		}
		return res, nil
	}

	// 智力检测：支持同源 SHA-256 共享去重（数据库 TTL 复用 + singleflight 并发合并）。
	var sharedKey string
	if opts.retestOf == "" && !meta.DisableSharedReuse {
		sharedKey = computeSharedCacheKey(ep, key, model, effort, params, timeout)
	}
	now := time.Now().UTC()

	if !opts.Manual && !meta.DisableSharedReuse {
		cached, err := s.Runs.FindLatestFreshBySharedKey(sharedKey, now.Add(-interval), target.ID)
		if err != nil {
			return nil, err
		}
		if cached != nil {
			reusedID := cached.ID
			run := &storage.ProbeIntelligenceRun{
				TargetID:        target.ID,
				DetectorKey:     key,
				ModelName:       model,
				ReasoningEffort: effort,
				Status:          cached.Status,
				Summary:         cached.Summary,
				ClaimedRank:     cached.ClaimedRank,
				TopCandidate:    cached.TopCandidate,
				LatencyMS:       cached.LatencyMS,
				FirstTokenMS:    cached.FirstTokenMS,
				OutputTokens:    cached.OutputTokens,
				ReasoningTokens: cached.ReasoningTokens,
				DetailJSON:      cached.DetailJSON,
				ArtifactSVG:     cached.ArtifactSVG,
				ErrorMessage:    cached.ErrorMessage,
				SharedCacheKey:  sharedKey,
				ReusedFromRunID: &reusedID,
				ObservedAt:      now,
			}
			if err := s.Runs.Append(run); err != nil {
				return nil, err
			}
			res := runToResult(run)
			if hook := s.currentResultHook(); hook != nil {
				hook(ctx, target, cfg, res)
			}
			return res, nil
		}
	}

	var cacheHistory storage.PromptCacheHistory
	if key == DetectorKeyPromptCache {
		cacheHistory, err = s.Runs.FindPromptCacheHistory(target.ID, key, model, ep.Protocol)
		if err != nil {
			return nil, err
		}
	}
	runProbe := func() (*DetectorRunResult, error) {
		if err := s.preflight(targetID, []string{key}, opts); err != nil {
			return nil, err
		}
		result, err := det.Run(ctx, s.Client, DetectorRunRequest{
			TargetID:            target.ID,
			ParamsJSON:          params,
			Manual:              opts.Manual,
			PriorCacheHitSeen:   cacheHistory.HitSeen,
			PriorCacheFieldSeen: cacheHistory.FieldSeen,
			allowLegacyBudget:   fromConfig && key == DetectorKeyCustomPrompt,
			userAgentInherited:  ep.userAgentInherited,
			Request: llmclient.Request{
				BaseURL:         ep.BaseURL,
				APIKey:          ep.APIKey,
				Protocol:        ep.Protocol,
				AuthStyle:       ep.AuthStyle,
				Model:           model,
				ReasoningEffort: effort,
				UserAgent:       ep.UserAgent,
				ExtraHeaders:    ep.ExtraHeaders,
				ProxyURL:        ep.ProxyURL,
				Timeout:         timeout,
			},
		})
		if stopped := meter.stopError(); stopped != nil {
			return nil, stopped
		}
		return result, err
	}
	var (
		res    *DetectorRunResult
		shared bool
		runErr error
	)
	if opts.retestOf != "" || meta.DisableSharedReuse {
		res, runErr = runProbe()
	} else {
		res, shared, runErr = s.inflight.Do(sharedKey, runProbe)
	}
	if runErr != nil {
		return nil, runErr
	}
	if res == nil {
		return nil, errors.New("detector returned empty result")
	}

	if opts.retestOf != "" {
		return res, nil
	}
	run := intelligenceRunFromResult(target.ID, key, model, effort, res)
	run.RunUUID = meter.runUUID
	run.SharedCacheKey = sharedKey
	if shared && s.Log != nil {
		s.Log.Debug("intelligence detector coalesced via singleflight", "target_id", target.ID, "detector", key)
	}
	if err := s.Runs.Append(run); err != nil {
		return res, err
	}
	if opts.Manual {
		if res.Status != storage.IntelligenceStatusError {
			_ = s.Configs.ResetConfigBackoff(target.ID, key)
		}
		s.notifyPublicDataChanged()
	}
	if hook := s.currentResultHook(); hook != nil {
		hook(ctx, target, cfg, res)
	}
	return res, nil
}

func intelligenceRunFromResult(targetID uint, key, model, effort string, res *DetectorRunResult) *storage.ProbeIntelligenceRun {
	return &storage.ProbeIntelligenceRun{
		TargetID:        targetID,
		DetectorKey:     key,
		ModelName:       model,
		ReasoningEffort: effort,
		Status:          res.Status,
		Summary:         res.Summary,
		ClaimedRank:     res.ClaimedRank,
		TopCandidate:    res.TopCandidate,
		LatencyMS:       res.LatencyMS,
		FirstTokenMS:    res.FirstTokenMS,
		OutputTokens:    res.OutputTokens,
		ReasoningTokens: res.ReasoningTokens,
		DetailJSON:      res.DetailJSON,
		ArtifactSVG:     res.ArtifactSVG,
		ErrorMessage:    res.ErrorMessage,
	}
}

// RunEnabledDetectors 手动依次触发某目标下所有已启用的检测插件。
func (s *Service) RunEnabledDetectors(ctx context.Context, targetID uint) (map[string]*DetectorRunResult, error) {
	cfgs, err := s.GetTargetDetectors(targetID)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, cfg := range cfgs {
		if cfg.Enabled {
			keys = append(keys, cfg.DetectorKey)
		}
	}
	opts := RunOptions{Manual: true, executionUUID: uuid.NewString()}
	if err := s.preflight(targetID, keys, opts); err != nil {
		return nil, err
	}
	results := make(map[string]*DetectorRunResult)
	for _, key := range keys {
		res, err := s.ExecuteDetector(ctx, targetID, key, opts)
		if budgetStopped(err) {
			return results, err
		}
		if err != nil {
			results[key] = &DetectorRunResult{
				Status:       storage.IntelligenceStatusError,
				Summary:      "执行失败",
				ErrorMessage: err.Error(),
			}
			continue
		}
		results[key] = res
	}
	return results, nil
}

type TargetRunHistory struct {
	storage.ProbeIntelligenceRun
	CanRetest bool                           `json:"can_retest"`
	Retests   []storage.ProbeIntelligenceRun `json:"retests,omitempty"`
}

func canRetestRun(run *storage.ProbeIntelligenceRun) bool {
	switch run.DetectorKey {
	case DetectorKeyCandy, DetectorKeyLMFPD, DetectorKeyPelican, DetectorKeyCustomPrompt:
		return run.Status != storage.IntelligenceStatusNormal && strings.TrimSpace(run.ModelName) != ""
	default:
		return false
	}
}

// ListTargetRuns 查询某目标某插件的历史检测记录（不含 artifact_svg）。
func (s *Service) ListTargetRuns(targetID uint, detectorKey string, limit int) ([]TargetRunHistory, error) {
	if _, err := s.Targets.FindByID(targetID); err != nil {
		return nil, err
	}
	if detectorKey == storage.IntelligenceRetestKey {
		return []TargetRunHistory{}, nil
	}
	runs, err := s.Runs.ListByTargetAndDetector(targetID, detectorKey, limit)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(runs))
	for i := range runs {
		if canRetestRun(&runs[i]) {
			keys = append(keys, runs[i].RunUUID)
		}
	}
	attempts, err := s.Runs.ListRetests(keys, false)
	if err != nil {
		return nil, err
	}
	history := make([]TargetRunHistory, 0, len(runs))
	for i := range runs {
		run := &runs[i]
		history = append(history, TargetRunHistory{ProbeIntelligenceRun: *run, CanRetest: canRetestRun(run), Retests: attempts[run.RunUUID]})
	}
	return history, nil
}

// GetRunArtifact 按 UUID 获取单条检测记录的完整内容（含 Pelican SVG）。
func (s *Service) GetRunArtifact(runUUID string) (*storage.ProbeIntelligenceRun, error) {
	return s.Runs.FindByUUID(runUUID)
}

func normalizeRunnerParams(tickInterval time.Duration, concurrency int) (time.Duration, int) {
	if tickInterval <= 0 {
		tickInterval = DefaultRunnerTickInterval
	}
	if concurrency <= 0 {
		concurrency = DefaultRunnerConcurrency
	}
	if concurrency > 32 {
		concurrency = 32
	}
	return tickInterval, concurrency
}

// Start 启动独立后台 Tick 调度器，定期扫描到期任务并以有界并发执行。
func (s *Service) Start(tickInterval time.Duration, concurrency int) {
	tickInterval, concurrency = normalizeRunnerParams(tickInterval, concurrency)

	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	if s.runnerRunning {
		return
	}

	if err := s.Costs.RecoverStaleReservations(time.Now().UTC()); err != nil && s.Log != nil {
		s.Log.Error("恢复探测预算预留失败", "err", err)
	}
	if _, err := s.RebalanceHeavySchedules(time.Now().UTC()); err != nil && s.Log != nil {
		s.Log.Warn("rebalance heavy probe schedules on start failed", "err", err)
	}

	s.shutdownCtx, s.shutdownCancel = context.WithCancel(context.Background())
	s.runnerRunning = true
	s.jobWG.Add(1)
	go s.runRechargeRateSync(s.shutdownCtx)
	s.startTickerLocked(tickInterval, concurrency)
}

// Reconfigure 平滑热重建后台调度器与并发 Worker 池，不阻塞等待已派发的长耗时在途任务。
// 若调度器未启动或参数未变化，返回 false 且不做任何重启。
func (s *Service) Reconfigure(tickInterval time.Duration, concurrency int) bool {
	tickInterval, concurrency = normalizeRunnerParams(tickInterval, concurrency)

	s.runnerMu.Lock()
	if !s.runnerRunning {
		s.runnerMu.Unlock()
		return false
	}
	if s.runnerTick == tickInterval && s.runnerConcurrency == concurrency {
		s.runnerMu.Unlock()
		return false
	}

	oldCancel := s.tickCancel
	s.tickCancel = nil
	s.runnerMu.Unlock()

	// 毫秒级停止旧代 Ticker 循环（不再拾取新任务），已在途的慢任务仍持 shutdownCtx 优雅完成。
	if oldCancel != nil {
		oldCancel()
	}
	s.tickWG.Wait()

	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	if !s.runnerRunning {
		return false
	}
	s.startTickerLocked(tickInterval, concurrency)
	return true
}

func (s *Service) startTickerLocked(tickInterval time.Duration, concurrency int) {
	tickCtx, tickCancel := context.WithCancel(s.shutdownCtx)
	s.tickCancel = tickCancel
	s.runnerTick = tickInterval
	s.runnerConcurrency = concurrency
	s.runnerGen++
	gen := s.runnerGen
	slots := newRunnerSlots(concurrency)
	jobCtx := s.shutdownCtx

	s.tickWG.Add(1)
	go func() {
		defer s.tickWG.Done()
		s.dispatchDueJobs(tickCtx, jobCtx, slots)
		ticker := time.NewTicker(tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-tickCtx.Done():
				return
			case <-ticker.C:
				s.dispatchDueJobs(tickCtx, jobCtx, slots)
			}
		}
	}()
	if s.Log != nil {
		s.Log.Info("intelligence runner generation started",
			"generation", gen,
			"tick_interval", tickInterval.String(),
			"concurrency", concurrency,
		)
	}
}

// RunnerStats 返回调度器当前运行状态（供测试与诊断）。
func (s *Service) RunnerStats() (running bool, tick time.Duration, concurrency int, gen uint64) {
	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	return s.runnerRunning, s.runnerTick, s.runnerConcurrency, s.runnerGen
}

// Stop 优雅停止后台调度器并等待所有在途 Worker 结束。
func (s *Service) Stop() {
	s.runnerMu.Lock()
	tickCancel := s.tickCancel
	shutdownCancel := s.shutdownCancel
	s.tickCancel = nil
	s.shutdownCancel = nil
	s.runnerRunning = false
	s.runnerMu.Unlock()

	if tickCancel != nil {
		tickCancel()
	}
	s.tickWG.Wait()

	if shutdownCancel != nil {
		shutdownCancel()
	}
	s.jobWG.Wait()
}

type runnerSlots struct {
	liveness, speed, regular, long chan struct{}
}

func newRunnerSlots(concurrency int) runnerSlots {
	return runnerSlots{
		liveness: make(chan struct{}, concurrency),
		speed:    make(chan struct{}, concurrency),
		regular:  make(chan struct{}, max(1, concurrency-1)),
		long:     make(chan struct{}, 1),
	}
}

func (s *Service) dispatchDueJobs(tickCtx, jobCtx context.Context, slots runnerSlots) {
	now := time.Now().UTC()
	dueList, err := s.Configs.ListDue(now)
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("list due probe detector configs failed", "err", err)
		}
		return
	}

	// liveness 优先于重型插件，保证 60s 测活不因重型插件积压而饿死。
	sort.SliceStable(dueList, func(i, j int) bool {
		hi := s.isHeavyDetector(dueList[i].DetectorKey)
		hj := s.isHeavyDetector(dueList[j].DetectorKey)
		if hi != hj {
			return !hi
		}
		ai, aj := dueList[i].NextRunAt, dueList[j].NextRunAt
		if ai == nil && aj != nil {
			return true
		}
		if ai != nil && aj == nil {
			return false
		}
		if ai != nil && aj != nil && !ai.UTC().Equal(aj.UTC()) {
			return ai.UTC().Before(aj.UTC())
		}
		return dueList[i].ID < dueList[j].ID
	})

	siteKeys := make(map[uint]string, len(dueList))
	resolveSiteKey := func(targetID uint) string {
		if sk, ok := siteKeys[targetID]; ok {
			return sk
		}
		t, findErr := s.Targets.FindByID(targetID)
		if findErr != nil {
			sk := fmt.Sprintf("target:%d", targetID)
			siteKeys[targetID] = sk
			return sk
		}
		sk, err := s.siteKeyForTarget(t, nil)
		if err != nil {
			if s.Log != nil {
				s.Log.Warn("无法解析监测站点", "target_id", targetID, "err", err)
			}
			return ""
		}
		siteKeys[targetID] = sk
		return sk
	}

	for _, cfg := range dueList {
		if tickCtx.Err() != nil {
			return
		}
		cfg := cfg
		isHeavy := s.isHeavyDetector(cfg.DetectorKey)
		sem := slots.regular
		if !isHeavy {
			sem = slots.liveness
		} else if cfg.DetectorKey == DetectorKeyPelican || cfg.DetectorKey == DetectorKeyLMFPD {
			sem = slots.long
		}
		// 满槽任务保持到期，继续派发其他池的任务，避免阻塞下一轮测活。
		select {
		case sem <- struct{}{}:
		default:
			continue
		}
		siteKey := resolveSiteKey(cfg.TargetID)
		if siteKey == "" || (isHeavy && s.isHeavySiteCoolingDown(siteKey, now)) {
			<-sem
			continue
		}

		interval := time.Duration(cfg.IntervalSeconds) * time.Second
		if interval < MinDetectorIntervalSec*time.Second {
			interval = MinDetectorIntervalSec * time.Second
		}
		// 低谷窗口内若该检测器配置为暂停，直接将排期推迟至低谷结束，不触发上游请求。
		schedPolicy := s.currentBackoffPolicy().Schedule.forDetector(cfg.DetectorKey, cfg.QuietHours)
		if pauseUntil, paused := schedPolicy.QuietPauseUntil(cfg.DetectorKey, now, interval, nil); paused {
			if err := s.Configs.DeferDueSchedule(cfg, now, pauseUntil); err != nil && s.Log != nil {
				s.Log.Warn("低谷推迟检测排期失败", "config_id", cfg.ID, "err", err)
			}
			<-sem
			continue
		}
		// 慢任务跨过下一个到期时间时，等它完成排期再拾取。
		lock := s.targetDetectorMutex(cfg.TargetID, cfg.DetectorKey)
		if !lock.TryLock() {
			<-sem
			continue
		}
		// 同上游站点互斥：重型插件之间严格串行；liveness 走独立通道，绝不被重型插件阻塞，
		// 同时避免同站多个 liveness 在同一毫秒齐发。
		var siteLock *sync.Mutex
		if isHeavy {
			siteLock = s.siteHeavyMutex(siteKey)
		} else {
			siteLock = s.siteLivenessMutex(siteKey)
		}
		if !siteLock.TryLock() {
			lock.Unlock()
			<-sem
			continue
		}

		// 拿到槽位后检查任务是否仍到期，再推进 next_run_at。
		preAdvancedNext := schedPolicy.ComputeNormalNextRun(cfg.DetectorKey, interval, nil, now, nil)
		advanced, err := s.Configs.AdvanceDueSchedule(cfg, now, preAdvancedNext)
		if err != nil || !advanced {
			siteLock.Unlock()
			lock.Unlock()
			<-sem
			if err != nil && s.Log != nil {
				s.Log.Warn("advance probe schedule failed", "config_id", cfg.ID, "err", err)
			}
			continue
		}

		s.jobWG.Add(1)
		go func() {
			defer s.jobWG.Done()
			defer func() { <-sem }()
			defer lock.Unlock()
			defer func() {
				if isHeavy {
					s.markHeavySiteFinished(siteKey, time.Now().UTC())
				}
				siteLock.Unlock()
			}()
			res, execErr := s.executeDetector(jobCtx, cfg.TargetID, cfg.DetectorKey, RunOptions{}, true)
			finished := time.Now().UTC()
			if jobCtx.Err() != nil {
				return
			}
			// 派发时已按间隔推进排期，预算拦截不改变健康状态。
			if budgetStopped(execErr) {
				if s.Log != nil {
					s.Log.Info("预算限制跳过本轮探测", "target_id", cfg.TargetID, "detector", cfg.DetectorKey, "err", execErr)
				}
				return
			}
			// 重新读取最新配置，避免在途探测结束时用旧间隔覆盖并发保存的新周期或禁用状态。
			latestCfg, findErr := s.Configs.Find(cfg.TargetID, cfg.DetectorKey)
			if findErr != nil || latestCfg == nil || !latestCfg.Enabled {
				return
			}
			scheduleCfg := *latestCfg
			if scheduleCfg.IntervalSeconds == cfg.IntervalSeconds &&
				scheduleCfg.NextRunAt != nil &&
				scheduleCfg.NextRunAt.UTC().Sub(preAdvancedNext.UTC()).Abs() < time.Second {
				scheduleCfg.NextRunAt = cfg.NextRunAt
			}
			decision := ComputeNextSchedule(s.currentBackoffPolicy(), &scheduleCfg, res, execErr, finished, nil)
			if isHeavy && decision.BackoffUntil == nil {
				decision.NextRunAt = s.avoidHeavySiteCollision(
					scheduleCfg.TargetID,
					scheduleCfg.DetectorKey,
					decision.NextRunAt,
					scheduleCfg.IntervalSeconds,
					finished,
				)
			}
			if err := s.Configs.UpdateScheduleWithBackoff(
				scheduleCfg.ID,
				finished,
				decision.NextRunAt,
				decision.ConsecutiveErrors,
				decision.LastErrorClass,
				decision.BackoffUntil,
			); err != nil && s.Log != nil {
				s.Log.Warn("update probe schedule failed", "config_id", cfg.ID, "err", err)
			}
			if execErr != nil && s.Log != nil {
				s.Log.Warn("scheduled probe execution failed",
					"target_id", cfg.TargetID,
					"detector", cfg.DetectorKey,
					"error_class", decision.LastErrorClass,
					"consecutive_errors", decision.ConsecutiveErrors,
					"next_run_at", decision.NextRunAt.Format(time.RFC3339),
					"err", execErr,
				)
			}
		}()
	}
	s.dispatchSpeedJobs(tickCtx, jobCtx, slots.speed, now)
}

// 测速使用独立的并发槽、目标锁和排期，手动触发也不改变测活退避与告警状态。
func (s *Service) dispatchSpeedJobs(tickCtx, jobCtx context.Context, slots chan struct{}, now time.Time) {
	due, err := s.Configs.ListDueSpeed(now)
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("读取测速排期失败", "err", err)
		}
		return
	}
	for _, cfg := range due {
		if tickCtx.Err() != nil {
			return
		}
		params, err := parseLivenessParams(cfg.ParamsJSON)
		if err != nil || params.SpeedIntervalSeconds == 0 {
			continue
		}
		baseSpeed := time.Duration(params.SpeedIntervalSeconds) * time.Second
		schedPolicy := s.currentBackoffPolicy().Schedule.forDetector(storage.ProbeKindSpeed, cfg.SpeedQuietHours)
		if pauseUntil, paused := schedPolicy.QuietPauseUntil(storage.ProbeKindSpeed, now, baseSpeed, nil); paused {
			if _, err := s.Configs.ClaimSpeed(cfg, now, pauseUntil); err != nil && s.Log != nil {
				s.Log.Warn("低谷推迟测速排期失败", "target_id", cfg.TargetID, "err", err)
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			return
		}
		lock := s.targetDetectorMutex(cfg.TargetID, storage.ProbeKindSpeed)
		if !lock.TryLock() {
			<-slots
			continue
		}
		next := schedPolicy.NextSpeedRunAt(baseSpeed, now, nil)
		claimed, err := s.Configs.ClaimSpeed(cfg, now, next)
		if err != nil || !claimed {
			lock.Unlock()
			<-slots
			if err != nil && s.Log != nil {
				s.Log.Warn("推进测速排期失败", "target_id", cfg.TargetID, "err", err)
			}
			continue
		}
		s.jobWG.Add(1)
		go func() {
			defer s.jobWG.Done()
			defer func() { <-slots }()
			defer lock.Unlock()
			if _, err := s.runProbeNow(jobCtx, cfg.TargetID, "", storage.ProbeKindSpeed, false); err != nil && s.Log != nil {
				s.Log.Warn("定时测速失败", "target_id", cfg.TargetID, "err", err)
			}
		}()
	}
}

func (s *Service) lockTargetDetector(targetID uint, key string) func() {
	mu := s.targetDetectorMutex(targetID, key)
	mu.Lock()
	return mu.Unlock
}

func (s *Service) targetDetectorMutex(targetID uint, key string) *sync.Mutex {
	lockKey := fmt.Sprintf("%d:%s", targetID, key)
	v, _ := s.targetDetectorLocks.LoadOrStore(lockKey, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func computeSharedCacheKey(ep *resolvedEndpoint, detectorKey, model, effort, params string, timeout time.Duration) string {
	keyHash := sha256.Sum256([]byte(ep.APIKey))
	canonicalParams := canonicalizeJSON(params)
	normalizedHeaders := make(map[string]string, len(ep.ExtraHeaders))
	headerKeys := make([]string, 0, len(ep.ExtraHeaders))
	for k, v := range ep.ExtraHeaders {
		nk := strings.ToLower(strings.TrimSpace(k))
		if nk == "" {
			continue
		}
		if _, exists := normalizedHeaders[nk]; !exists {
			headerKeys = append(headerKeys, nk)
		}
		normalizedHeaders[nk] = strings.TrimSpace(v)
	}
	sort.Strings(headerKeys)
	var headerPart strings.Builder
	for _, k := range headerKeys {
		headerPart.WriteString(k)
		headerPart.WriteByte('=')
		headerPart.WriteString(normalizedHeaders[k])
		headerPart.WriteByte(';')
	}
	raw := strings.Join([]string{
		strings.ToLower(strings.TrimRight(ep.BaseURL, "/")),
		hex.EncodeToString(keyHash[:]),
		ep.Protocol,
		ep.AuthStyle,
		strings.TrimSpace(model),
		strings.ToLower(strings.TrimSpace(effort)),
		strings.TrimSpace(detectorKey),
		canonicalParams,
		timeout.String(),
		strings.TrimSpace(ep.UserAgent),
		strings.TrimSpace(ep.ProxyURL),
		headerPart.String(),
	}, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func canonicalizeJSON(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	decoder := json.NewDecoder(strings.NewReader(s))
	decoder.UseNumber()
	var v any
	if decoder.Decode(&v) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return s
	}
	if fields, ok := v.(map[string]any); ok {
		seen := make(map[string]bool, len(fields))
		for name := range fields {
			folded := strings.ToLower(name)
			if seen[folded] {
				// The struct decoder uses the last matching field, so order matters.
				return s
			}
			seen[folded] = true
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return s
	}
	return string(b)
}

func runToResult(r *storage.ProbeIntelligenceRun) *DetectorRunResult {
	return &DetectorRunResult{
		Status:          r.Status,
		Summary:         r.Summary,
		ClaimedRank:     r.ClaimedRank,
		TopCandidate:    r.TopCandidate,
		FirstTokenMS:    r.FirstTokenMS,
		LatencyMS:       r.LatencyMS,
		OutputTokens:    r.OutputTokens,
		ReasoningTokens: r.ReasoningTokens,
		DetailJSON:      r.DetailJSON,
		ArtifactSVG:     r.ArtifactSVG,
		ErrorMessage:    r.ErrorMessage,
	}
}

// inflightGroup 轻量级泛型 singleflight，合并同一时刻的同源探测请求，零外部依赖。
type inflightCall struct {
	wg  sync.WaitGroup
	val *DetectorRunResult
	err error
}

type inflightGroup struct {
	mu sync.Mutex
	m  map[string]*inflightCall
}

func (g *inflightGroup) Do(key string, fn func() (*DetectorRunResult, error)) (*DetectorRunResult, bool, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*inflightCall)
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		if c.val == nil {
			return nil, true, c.err
		}
		cp := *c.val
		return &cp, true, c.err
	}
	c := &inflightCall{}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	normalReturn := false
	defer func() {
		if !normalReturn {
			c.err = errors.New("inflight detector execution panicked")
		}
		g.mu.Lock()
		delete(g.m, key)
		g.mu.Unlock()
		c.wg.Done()
	}()

	c.val, c.err = fn()
	normalReturn = true

	if c.val == nil {
		return nil, false, c.err
	}
	cp := *c.val
	return &cp, false, c.err
}
