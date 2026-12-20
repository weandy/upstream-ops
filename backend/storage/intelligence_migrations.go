package storage

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func migrateIntelligenceExtensions(db *gorm.DB) error {
	if err := db.AutoMigrate(&ProbeConnection{}, &ProbeConnectionBatch{}, &ProbeCostEntry{}, &ProbeBudgetSettings{}, &ProbeBudgetWindow{}); err != nil {
		return err
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ProbeBudgetSettings{ID: 1, Mode: BudgetOff, Timezone: "Asia/Shanghai"}).Error
}
