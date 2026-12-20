package storage

import (
	"bytes"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type UsageAuditAPIKeyLookup struct {
	UserID int64
	Page   int
	After  *time.Time
}

func (s *SiteOpsStore) DueUsageAuditAPIKeyUser(ctx context.Context, state SiteOpsUsageAuditSync, now time.Time, cutoff time.Time) (user SiteOpsUsageAuditUser, err error) {
	defer warnSlowSiteOps("DueUsageAuditAPIKeyUser", time.Now())
	db := s.readDB.WithContext(ctx)
	err = dueAuditKeyCursor(db, state, now).Take(&user).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return
	}
	err = dueUsageAuditAPIKeyUser(db, state, now, cutoff).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	return
}

func dueAuditKeyCursor(db *gorm.DB, state SiteOpsUsageAuditSync, now time.Time) *gorm.DB {
	return auditScope(db.Model(&SiteOpsUsageAuditUser{}), state.InstanceID, state.CacheID).
		Select("user_id", "api_key_lookup_page").
		Where("api_key_lookup_page > 1").Where("api_key_lookup_after IS NULL OR api_key_lookup_after <= ?", now).
		Order("api_key_lookup_page DESC, user_id ASC")
}

func dueUsageAuditAPIKeyUser(db *gorm.DB, state SiteOpsUsageAuditSync, now, cutoff time.Time) *gorm.DB {
	// SQLite 用 CROSS JOIN 固定用户表为外循环，按游标顺序逐个查覆盖索引，找到首条即可停止。
	join := "JOIN"
	if db.Dialector.Name() == "sqlite" {
		join = "CROSS JOIN"
	}
	q := db.Table("site_ops_usage_audit_users AS u").Select("u.user_id, u.api_key_lookup_page").
		Joins(join+" site_ops_usage_audit_logs AS l ON l.instance_id = u.instance_id AND l.cache_id = u.cache_id AND l.user_id = u.user_id").
		Joins("LEFT JOIN site_ops_usage_audit_api_keys AS k ON k.instance_id = l.instance_id AND k.cache_id = l.cache_id AND k.api_key_id = l.api_key_id").
		Where("u.instance_id = ? AND u.cache_id = ? AND u.api_key_lookup_page <= 1", state.InstanceID, state.CacheID).
		Where("u.api_key_lookup_after IS NULL OR u.api_key_lookup_after <= ?", now).
		Where("l.api_key_id > 0 AND k.api_key_id IS NULL")
	if !cutoff.IsZero() {
		q = q.Where("l.created_at_ns >= ?", cutoff.UnixNano())
	}
	return q.Order("u.api_key_lookup_page DESC, u.user_id ASC")
}

func (s *SiteOpsStore) UsageAuditAPIKeys(ctx context.Context, filter UsageAuditLogFilter, ids []int64) (rows []SiteOpsUsageAuditAPIKey, err error) {
	err = auditScope(s.readDB.WithContext(ctx).Model(&SiteOpsUsageAuditAPIKey{}), filter.InstanceID, filter.CacheID).
		Select("api_key_id", "name").Where("api_key_id IN ?", ids).Find(&rows).Error
	return
}

func newerAuditAPIKey(candidate, stored SiteOpsUsageAuditAPIKey) bool {
	if candidate.ObservedAtNS != stored.ObservedAtNS {
		return candidate.ObservedAtNS > stored.ObservedAtNS
	}
	if candidate.LogID == stored.LogID {
		return candidate.UserID != stored.UserID || !bytes.Equal(candidate.Name, stored.Name)
	}
	// A directory lookup takes precedence if both observations have the same timestamp.
	return stored.LogID != 0 && (candidate.LogID == 0 || candidate.LogID > stored.LogID)
}

func upsertUsageAuditAPIKeys(tx *gorm.DB, state SiteOpsUsageAuditSync, observed []SiteOpsUsageAuditAPIKey) error {
	if len(observed) == 0 {
		return nil
	}
	latest := make(map[int64]SiteOpsUsageAuditAPIKey, len(observed))
	ids := make([]int64, 0, len(observed))
	for _, row := range observed {
		if row.APIKeyID <= 0 || len(row.Name) == 0 {
			continue
		}
		previous, ok := latest[row.APIKeyID]
		if !ok {
			ids = append(ids, row.APIKeyID)
		}
		if !ok || newerAuditAPIKey(row, previous) {
			row.InstanceID, row.CacheID = state.InstanceID, state.CacheID
			latest[row.APIKeyID] = row
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var stored []SiteOpsUsageAuditAPIKey
	if err := auditScope(tx.Model(&SiteOpsUsageAuditAPIKey{}), state.InstanceID, state.CacheID).
		Where("api_key_id IN ?", ids).Find(&stored).Error; err != nil {
		return err
	}
	// The instance lock and lease fence serialize writes to this cache generation.
	for _, row := range stored {
		if !newerAuditAPIKey(latest[row.APIKeyID], row) {
			delete(latest, row.APIKeyID)
		}
	}
	if len(latest) == 0 {
		return nil
	}
	updates := make([]SiteOpsUsageAuditAPIKey, 0, len(latest))
	for _, row := range latest {
		updates = append(updates, row)
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "instance_id"}, {Name: "cache_id"}, {Name: "api_key_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"user_id", "name", "observed_at_ns", "log_id"}),
	}).CreateInBatches(updates, 100).Error
}
