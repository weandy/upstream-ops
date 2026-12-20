package intelligence

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

const (
	// DefaultHeavyStaggerStep 同上游站点下重型智力插件之间的最大错峰步长。
	DefaultHeavyStaggerStep = 30 * time.Second
	// DefaultHeavySiteCooldown 运行时同上游站点相邻两个重型插件结束后的最小喘气冷却。
	DefaultHeavySiteCooldown = 5 * time.Second
)

func (s *Service) isHeavyDetector(key string) bool {
	k := strings.TrimSpace(key)
	if s != nil && s.Registry != nil {
		if det, ok := s.Registry.Get(k); ok {
			return det.Meta().Category != DetectorCategoryLiveness
		}
	}
	return k != DetectorKeyLiveness
}

func heavyStaggerStepForInterval(intervalSec int) time.Duration {
	if intervalSec > 0 {
		dur := time.Duration(intervalSec) * time.Second / 10
		if dur < DefaultHeavyStaggerStep {
			return dur
		}
	}
	return DefaultHeavyStaggerStep
}

func (s *Service) heavyCooldownDuration() time.Duration {
	if s != nil && s.heavySiteCooldown > 0 {
		return s.heavySiteCooldown
	}
	return DefaultHeavySiteCooldown
}

func normalizeSiteKeyFromURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err == nil && u != nil && u.Scheme != "" && u.Host != "" {
		return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	}
	return strings.ToLower(strings.TrimRight(trimmed, "/"))
}

func (s *Service) resolveChannelSiteURLs(targets []storage.ProbeTarget) ([]storage.ProbeTarget, map[uint]string, error) {
	targets, err := s.resolveEffectiveTargets(targets)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[uint]string)
	if s == nil || s.Channels == nil {
		return targets, out, nil
	}
	for _, t := range targets {
		if strings.TrimSpace(t.BaseURL) != "" || t.SourceKind != storage.ProbeSourceChannel || t.ChannelID == 0 {
			continue
		}
		if _, seen := out[t.ChannelID]; seen {
			continue
		}
		ch, err := s.Channels.FindByID(t.ChannelID)
		if err == nil && ch != nil {
			out[t.ChannelID] = strings.TrimSpace(ch.SiteURL)
		} else {
			out[t.ChannelID] = ""
		}
	}
	return targets, out, nil
}

func (s *Service) siteKeyForTarget(target *storage.ProbeTarget, channelURLs map[uint]string) (string, error) {
	effective, err := s.resolveEffectiveTarget(target)
	if err != nil {
		return "", err
	}
	return s.siteKeyForEffectiveTarget(effective, channelURLs), nil
}

func (s *Service) siteKeyForEffectiveTarget(target *storage.ProbeTarget, channelURLs map[uint]string) string {
	if target == nil {
		return "target:0"
	}
	rawURL := strings.TrimSpace(target.BaseURL)
	if rawURL == "" && target.SourceKind == storage.ProbeSourceChannel && target.ChannelID > 0 {
		if channelURLs != nil {
			rawURL = strings.TrimSpace(channelURLs[target.ChannelID])
		}
		if rawURL == "" && s != nil && s.Channels != nil {
			if ch, err := s.Channels.FindByID(target.ChannelID); err == nil && ch != nil {
				rawURL = strings.TrimSpace(ch.SiteURL)
			}
		}
	}
	if norm := normalizeSiteKeyFromURL(rawURL); norm != "" {
		return "site:" + norm
	}
	if target.SourceKind == storage.ProbeSourceChannel && target.ChannelID > 0 {
		return fmt.Sprintf("channel:%d", target.ChannelID)
	}
	return fmt.Sprintf("target:%d", target.ID)
}

func (s *Service) siteScheduleMutex(siteKey string) *sync.Mutex {
	v, _ := s.siteScheduleLocks.LoadOrStore(siteKey, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (s *Service) siteHeavyMutex(siteKey string) *sync.Mutex {
	v, _ := s.siteHeavyLocks.LoadOrStore(siteKey, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (s *Service) siteLivenessMutex(siteKey string) *sync.Mutex {
	v, _ := s.siteLivenessLocks.LoadOrStore(siteKey, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (s *Service) isHeavySiteCoolingDown(siteKey string, now time.Time) bool {
	cooldown := s.heavyCooldownDuration()
	if cooldown <= 0 {
		return false
	}
	v, ok := s.siteHeavyLastFinish.Load(siteKey)
	if !ok {
		return false
	}
	last, ok := v.(time.Time)
	if !ok || last.IsZero() {
		return false
	}
	return now.Sub(last) < cooldown
}

func (s *Service) markHeavySiteFinished(siteKey string, finished time.Time) {
	s.siteHeavyLastFinish.Store(siteKey, finished.UTC())
}

func hasMinSpacing(candidate time.Time, occupied []time.Time, step time.Duration) bool {
	if step <= 0 {
		return true
	}
	c := candidate.UTC()
	for _, occ := range occupied {
		diff := c.Sub(occ.UTC())
		if diff < 0 {
			diff = -diff
		}
		if diff < step {
			return false
		}
	}
	return true
}

// allocateHeavySlot 从 base 起寻找第一个与所有 occupied 槽位间距均 >= step 的时间点。
func allocateHeavySlot(base time.Time, occupied []time.Time, step time.Duration) time.Time {
	candidate := base.UTC()
	if step <= 0 {
		return candidate
	}
	for {
		var earliestConflict time.Time
		conflicted := false
		for _, occ := range occupied {
			o := occ.UTC()
			diff := candidate.Sub(o)
			if diff < 0 {
				diff = -diff
			}
			if diff < step {
				if !conflicted || o.After(earliestConflict) {
					earliestConflict = o
				}
				conflicted = true
			}
		}
		if !conflicted {
			return candidate
		}
		next := earliestConflict.Add(step)
		if !next.After(candidate) {
			next = candidate.Add(step)
		}
		candidate = next
	}
}

// collectSameSiteOccupiedHeavyTimes 收集同一上游站点下其他已启用重型插件的计划时间槽。
// excludeTargetID 与 excludeKeys 可用于排除本次正在重写排期的配置项。
func (s *Service) collectSameSiteOccupiedHeavyTimes(
	siteKey string,
	excludeTargetID uint,
	excludeKeys map[string]bool,
	now time.Time,
) ([]time.Time, error) {
	targets, err := s.Targets.List()
	if err != nil {
		return nil, err
	}
	targets, channelURLs, err := s.resolveChannelSiteURLs(targets)
	if err != nil {
		return nil, err
	}
	sameSiteIDs := make([]uint, 0, len(targets))
	for i := range targets {
		t := targets[i]
		if !t.Enabled && t.ID != excludeTargetID {
			continue
		}
		if s.siteKeyForEffectiveTarget(&t, channelURLs) == siteKey {
			sameSiteIDs = append(sameSiteIDs, t.ID)
		}
	}
	if len(sameSiteIDs) == 0 {
		return nil, nil
	}
	byTarget, err := s.Configs.ListByTargets(sameSiteIDs)
	if err != nil {
		return nil, err
	}
	cutoff := now.UTC().Add(-DefaultHeavyStaggerStep)
	occupied := make([]time.Time, 0)
	for _, tid := range sameSiteIDs {
		for _, cfg := range byTarget[tid] {
			if !cfg.Enabled || !s.isHeavyDetector(cfg.DetectorKey) || cfg.NextRunAt == nil {
				continue
			}
			if tid == excludeTargetID && (excludeKeys == nil || excludeKeys[cfg.DetectorKey]) {
				continue
			}
			next := cfg.NextRunAt.UTC()
			if next.Before(cutoff) {
				continue
			}
			occupied = append(occupied, next)
		}
	}
	return occupied, nil
}

// resetTargetBackoffStaggered 清零目标退避状态，立即恢复 liveness，
// 并将该目标下已启用的重型插件按同站动态步长重新错峰排期。
func (s *Service) resetTargetBackoffStaggered(targetID uint, now time.Time) error {
	target, err := s.Targets.FindByID(targetID)
	if err != nil {
		return err
	}
	siteKey, err := s.siteKeyForTarget(target, nil)
	if err != nil {
		return err
	}
	siteMu := s.siteScheduleMutex(siteKey)
	siteMu.Lock()
	defer siteMu.Unlock()

	unlock := s.lockTargetDetector(targetID, "")
	defer unlock()

	cfgs, err := s.Configs.ListByTarget(targetID)
	if err != nil {
		return err
	}
	nowUTC := now.UTC()
	occupied, err := s.collectSameSiteOccupiedHeavyTimes(siteKey, targetID, nil, nowUTC)
	if err != nil {
		return err
	}

	nextByID := make(map[uint]time.Time, len(cfgs))
	for _, cfg := range cfgs {
		if !cfg.Enabled {
			continue
		}
		if !s.isHeavyDetector(cfg.DetectorKey) {
			nextByID[cfg.ID] = nowUTC
			continue
		}
		step := heavyStaggerStepForInterval(cfg.IntervalSeconds)
		slot := allocateHeavySlot(nowUTC.Add(step), occupied, step)
		occupied = append(occupied, slot)
		nextByID[cfg.ID] = slot
	}

	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&storage.ProbeDetectorConfig{}).Where("target_id = ?", targetID).Updates(map[string]any{
			"consecutive_errors": 0,
			"last_error_class":   "",
			"backoff_until":      nil,
			"updated_at":         nowUTC,
		}).Error; err != nil {
			return err
		}
		for id, nextAt := range nextByID {
			if err := tx.Model(&storage.ProbeDetectorConfig{}).Where("id = ?", id).Updates(map[string]any{
				"next_run_at": nextAt,
				"updated_at":  nowUTC,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// RebalanceHeavySchedules 在调度器启动时对存量已启用的重型插件做一次幂等错峰重排：
//   - 仅处理同一上游站点内过期、缺少计划时间或彼此间距小于动态步长的重型插件；
//   - 已经错开且仍在未来的插件保持原地不动，重启不重复洗牌；
//   - 处于上游退避期（backoff_until > now）的插件严格保留原退避时间并计入已占用槽位。
func (s *Service) RebalanceHeavySchedules(now time.Time) (int, error) {
	return s.rebalanceHeavySchedules(now, "")
}

func (s *Service) rebalanceHeavySchedules(now time.Time, onlySite string) (int, error) {
	nowUTC := now.UTC()
	targets, err := s.Targets.List()
	if err != nil {
		return 0, err
	}
	if len(targets) == 0 {
		return 0, nil
	}
	targets, channelURLs, err := s.resolveChannelSiteURLs(targets)
	if err != nil {
		return 0, err
	}

	enabledIDs := make([]uint, 0, len(targets))
	siteOrder := make([]string, 0)
	siteTargets := make(map[string][]storage.ProbeTarget)
	for _, t := range targets {
		if !t.Enabled {
			continue
		}
		sk := s.siteKeyForEffectiveTarget(&t, channelURLs)
		if onlySite != "" && sk != onlySite {
			continue
		}
		enabledIDs = append(enabledIDs, t.ID)
		if _, exists := siteTargets[sk]; !exists {
			siteOrder = append(siteOrder, sk)
		}
		siteTargets[sk] = append(siteTargets[sk], t)
	}
	if len(enabledIDs) == 0 {
		return 0, nil
	}

	byTarget, err := s.Configs.ListByTargets(enabledIDs)
	if err != nil {
		return 0, err
	}

	type scheduleUpdate struct {
		id     uint
		nextAt time.Time
	}
	var updates []scheduleUpdate

	for _, sk := range siteOrder {
		var (
			occupied []time.Time
			mutable  []storage.ProbeDetectorConfig
		)
		for _, t := range siteTargets[sk] {
			for _, cfg := range byTarget[t.ID] {
				if !cfg.Enabled || !s.isHeavyDetector(cfg.DetectorKey) {
					continue
				}
				if cfg.BackoffUntil != nil && cfg.BackoffUntil.UTC().After(nowUTC) &&
					cfg.NextRunAt != nil && cfg.NextRunAt.UTC().After(nowUTC) {
					occupied = append(occupied, cfg.NextRunAt.UTC())
					continue
				}
				mutable = append(mutable, cfg)
			}
		}
		if len(mutable) == 0 {
			continue
		}

		// 先按现有 next_run_at 升序处理：健康未来排期的尽量保留原位，过期/撞车的顺延错开。
		sort.SliceStable(mutable, func(i, j int) bool {
			a, b := mutable[i].NextRunAt, mutable[j].NextRunAt
			aFuture := a != nil && a.UTC().After(nowUTC)
			bFuture := b != nil && b.UTC().After(nowUTC)
			if aFuture != bFuture {
				return aFuture
			}
			if aFuture && bFuture && !a.UTC().Equal(b.UTC()) {
				return a.UTC().Before(b.UTC())
			}
			if mutable[i].TargetID != mutable[j].TargetID {
				return mutable[i].TargetID < mutable[j].TargetID
			}
			return mutable[i].ID < mutable[j].ID
		})

		for _, cfg := range mutable {
			step := heavyStaggerStepForInterval(cfg.IntervalSeconds)
			if cfg.NextRunAt != nil && cfg.NextRunAt.UTC().After(nowUTC) && hasMinSpacing(cfg.NextRunAt.UTC(), occupied, step) {
				occupied = append(occupied, cfg.NextRunAt.UTC())
				continue
			}
			slot := allocateHeavySlot(nowUTC.Add(step), occupied, step)
			occupied = append(occupied, slot)
			updates = append(updates, scheduleUpdate{id: cfg.ID, nextAt: slot})
		}
	}

	if len(updates) == 0 {
		return 0, nil
	}

	if err := s.db.Transaction(func(tx *gorm.DB) error {
		for _, u := range updates {
			if err := tx.Model(&storage.ProbeDetectorConfig{}).Where("id = ?", u.id).Updates(map[string]any{
				"next_run_at": u.nextAt,
				"updated_at":  nowUTC,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}

	if s.Log != nil {
		s.Log.Info("rebalanced heavy probe schedules", "rebalanced_count", len(updates))
	}
	return len(updates), nil
}

// avoidHeavySiteCollision 在重型插件正常结束计算下次时间后，如恰巧与同站其它重型插件间距过小，
// 自动顺延至最近的空槽（正常错峰场景零碰撞、完全保留原锚点）。
func (s *Service) avoidHeavySiteCollision(
	targetID uint,
	detectorKey string,
	candidate time.Time,
	intervalSec int,
	now time.Time,
) time.Time {
	if !s.isHeavyDetector(detectorKey) {
		return candidate
	}
	target, err := s.Targets.FindByID(targetID)
	if err != nil {
		return candidate
	}
	siteKey, err := s.siteKeyForTarget(target, nil)
	if err != nil {
		return candidate
	}
	occupied, err := s.collectSameSiteOccupiedHeavyTimes(siteKey, targetID, map[string]bool{detectorKey: true}, now)
	if err != nil || len(occupied) == 0 {
		return candidate
	}
	step := heavyStaggerStepForInterval(intervalSec)
	if hasMinSpacing(candidate, occupied, step) {
		return candidate
	}
	return allocateHeavySlot(candidate, occupied, step)
}
