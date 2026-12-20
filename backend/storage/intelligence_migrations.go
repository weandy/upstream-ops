package storage

import "gorm.io/gorm"

func migrateIntelligenceExtensions(db *gorm.DB) error {
	return db.AutoMigrate(&ProbeCostEntry{})
}
