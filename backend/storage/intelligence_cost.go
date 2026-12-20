package storage

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CostReserved  = "reserved"
	CostSettled   = "settled"
	CostReleased  = "released"
	CostUncertain = "uncertain"
)

// 每个上游请求一条，保留原始用量，重算时按协议拆桶。
type ProbeCostEntry struct {
	ID                    uint64
	RequestUUID           string `gorm:"size:36;uniqueIndex;not null"`
	ExecutionUUID         string `gorm:"size:36;index"`
	RunUUID               string `gorm:"size:64;index"`
	TargetID              uint   `gorm:"index;index:idx_probe_cost_history,priority:1"`
	DetectorKey           string `gorm:"size:64;index;index:idx_probe_cost_history,priority:2"`
	ModelName             string `gorm:"size:255;index:idx_probe_cost_history,priority:3"`
	Protocol              string `gorm:"size:32;index:idx_probe_cost_history,priority:4"`
	ReasoningEffort       string `gorm:"size:32;index:idx_probe_cost_history,priority:5"`
	AttemptIndex          int
	BudgetDay             string `gorm:"size:10"`
	RunBudget             bool
	Trigger               string    `gorm:"size:16"`
	ObservedAt            time.Time `gorm:"index;index:idx_probe_cost_history,priority:6"`
	InputTokens           int
	OutputTokens          int
	CacheReadTokens       int
	CacheCreationTokens   int
	CacheCreation5mTokens int
	CacheCreation1hTokens int
	ReasoningTokens       int
	PriceSource           string `gorm:"size:32"`
	InputPricePerToken    float64
	OutputPricePerToken   float64
	PriceMultiplier       float64
	RechargeRate          float64
	EstimatedMicroUSD     int64  `gorm:"column:estimated_microusd"`
	ReservedMicroUSD      int64  `gorm:"column:reserved_microusd"`
	ReferenceMicroUSD     int64  `gorm:"column:reference_microusd"`
	ChargedMicroUSD       int64  `gorm:"column:charged_microusd"`
	CashCNYMicro          int64  `gorm:"column:cash_cny_micro"`
	State                 string `gorm:"size:16;index"`
	UsageSource           string `gorm:"size:16"`
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type ProbeCosts struct {
	db, readDB *gorm.DB
}

func NewProbeCosts(db *gorm.DB) *ProbeCosts { return &ProbeCosts{db: db, readDB: db} }

func (r *ProbeCosts) SetReadDB(reader *gorm.DB) {
	if reader != nil {
		r.readDB = reader
	}
}

func (r *ProbeCosts) Record(entry *ProbeCostEntry) error {
	return r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(entry).Error
}

func (r *ProbeCosts) LatestUsage(key ProbeCostEntry) (*ProbeCostEntry, error) {
	var entry ProbeCostEntry
	result := r.readDB.Where("target_id = ? AND detector_key = ? AND model_name = ? AND protocol = ? AND reasoning_effort = ?", key.TargetID, key.DetectorKey, key.ModelName, key.Protocol, key.ReasoningEffort).
		Where("state = ? AND usage_source = ?", CostSettled, "reported").
		Where("input_tokens > 0 OR output_tokens > 0 OR cache_read_tokens > 0 OR cache_creation_tokens > 0").
		Order("observed_at DESC, id DESC").Limit(1).Find(&entry)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &entry, nil
}

type ProbeCostTotal struct {
	TargetID  uint
	Calls     int64
	Unpriced  int64
	Reference int64
	Charged   int64
	Cash      int64
}

func (r *ProbeCosts) Ranking(start, end time.Time) ([]ProbeCostTotal, error) {
	var rows []ProbeCostTotal
	err := r.readDB.Model(&ProbeCostEntry{}).Where("observed_at >= ? AND observed_at < ?", start, end).
		Select(`target_id, COUNT(*) AS calls, SUM(CASE WHEN price_source = 'unknown' THEN 1 ELSE 0 END) AS unpriced,
 SUM(reference_microusd) AS reference, SUM(charged_microusd) AS charged, SUM(cash_cny_micro) AS cash`).
		Group("target_id").Order("charged DESC, target_id").Scan(&rows).Error
	return rows, err
}

func (r *ProbeCosts) UnpricedModels(start, end time.Time) ([]string, error) {
	models := []string{}
	err := r.readDB.Model(&ProbeCostEntry{}).Where("observed_at >= ? AND observed_at < ? AND price_source = ?", start, end, "unknown").Distinct("model_name").Order("model_name").Pluck("model_name", &models).Error
	return models, err
}
