package storage

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestBudgetConcurrentLastReservation(t *testing.T) {
	repo := NewProbeCosts(openTestDB(t))
	settings, err := repo.BudgetSettings()
	if err != nil || settings.Mode != BudgetOff || settings.Timezone != "Asia/Shanghai" {
		t.Fatalf("默认配置错误 %+v %v", settings, err)
	}
	settings.Mode = BudgetEnforce
	settings.DailyLimitMicroUSD = 100
	if err := repo.SaveBudgetSettings(settings); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	var group sync.WaitGroup
	winners := make(chan ProbeCostEntry, 20)
	for i := 0; i < 20; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			entry := ProbeCostEntry{RequestUUID: fmt.Sprint(i), EstimatedMicroUSD: 100, ObservedAt: now}
			_, err := repo.Reserve(&entry)
			if err == nil {
				winners <- entry
			} else if !errors.Is(err, ErrBudgetExceeded) {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	if len(winners) != 1 {
		t.Fatalf("应仅允许一次预留，实际 %d", len(winners))
	}
	winner := <-winners
	winner.State = CostSettled
	winner.ChargedMicroUSD = 63
	for i := 0; i < 2; i++ {
		if err := repo.Settle(&winner); err != nil {
			t.Fatal(err)
		}
	}
	daily, err := repo.DailyWindow(settings, now)
	if err != nil || daily.ReservedMicroUSD != 0 || daily.SpentMicroUSD != 63 || daily.Version != 2 {
		t.Fatalf("重复结算错误 %+v %v", daily, err)
	}
	var count int64
	if err := repo.db.Model(&ProbeCostEntry{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("账目数量错误 %d %v", count, err)
	}
}

func TestBudgetWindowRollbackReleaseAndRecovery(t *testing.T) {
	repo := NewProbeCosts(openTestDB(t))
	settings := ProbeBudgetSettings{Mode: BudgetEnforce, Timezone: "UTC", DailyLimitMicroUSD: 200, RunLimitMicroUSD: 60}
	if err := repo.SaveBudgetSettings(settings); err != nil {
		t.Fatal(err)
	}
	entry := ProbeCostEntry{RequestUUID: "first", ExecutionUUID: "run", EstimatedMicroUSD: 50, ObservedAt: time.Now().UTC()}
	if _, err := repo.Reserve(&entry); err != nil {
		t.Fatal(err)
	}
	next := ProbeCostEntry{RequestUUID: "second", ExecutionUUID: "run", EstimatedMicroUSD: 30, ObservedAt: entry.ObservedAt}
	w, err := repo.Reserve(&next)
	if !errors.Is(err, ErrBudgetExceeded) || w.ScopeKey != ScopeRun {
		t.Fatalf("应超出单次预算 %+v %v", w, err)
	}
	daily, err := repo.DailyWindow(settings, entry.ObservedAt)
	if err != nil || daily.ReservedMicroUSD != 50 {
		t.Fatalf("日预算未回滚 %+v %v", daily, err)
	}
	entry.State = CostReleased
	if err := repo.Settle(&entry); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Reserve(&next); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecoverStaleReservations(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	next.State = CostSettled
	next.ChargedMicroUSD = 30
	if err := repo.Settle(&next); err != nil {
		t.Fatal(err)
	}
	var stored ProbeCostEntry
	if err := repo.db.First(&stored, next.ID).Error; err != nil || stored.State != CostUncertain {
		t.Fatalf("恢复状态错误 %+v %v", stored, err)
	}
	var windows []ProbeBudgetWindow
	if err := repo.db.Find(&windows).Error; err != nil || len(windows) != 2 {
		t.Fatalf("窗口数量错误 %v %v", windows, err)
	}
	for _, window := range windows {
		if window.ReservedMicroUSD != 0 || window.SpentMicroUSD != 0 {
			t.Fatalf("遗留额度 %+v", window)
		}
	}
}

func TestBudgetDayBoundaryAndTimezone(t *testing.T) {
	repo := NewProbeCosts(openTestDB(t))
	settings := ProbeBudgetSettings{Mode: BudgetEnforce, Timezone: "Asia/Shanghai", DailyLimitMicroUSD: 100}
	if err := repo.SaveBudgetSettings(settings); err != nil {
		t.Fatal(err)
	}
	before := time.Date(2024, 1, 1, 15, 59, 59, 0, time.UTC)
	after := before.Add(time.Second)
	first := ProbeCostEntry{RequestUUID: "day1", EstimatedMicroUSD: 100, ObservedAt: before}
	second := ProbeCostEntry{RequestUUID: "day2", EstimatedMicroUSD: 100, ObservedAt: after}
	for _, entry := range []*ProbeCostEntry{&first, &second} {
		if _, err := repo.Reserve(entry); err != nil {
			t.Fatal(err)
		}
	}
	first.State = CostSettled
	first.ChargedMicroUSD = 80
	if err := repo.Settle(&first); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecoverStaleReservations(after); err != nil {
		t.Fatal(err)
	}
	daily, err := repo.DailyWindow(settings, after)
	if err != nil || daily.WindowKey != "2024-01-02" || daily.ReservedMicroUSD != 100 || daily.SpentMicroUSD != 0 {
		t.Fatalf("跨日预留错误 %+v %v", daily, err)
	}
	previous, err := repo.DailyWindow(settings, before)
	if err != nil || previous.ReservedMicroUSD != 0 || previous.SpentMicroUSD != 80 {
		t.Fatalf("原日结算错误 %+v %v", previous, err)
	}
}
