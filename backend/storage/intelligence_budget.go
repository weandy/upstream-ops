package storage

import (
	"errors"
	"time"
	_ "time/tzdata"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BudgetOff     = "off"
	BudgetObserve = "observe"
	BudgetEnforce = "enforce"
	ScopeDaily    = "global_daily"
	ScopeRun      = "run"
)

var ErrBudgetExceeded = errors.New("探测费用超出预算")

type ProbeBudgetSettings struct {
	ID                 uint   `gorm:"primaryKey;autoIncrement:false"`
	DailyLimitMicroUSD int64  `gorm:"column:daily_limit_microusd"`
	RunLimitMicroUSD   int64  `gorm:"column:run_limit_microusd"`
	Timezone           string `gorm:"size:64;default:Asia/Shanghai"`
	Mode               string `gorm:"size:16;default:off"`
	UpdatedAt          time.Time
}

type ProbeBudgetWindow struct {
	ID               uint64
	ScopeKey         string `gorm:"size:32;uniqueIndex:idx_probe_budget_window"`
	WindowKey        string `gorm:"size:64;uniqueIndex:idx_probe_budget_window"`
	LimitMicroUSD    int64  `gorm:"column:limit_microusd"`
	ReservedMicroUSD int64  `gorm:"column:reserved_microusd"`
	SpentMicroUSD    int64  `gorm:"column:spent_microusd"`
	Version          int64
	UpdatedAt        time.Time
}

func (r *ProbeCosts) BudgetSettings() (ProbeBudgetSettings, error) {
	var settings ProbeBudgetSettings
	err := r.readDB.First(&settings, 1).Error
	return settings, err
}

func lockedSettings(tx *gorm.DB) (ProbeBudgetSettings, error) {
	var settings ProbeBudgetSettings
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&settings, 1).Error
	return settings, err
}

func (r *ProbeCosts) SaveBudgetSettings(settings ProbeBudgetSettings) error {
	if settings.Mode != BudgetOff && settings.Mode != BudgetObserve && settings.Mode != BudgetEnforce {
		return errors.New("预算模式无效")
	}
	if settings.DailyLimitMicroUSD < 0 || settings.RunLimitMicroUSD < 0 {
		return errors.New("预算限额不能为负数")
	}
	loc, err := time.LoadLocation(settings.Timezone)
	if err != nil || settings.Timezone == "" || settings.Timezone == "Local" {
		return errors.New("请填写有效时区，例如 Asia/Shanghai")
	}
	settings.ID = 1
	return r.db.Transaction(func(tx *gorm.DB) error {
		previous, err := lockedSettings(tx)
		if err != nil {
			return err
		}
		if err := tx.Save(&settings).Error; err != nil {
			return err
		}
		now := time.Now().In(loc)
		day := now.Format(time.DateOnly)
		if settings.Timezone == previous.Timezone {
			return budgetWindow(tx, ScopeDaily, day).Update("limit_microusd", settings.DailyLimitMicroUSD).Error
		}
		// 时区切换时按新日界重建今日窗口，未完成请求随窗口一起调整。
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).UTC()
		if err := tx.Where("scope_key = ? AND window_key >= ?", ScopeDaily, day).Delete(&ProbeBudgetWindow{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&ProbeCostEntry{}).Where("state = ? AND (observed_at >= ? OR budget_day >= ?)", CostReserved, start, day).
			Update("budget_day", gorm.Expr("CASE WHEN observed_at >= ? THEN ? ELSE '' END", start, day)).Error; err != nil {
			return err
		}
		window, err := initialDailyWindow(tx, start.In(loc), settings.DailyLimitMicroUSD)
		if err != nil {
			return err
		}
		return tx.Create(&window).Error
	})
}

func budgetWindow(db *gorm.DB, scope, key string) *gorm.DB {
	return db.Model(&ProbeBudgetWindow{}).Where("scope_key = ? AND window_key = ?", scope, key)
}

func initialDailyWindow(db *gorm.DB, start time.Time, limit int64) (ProbeBudgetWindow, error) {
	day := start.Format(time.DateOnly)
	end := start.AddDate(0, 0, 1).UTC()
	var totals struct{ Spent, Reserved int64 }
	err := db.Model(&ProbeCostEntry{}).Where("observed_at >= ? AND observed_at < ?", start.UTC(), end).Select(`COALESCE(SUM(charged_microusd),0) AS spent,
 COALESCE(SUM(CASE WHEN state = 'reserved' THEN reserved_microusd ELSE 0 END),0) AS reserved`).Scan(&totals).Error
	return ProbeBudgetWindow{ScopeKey: ScopeDaily, WindowKey: day, LimitMicroUSD: limit, SpentMicroUSD: totals.Spent, ReservedMicroUSD: totals.Reserved}, err
}

func dailyWindow(db *gorm.DB, settings ProbeBudgetSettings, at time.Time) (ProbeBudgetWindow, error) {
	loc, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		return ProbeBudgetWindow{}, err
	}
	local := at.In(loc)
	day := local.Format(time.DateOnly)
	var window ProbeBudgetWindow
	result := budgetWindow(db, ScopeDaily, day).Limit(1).Find(&window)
	if result.Error != nil {
		return window, result.Error
	}
	if result.RowsAffected == 0 {
		start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		return initialDailyWindow(db, start, settings.DailyLimitMicroUSD)
	}
	window.LimitMicroUSD = settings.DailyLimitMicroUSD
	return window, nil
}

func (r *ProbeCosts) DailyWindow(settings ProbeBudgetSettings, at time.Time) (ProbeBudgetWindow, error) {
	return dailyWindow(r.readDB, settings, at)
}

// 先锁配置再按日、运行的固定顺序预留。冲突更新只同步限额，保留其他请求的金额。
func (r *ProbeCosts) Reserve(entry *ProbeCostEntry) (*ProbeBudgetWindow, error) {
	var exceeded *ProbeBudgetWindow
	err := r.db.Transaction(func(tx *gorm.DB) error {
		settings, err := lockedSettings(tx)
		if err != nil {
			return err
		}
		if entry.ObservedAt.IsZero() {
			entry.ObservedAt = time.Now()
		}
		entry.ObservedAt = entry.ObservedAt.UTC()
		daily, err := dailyWindow(tx, settings, entry.ObservedAt)
		if err != nil {
			return err
		}
		entry.State = CostReserved
		entry.BudgetDay = daily.WindowKey
		entry.ReservedMicroUSD = 0
		if settings.Mode != BudgetOff {
			entry.ReservedMicroUSD = entry.EstimatedMicroUSD
		}
		if entry.ReservedMicroUSD < 0 || entry.RequestUUID == "" {
			return errors.New("预留参数无效")
		}
		windows := []ProbeBudgetWindow{daily}
		entry.RunBudget = settings.Mode != BudgetOff && settings.RunLimitMicroUSD > 0
		if entry.RunBudget {
			if entry.ExecutionUUID == "" {
				return errors.New("缺少执行编号")
			}
			windows = append(windows, ProbeBudgetWindow{ScopeKey: ScopeRun, WindowKey: entry.ExecutionUUID, LimitMicroUSD: settings.RunLimitMicroUSD})
		}
		for _, w := range windows {
			if w.ID == 0 {
				upsert := clause.OnConflict{
					Columns:   []clause.Column{{Name: "scope_key"}, {Name: "window_key"}},
					DoUpdates: clause.AssignmentColumns([]string{"limit_microusd"}),
				}
				if err := tx.Clauses(upsert).Create(&w).Error; err != nil {
					return err
				}
			}
			amount := entry.ReservedMicroUSD
			update := map[string]any{"reserved_microusd": gorm.Expr("reserved_microusd + ?", amount), "version": gorm.Expr("version + 1")}
			q := budgetWindow(tx, w.ScopeKey, w.WindowKey)
			if settings.Mode != BudgetOff {
				q = q.Where("limit_microusd = 0 OR spent_microusd + reserved_microusd + ? <= limit_microusd", amount)
			}
			result := q.Updates(update)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				var current ProbeBudgetWindow
				if err := budgetWindow(tx, w.ScopeKey, w.WindowKey).First(&current).Error; err != nil {
					return err
				}
				exceeded = &current
				if settings.Mode == BudgetEnforce {
					return ErrBudgetExceeded
				}
				if err := budgetWindow(tx, w.ScopeKey, w.WindowKey).Updates(update).Error; err != nil {
					return err
				}
			}
		}
		return tx.Create(entry).Error
	})
	return exceeded, err
}

func (r *ProbeCosts) Settle(entry *ProbeCostEntry) error {
	switch entry.State {
	case CostSettled:
		if entry.ChargedMicroUSD < 0 {
			return errors.New("结算费用不能为负数")
		}
	case CostReleased, CostUncertain:
		entry.ChargedMicroUSD, entry.ReferenceMicroUSD, entry.CashCNYMicro = 0, 0, 0
	default:
		return errors.New("无效的账目终态")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		// 与预留及更新时区采用相同加锁顺序，按数据库中的原始预留金额释放。
		if _, err := lockedSettings(tx); err != nil {
			return err
		}
		var original ProbeCostEntry
		q := tx.Model(&ProbeCostEntry{}).Where("request_uuid = ? AND state = ?", entry.RequestUUID, CostReserved)
		result := q.Session(&gorm.Session{}).Limit(1).Find(&original)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		result = q.Select("State", "UsageSource", "ReferenceMicroUSD", "ChargedMicroUSD", "CashCNYMicro",
			"InputTokens", "OutputTokens", "CacheReadTokens", "CacheCreationTokens", "CacheCreation5mTokens",
			"CacheCreation1hTokens", "ReasoningTokens", "UpdatedAt").Updates(entry)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		release := func(scope, key string) error {
			reserved := original.ReservedMicroUSD
			result := budgetWindow(tx, scope, key).Updates(map[string]any{
				"reserved_microusd": gorm.Expr("CASE WHEN reserved_microusd >= ? THEN reserved_microusd - ? ELSE 0 END", reserved, reserved),
				"spent_microusd":    gorm.Expr("spent_microusd + ?", entry.ChargedMicroUSD),
				"version":           gorm.Expr("version + 1"),
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("预算窗口缺失")
			}
			return nil
		}
		if original.BudgetDay != "" {
			if err := release(ScopeDaily, original.BudgetDay); err != nil {
				return err
			}
		}
		if original.RunBudget {
			return release(ScopeRun, original.ExecutionUUID)
		}
		return nil
	})
}

func (r *ProbeCosts) RecoverStaleReservations(before time.Time) error {
	for {
		var entries []ProbeCostEntry
		if err := r.db.Where("state = ? AND observed_at < ?", CostReserved, before.UTC()).Order("id").Limit(100).Find(&entries).Error; err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		for i := range entries {
			entries[i].State = CostUncertain
			if err := r.Settle(&entries[i]); err != nil {
				return err
			}
		}
	}
}
