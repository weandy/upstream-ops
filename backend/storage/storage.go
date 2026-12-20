// Package storage 提供 GORM 仓储与领域模型持久化。
package storage

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sqliteDriver "github.com/glebarez/sqlite"
	mysqlDriver "gorm.io/driver/mysql"
	postgresDriver "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type DBDriver string

const (
	DBDriverSQLite   DBDriver = "sqlite"
	DBDriverMySQL    DBDriver = "mysql"
	DBDriverPostgres DBDriver = "postgres"
)

type DBConfig struct {
	Driver       DBDriver
	Path         string
	DSN          string
	Host         string
	Port         int
	User         string
	Password     string
	Name         string
	SSLMode      string
	TimeZone     string
	MaxOpenConns int
	MaxIdleConns int
}

func (c DBConfig) SQLitePath() string {
	if strings.TrimSpace(c.Path) != "" {
		return c.Path
	}
	return "./data/upstream-ops.db"
}

func (c DBConfig) MySQLDSN() string {
	if raw := strings.TrimSpace(c.DSN); raw != "" {
		return raw
	}
	host := strings.TrimSpace(c.Host)
	if host == "" {
		host = "localhost"
	}
	port := c.Port
	if port <= 0 {
		port = 3306
	}
	return fmt.Sprintf(
		"%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=True&loc=Local",
		c.User, c.Password, host, port, c.Name,
	)
}

// PostgresDSN 构造标准 RFC 3986 postgres:// 连接串，自动安全转义特殊字符凭据。
func (c DBConfig) PostgresDSN() string {
	if raw := strings.TrimSpace(c.DSN); raw != "" {
		return raw
	}
	host := strings.TrimSpace(c.Host)
	if host == "" {
		host = "localhost"
	}
	port := c.Port
	if port <= 0 {
		port = 5432
	}
	sslMode := strings.TrimSpace(c.SSLMode)
	if sslMode == "" {
		sslMode = "disable"
	}
	tz := strings.TrimSpace(c.TimeZone)
	if tz == "" {
		tz = "Asia/Shanghai"
	}

	u := &url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		Path:   "/" + strings.TrimLeft(strings.TrimSpace(c.Name), "/"),
	}
	if strings.TrimSpace(c.User) != "" || c.Password != "" {
		if c.Password != "" {
			u.User = url.UserPassword(c.User, c.Password)
		} else {
			u.User = url.User(c.User)
		}
	}
	q := u.Query()
	q.Set("sslmode", sslMode)
	q.Set("TimeZone", tz)
	u.RawQuery = q.Encode()
	return u.String()
}

// newGormLogger 关掉 GORM 默认 logger 对 ErrRecordNotFound 的告警噪音。
//
// 业务代码（如 Rates.Upsert）显式处理了"找不到就插入"，这种情况下 GORM 默认仍会
// 把 record not found 当 Warn 打出来，造成日志看起来满是错误其实没问题。
// IgnoreRecordNotFoundError = true 可以静默这类预期内的"未找到"。
func newGormLogger() logger.Interface {
	return logger.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags),
		logger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
			Colorful:                  true,
		},
	)
}

func Open(cfg DBConfig) (*gorm.DB, error) {
	return openDB(cfg, false)
}

// OpenReadDB 由调用方关闭独立读池。内存库和服务端数据库共用原池。
func OpenReadDB(cfg DBConfig, writer *gorm.DB) (*gorm.DB, error) {
	path, query, _ := strings.Cut(cfg.SQLitePath(), "?")
	params, _ := url.ParseQuery(query)
	if normalizeDriver(cfg.Driver) != DBDriverSQLite || path == ":memory:" || path == "file::memory:" || params.Get("mode") == "memory" {
		return writer, nil
	}
	return openDB(cfg, true)
}

func openDB(cfg DBConfig, readOnly bool) (*gorm.DB, error) {
	driver := normalizeDriver(cfg.Driver)

	var dialector gorm.Dialector
	switch driver {
	case DBDriverSQLite:
		path, query, _ := strings.Cut(cfg.SQLitePath(), "?")
		if err := os.MkdirAll(filepath.Dir(strings.TrimPrefix(path, "file:")), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite dir: %w", err)
		}
		params, err := url.ParseQuery(query)
		if err != nil {
			return nil, fmt.Errorf("parse sqlite options: %w", err)
		}
		for _, pragma := range []string{"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)"} {
			params.Add("_pragma", pragma)
		}
		if readOnly {
			params.Add("_pragma", "query_only(ON)")
		}
		dialector = sqliteDriver.Open(path + "?" + params.Encode())
	case DBDriverMySQL:
		dialector = mysqlDriver.Open(cfg.MySQLDSN())
	case DBDriverPostgres:
		dialector = postgresDriver.Open(cfg.PostgresDSN())
	default:
		return nil, fmt.Errorf("unsupported database driver: %s", cfg.Driver)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger: newGormLogger(),
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get sql.DB: %w", err)
	}

	switch driver {
	case DBDriverSQLite:
		size := 1
		if readOnly {
			size = 3
		}
		sqlDB.SetMaxOpenConns(size)
		sqlDB.SetMaxIdleConns(size)
	default:
		if cfg.MaxOpenConns > 0 {
			sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
		}
		if cfg.MaxIdleConns > 0 {
			sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
		}
	}

	return db, nil
}

func normalizeDriver(raw DBDriver) DBDriver {
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case "", "sqlite", "sqlite3":
		return DBDriverSQLite
	case "mysql":
		return DBDriverMySQL
	case "postgres", "postgresql", "pg":
		return DBDriverPostgres
	default:
		return DBDriver(strings.ToLower(strings.TrimSpace(string(raw))))
	}
}

// AutoMigrate 启动时自动同步表结构。
func AutoMigrate(db *gorm.DB) error {
	if err := dropDeletedAtColumns(db); err != nil {
		return err
	}
	if err := dropObsoleteRateSiteColumns(db); err != nil {
		return err
	}
	// 仅 AutoMigrate 当前模型（网关未发布，不做「密钥→组」等历史数据迁移）
	if err := db.AutoMigrate(
		&Channel{},
		&AuthSession{},
		&CaptchaConfig{},
		&RateSnapshot{},
		&RateChangeLog{},
		&UpstreamAnnouncement{},
		&BalanceSnapshot{},
		&CostSnapshot{},
		&NotificationChannel{},
		&NotificationLog{},
		&NotificationCooldown{},
		&MonitorLog{},
		&GatewayGroup{},
		&GatewayKey{},
		&GatewayRoute{},
		&GatewayProvider{},
		&GatewayUsageLog{},
		&ModelPriceOverride{},
		&ProbeTarget{},
		&ProbeDetectorConfig{},
		&ProbeLivenessSample{},
		&ProbeIntelligenceRun{},
		&EmbedSite{},
		&SiteOpsInstance{},
		&SiteOpsSnapshot{},
		&SiteOpsGroupSnapshot{},
		&SiteOpsEvent{},
		&SiteOpsAlertDelivery{},
		&SiteOpsAccountWindowSample{},
		&SiteOpsAccountCost{},
		&SiteOpsReferencePrice{},
		&SiteOpsAnalyticsSnapshot{},
		&SiteOpsUserConcurrencyPeak{},
	); err != nil {
		return err
	}
	if err := migrateIntelligenceExtensions(db); err != nil {
		return err
	}
	if err := NewSiteOpsStore(db).db.AutoMigrate(&SiteOpsMailScope{}, &SiteOpsMailSMTP{}, &SiteOpsMailTemplate{},
		&SiteOpsMailSuppression{}, &SiteOpsMailBatch{}, &SiteOpsMailItem{}); err != nil {
		return fmt.Errorf("mail schema migration failed")
	}
	if err := NewSiteOpsStore(db).db.AutoMigrate(&SiteOpsUsageAuditSync{}, &SiteOpsUsageAuditDay{}, &SiteOpsUsageAuditLog{},
		&SiteOpsUsageAuditUser{}, &SiteOpsUsageAuditAPIKey{}, &SiteOpsUsageAuditAnomalyConfig{}); err != nil {
		return fmt.Errorf("usage audit schema migration failed: %w", err)
	}
	if err := relaxProbeTargetNameUniqueIndex(db); err != nil {
		return fmt.Errorf("relax probe_targets.name unique index: %w", err)
	}
	if err := softenLegacyLMFPDConfigs(db); err != nil {
		return fmt.Errorf("soften legacy lmfpd configs: %w", err)
	}
	return backfillChannelTodayCostAt(db)
}

// relaxProbeTargetNameUniqueIndex 移除旧版 probe_targets.name 唯一索引并改为普通索引，
// 允许同一目标站创建多个同名或同前缀监测目标（仍由 slug 保持唯一 URL 标识）。
func relaxProbeTargetNameUniqueIndex(db *gorm.DB) error {
	if !db.Migrator().HasTable(&ProbeTarget{}) {
		return nil
	}
	indexes, err := db.Migrator().GetIndexes(&ProbeTarget{})
	if err != nil {
		return err
	}
	dropped := false
	for _, idx := range indexes {
		cols := idx.Columns()
		if len(cols) != 1 || !strings.EqualFold(cols[0], "name") {
			continue
		}
		unique, ok := idx.Unique()
		if !ok || !unique {
			continue
		}
		if err := db.Migrator().DropIndex(&ProbeTarget{}, idx.Name()); err != nil {
			return err
		}
		dropped = true
	}
	if dropped && !db.Migrator().HasIndex(&ProbeTarget{}, "Name") {
		if err := db.Migrator().CreateIndex(&ProbeTarget{}, "Name"); err != nil {
			return err
		}
	}
	return nil
}

// softenLegacyLMFPDConfigs 将旧版默认写入的 lmfpd 高并发配置（无 round_interval_ms 且 concurrency > 1）
// 一次性平滑降为串行（concurrency=1, round_interval_ms=1500）；
// 已包含 round_interval_ms 的新版配置视为用户显式选择，迁移时保持不动。
func softenLegacyLMFPDConfigs(db *gorm.DB) error {
	if !db.Migrator().HasTable(&ProbeDetectorConfig{}) {
		return nil
	}
	var rows []ProbeDetectorConfig
	if err := db.Where("detector_key = ? AND params_json <> ?", "lmfpd", "").Find(&rows).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, row := range rows {
		raw := strings.TrimSpace(row.ParamsJSON)
		if raw == "" {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		var params map[string]any
		if err := dec.Decode(&params); err != nil || params == nil {
			continue
		}
		if _, hasInterval := params["round_interval_ms"]; hasInterval {
			continue
		}
		concRaw, hasConc := params["concurrency"]
		if !hasConc {
			continue
		}
		concVal, ok := parseJSONInt(concRaw)
		if !ok || concVal <= 1 {
			continue
		}
		params["concurrency"] = 1
		params["round_interval_ms"] = 1500
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		if err := db.Model(&ProbeDetectorConfig{}).Where("id = ?", row.ID).Updates(map[string]any{
			"params_json": string(encoded),
			"updated_at":  now,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

func parseJSONInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

// backfillChannelTodayCostAt 给升级前写入的 today_cost 补上采集时间 today_cost_at。
//
// 旧版本只写 today_cost 不记时间。不能在读取时拿 last_balance_at 代替：余额单独刷新
// （兑换码充值、消费采集失败等）会把它更新到今天，已经过期的 today_cost 又会被当成今日数据。
// 所以在迁移时一次性回填：优先取该渠道最近一条消费快照的 sampled_at（与 today_cost
// 同一轮采集写入）；快照已被清理的，退回当时的 last_balance_at。两者都没有的保持 NULL，
// EffectiveTodayCost 原样返回。
//
// 只处理 today_cost_at IS NULL 的行，重复执行无副作用；子查询读的是另一张表，
// SQLite 与 MySQL 的 UPDATE 都支持。
func backfillChannelTodayCostAt(db *gorm.DB) error {
	const pending = "today_cost_at IS NULL AND today_cost IS NOT NULL"
	if err := db.Exec("UPDATE channels SET today_cost_at = (" +
		"SELECT MAX(cost_snapshots.sampled_at) FROM cost_snapshots WHERE cost_snapshots.channel_id = channels.id" +
		") WHERE " + pending +
		" AND EXISTS (SELECT 1 FROM cost_snapshots WHERE cost_snapshots.channel_id = channels.id)").Error; err != nil {
		return fmt.Errorf("backfill channels.today_cost_at from cost_snapshots: %w", err)
	}
	if err := db.Exec("UPDATE channels SET today_cost_at = last_balance_at WHERE " + pending +
		" AND last_balance_at IS NOT NULL").Error; err != nil {
		return fmt.Errorf("backfill channels.today_cost_at from last_balance_at: %w", err)
	}
	return nil
}

func dropObsoleteRateSiteColumns(db *gorm.DB) error {
	targets := []struct {
		table string
		model any
	}{
		{table: "rate_snapshots", model: &RateSnapshot{}},
		{table: "rate_change_logs", model: &RateChangeLog{}},
	}
	for _, target := range targets {
		if !db.Migrator().HasTable(target.model) {
			continue
		}
		hasColumn, err := tableHasColumn(db, target.table, "site_id")
		if err != nil {
			return fmt.Errorf("inspect obsolete %s.site_id: %w", target.table, err)
		}
		if !hasColumn {
			continue
		}
		if err := db.Migrator().DropColumn(target.model, "site_id"); err != nil {
			return fmt.Errorf("drop obsolete %s.site_id: %w", target.table, err)
		}
		hasColumn, err = tableHasColumn(db, target.table, "site_id")
		if err != nil {
			return fmt.Errorf("inspect obsolete %s.site_id after drop: %w", target.table, err)
		}
		if hasColumn && db.Dialector.Name() == "sqlite" {
			if err := db.Exec("ALTER TABLE " + target.table + " DROP COLUMN site_id").Error; err != nil {
				return fmt.Errorf("drop sqlite obsolete %s.site_id: %w", target.table, err)
			}
		}
	}
	return nil
}

func dropDeletedAtColumns(db *gorm.DB) error {
	targets := []struct {
		table string
		model any
	}{
		{table: "channels", model: &Channel{}},
		{table: "captcha_configs", model: &CaptchaConfig{}},
		{table: "notification_channels", model: &NotificationChannel{}},
	}

	for _, target := range targets {
		if !db.Migrator().HasTable(target.model) {
			continue
		}
		hasColumn, err := tableHasColumn(db, target.table, "deleted_at")
		if err != nil {
			return fmt.Errorf("inspect %s.deleted_at: %w", target.table, err)
		}
		if !hasColumn {
			continue
		}
		if err := db.Exec("DELETE FROM " + target.table + " WHERE deleted_at IS NOT NULL").Error; err != nil {
			return fmt.Errorf("delete soft-deleted rows from %s: %w", target.table, err)
		}
		if db.Migrator().HasIndex(target.model, "idx_"+target.table+"_deleted_at") {
			if err := db.Migrator().DropIndex(target.model, "idx_"+target.table+"_deleted_at"); err != nil {
				return fmt.Errorf("drop %s deleted_at index: %w", target.table, err)
			}
		}
		if err := db.Migrator().DropColumn(target.model, "deleted_at"); err != nil {
			return fmt.Errorf("drop %s.deleted_at: %w", target.table, err)
		}
		hasColumn, err = tableHasColumn(db, target.table, "deleted_at")
		if err != nil {
			return fmt.Errorf("inspect %s.deleted_at after drop: %w", target.table, err)
		}
		if hasColumn && db.Dialector.Name() == "sqlite" {
			if err := db.Exec("ALTER TABLE " + target.table + " DROP COLUMN deleted_at").Error; err != nil {
				return fmt.Errorf("drop sqlite %s.deleted_at: %w", target.table, err)
			}
		}
	}
	return nil
}

func tableHasColumn(db *gorm.DB, table, column string) (bool, error) {
	columns, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		return false, err
	}
	for _, c := range columns {
		if strings.EqualFold(c.Name(), column) {
			return true, nil
		}
	}
	return false, nil
}
