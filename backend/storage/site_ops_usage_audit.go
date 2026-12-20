package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrUsageAuditLeaseLost = errors.New("usage audit lease lost")

type UsageAuditEpoch struct {
	InstanceID uint
	Generation int64
	CredGen    int64
}

func auditScope(db *gorm.DB, id uint, cacheID string) *gorm.DB {
	return db.Where("instance_id = ? AND cache_id = ?", id, cacheID)
}

func auditState(db *gorm.DB, id uint, lock bool) (row SiteOpsUsageAuditSync, err error) {
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err = db.Where("instance_id = ?", id).Take(&row).Error
	return
}

func (s *SiteOpsStore) UsageAuditCacheID(ctx context.Context, id uint) (string, error) {
	row, err := auditState(s.readDB.WithContext(ctx).Select("cache_id"), id, false)
	return row.CacheID, err
}

func checkAuditEpoch(inst *SiteOpsInstance, epoch UsageAuditEpoch) error {
	if inst.Generation != epoch.Generation || inst.CredGen != epoch.CredGen {
		return ErrSiteOpsGenerationMismatch
	}
	return nil
}

// Take the SQLite write lock before reading state. A deferred transaction that
// first reads can otherwise fail to upgrade when another process writes in WAL mode.
func lockSiteOpsInstanceForWrite(tx *gorm.DB, id uint) (*SiteOpsInstance, error) {
	if tx.Dialector.Name() == "sqlite" {
		if err := tx.Model(&SiteOpsInstance{}).Where("id = ?", id).UpdateColumn("generation", gorm.Expr("generation")).Error; err != nil {
			return nil, err
		}
	}
	return findSiteOpsInstance(tx.Clauses(clause.Locking{Strength: "UPDATE"}), id)
}

func newAuditState(inst *SiteOpsInstance, now time.Time) SiteOpsUsageAuditSync {
	status := AuditQueued
	if !inst.Enabled {
		status = AuditPaused
	}
	return SiteOpsUsageAuditSync{
		InstanceID: inst.ID, CacheID: uuid.NewString(), Generation: inst.Generation, CredGen: inst.CredGen,
		Status: status, DesiredFromNS: now.Add(-UsageAuditDefaultLookback).UnixNano(), DesiredToNS: now.UnixNano(),
		NextRunAt: now.UTC(), DirectoryPage: 1,
	}
}

func reconcileAuditState(tx *gorm.DB, previous, inst *SiteOpsInstance, now time.Time) error {
	row, err := auditState(tx, inst.ID, true)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		newState := newAuditState(inst, now)
		return tx.Create(&newState).Error
	}
	if err != nil || previous == nil {
		return err
	}
	if previous.BaseURL != inst.BaseURL || previous.CredGen != inst.CredGen || previous.APIKeyCipher != inst.APIKeyCipher ||
		previous.KeyKind != inst.KeyKind || previous.ProxyEnabled != inst.ProxyEnabled {
		newState := newAuditState(inst, now)
		if inst.ProxyEnabled {
			newState.ProxyBinding = row.ProxyBinding
		}
		return tx.Select("*").Save(&newState).Error
	}
	status := AuditQueued
	if !inst.Enabled {
		status = AuditPaused
	}
	return tx.Model(&row).Updates(map[string]any{
		"generation": inst.Generation, "cred_gen": inst.CredGen, "status": status, "next_run_at": now.UTC(),
		"lease_owner": "", "lease_until": nil, "fence_token": row.FenceToken + 1, "last_error_code": "",
	}).Error
}

// InitUsageAudit provides an initial task and checks its configured proxy route.
func (s *SiteOpsStore) InitUsageAudit(ctx context.Context, id uint, now time.Time, proxyBinding string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inst, err := lockSiteOpsInstanceForWrite(tx, id)
		if err != nil {
			return err
		}
		if !inst.ProxyEnabled {
			proxyBinding = ""
		}
		row, err := auditState(tx, id, true)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row = newAuditState(inst, now)
			row.ProxyBinding = proxyBinding
			return tx.Create(&row).Error
		}
		if err != nil || row.ProxyBinding == proxyBinding {
			return err
		}
		row = newAuditState(inst, now)
		row.ProxyBinding = proxyBinding
		return tx.Select("*").Save(&row).Error
	})
}

type UsageAuditStateView struct {
	Sync         SiteOpsUsageAuditSync
	Days         []SiteOpsUsageAuditDay
	Enabled      bool
	ProxyEnabled bool
	BackoffUntil *time.Time
	PendingUsers int64
}

func auditDays(db *gorm.DB, state SiteOpsUsageAuditSync, first, last string) *gorm.DB {
	return auditScope(db.Model(&SiteOpsUsageAuditDay{}), state.InstanceID, state.CacheID).
		Where("source_date BETWEEN ? AND ?", first, last)
}

func auditReadOptions(db *gorm.DB) *sql.TxOptions {
	if db.Dialector.Name() == "sqlite" {
		return nil
	}
	return &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
}

func (s *SiteOpsStore) UsageAuditState(ctx context.Context, epoch UsageAuditEpoch, first, last string) (out UsageAuditStateView, err error) {
	err = s.readDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inst, err := findSiteOpsInstance(tx.Select("id", "generation", "cred_gen", "enabled", "backoff_until", "proxy_enabled"), epoch.InstanceID)
		if err != nil {
			return err
		}
		if err = checkAuditEpoch(inst, epoch); err != nil {
			return err
		}
		out.Enabled, out.BackoffUntil = inst.Enabled, inst.BackoffUntil
		out.ProxyEnabled = inst.ProxyEnabled
		out.Sync, err = auditState(tx, epoch.InstanceID, false)
		if err != nil {
			return err
		}
		if first != "" {
			if err = auditDays(tx, out.Sync, first, last).Order("source_date ASC").Find(&out.Days).Error; err != nil {
				return err
			}
		}
		return auditScope(tx.Model(&SiteOpsUsageAuditUser{}), epoch.InstanceID, out.Sync.CacheID).
			Where("state = ?", AuditUserPending).Count(&out.PendingUsers).Error
	}, auditReadOptions(s.readDB))
	return
}

type UsageAuditSchedule struct {
	FromNS, ToNS      int64
	FirstDay, LastDay string
	Recheck           bool
	DirectoryUserIDs  []int64
	RequestDirectory  bool
}

func (s *SiteOpsStore) ScheduleUsageAudit(ctx context.Context, epoch UsageAuditEpoch, in UsageAuditSchedule, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inst, err := lockSiteOpsInstanceForWrite(tx, epoch.InstanceID)
		if err != nil {
			return err
		}
		if err = checkAuditEpoch(inst, epoch); err != nil {
			return err
		}
		state, err := auditState(tx, inst.ID, true)
		if err != nil {
			return err
		}
		fields := map[string]any{}
		if in.FromNS < in.ToNS {
			fields["desired_from_ns"] = min(in.FromNS, state.DesiredFromNS)
			fields["desired_to_ns"] = max(in.ToNS, state.DesiredToNS)
			if in.Recheck {
				if err = auditDays(tx, state, in.FirstDay, in.LastDay).UpdateColumn("recheck_requested_at", now.UTC()).Error; err != nil {
					return err
				}
			}
		}
		if in.RequestDirectory && state.DirectoryReadyAt == nil && state.DirectoryPage == 1 {
			fields["directory_next_at"] = now.UTC()
		}
		if err := queueAuditUsers(tx, state, in.DirectoryUserIDs, now); err != nil {
			return err
		}
		if inst.Enabled && state.Status != AuditRunning && (state.Status != AuditBackoff || !state.NextRunAt.After(now)) &&
			(state.Status != AuditBlocked || in.Recheck) {
			fields["next_run_at"], fields["status"] = now.UTC(), AuditQueued
		}
		if len(fields) == 0 {
			return nil
		}
		return tx.Model(&state).Updates(fields).Error
	})
}

func queueAuditUsers(tx *gorm.DB, state SiteOpsUsageAuditSync, ids []int64, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	rows := make([]SiteOpsUsageAuditUser, len(ids))
	for i, id := range ids {
		rows[i] = SiteOpsUsageAuditUser{InstanceID: state.InstanceID, CacheID: state.CacheID, UserID: id, State: AuditUserPending, NextFetchAt: &now}
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rows, 100).Error
}

func dueUsageAudit(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Where("status <> ? AND next_run_at <= ? AND (lease_until IS NULL OR lease_until <= ?)", AuditPaused, now, now)
}

func (s *SiteOpsStore) DueUsageAudit(ctx context.Context, now time.Time, limit int) (ids []uint, err error) {
	err = dueUsageAudit(s.readDB.WithContext(ctx).Model(&SiteOpsUsageAuditSync{}), now).
		Order("next_run_at, instance_id").Limit(limit).Pluck("instance_id", &ids).Error
	return
}

func (s *SiteOpsStore) LeaseUsageAudit(ctx context.Context, id uint, owner string, now, until time.Time) (out *SiteOpsUsageAuditSync, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inst, err := lockSiteOpsInstanceForWrite(tx, id)
		if err != nil {
			return err
		}
		if !inst.Enabled {
			return nil
		}
		row, err := auditState(dueUsageAudit(tx, now), id, true)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.Generation != inst.Generation || row.CredGen != inst.CredGen {
			return ErrSiteOpsGenerationMismatch
		}
		row.LeaseOwner, row.LeaseUntil, row.Status = owner, &until, AuditRunning
		row.FenceToken++
		q := tx.Model(&row).Where("fence_token = ?", row.FenceToken-1)
		if r := q.Updates(map[string]any{"lease_owner": owner, "lease_until": until, "status": row.Status, "fence_token": row.FenceToken}); r.Error != nil || r.RowsAffected != 1 {
			if r.Error != nil {
				return r.Error
			}
			return ErrUsageAuditLeaseLost
		}
		out = &row
		return nil
	})
	return
}

func (s *SiteOpsStore) UsageAuditDays(ctx context.Context, state SiteOpsUsageAuditSync, first, last string) (out []SiteOpsUsageAuditDay, err error) {
	err = auditDays(s.readDB.WithContext(ctx), state, first, last).Order("source_date DESC").Find(&out).Error
	return
}

func (s *SiteOpsStore) DueUsageAuditUser(ctx context.Context, state SiteOpsUsageAuditSync, now time.Time) (user SiteOpsUsageAuditUser, found bool, err error) {
	err = auditScope(s.readDB.WithContext(ctx), state.InstanceID, state.CacheID).
		Where("state IN ? AND next_fetch_at <= ?", []string{AuditUserPending, AuditUserMissing, AuditUserDeleted}, now).
		Order("next_fetch_at, user_id").Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return user, false, nil
	}
	return user, err == nil, err
}

type UsageAuditCommit struct {
	Now                time.Time
	Status             string
	Next               time.Time
	ErrorCode          string
	BackoffUntil       *time.Time
	Day                *SiteOpsUsageAuditDay
	Logs               []SiteOpsUsageAuditLog
	Users              []SiteOpsUsageAuditUser
	DirectoryPage      int
	DirectoryScanAt    *time.Time
	DirectoryReadyAt   *time.Time
	DirectoryNextAt    *time.Time
	DirectoryErrorCode string
	DirectoryWorked    bool
	APIKeys            []SiteOpsUsageAuditAPIKey
	APIKeyLookup       *UsageAuditAPIKeyLookup
	APIKeyLookupAfter  *time.Time
}

func (s *SiteOpsStore) CommitUsageAudit(ctx context.Context, lease SiteOpsUsageAuditSync, in UsageAuditCommit) error {
	defer warnSlowSiteOps("CommitUsageAudit", time.Now())
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inst, err := lockSiteOpsInstanceForWrite(tx, lease.InstanceID)
		if err != nil {
			return err
		}
		if err = checkAuditEpoch(inst, UsageAuditEpoch{lease.InstanceID, lease.Generation, lease.CredGen}); err != nil || !inst.Enabled {
			return ErrSiteOpsGenerationMismatch
		}
		state, err := auditState(tx, lease.InstanceID, true)
		if err != nil {
			return err
		}
		if state.CacheID != lease.CacheID || state.LeaseOwner != lease.LeaseOwner || state.FenceToken != lease.FenceToken ||
			state.LeaseUntil == nil || !state.LeaseUntil.After(in.Now) {
			return ErrUsageAuditLeaseLost
		}

		fields := map[string]any{"lease_owner": "", "lease_until": nil, "status": in.Status, "next_run_at": in.Next, "last_error_code": in.ErrorCode}
		if in.Day != nil {
			in.Day.InstanceID, in.Day.CacheID = state.InstanceID, state.CacheID
			dayColumns := []string{"phase", "upper_id", "next_page", "page_size", "boundary_hash", "boundary_last_id", "committed_pages",
				"total_pages", "scan_from_ns", "scan_to_ns", "scan_started_at", "covered_from_ns", "covered_to_ns", "verified_at"}
			if err = tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "instance_id"}, {Name: "cache_id"}, {Name: "source_date"}},
				DoUpdates: clause.AssignmentColumns(dayColumns),
			}).Create(in.Day).Error; err != nil {
				return err
			}
			fields["current_date"] = in.Day.SourceDate
			if in.Day.Phase == AuditDayVerified {
				fields["last_success_at"] = in.Now
			}
		}
		if len(in.Logs) != 0 {
			inserted, err := insertUsageAuditLogs(tx, state, in.Logs, in.Now)
			if err != nil {
				return err
			}
			if inserted {
				fields["data_revision"] = state.DataRevision + 1
			}
		}
		if len(in.Users) != 0 {
			for i := range in.Users {
				in.Users[i].InstanceID, in.Users[i].CacheID = state.InstanceID, state.CacheID
			}
			if err = tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "instance_id"}, {Name: "cache_id"}, {Name: "user_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"email", "email_fold", "email_fold_full", "state", "observed_at", "next_fetch_at"}),
			}).CreateInBatches(in.Users, 100).Error; err != nil {
				return err
			}
		}
		if in.DirectoryPage > 0 {
			fields["directory_page"], fields["directory_scan_at"], fields["directory_next_at"] = in.DirectoryPage, in.DirectoryScanAt, in.DirectoryNextAt
		} else if in.DirectoryNextAt != nil {
			fields["directory_next_at"] = in.DirectoryNextAt
		}
		if in.DirectoryReadyAt != nil {
			fields["directory_ready_at"] = in.DirectoryReadyAt
			if in.DirectoryScanAt != nil {
				if err = auditScope(tx.Model(&SiteOpsUsageAuditUser{}), state.InstanceID, state.CacheID).
					Where("state = ? AND observed_at < ?", AuditUserActive, in.DirectoryScanAt).
					Updates(map[string]any{"state": AuditUserPending, "next_fetch_at": in.Now}).Error; err != nil {
					return err
				}
			}
		}
		if in.DirectoryWorked {
			fields["directory_error_code"] = in.DirectoryErrorCode
			fields["directory_next_at"] = in.DirectoryNextAt
		}
		if err := upsertUsageAuditAPIKeys(tx, state, in.APIKeys); err != nil {
			return err
		}
		if lookup := in.APIKeyLookup; lookup != nil {
			if err := auditScope(tx.Model(&SiteOpsUsageAuditUser{}), state.InstanceID, state.CacheID).
				Where("user_id = ?", lookup.UserID).Updates(map[string]any{
				"api_key_lookup_page": lookup.Page, "api_key_lookup_after": lookup.After,
			}).Error; err != nil {
				return err
			}
		}
		if in.APIKeyLookupAfter != nil {
			fields["api_key_lookup_after"] = in.APIKeyLookupAfter
		}
		if in.BackoffUntil != nil && (inst.BackoffUntil == nil || inst.BackoffUntil.Before(*in.BackoffUntil)) {
			if err = tx.Model(inst).UpdateColumn("backoff_until", in.BackoffUntil).Error; err != nil {
				return err
			}
		}
		return tx.Model(&state).Updates(fields).Error
	})
}

func insertUsageAuditLogs(tx *gorm.DB, state SiteOpsUsageAuditSync, rows []SiteOpsUsageAuditLog, now time.Time) (bool, error) {
	ids := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for i := range rows {
		row := &rows[i]
		row.InstanceID, row.CacheID, row.IngestRevision = state.InstanceID, state.CacheID, state.DataRevision+1
		if row.UserID > 0 && !seen[row.UserID] {
			ids = append(ids, row.UserID)
			seen[row.UserID] = true
		}
	}
	// Count inserted rows by revision. MySQL's ON DUPLICATE KEY may report
	// existing rows as affected when clientFoundRows is enabled.
	res := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "instance_id"}, {Name: "cache_id"}, {Name: "upstream_log_id"}},
		DoNothing: true,
	}).CreateInBatches(rows, 30)
	if res.Error != nil {
		return false, res.Error
	}
	if err := queueAuditUsers(tx, state, ids, now); err != nil {
		return false, err
	}
	if tx.Dialector.Name() != "mysql" {
		return res.RowsAffected > 0, nil
	}
	var existing int
	err := auditScope(tx.Model(&SiteOpsUsageAuditLog{}), state.InstanceID, state.CacheID).
		Where("ingest_revision = ?", state.DataRevision+1).Limit(1).Select("1").Scan(&existing).Error
	return existing == 1, err
}

type UsageAuditLogFilter struct {
	InstanceID         uint
	CacheID            string
	Revision           int64
	FromNS, ToNS       int64
	UserIDs            []int64
	APIKeyID, GroupID  *int64
	BillingType        *int
	Model              string
	UpstreamModel      string
	InboundEndpoint    string
	IPAmbiguous        *bool
	IPFamily           uint8
	IPFrom, IPTo       string
	IPRaw, UA, UAExact *string
	UAExclude          bool
	UAHash             []byte
	ClientFamily       string
}

// All inputs to this helper are fixed SQL expressions, with operands bound separately.
func auditContains(db *gorm.DB, column string) string {
	switch db.Dialector.Name() {
	case "postgres":
		return "POSITION( ? IN " + column + ")"
	case "mysql":
		return "LOCATE( ?, " + column + ")"
	default:
		return "INSTR(" + column + ", ?)"
	}
}

func (s *SiteOpsStore) usageAuditLogScope(ctx context.Context, f UsageAuditLogFilter) *gorm.DB {
	return auditScope(s.readDB.WithContext(ctx).Model(&SiteOpsUsageAuditLog{}), f.InstanceID, f.CacheID).
		Where("created_at_ns >= ? AND created_at_ns < ? AND ingest_revision <= ?", f.FromNS, f.ToNS, f.Revision)
}

func (s *SiteOpsStore) usageAuditLogs(ctx context.Context, f UsageAuditLogFilter) *gorm.DB {
	q := s.usageAuditLogScope(ctx, f)
	if len(f.UserIDs) > 0 {
		q = q.Where("user_id IN ?", f.UserIDs)
	}
	if f.APIKeyID != nil {
		q = q.Where("api_key_id = ?", *f.APIKeyID)
	}
	if f.GroupID != nil {
		q = q.Where("group_id = ?", *f.GroupID)
	}
	if f.BillingType != nil {
		q = q.Where("billing_type = ?", *f.BillingType)
	}
	if f.Model != "" {
		q = q.Where("model = ?", []byte(f.Model))
	}
	if f.UpstreamModel != "" {
		q = q.Where("upstream_model = ?", []byte(f.UpstreamModel))
	}
	if f.InboundEndpoint != "" {
		q = q.Where("inbound_endpoint = ?", []byte(f.InboundEndpoint))
	}
	if f.IPAmbiguous != nil {
		q = q.Where("ip_ambiguous = ?", *f.IPAmbiguous)
	}
	if f.IPFamily != 0 {
		q = q.Where("ip_family = ? AND ip_key BETWEEN ? AND ?", f.IPFamily, f.IPFrom, f.IPTo)
	}
	if f.IPRaw != nil {
		q = q.Where("ip_raw = ?", []byte(*f.IPRaw))
	}
	if f.UAExact != nil {
		q = q.Where("ua_hash = ? AND ua_raw = ?", f.UAHash, []byte(*f.UAExact))
	}
	if f.UA != nil && *f.UA != "" {
		comparison := " > 0"
		if f.UAExclude {
			comparison = " = 0"
		}
		q = q.Where(auditContains(q, "ua_raw")+comparison, []byte(*f.UA))
	}
	if f.ClientFamily != "" {
		q = q.Where("client_family = ?", f.ClientFamily)
	}
	return q
}

var usageAuditFilterColumns = map[string]string{
	"model":            "model",
	"upstream_model":   "upstream_model",
	"inbound_endpoint": "inbound_endpoint",
	"ip":               "ip_raw",
	"ua":               "ua_raw",
}

func ValidUsageAuditFilterField(field string) bool {
	return usageAuditFilterColumns[field] != ""
}

func (s *SiteOpsStore) UsageAuditDistinctValues(ctx context.Context, f UsageAuditLogFilter, field, query string, limit int) ([]string, int64, error) {
	column, ok := usageAuditFilterColumns[field]
	if !ok {
		return nil, 0, gorm.ErrInvalidField
	}
	// COUNT(DISTINCT ...) skips NULL, so exclude it from the value list as well.
	q := s.usageAuditLogs(ctx, f).Where(column + " IS NOT NULL AND length(" + column + ") > 0")
	if query != "" {
		q = q.Where(auditContains(q, column)+" > 0", []byte(query))
	}
	q = q.Session(&gorm.Session{})
	var total int64
	if err := q.Distinct(column).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	values := make([]string, 0, limit)
	err := q.Select("DISTINCT "+column).Order(column).Limit(limit).Pluck(column, &values).Error
	return values, total, err
}

func (s *SiteOpsStore) CountUsageAuditLogs(ctx context.Context, f UsageAuditLogFilter) (total int64, err error) {
	defer warnSlowSiteOps("CountUsageAuditLogs", time.Now())
	err = s.usageAuditLogs(ctx, f).Count(&total).Error
	return
}

func (s *SiteOpsStore) ReadUsageAuditLogs(ctx context.Context, f UsageAuditLogFilter, visit func(SiteOpsUsageAuditLog)) error {
	defer warnSlowSiteOps("ReadUsageAuditLogs", time.Now())
	return readUsageAuditRows(s.usageAuditLogs(ctx, f).Order("created_at_ns DESC, upstream_log_id DESC"), visit)
}

func readUsageAuditRows[T any](q *gorm.DB, visit func(T)) error {
	rows, err := q.Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row T
		if err = q.ScanRows(rows, &row); err != nil {
			return err
		}
		visit(row)
	}
	return rows.Err()
}

func (s *SiteOpsStore) UsageAuditLogPage(ctx context.Context, f UsageAuditLogFilter, offset, size int) (rows []SiteOpsUsageAuditLog, err error) {
	defer warnSlowSiteOps("UsageAuditLogPage", time.Now())
	err = s.usageAuditLogs(ctx, f).Order("created_at_ns DESC, upstream_log_id DESC").Offset(offset).Limit(size).Find(&rows).Error
	return
}

func (s *SiteOpsStore) SearchUsageAuditUsers(ctx context.Context, id uint, cacheID, fold string, ids []int64, offset, size int) (rows []SiteOpsUsageAuditUser, total int64, err error) {
	q := auditScope(s.readDB.WithContext(ctx).Model(&SiteOpsUsageAuditUser{}), id, cacheID)
	if len(ids) > 0 {
		q = q.Where("user_id IN ?", ids)
	}
	if fold != "" {
		const fullFold = "COALESCE(email_fold_full, email_fold)"
		contains := auditContains(q, fullFold)
		q = q.Where(contains+" > 0", []byte(fold)).
			Order(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN " + fullFold + " = ? THEN 0 WHEN " + contains + " = 1 THEN 1 ELSE 2 END, " + fullFold + ", user_id ASC",
				Vars: []any{[]byte(fold), []byte(fold)}}})
	} else {
		q = q.Order("user_id ASC")
	}
	if size > 0 {
		if err = q.Count(&total).Error; err != nil {
			return
		}
		q = q.Offset(offset).Limit(size)
	}
	err = q.Find(&rows).Error
	return
}

func auditRetired(table string) string {
	return "NOT EXISTS (SELECT 1 FROM site_ops_usage_audit_sync AS current_scope WHERE current_scope.instance_id = " +
		table + ".instance_id AND current_scope.cache_id = " + table + ".cache_id)"
}

type auditPurgeDay struct {
	InstanceID uint
	CacheID    string
	SourceDate string
}

type auditPurgeUser struct {
	InstanceID uint
	CacheID    string
	UserID     int64
}

// Each delete is bounded. Retired identifiers are never reused, so a selection
// of retired rows remains safe if a site changes or disappears during cleanup.
func (s *SiteOpsStore) PurgeUsageAudit(ctx context.Context, cutoffNS *int64, firstRetainedDay string, batchSize, maxBatches int) (deleted int64, err error) {
	defer warnSlowSiteOps("PurgeUsageAudit", time.Now())
	if batchSize <= 0 || maxBatches <= 0 {
		return 0, nil
	}
	db := s.db.WithContext(ctx)
	add := func(r *gorm.DB) error {
		deleted += r.RowsAffected
		return r.Error
	}
	for i := 0; i < maxBatches; i++ {
		var expired, retired []uint64
		if cutoffNS != nil {
			if err = db.Model(&SiteOpsUsageAuditLog{}).Where("created_at_ns < ?", *cutoffNS).
				Order("created_at_ns, id").Limit(batchSize).Pluck("id", &expired).Error; err != nil {
				return
			}
		}
		log := SiteOpsUsageAuditLog{}
		if err = db.Model(&log).Where(auditRetired(log.TableName())).Order("id").Limit(batchSize).Pluck("id", &retired).Error; err != nil {
			return
		}
		for _, ids := range [][]uint64{expired, retired} {
			if len(ids) > 0 {
				if err = add(db.Where("id IN ?", ids).Delete(&log)); err != nil {
					return
				}
			}
		}
		if len(expired) < batchSize && len(retired) < batchSize {
			break
		}
	}
	for i := 0; i < maxBatches; i++ {
		var days []auditPurgeDay
		day := SiteOpsUsageAuditDay{}
		q := db.Model(&day).Where(auditRetired(day.TableName()))
		if cutoffNS != nil {
			q = q.Or("source_date < ?", firstRetainedDay)
		}
		if err = q.Select("instance_id", "cache_id", "source_date").Order("source_date, instance_id, cache_id").Limit(batchSize).Find(&days).Error; err != nil {
			return
		}
		for _, row := range days {
			if err = add(auditScope(db, row.InstanceID, row.CacheID).Where("source_date = ?", row.SourceDate).Delete(&day)); err != nil {
				return
			}
		}
		if len(days) < batchSize {
			break
		}
	}
	for i := 0; i < maxBatches; i++ {
		var users []auditPurgeUser
		user := SiteOpsUsageAuditUser{}
		if err = db.Model(&user).Where(auditRetired(user.TableName())).Select("instance_id", "cache_id", "user_id").
			Order("instance_id, cache_id, user_id").Limit(batchSize).Find(&users).Error; err != nil {
			return
		}
		for _, row := range users {
			if err = add(auditScope(db, row.InstanceID, row.CacheID).Where("user_id = ?", row.UserID).Delete(&user)); err != nil {
				return
			}
		}
		if len(users) < batchSize {
			break
		}
	}
	for i := 0; i < maxBatches; i++ {
		var keys []SiteOpsUsageAuditAPIKey
		key := SiteOpsUsageAuditAPIKey{}
		if err = db.Model(&key).Where(auditRetired(key.TableName())).Select("instance_id", "cache_id", "api_key_id").
			Order("instance_id, cache_id, api_key_id").Limit(batchSize).Find(&keys).Error; err != nil {
			return
		}
		for _, row := range keys {
			if err = add(auditScope(db, row.InstanceID, row.CacheID).Where("api_key_id = ?", row.APIKeyID).Delete(&key)); err != nil {
				return
			}
		}
		if len(keys) < batchSize {
			break
		}
	}
	return
}
