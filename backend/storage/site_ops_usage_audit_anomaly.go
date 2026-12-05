package storage

import (
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SiteOpsUsageAuditAnomalyConfig struct {
	InstanceID     uint   `gorm:"primaryKey;autoIncrement:false"`
	Preset         string `gorm:"size:16;not null"`
	ThresholdsJSON string `gorm:"type:text;not null"`
	Revision       int64  `gorm:"not null"`
	UpdatedAt      *time.Time
}

func (SiteOpsUsageAuditAnomalyConfig) TableName() string {
	return "site_ops_usage_audit_anomaly_configs"
}

type UsageAuditAnomalyScope struct {
	SiteOpsUsageAuditAnomalyConfig
	Generation   int64
	CredGen      int64
	ProxyEnabled bool
	ProxyBinding string
	CacheID      string
	DataRevision int64
	Days         []SiteOpsUsageAuditDay `gorm:"-"`
}

func (s *SiteOpsStore) UsageAuditAnomalyScope(ctx context.Context, id uint, first, last string) (out UsageAuditAnomalyScope, err error) {
	read := func(db *gorm.DB) error {
		err := db.Table("site_ops_instances AS i").
			Select("i.id AS instance_id, i.generation, i.cred_gen, i.proxy_enabled, a.proxy_binding, a.cache_id, a.data_revision, "+
				"c.preset, c.thresholds_json, c.revision, c.updated_at").
			Joins("LEFT JOIN site_ops_usage_audit_sync AS a ON a.instance_id = i.id").
			Joins("LEFT JOIN site_ops_usage_audit_anomaly_configs AS c ON c.instance_id = i.id").
			Where("i.id = ?", id).Take(&out).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrSiteOpsNotFound
		}
		if err != nil || first == "" || out.CacheID == "" {
			return err
		}
		return auditDays(db, SiteOpsUsageAuditSync{InstanceID: id, CacheID: out.CacheID}, first, last).
			Order("source_date ASC").Find(&out.Days).Error
	}
	db := s.db.WithContext(ctx)
	if first == "" {
		err = read(db)
	} else {
		err = db.Transaction(read, auditReadOptions(db))
	}
	return
}

func (s *SiteOpsStore) PutUsageAuditAnomalyConfig(ctx context.Context, generation int64, row SiteOpsUsageAuditAnomalyConfig) (out UsageAuditAnomalyScope, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inst, err := lockSiteOpsInstanceForWrite(tx, row.InstanceID)
		if err != nil {
			return err
		}
		if inst.Generation != generation {
			return ErrSiteOpsGenerationMismatch
		}
		var previous SiteOpsUsageAuditAnomalyConfig
		err = tx.Where("instance_id = ?", row.InstanceID).Take(&previous).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && previous.Preset == row.Preset && previous.ThresholdsJSON == row.ThresholdsJSON {
			out = UsageAuditAnomalyScope{SiteOpsUsageAuditAnomalyConfig: previous, Generation: inst.Generation, CredGen: inst.CredGen}
			return nil
		}
		row.Revision = previous.Revision + 1
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "instance_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"preset", "thresholds_json", "revision", "updated_at"}),
		}).Create(&row).Error; err != nil {
			return err
		}
		out = UsageAuditAnomalyScope{SiteOpsUsageAuditAnomalyConfig: row, Generation: inst.Generation, CredGen: inst.CredGen}
		return nil
	})
	return
}

type UsageAuditPeerActivity struct {
	IPKey       string
	UserID      int64
	Requests    int
	FirstSeenNS int64
	LastSeenNS  int64
}

func usageAuditAnomalyPeersQuery(db *gorm.DB, ips []netip.Addr) *gorm.DB {
	var v4, v6 []string
	for _, ip := range ips {
		key := hex.EncodeToString(ip.AsSlice())
		if ip.Is4() {
			v4 = append(v4, key)
		} else {
			v6 = append(v6, key)
		}
	}
	return db.Select("ip_key, user_id, COUNT(*) AS requests, MIN(created_at_ns) AS first_seen_ns, MAX(created_at_ns) AS last_seen_ns").
		Where("(ip_family = 4 AND ip_key IN ?) OR (ip_family = 6 AND ip_key IN ?)", v4, v6).
		Where("user_id > 0 AND ip_ambiguous = ?", false).
		Group("ip_key, user_id")
}

// Only canonical IPs observed for the selected user can enter this query.
func (s *SiteOpsStore) ReadUsageAuditAnomalyPeers(ctx context.Context, filter UsageAuditLogFilter, ips []netip.Addr, visit func(UsageAuditPeerActivity)) error {
	for start := 0; start < len(ips); start += 400 {
		q := usageAuditAnomalyPeersQuery(s.usageAuditLogScope(ctx, filter), ips[start:min(start+400, len(ips))])
		if err := readUsageAuditRows(q, visit); err != nil {
			return err
		}
	}
	return nil
}
