package storage

import (
	"testing"
	"time"
)

func TestProbeTargetCostTotals(t *testing.T) {
	reader := openTestDB(t)
	repo := NewProbeCosts(nil)
	repo.SetReadDB(reader)
	now := time.Date(2026, 12, 20, 14, 30, 0, 0, time.FixedZone("东八区", 8*3600))
	rows, err := repo.TargetTotals(now)
	if err != nil || len(rows) != 0 {
		t.Fatalf("空账本汇总错误：%+v %v", rows, err)
	}
	start := now.UTC().Add(-24 * time.Hour)
	entries := []ProbeCostEntry{
		{RequestUUID: "old", TargetID: 1, ObservedAt: start.Add(-time.Second), State: CostSettled, ReferenceMicroUSD: 10, ChargedMicroUSD: 5, CashCNYMicro: 35},
		{RequestUUID: "boundary", TargetID: 1, ObservedAt: start, State: CostSettled, ReferenceMicroUSD: 6, ChargedMicroUSD: 3, CashCNYMicro: 21},
		{RequestUUID: "unknown", TargetID: 1, ObservedAt: start.Add(time.Minute), State: CostSettled, PriceSource: "unknown"},
		{RequestUUID: "released", TargetID: 1, ObservedAt: start, State: CostReleased, PriceSource: "unknown", ChargedMicroUSD: 99, ReservedMicroUSD: 99},
		{RequestUUID: "other", TargetID: 2, ObservedAt: now.UTC().Add(-time.Hour), State: CostSettled, ReferenceMicroUSD: 8, ChargedMicroUSD: 4, CashCNYMicro: 28},
		{RequestUUID: "future", TargetID: 3, ObservedAt: now.UTC(), State: CostSettled, ChargedMicroUSD: 99},
	}
	if err := reader.Create(&entries).Error; err != nil {
		t.Fatal(err)
	}
	rows, err = repo.TargetTotals(now)
	if err != nil || len(rows) != 2 {
		t.Fatalf("目标汇总错误：%+v %v", rows, err)
	}
	first := ProbeTargetCostTotals{
		TargetID: 1,
		Last24h:  ProbeCostTotal{Calls: 2, Unpriced: 1, Reference: 6, Charged: 3, Cash: 21},
		Total:    ProbeCostTotal{Calls: 3, Unpriced: 1, Reference: 16, Charged: 8, Cash: 56},
	}
	other := ProbeCostTotal{Calls: 1, Reference: 8, Charged: 4, Cash: 28}
	if rows[0] != first || rows[1] != (ProbeTargetCostTotals{TargetID: 2, Last24h: other, Total: other}) {
		t.Fatalf("滚动窗口或累计金额错误：%+v", rows)
	}
}
