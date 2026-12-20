package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestUsageAuditStorageScopeDedupeAndPurge(t *testing.T) {
	store := newTestSiteOpsStore(t)
	ctx := context.Background()
	inst := createTestSiteOpsInstance(t, store, "audit", true, 0)
	now := time.Now().UTC().Add(time.Second)
	epoch := func() UsageAuditEpoch { return UsageAuditEpoch{inst.ID, inst.Generation, inst.CredGen} }
	state := func() UsageAuditStateView {
		t.Helper()
		view, err := store.UsageAuditState(ctx, epoch(), "2020-01-01", "2030-01-01")
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	lease := func(owner string) SiteOpsUsageAuditSync {
		t.Helper()
		leased, err := store.LeaseUsageAudit(ctx, inst.ID, owner, now, now.Add(time.Minute))
		if err != nil || leased == nil {
			t.Fatal(leased, err)
		}
		return *leased
	}
	commit := func(work SiteOpsUsageAuditSync, day *SiteOpsUsageAuditDay, rows ...SiteOpsUsageAuditLog) {
		t.Helper()
		if err := store.CommitUsageAudit(ctx, work, UsageAuditCommit{Now: now, Next: now, Status: AuditQueued, Day: day, Logs: rows}); err != nil {
			t.Fatal(err)
		}
	}
	first := state().Sync
	if first.CacheID == "" || first.Status != AuditQueued || first.DesiredToNS-first.DesiredFromNS != int64(30*24*time.Hour) {
		t.Fatal(first)
	}
	log := func(id int64, created time.Time) SiteOpsUsageAuditLog {
		ua := []byte("  Agent (中); build \"" + strings.Repeat("z", 4096) + "\"\x00  ")
		hash := sha256.Sum256(ua)
		return SiteOpsUsageAuditLog{UpstreamLogID: id, UserID: 71, CreatedAtNS: created.UnixNano(), IPRaw: []byte("  192.0.2.1  "), IPKey: "c0000201", IPFamily: 4, UARaw: ua, UAHash: hash[:], ClientFamily: "other"}
	}
	old := log(1, now.AddDate(0, 0, -100))
	recent := log(3, now)
	lower := log(2, now)
	day := SiteOpsUsageAuditDay{SourceDate: now.Format(time.DateOnly), Phase: AuditDayVerified, VerifiedAt: &now}
	commit(lease("first"), &day, old, recent, lower)
	commit(lease("duplicate"), nil, log(3, now))
	view := state()
	if view.Sync.DataRevision != 1 || view.PendingUsers != 1 || len(view.Days) != 1 {
		t.Fatal(view)
	}
	filter := UsageAuditLogFilter{InstanceID: inst.ID, CacheID: first.CacheID, Revision: 1, FromNS: old.CreatedAtNS, ToNS: now.Add(time.Second).UnixNano()}
	rows, err := store.UsageAuditLogPage(ctx, filter, 0, 2)
	if err != nil || len(rows) != 2 || rows[0].UpstreamLogID != 3 || rows[1].UpstreamLogID != 2 ||
		string(rows[0].UARaw) != string(recent.UARaw) || string(rows[0].IPRaw) != string(recent.IPRaw) {
		t.Fatal("raw roundtrip/sort failed", len(rows), err)
	}
	cutoff := now.AddDate(0, 0, -90).UnixNano()
	n, err := store.PurgeUsageAudit(ctx, &cutoff, "2020-01-01", 1, 1)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	held := lease("old-scope")
	update := func(mut func()) {
		t.Helper()
		inst.Generation++
		mut()
		if err := store.UpdateInstance(ctx, &inst); err != nil {
			t.Fatal(err)
		}
	}
	update(func() { inst.Name = "Renamed"; inst.SortOrder++ })
	if err := store.CommitUsageAudit(ctx, held, UsageAuditCommit{Now: now, Next: now, Status: AuditIdle}); !errors.Is(err, ErrSiteOpsGenerationMismatch) {
		t.Fatal(err)
	}
	update(func() { inst.Enabled = false })
	if got := state(); got.Sync.CacheID != first.CacheID || got.Sync.Status != AuditPaused || got.Enabled {
		t.Fatal(got)
	}
	update(func() { inst.Enabled = true })
	if got := state().Sync; got.CacheID != first.CacheID || got.DataRevision != 1 || got.Status != AuditQueued {
		t.Fatal(got)
	}
	update(func() { inst.ProxyEnabled = true })
	if next := state().Sync; next.CacheID == first.CacheID || next.DataRevision != 0 {
		t.Fatal(next)
	}
	n, err = store.PurgeUsageAudit(ctx, nil, "", 1, 1)
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	// One retired log remains after the first batch.
	var pending int64
	if err = store.db.Model(&SiteOpsUsageAuditLog{}).Where("cache_id = ?", first.CacheID).Count(&pending).Error; err != nil || pending != 1 {
		t.Fatal(pending, err)
	}
	next := state().Sync
	commit(lease("new-scope"), nil, log(3, now))
	if err = store.DeleteInstance(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.UsageAuditState(ctx, epoch(), "", ""); !errors.Is(err, ErrSiteOpsNotFound) {
		t.Fatal(err)
	}
	if err = store.db.Model(&SiteOpsUsageAuditLog{}).Where("cache_id = ?", next.CacheID).Count(&pending).Error; err != nil || pending != 1 {
		t.Fatal(pending, err)
	}
	if _, err = store.PurgeUsageAudit(ctx, nil, "", 1, 10); err != nil {
		t.Fatal(err)
	}
	if err = store.db.Model(&SiteOpsUsageAuditLog{}).Count(&pending).Error; err != nil || pending != 0 {
		t.Fatal(pending, err)
	}
}

func TestUsageAuditLeaseFenceAndLegacyInit(t *testing.T) {
	store := newTestSiteOpsStore(t)
	ctx := context.Background()
	inst := SiteOpsInstance{Name: "Legacy", Slug: "legacy", BaseURL: "https://portal.example.com", Enabled: true}
	if err := store.db.Create(&inst).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.InitUsageAudit(ctx, inst.ID, now, ""); err != nil {
		t.Fatal(err)
	}
	first, err := store.LeaseUsageAudit(ctx, inst.ID, "one", now, now.Add(time.Second))
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	if r, e := store.LeaseUsageAudit(ctx, inst.ID, "two", now, now.Add(time.Second)); e != nil || r != nil {
		t.Fatal(r, e)
	}
	now = now.Add(2 * time.Second)
	second, err := store.LeaseUsageAudit(ctx, inst.ID, "two", now, now.Add(time.Minute))
	if err != nil || second == nil || second.FenceToken <= first.FenceToken {
		t.Fatal(second, err)
	}
	change := UsageAuditCommit{Now: now, Status: AuditIdle, Next: now}
	if err = store.CommitUsageAudit(ctx, *first, change); !errors.Is(err, ErrUsageAuditLeaseLost) {
		t.Fatal(err)
	}
	if err = store.CommitUsageAudit(ctx, *second, change); err != nil {
		t.Fatal(err)
	}
}

func TestUsageAuditAPIKeyCatalogUpgradesOldCache(t *testing.T) {
	store := newTestSiteOpsStore(t)
	ctx := context.Background()
	inst := createTestSiteOpsInstance(t, store, "keys", true, 0)
	now := time.Now().UTC().Add(time.Second)
	commit := func(in UsageAuditCommit) {
		t.Helper()
		lease, err := store.LeaseUsageAudit(ctx, inst.ID, "keys", now, now.Add(time.Minute))
		if err != nil || lease == nil {
			t.Fatal(lease, err)
		}
		in.Now, in.Next, in.Status = now, now, AuditIdle
		if err := store.CommitUsageAudit(ctx, *lease, in); err != nil {
			t.Fatal(err)
		}
	}
	log := SiteOpsUsageAuditLog{UpstreamLogID: 10, UserID: 7, APIKeyID: 8, CreatedAtNS: now.Add(-time.Hour).UnixNano(),
		IPRaw: []byte("192.0.2.1"), UARaw: []byte("agent"), UAHash: make([]byte, 32)}
	commit(UsageAuditCommit{Logs: []SiteOpsUsageAuditLog{log}})
	initialCache, err := store.UsageAuditCacheID(ctx, inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		"ALTER TABLE site_ops_usage_audit_sync DROP COLUMN api_key_lookup_after",
		"DROP INDEX idx_audit_key_cursor",
		"DROP INDEX idx_audit_uid_time_key",
		"ALTER TABLE site_ops_usage_audit_users DROP COLUMN api_key_lookup_page",
		"ALTER TABLE site_ops_usage_audit_users DROP COLUMN api_key_lookup_after",
		"DROP TABLE site_ops_usage_audit_api_keys",
	} {
		if err := store.db.Exec(ddl).Error; err != nil {
			t.Fatalf("prepare legacy schema: %v", err)
		}
	}
	if err := AutoMigrate(store.db); err != nil {
		t.Fatal(err)
	}
	epoch := UsageAuditEpoch{InstanceID: inst.ID, Generation: inst.Generation, CredGen: inst.CredGen}
	view, err := store.UsageAuditState(ctx, epoch, "", "")
	if err != nil || view.Sync.CacheID != initialCache || view.Sync.DataRevision != 1 || view.PendingUsers != 1 {
		t.Fatal("legacy cache state did not survive", err)
	}
	user, err := store.DueUsageAuditAPIKeyUser(ctx, view.Sync, now, now.Add(-2*time.Hour))
	if err != nil || user.UserID != log.UserID || user.APIKeyLookupPage != 0 {
		t.Fatal("legacy user was not eligible for name lookup", err)
	}
	latest := SiteOpsUsageAuditAPIKey{APIKeyID: 8, UserID: 7, Name: []byte("  Current  "), ObservedAtNS: now.UnixNano()}
	older := SiteOpsUsageAuditAPIKey{APIKeyID: 8, UserID: 7, Name: []byte("Old"), ObservedAtNS: log.CreatedAtNS, LogID: log.UpstreamLogID}
	commit(UsageAuditCommit{APIKeys: []SiteOpsUsageAuditAPIKey{latest, older}})
	commit(UsageAuditCommit{APIKeys: []SiteOpsUsageAuditAPIKey{older}, Logs: []SiteOpsUsageAuditLog{log}})
	filter := UsageAuditLogFilter{InstanceID: inst.ID, CacheID: initialCache, Revision: 1, FromNS: log.CreatedAtNS, ToNS: now.UnixNano()}
	keys, err := store.UsageAuditAPIKeys(ctx, filter, []int64{8})
	if err != nil || len(keys) != 1 || string(keys[0].Name) != string(latest.Name) {
		t.Fatal("a replay overwrote the latest key name", err)
	}
	rows, err := store.UsageAuditLogPage(ctx, filter, 0, 20)
	if err != nil || len(rows) != 1 || rows[0].UpstreamLogID != log.UpstreamLogID || string(rows[0].IPRaw) != string(log.IPRaw) {
		t.Fatal("legacy log did not survive upgrade and replay", err)
	}
	if err := store.DeleteInstance(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PurgeUsageAudit(ctx, nil, "", 10, 1); err != nil {
		t.Fatal(err)
	}
	keys, err = store.UsageAuditAPIKeys(ctx, filter, []int64{8})
	if err != nil || len(keys) != 0 {
		t.Fatal("retired key name was not purged", err)
	}
}

func TestUsageAuditFilterDialectSQL(t *testing.T) {
	store := newTestSiteOpsStore(t)
	conn, err := store.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dialect gorm.Dialector
		want    string
	}{
		{mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), "LOCATE( ?, ua_raw)"},
		{postgres.New(postgres.Config{Conn: conn}), "POSITION( $6 IN ua_raw)"},
	} {
		t.Run(tc.dialect.Name(), func(t *testing.T) {
			db, err := gorm.Open(tc.dialect, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
			if err != nil {
				t.Fatal(err)
			}
			ua := "quoted UA/%"
			f := UsageAuditLogFilter{InstanceID: 1, CacheID: "scope", Revision: 2, FromNS: 3, ToNS: 4, UA: &ua}
			stmt := NewSiteOpsStore(db).usageAuditLogs(context.Background(), f).Find(&[]SiteOpsUsageAuditLog{}).Statement
			if !strings.Contains(stmt.SQL.String(), tc.want) || len(stmt.Vars) != 6 {
				t.Fatal(stmt.SQL.String(), stmt.Vars)
			}
			if raw, ok := stmt.Vars[5].([]byte); !ok || string(raw) != ua {
				t.Fatal("binary operand was not bound")
			}
			now := time.Now().UTC()
			cutoff := now.Add(-24 * time.Hour)
			state := SiteOpsUsageAuditSync{InstanceID: 1, CacheID: "scope"}
			stmt = dueUsageAuditAPIKeyUser(db, state, now, cutoff).Take(&SiteOpsUsageAuditUser{}).Statement
			sqlText := stmt.SQL.String()
			if !strings.Contains(sqlText, "JOIN site_ops_usage_audit_logs AS l") ||
				!strings.Contains(sqlText, "LEFT JOIN site_ops_usage_audit_api_keys AS k") ||
				len(stmt.Vars) != 5 || stmt.Vars[3] != cutoff.UnixNano() {
				t.Fatal(sqlText, stmt.Vars)
			}
		})
	}
}

func TestAuditKeyCursorAndCoveringIndex(t *testing.T) {
	store := newTestSiteOpsStore(t)
	db := store.db
	state := SiteOpsUsageAuditSync{InstanceID: 1, CacheID: "test"}
	now := time.Now().UTC()
	later := now.Add(time.Hour)
	cutoff := now.Add(-time.Minute)
	users := []SiteOpsUsageAuditUser{
		{InstanceID: 1, CacheID: "test", UserID: 1},
		{InstanceID: 1, CacheID: "test", UserID: 2, APIKeyLookupPage: 2},
		{InstanceID: 1, CacheID: "test", UserID: 3, APIKeyLookupPage: 3, APIKeyLookupAfter: &later},
	}
	if err := db.Create(&users).Error; err != nil {
		t.Fatal(err)
	}
	row := SiteOpsUsageAuditLog{InstanceID: 1, CacheID: "test", UserID: 1, APIKeyID: 4, CreatedAtNS: now.UnixNano(), IPRaw: []byte("ip"), UARaw: []byte("ua"), UAHash: make([]byte, 32)}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	check := func(from time.Time, want int64) {
		t.Helper()
		user, err := store.DueUsageAuditAPIKeyUser(context.Background(), state, now, from)
		if err != nil || user.UserID != want {
			t.Fatalf("user=%d want %d err=%v", user.UserID, want, err)
		}
	}
	check(cutoff, 2)
	if err := db.Delete(&users[1]).Error; err != nil {
		t.Fatal(err)
	}
	check(cutoff, 1)
	check(later, 0)
	if err := db.Create(&SiteOpsUsageAuditAPIKey{InstanceID: 1, CacheID: "test", APIKeyID: 4, Name: []byte("key")}).Error; err != nil {
		t.Fatal(err)
	}
	check(time.Time{}, 0)
	dry := db.Session(&gorm.Session{DryRun: true})
	for want, q := range map[string]*gorm.DB{
		"idx_audit_key_cursor":                  dueAuditKeyCursor(dry, state, now),
		"COVERING INDEX idx_audit_uid_time_key": dueUsageAuditAPIKeyUser(dry, state, now, cutoff),
	} {
		stmt := q.Take(&SiteOpsUsageAuditUser{}).Statement
		var plan []struct{ Detail string }
		if err := db.Raw("EXPLAIN QUERY PLAN "+stmt.SQL.String(), stmt.Vars...).Scan(&plan).Error; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(fmt.Sprint(plan), want) {
			t.Fatalf("want %s, plan %v", want, plan)
		}
	}
}
