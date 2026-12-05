package storage

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestUsageAuditAnomalyConfigInstanceLifecycle(t *testing.T) {
	store := newTestSiteOpsStore(t)
	ctx := context.Background()
	inst := createTestSiteOpsInstance(t, store, "anomaly", true, 0)
	other := createTestSiteOpsInstance(t, store, "other-anomaly", true, 0)
	read := func(id uint) UsageAuditAnomalyScope {
		t.Helper()
		out, err := store.UsageAuditAnomalyScope(ctx, id, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	start := read(inst.ID)
	if start.InstanceID != inst.ID || start.CacheID == "" || start.Generation != inst.Generation || start.CredGen != inst.CredGen ||
		start.Revision != 0 || start.UpdatedAt != nil {
		t.Fatalf("invalid unconfigured scope %+v", start)
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	in := SiteOpsUsageAuditAnomalyConfig{InstanceID: inst.ID, Preset: "standard", ThresholdsJSON: "{}", UpdatedAt: &at}
	if _, err := store.PutUsageAuditAnomalyConfig(ctx, inst.Generation+1, in); !errors.Is(err, ErrSiteOpsGenerationMismatch) {
		t.Fatal(err)
	}
	if read(inst.ID).Revision != 0 {
		t.Fatal("stale generation wrote a record")
	}
	written, err := store.PutUsageAuditAnomalyConfig(ctx, inst.Generation, in)
	if err != nil || written.Revision != 1 || written.Generation != inst.Generation || written.CredGen != inst.CredGen {
		t.Fatal(written, err)
	}
	in.Preset = "custom"
	in.ThresholdsJSON = `{"min_user_requests":4}`
	if _, err = store.PutUsageAuditAnomalyConfig(ctx, inst.Generation, in); err != nil {
		t.Fatal(err)
	}
	got := read(inst.ID)
	if got.Preset != in.Preset || got.ThresholdsJSON != in.ThresholdsJSON || got.Revision != 2 || !got.UpdatedAt.Equal(at) ||
		start.CacheID != got.CacheID || start.Generation != got.Generation || read(other.ID).Revision != 0 {
		t.Fatalf("invalid persisted scope %+v", got)
	}
	retryAt := at.Add(time.Second)
	in.UpdatedAt = &retryAt
	retried, err := store.PutUsageAuditAnomalyConfig(ctx, inst.Generation, in)
	if err != nil || retried.Revision != got.Revision || !retried.UpdatedAt.Equal(at) {
		t.Fatalf("identical update changed policy %+v %v", retried, err)
	}
	if err := store.DeleteInstance(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	var left int64
	if err = store.db.Model(&SiteOpsUsageAuditAnomalyConfig{}).Where("instance_id = ?", inst.ID).Count(&left).Error; err != nil || left != 0 {
		t.Fatal(left, err)
	}
	if _, err = store.UsageAuditAnomalyScope(ctx, inst.ID, "", ""); !errors.Is(err, ErrSiteOpsNotFound) {
		t.Fatal(err)
	}
}

func TestUsageAuditAnomalyPeerQueryDialects(t *testing.T) {
	store := newTestSiteOpsStore(t)
	sql, err := store.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	ips := []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")}
	for _, dialect := range []gorm.Dialector{
		mysql.New(mysql.Config{Conn: sql, SkipInitializeWithVersion: true}),
		postgres.New(postgres.Config{Conn: sql}),
	} {
		t.Run(dialect.Name(), func(t *testing.T) {
			db, err := gorm.Open(dialect, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
			if err != nil {
				t.Fatal(err)
			}
			filter := UsageAuditLogFilter{InstanceID: 1, CacheID: "audit-scope", FromNS: 3, ToNS: 5, Revision: 2}
			scope := NewSiteOpsStore(db).usageAuditLogScope(context.Background(), filter)
			stmt := usageAuditAnomalyPeersQuery(scope, ips).Find(&[]UsageAuditPeerActivity{}).Statement
			for _, clause := range []string{"GROUP BY ", "COUNT(*) AS requests", "MIN(created_at_ns)", "MAX(created_at_ns)", "user_id > 0",
				"AND ((ip_family = 4 AND ip_key IN (", " OR (ip_family = 6 AND ip_key IN ("} {
				if !strings.Contains(stmt.SQL.String(), clause) {
					t.Fatal(stmt.SQL.String())
				}
			}
			if len(stmt.Vars) != 8 || stmt.Vars[5] != "c0000201" || stmt.Vars[6] != "20010db8000000000000000000000001" {
				t.Fatal(stmt.Vars)
			}
		})
	}
}
