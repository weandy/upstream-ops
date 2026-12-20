package intelligence

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

var ErrBudgetExceeded = storage.ErrBudgetExceeded
var errBudgetUnavailable = errors.New("暂时无法核对探测预算")

type BudgetExceededError struct {
	Scope        string  `json:"scope"`
	LimitUSD     float64 `json:"limit_usd"`
	SpentUSD     float64 `json:"spent_usd"`
	ReservedUSD  float64 `json:"reserved_usd"`
	EstimatedUSD float64 `json:"estimated_usd"`
}

func (e *BudgetExceededError) Unwrap() error { return ErrBudgetExceeded }
func (e *BudgetExceededError) Error() string {
	scope := "每日"
	if e.Scope == storage.ScopeRun {
		scope = "单次"
	}
	return fmt.Sprintf("超出%s探测预算，限额 $%.6f，已用 $%.6f，已预留 $%.6f，本次预计 $%.6f", scope, e.LimitUSD, e.SpentUSD, e.ReservedUSD, e.EstimatedUSD)
}

func budgetExceeded(w storage.ProbeBudgetWindow, amount int64) *BudgetExceededError {
	return &BudgetExceededError{
		Scope:        w.ScopeKey,
		LimitUSD:     float64(w.LimitMicroUSD) / micros,
		SpentUSD:     float64(w.SpentMicroUSD) / micros,
		ReservedUSD:  float64(w.ReservedMicroUSD) / micros,
		EstimatedUSD: float64(amount) / micros,
	}
}

type BudgetSettings struct {
	Mode          string  `json:"mode"`
	Timezone      string  `json:"timezone"`
	DailyLimitUSD float64 `json:"daily_limit_usd"`
	RunLimitUSD   float64 `json:"run_limit_usd"`
	SpentUSD      float64 `json:"spent_usd"`
	ReservedUSD   float64 `json:"reserved_usd"`
}

func (s *Service) BudgetSettings() (*BudgetSettings, error) {
	settings, err := s.Costs.BudgetSettings()
	if err != nil {
		return nil, err
	}
	daily, err := s.Costs.DailyWindow(settings, time.Now())
	if err != nil {
		return nil, err
	}
	return &BudgetSettings{
		Mode: settings.Mode, Timezone: settings.Timezone,
		DailyLimitUSD: float64(settings.DailyLimitMicroUSD) / micros,
		RunLimitUSD:   float64(settings.RunLimitMicroUSD) / micros,
		SpentUSD:      float64(daily.SpentMicroUSD) / micros,
		ReservedUSD:   float64(daily.ReservedMicroUSD) / micros,
	}, nil
}

func (s *Service) SaveBudgetSettings(input BudgetSettings) error {
	for _, limit := range []float64{input.DailyLimitUSD, input.RunLimitUSD} {
		if limit < 0 || limit*micros >= math.MaxInt64 || math.IsNaN(limit) || float64(microAmount(limit))/micros != limit {
			return errors.New("美元限额须为非负数，最多保留六位小数")
		}
	}
	return s.Costs.SaveBudgetSettings(storage.ProbeBudgetSettings{
		Mode: input.Mode, Timezone: strings.TrimSpace(input.Timezone),
		DailyLimitMicroUSD: microAmount(input.DailyLimitUSD),
		RunLimitMicroUSD:   microAmount(input.RunLimitUSD),
	})
}

func (s *Service) preflight(targetID uint, keys []string, opts RunOptions) error {
	if len(keys) == 0 {
		return nil
	}
	settings, err := s.Costs.BudgetSettings()
	if err != nil {
		return errBudgetUnavailable
	}
	if settings.Mode != storage.BudgetEnforce || (settings.DailyLimitMicroUSD == 0 && settings.RunLimitMicroUSD == 0) {
		return nil
	}
	var amount int64
	for _, key := range keys {
		estimate, err := s.Estimate(targetID, key, opts)
		if err != nil {
			return err
		}
		amount += estimate.chargedMicroUSD
	}
	if settings.RunLimitMicroUSD > 0 && amount > settings.RunLimitMicroUSD {
		return budgetExceeded(storage.ProbeBudgetWindow{ScopeKey: storage.ScopeRun, LimitMicroUSD: settings.RunLimitMicroUSD}, amount)
	}
	if settings.DailyLimitMicroUSD > 0 {
		daily, err := s.Costs.DailyWindow(settings, time.Now())
		if err != nil {
			return errBudgetUnavailable
		}
		if amount > daily.LimitMicroUSD-daily.SpentMicroUSD-daily.ReservedMicroUSD {
			return budgetExceeded(daily, amount)
		}
	}
	return nil
}

func budgetStopped(err error) bool {
	return errors.Is(err, ErrBudgetExceeded) || errors.Is(err, errBudgetUnavailable)
}

// 插件可能将调用错误转换成判定结果，运行层须独立保留预算错误。
func (m *runMeter) reserve(entry *storage.ProbeCostEntry) error {
	if err := m.stopError(); err != nil {
		return err
	}
	exceeded, err := m.service.Costs.Reserve(entry)
	if exceeded != nil {
		detail := budgetExceeded(*exceeded, entry.EstimatedMicroUSD)
		if errors.Is(err, ErrBudgetExceeded) {
			err = detail
		} else if m.service.Log != nil {
			m.service.Log.Warn("探测预算观测超限", "target_id", entry.TargetID, "detail", detail.Error())
		}
	}
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrBudgetExceeded) {
		if m.service.Log != nil {
			m.service.Log.Error("预留探测费用失败", "err", err)
		}
		settings, readErr := m.service.Costs.BudgetSettings()
		if readErr == nil && settings.Mode != storage.BudgetEnforce {
			entry.State = ""
			return nil
		}
		err = errBudgetUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped == nil {
		m.stopped = err
	}
	return m.stopped
}

func (m *runMeter) stopError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}
