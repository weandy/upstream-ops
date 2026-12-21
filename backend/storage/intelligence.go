package storage

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func normalizeTargetTags(tags []string) []string {
	out := make([]string, 0, min(len(tags), 8))
	for _, tag := range tags {
		runes := []rune(strings.TrimSpace(tag))
		tag = strings.TrimSpace(string(runes[:min(len(runes), 32)]))
		if tag == "" || slices.Contains(out, tag) {
			continue
		}
		out = append(out, tag)
		if len(out) == 8 {
			break
		}
	}
	return out
}

// 共享请求头和含凭据的旧请求头只允许覆盖，防止通过目标详情或对比接口回显。
func (t ProbeTarget) PrivateHeaders() bool {
	if t.ConnectionID != nil {
		return true
	}
	var headers map[string]string
	if t.ExtraHeadersJSON == "" {
		return false
	}
	if json.Unmarshal([]byte(t.ExtraHeadersJSON), &headers) != nil {
		return true
	}
	for name := range headers {
		lower := strings.ToLower(name)
		for _, part := range []string{"key", "auth", "cookie", "token", "secret", "password"} {
			if strings.Contains(lower, part) {
				return true
			}
		}
	}
	return false
}

func (t ProbeTarget) MarshalJSON() ([]byte, error) {
	type view ProbeTarget
	if t.PrivateHeaders() {
		t.ExtraHeadersJSON = ""
	}
	return json.Marshal(view(t))
}

func (t *ProbeTarget) BeforeSave(_ *gorm.DB) error {
	t.Tags = normalizeTargetTags(t.Tags)
	raw, err := json.Marshal(t.Tags)
	t.TagsJSON = string(raw)
	return err
}

func (t *ProbeTarget) AfterFind(_ *gorm.DB) error {
	var tags []string
	if t.TagsJSON != "" && json.Unmarshal([]byte(t.TagsJSON), &tags) != nil {
		tags = nil
	}
	t.Tags = normalizeTargetTags(tags)
	return nil
}

// ProbeTargets 监测目标仓储。
type ProbeTargets struct{ db *gorm.DB }

func NewProbeTargets(db *gorm.DB) *ProbeTargets { return &ProbeTargets{db: db} }

func (r *ProbeTargets) Create(t *ProbeTarget) error {
	if t.Enabled {
		return r.db.Create(t).Error
	}
	// GORM 会将 false 替换为列默认值 true，需在调度器可见之前恢复停用状态。
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(t).Error; err != nil {
			return err
		}
		t.Enabled = false
		return tx.Model(t).Update("enabled", false).Error
	})
}

func (r *ProbeTargets) Update(t *ProbeTarget) error {
	result := r.db.Model(t).Where(map[string]any{"connection_id": t.ConnectionID}).Select("*").Updates(t)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrConnectionChanged
	}
	return nil
}

func (r *ProbeTargets) ListAutoRechargeTargets() ([]ProbeTarget, error) {
	var targets []ProbeTarget
	err := r.db.Select("id", "connection_id", "base_url", "source_kind", "channel_id", "proxy_enabled", "recharge_rate").
		Where("enabled = ? AND recharge_rate_mode = ?", true, RechargeRateAuto).Order("id").Find(&targets).Error
	return targets, err
}

// 请求期间可能已停用、切换上游或手动修改汇率，仅更新仍符合条件的原记录。
func (r *ProbeTargets) SyncRechargeRate(t ProbeTarget, rate float64, at time.Time) error {
	query := r.db.Model(&ProbeTarget{}).
		Where("id = ? AND enabled = ? AND recharge_rate_mode = ?", t.ID, true, RechargeRateAuto).
		Where("recharge_rate = ?", t.RechargeRate)
	const sameSite = "base_url = ? AND channel_id = ? AND proxy_enabled = ?"
	if t.ConnectionID == nil {
		query = query.Where("connection_id IS NULL").Where(sameSite, t.BaseURL, t.ChannelID, t.ProxyEnabled)
	} else {
		conn := r.db.Model(&ProbeConnection{}).Select("id").Where("id = ?", *t.ConnectionID).Where(sameSite, t.BaseURL, t.ChannelID, t.ProxyEnabled)
		query = query.Where("connection_id IN (?)", conn)
	}
	return query.
		Updates(map[string]any{"recharge_rate": rate, "recharge_rate_synced_at": at}).Error
}

func (r *ProbeTargets) SetEnabled(id uint, enabled bool) error {
	return r.db.Model(&ProbeTarget{}).Where("id = ?", id).Updates(map[string]any{
		"enabled":    enabled,
		"updated_at": time.Now(),
	}).Error
}

func (r *ProbeTargets) FindByID(id uint) (*ProbeTarget, error) {
	var t ProbeTarget
	if err := r.db.First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *ProbeTargets) FindBySlug(slug string) (*ProbeTarget, error) {
	var t ProbeTarget
	if err := r.db.Where("slug = ?", strings.TrimSpace(slug)).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *ProbeTargets) List() ([]ProbeTarget, error) {
	var list []ProbeTarget
	if err := r.db.Order("sort_order ASC").Order("id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *ProbeTargets) ListEmbedVisible() ([]ProbeTarget, error) {
	var list []ProbeTarget
	if err := r.db.Where("enabled = ? AND embed_visible = ?", true, true).
		Order("sort_order ASC").Order("id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *ProbeTargets) UpdateKey(id uint, keyID int64, keyName, cipherText, hint string) error {
	result := r.db.Model(&ProbeTarget{}).Where("id = ? AND connection_id IS NULL", id).Updates(map[string]any{
		"api_key_id":     keyID,
		"api_key_name":   keyName,
		"api_key_cipher": cipherText,
		"api_key_hint":   hint,
		"updated_at":     time.Now(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrConnectionChanged
	}
	return nil
}

// Delete 删除目标并级联清理其检测配置、测活样本与智力检测历史。
func (r *ProbeTargets) Delete(id uint) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		for _, m := range []any{
			&ProbeDetectorConfig{},
			&ProbeLivenessSample{},
			&ProbeIntelligenceRun{},
		} {
			if err := tx.Where("target_id = ?", id).Delete(m).Error; err != nil {
				return err
			}
		}
		return tx.Delete(&ProbeTarget{}, id).Error
	})
}

// ProbeDetectorConfigs 目标 × 插件配置仓储。
type ProbeDetectorConfigs struct{ db *gorm.DB }

func NewProbeDetectorConfigs(db *gorm.DB) *ProbeDetectorConfigs {
	return &ProbeDetectorConfigs{db: db}
}

func (r *ProbeDetectorConfigs) ListByTarget(targetID uint) ([]ProbeDetectorConfig, error) {
	var list []ProbeDetectorConfig
	if err := r.db.Where("target_id = ?", targetID).Order("id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// ListByTargets 批量查询多个目标的全部检测插件配置（按 target_id 分组）。
func (r *ProbeDetectorConfigs) ListByTargets(targetIDs []uint) (map[uint][]ProbeDetectorConfig, error) {
	out := make(map[uint][]ProbeDetectorConfig, len(targetIDs))
	if len(targetIDs) == 0 {
		return out, nil
	}
	var list []ProbeDetectorConfig
	if err := r.db.Where("target_id IN ?", targetIDs).Order("target_id ASC").Order("id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	for _, cfg := range list {
		out[cfg.TargetID] = append(out[cfg.TargetID], cfg)
	}
	return out, nil
}

func (r *ProbeDetectorConfigs) Find(targetID uint, detectorKey string) (*ProbeDetectorConfig, error) {
	var c ProbeDetectorConfig
	if err := r.db.Where("target_id = ? AND detector_key = ?", targetID, detectorKey).First(&c).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// Upsert 按 (target_id, detector_key) 跨方言原子更新或插入。
func (r *ProbeDetectorConfigs) Upsert(cfg *ProbeDetectorConfig) error {
	return r.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "target_id"}, {Name: "detector_key"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"enabled",
			"model_name",
			"reasoning_effort",
			"interval_seconds",
			"timeout_seconds",
			"alert_enabled",
			"alert_threshold",
			"params_json",
			"quiet_multiplier", "quiet_start", "quiet_end",
			"speed_quiet_multiplier", "speed_quiet_start", "speed_quiet_end",
			"embed_visible",
			"consecutive_errors",
			"last_error_class",
			"backoff_until",
			"next_run_at",
			"updated_at",
		}),
	}).Create(cfg).Error
}

// ListDue 返回已启用且到期的检测配置（仅包含其所属 ProbeTarget 也已启用的配置）。
func (r *ProbeDetectorConfigs) ListDue(now time.Time) ([]ProbeDetectorConfig, error) {
	var list []ProbeDetectorConfig
	err := r.db.Model(&ProbeDetectorConfig{}).
		Joins("JOIN probe_targets ON probe_targets.id = probe_detector_configs.target_id").
		Where("probe_targets.enabled = ? AND probe_detector_configs.enabled = ?", true, true).
		Where("probe_detector_configs.next_run_at IS NULL OR probe_detector_configs.next_run_at <= ?", now).
		Order("probe_detector_configs.id ASC").
		Find(&list).Error
	if err != nil {
		return nil, err
	}
	return list, nil
}

// ListDueSpeed 也选择尚未排期的旧配置，避免迁移时改写已有记录。
func (r *ProbeDetectorConfigs) ListDueSpeed(now time.Time) ([]ProbeDetectorConfig, error) {
	var list []ProbeDetectorConfig
	err := r.db.Model(&ProbeDetectorConfig{}).
		Joins("JOIN probe_targets ON probe_targets.id = probe_detector_configs.target_id").
		Where("probe_targets.enabled = ? AND probe_detector_configs.enabled = ? AND detector_key = ?", true, true, ProbeKindLiveness).
		Where("backoff_until IS NULL OR backoff_until <= ?", now).
		Where("next_speed_at IS NULL OR next_speed_at <= ?", now).
		Order("next_speed_at ASC, probe_detector_configs.id ASC").Find(&list).Error
	return list, err
}

// scannedConfig 防止扫描后用旧策略领取任务。旧行可能没有更新时间。
func (r *ProbeDetectorConfigs) scannedConfig(cfg ProbeDetectorConfig) *gorm.DB {
	query := r.db.Model(&ProbeDetectorConfig{}).Where("id = ? AND enabled = ?", cfg.ID, true)
	if cfg.UpdatedAt.IsZero() {
		return query.Where("updated_at IS NULL OR updated_at = ?", cfg.UpdatedAt)
	}
	return query.Where("updated_at = ?", cfg.UpdatedAt)
}

func (r *ProbeDetectorConfigs) ClaimSpeed(cfg ProbeDetectorConfig, now, next time.Time) (bool, error) {
	result := r.scannedConfig(cfg).Where("params_json = ?", cfg.ParamsJSON).
		Where("next_speed_at IS NULL OR next_speed_at <= ?", now).
		UpdateColumns(map[string]any{"next_speed_at": next})
	return result.RowsAffected > 0, result.Error
}

// DeferDueSchedule 低谷暂停只推迟排期，不记录虚假的执行时间。
func (r *ProbeDetectorConfigs) DeferDueSchedule(cfg ProbeDetectorConfig, now, next time.Time) error {
	return r.scannedConfig(cfg).
		Where("next_run_at IS NULL OR next_run_at <= ?", now).
		UpdateColumn("next_run_at", next).Error
}

// AdvanceDueSchedule 仅领取扫描后仍到期、启用且配置未变的任务。
func (r *ProbeDetectorConfigs) AdvanceDueSchedule(cfg ProbeDetectorConfig, now, next time.Time) (bool, error) {
	result := r.scannedConfig(cfg).
		Where("next_run_at IS NULL OR next_run_at <= ?", now).
		Updates(map[string]any{"last_run_at": now, "next_run_at": next})
	return result.RowsAffected > 0, result.Error
}

func (r *ProbeDetectorConfigs) UpdateSchedule(id uint, lastRunAt, nextRunAt time.Time) error {
	return r.db.Model(&ProbeDetectorConfig{}).Where("id = ?", id).Updates(map[string]any{
		"last_run_at": lastRunAt,
		"next_run_at": nextRunAt,
		"updated_at":  time.Now(),
	}).Error
}

// UpdateScheduleWithBackoff 原子更新最近执行时间、下次计划时间与异常指数退避状态。
func (r *ProbeDetectorConfigs) UpdateScheduleWithBackoff(
	id uint,
	lastRunAt, nextRunAt time.Time,
	consecutiveErrors int,
	lastErrorClass string,
	backoffUntil *time.Time,
) error {
	return r.db.Model(&ProbeDetectorConfig{}).Where("id = ?", id).Updates(map[string]any{
		"last_run_at":        lastRunAt,
		"next_run_at":        nextRunAt,
		"consecutive_errors": consecutiveErrors,
		"last_error_class":   strings.TrimSpace(lastErrorClass),
		"backoff_until":      backoffUntil,
		"updated_at":         time.Now(),
	}).Error
}

// ResetTargetBackoff 清零某目标下所有插件的退避状态，并将已启用插件立刻安排下一轮探测。
func (r *ProbeDetectorConfigs) ResetTargetBackoff(targetID uint, now time.Time) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ProbeDetectorConfig{}).Where("target_id = ?", targetID).Updates(map[string]any{
			"consecutive_errors": 0,
			"last_error_class":   "",
			"backoff_until":      nil,
			"updated_at":         now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&ProbeDetectorConfig{}).
			Where("target_id = ? AND enabled = ?", targetID, true).
			Updates(map[string]any{
				"next_run_at": now,
				"updated_at":  now,
			}).Error
	})
}

// ResetConfigBackoff 清零单条插件配置的退避状态（不改动其下次计划时间）。
func (r *ProbeDetectorConfigs) ResetConfigBackoff(targetID uint, detectorKey string) error {
	return r.db.Model(&ProbeDetectorConfig{}).
		Where("target_id = ? AND detector_key = ?", targetID, strings.TrimSpace(detectorKey)).
		Updates(map[string]any{
			"consecutive_errors": 0,
			"last_error_class":   "",
			"backoff_until":      nil,
			"updated_at":         time.Now(),
		}).Error
}

// ProbeLivenessSamples 主动测活采样仓储。
type ProbeLivenessSamples struct{ db *gorm.DB }

func NewProbeLivenessSamples(db *gorm.DB) *ProbeLivenessSamples {
	return &ProbeLivenessSamples{db: db}
}

func (r *ProbeLivenessSamples) Append(s *ProbeLivenessSample) error {
	if s.ObservedAt.IsZero() {
		s.ObservedAt = time.Now().UTC()
	}
	return r.db.Create(s).Error
}

type ProbeSampleQuery struct {
	Kind, Verdict, Trigger string
	From, To               time.Time
	Limit                  int
	BeforeID               uint
}

// 时间范围左闭右开，直接按目标与 UTC 时间过滤，保留复合索引的范围查找。
func (r *ProbeLivenessSamples) sampleRange(targetID uint, q ProbeSampleQuery) *gorm.DB {
	db := r.db.Where("target_id = ?", targetID)
	if !q.From.IsZero() {
		db = db.Where("observed_at >= ?", q.From.UTC())
	}
	if !q.To.IsZero() {
		db = db.Where("observed_at < ?", q.To.UTC())
	}
	if q.Trigger == "manual" || q.Trigger == "auto" {
		db = db.Where(map[string]any{"trigger": q.Trigger})
	}
	return db
}

// ListSpeedMetrics 只读取时段汇总需要的测速列，独立于明细的判定筛选和翻页位置。
func (r *ProbeLivenessSamples) ListSpeedMetrics(targetID uint, q ProbeSampleQuery) ([]ProbeLivenessSample, error) {
	if q.Kind == ProbeKindLiveness {
		return nil, nil
	}
	var rows []ProbeLivenessSample
	err := r.sampleRange(targetID, q).Where("probe_kind = ?", ProbeKindSpeed).
		Select("success, stream_verdict, tps_invalid_reason, tps_quality, tps, visible_tokens, latency_ms, first_token_ms, service_tier, request_id_shape").Find(&rows).Error
	return rows, err
}

func (r *ProbeLivenessSamples) ListSamplePage(targetID uint, q ProbeSampleQuery) ([]ProbeLivenessSample, bool, error) {
	db := r.sampleRange(targetID, q)
	switch q.Kind {
	case ProbeKindSpeed:
		db = db.Where("probe_kind = ?", ProbeKindSpeed)
	case ProbeKindLiveness:
		db = db.Where("probe_kind <> ?", ProbeKindSpeed)
	}
	switch q.Verdict {
	case "failed":
		db = db.Where("success = ?", false)
	case "genuine_sse":
		db = db.Where("success = ? AND stream_verdict = ?", true, q.Verdict)
	case "buffered":
		db = db.Where("success = ? AND (stream_verdict IN ? OR tps_invalid_reason = ?)", true, []string{"suspect_buffered", "buffered"}, "suspect_buffered")
	case "insufficient_steady_window":
		db = db.Where("success = ? AND tps_invalid_reason = ? AND stream_verdict NOT IN ?", true, q.Verdict, []string{"suspect_buffered", "buffered"})
	}
	if q.BeforeID != 0 {
		// 并发探测可能先发后到，主键大小不能代表采样先后。
		var cursor ProbeLivenessSample
		if err := r.db.Select("observed_at").Where("target_id = ? AND id = ?", targetID, q.BeforeID).First(&cursor).Error; err != nil {
			return nil, false, err
		}
		db = db.Where("(observed_at, id) < (?, ?)", cursor.ObservedAt, q.BeforeID)
	}
	limit := min(q.Limit, 500)
	if limit <= 0 {
		limit = 100
	}
	rows := []ProbeLivenessSample{}
	if err := db.Order("observed_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	if len(rows) > limit {
		return rows[:limit], true, nil
	}
	return rows, false, nil
}

func (r *ProbeLivenessSamples) ListByTargetSince(targetID uint, since time.Time) ([]ProbeLivenessSample, error) {
	var list []ProbeLivenessSample
	if err := r.db.Where("target_id = ? AND observed_at >= ?", targetID, since).
		Order("observed_at ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// ListByTargetsSince 批量查询多个目标在指定时间之后的测活样本（按 target_id 分组、observed_at 升序）。
func (r *ProbeLivenessSamples) ListByTargetsSince(targetIDs []uint, since time.Time) (map[uint][]ProbeLivenessSample, error) {
	out := make(map[uint][]ProbeLivenessSample, len(targetIDs))
	if len(targetIDs) == 0 {
		return out, nil
	}
	var list []ProbeLivenessSample
	if err := r.db.Where("target_id IN ? AND observed_at >= ?", targetIDs, since).
		Order("target_id ASC").Order("observed_at ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	for _, sample := range list {
		out[sample.TargetID] = append(out[sample.TargetID], sample)
	}
	return out, nil
}

func (r *ProbeLivenessSamples) ListRecentByTarget(targetID uint, limit int) ([]ProbeLivenessSample, error) {
	return r.listRecent(targetID, limit, false)
}

func (r *ProbeLivenessSamples) ListRecentLiveness(targetID uint, limit int) ([]ProbeLivenessSample, error) {
	return r.listRecent(targetID, limit, true)
}

func (r *ProbeLivenessSamples) listRecent(targetID uint, limit int, livenessOnly bool) ([]ProbeLivenessSample, error) {
	if limit <= 0 {
		limit = 20
	}
	var list []ProbeLivenessSample
	query := r.db.Where("target_id = ?", targetID)
	if livenessOnly {
		query = query.Where("probe_kind <> ?", ProbeKindSpeed)
	}
	if err := query.Order("observed_at DESC").Limit(limit).Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

func (r *ProbeLivenessSamples) DeleteBefore(cutoff time.Time) (int64, error) {
	res := r.db.Where("observed_at < ?", cutoff).Delete(&ProbeLivenessSample{})
	return res.RowsAffected, res.Error
}

// ProbeIntelligenceRuns 智力检测记录仓储。
type ProbeIntelligenceRuns struct{ db *gorm.DB }

// Retests use a private detector key and the original run UUID as their link.
// Normal probe, schedule and cross-target cache queries keep using real detector keys.
const IntelligenceRetestKey = "retest"

func NewProbeIntelligenceRuns(db *gorm.DB) *ProbeIntelligenceRuns {
	return &ProbeIntelligenceRuns{db: db}
}

func (r *ProbeIntelligenceRuns) Append(run *ProbeIntelligenceRun) error {
	if strings.TrimSpace(run.RunUUID) == "" {
		run.RunUUID = uuid.NewString()
	}
	if run.ObservedAt.IsZero() {
		run.ObservedAt = time.Now().UTC()
	}
	return r.db.Create(run).Error
}

func (r *ProbeIntelligenceRuns) AppendRetest(originalUUID string, run *ProbeIntelligenceRun) error {
	run.DetectorKey = IntelligenceRetestKey
	run.SharedCacheKey = originalUUID
	return r.Append(run)
}

// ListRetests groups attempts by original run UUID, latest first, without loading artifacts.
func (r *ProbeIntelligenceRuns) ListRetests(originalUUIDs []string, onlyPassed bool) (map[string][]ProbeIntelligenceRun, error) {
	result := make(map[string][]ProbeIntelligenceRun)
	for start := 0; start < len(originalUUIDs); start += 500 {
		keys := originalUUIDs[start:min(start+500, len(originalUUIDs))]
		q := r.db.Omit("artifact_svg").Where("detector_key = ? AND shared_cache_key IN ?", IntelligenceRetestKey, keys)
		if onlyPassed {
			q = q.Where("status = ?", IntelligenceStatusNormal)
		}
		var rows []ProbeIntelligenceRun
		if err := q.Order("observed_at DESC").Order("id DESC").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, run := range rows {
			result[run.SharedCacheKey] = append(result[run.SharedCacheKey], run)
		}
	}
	return result, nil
}

func (r *ProbeIntelligenceRuns) FindPassingRetest(original *ProbeIntelligenceRun) (*ProbeIntelligenceRun, error) {
	var run ProbeIntelligenceRun
	err := r.db.Where("detector_key = ? AND shared_cache_key = ? AND target_id = ? AND model_name = ? AND status = ?",
		IntelligenceRetestKey, original.RunUUID, original.TargetID, original.ModelName, IntelligenceStatusNormal).
		Order("observed_at DESC").Order("id DESC").First(&run).Error
	return &run, err
}

// ListByTargetAndDetector 列出某目标某检测器的历史记录（倒序），跳过大字段 artifact_svg。
func (r *ProbeIntelligenceRuns) ListByTargetAndDetector(targetID uint, detectorKey string, limit int) ([]ProbeIntelligenceRun, error) {
	if limit <= 0 {
		limit = 48
	}
	var list []ProbeIntelligenceRun
	q := r.db.Omit("artifact_svg").Where("target_id = ?", targetID)
	if strings.TrimSpace(detectorKey) != "" {
		q = q.Where("detector_key = ?", detectorKey)
	} else {
		q = q.Where("detector_key <> ?", IntelligenceRetestKey)
	}
	if err := q.Order("observed_at DESC").Order("id DESC").Limit(limit).Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

type PromptCacheHistory struct {
	HitSeen   bool
	FieldSeen bool
}

// FindPromptCacheHistory reads evidence from original runs for the same target,
// model and protocol. Decoding in Go keeps the query portable across dialects.
func (r *ProbeIntelligenceRuns) FindPromptCacheHistory(targetID uint, detectorKey, modelName, protocol string) (PromptCacheHistory, error) {
	var history PromptCacheHistory
	rows, err := r.db.Model(&ProbeIntelligenceRun{}).Select("model_name", "detail_json").
		Where("target_id = ? AND detector_key = ? AND model_name = ? AND reused_from_run_id IS NULL",
			targetID, detectorKey, modelName).
		Order("observed_at DESC").Order("id DESC").Rows()
	if err != nil {
		return history, err
	}
	defer rows.Close()
	for rows.Next() {
		var model, detailJSON string
		if err := rows.Scan(&model, &detailJSON); err != nil {
			return history, err
		}
		var detail struct {
			SchemaVersion int    `json:"schema_version"`
			Protocol      string `json:"protocol"`
			Verdict       string `json:"verdict"`
			Metrics       struct {
				CacheAvailable bool `json:"cache_available"`
			} `json:"metrics"`
			Rounds []struct {
				Kind                  string `json:"kind"`
				EchoOK                bool   `json:"echo_ok"`
				CacheReadFieldPresent bool   `json:"cache_read_field_present"`
				CacheReadTokens       int    `json:"cache_read_tokens"`
				NetCacheReadTokens    int    `json:"net_cache_read_tokens"`
			} `json:"rounds"`
		}
		if model != modelName || json.Unmarshal([]byte(detailJSON), &detail) != nil || detail.Protocol != protocol {
			continue
		}
		if detail.SchemaVersion >= 2 {
			history.HitSeen = history.HitSeen || detail.Metrics.CacheAvailable
			for _, round := range detail.Rounds {
				history.FieldSeen = history.FieldSeen || round.CacheReadFieldPresent
			}
		} else {
			// A positive legacy count proves presence. Legacy cache_available
			// also included write-only runs, so require a verified warm read.
			validLegacyHit := detail.Metrics.CacheAvailable
			switch detail.Verdict {
			case "fake_hit_suspected", "usage_conflict", "control_invalidated", "echo_mismatch":
				validLegacyHit = false
			}
			for _, round := range detail.Rounds {
				history.FieldSeen = history.FieldSeen || round.CacheReadTokens > 0
				history.HitSeen = history.HitSeen || (validLegacyHit && round.Kind == "warm" && round.EchoOK && round.NetCacheReadTokens > 0)
			}
		}
		if history.HitSeen && history.FieldSeen {
			break
		}
	}
	return history, rows.Err()
}

// ListRecentScheduledStatuses continues past manual rows until it has limit
// samples or exhausts the history. Rows without a trigger count as scheduled.
func (r *ProbeIntelligenceRuns) ListRecentScheduledStatuses(targetID uint, detectorKey string, limit int) ([]string, error) {
	rows, err := r.db.Model(&ProbeIntelligenceRun{}).Select("status", "detail_json").
		Where("target_id = ? AND detector_key = ?", targetID, detectorKey).
		Order("observed_at DESC").Order("id DESC").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var statuses []string
	for len(statuses) < limit && rows.Next() {
		var status, detailJSON string
		if err := rows.Scan(&status, &detailJSON); err != nil {
			return nil, err
		}
		if !IsManualIntelligenceRun(detailJSON) {
			statuses = append(statuses, status)
		}
	}
	return statuses, rows.Err()
}

func IsManualIntelligenceRun(detailJSON string) bool {
	var detail struct {
		Trigger string `json:"trigger"`
	}
	return json.Unmarshal([]byte(detailJSON), &detail) == nil && detail.Trigger == "manual"
}

// ListByTargetAndDetectorSince 按时间窗口列出历史记录（跳过 artifact_svg）。
func (r *ProbeIntelligenceRuns) ListByTargetAndDetectorSince(targetID uint, detectorKey string, since time.Time) ([]ProbeIntelligenceRun, error) {
	var list []ProbeIntelligenceRun
	if err := r.db.Omit("artifact_svg").
		Where("target_id = ? AND detector_key = ? AND observed_at >= ?", targetID, detectorKey, since).
		Order("observed_at DESC").Order("id DESC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// ListByTargetsSince 批量按时间窗口查询多个目标指定插件的历史记录（跳过 artifact_svg，按 target_id 分组）。
func (r *ProbeIntelligenceRuns) ListByTargetsSince(targetIDs []uint, detectorKey string, since time.Time) (map[uint][]ProbeIntelligenceRun, error) {
	out := make(map[uint][]ProbeIntelligenceRun, len(targetIDs))
	if len(targetIDs) == 0 {
		return out, nil
	}
	var list []ProbeIntelligenceRun
	q := r.db.Omit("artifact_svg").Where("target_id IN ? AND observed_at >= ?", targetIDs, since)
	if strings.TrimSpace(detectorKey) != "" {
		q = q.Where("detector_key = ?", detectorKey)
	} else {
		q = q.Where("detector_key <> ?", IntelligenceRetestKey)
	}
	if err := q.Order("target_id ASC").Order("observed_at DESC").Order("id DESC").Find(&list).Error; err != nil {
		return nil, err
	}
	for _, run := range list {
		out[run.TargetID] = append(out[run.TargetID], run)
	}
	return out, nil
}

// ListLatestByTargets 使用标准窗口函数一次性批量查询多个目标 × 多个插件的最近 N 条记录（跳过 artifact_svg）。
func (r *ProbeIntelligenceRuns) ListLatestByTargets(targetIDs []uint, detectorKeys []string, perGroupLimit int) (map[uint]map[string][]ProbeIntelligenceRun, error) {
	out := make(map[uint]map[string][]ProbeIntelligenceRun, len(targetIDs))
	if len(targetIDs) == 0 || len(detectorKeys) == 0 {
		return out, nil
	}
	if perGroupLimit <= 0 {
		perGroupLimit = 1
	}
	const cols = "id, run_uuid, target_id, detector_key, model_name, reasoning_effort, status, summary, claimed_rank, top_candidate, latency_ms, first_token_ms, output_tokens, reasoning_tokens, detail_json, error_message, shared_cache_key, reused_from_run_id, observed_at"
	query := "SELECT " + cols + " FROM (" +
		"SELECT " + cols + ", ROW_NUMBER() OVER (PARTITION BY target_id, detector_key ORDER BY observed_at DESC, id DESC) AS rn " +
		"FROM probe_intelligence_runs WHERE target_id IN ? AND detector_key IN ?" +
		") ranked WHERE rn <= ? ORDER BY target_id ASC, detector_key ASC, rn ASC"

	var rows []ProbeIntelligenceRun
	if err := r.db.Raw(query, targetIDs, detectorKeys, perGroupLimit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, run := range rows {
		byDet, ok := out[run.TargetID]
		if !ok {
			byDet = make(map[string][]ProbeIntelligenceRun)
			out[run.TargetID] = byDet
		}
		byDet[run.DetectorKey] = append(byDet[run.DetectorKey], run)
	}
	return out, nil
}

// FindByUUID 按对外 UUID 查完整记录（含 artifact_svg）。
func (r *ProbeIntelligenceRuns) FindByUUID(runUUID string) (*ProbeIntelligenceRun, error) {
	var run ProbeIntelligenceRun
	if err := r.db.Where("run_uuid = ?", strings.TrimSpace(runUUID)).First(&run).Error; err != nil {
		return nil, err
	}
	return &run, nil
}

// FindLatestFreshBySharedKey 按同源缓存键查最近一条可复用的新鲜结果。
// 只匹配其他目标的原始采样：本目标自己的上一轮、以及由缓存复制出来的记录都不能再当缓存源，
// 否则慢检测（画鹈鹕约 100 秒）会在下一个整点仍落在 TTL 内，把同一张图无限复制下去。
func (r *ProbeIntelligenceRuns) FindLatestFreshBySharedKey(sharedKey string, since time.Time, excludeTargetID uint) (*ProbeIntelligenceRun, error) {
	if strings.TrimSpace(sharedKey) == "" {
		return nil, nil
	}
	q := r.db.Where(
		"shared_cache_key = ? AND observed_at >= ? AND status <> ? AND reused_from_run_id IS NULL",
		sharedKey, since, IntelligenceStatusError,
	)
	if excludeTargetID != 0 {
		q = q.Where("target_id <> ?", excludeTargetID)
	}
	var run ProbeIntelligenceRun
	err := q.Order("observed_at DESC").Order("id DESC").First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

func (r *ProbeIntelligenceRuns) DeleteBefore(cutoff time.Time) (int64, error) {
	res := r.db.Where("observed_at < ?", cutoff).Delete(&ProbeIntelligenceRun{})
	return res.RowsAffected, res.Error
}
