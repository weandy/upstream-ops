package intelligence

import (
	"errors"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/storage"
)

// SchedulePolicy 控制正常探测的低谷降频时段与反固定节拍随机抖动。
type SchedulePolicy struct {
	config.QuietHoursConfig
	QuietEnabled bool
	Location     *time.Location
	StartMinutes int
	EndMinutes   int
	JitterPct    int
}

// SchedulePolicyFromConfig 从全局 IntelligenceConfig 解析低谷时段与随机抖动策略。
func SchedulePolicyFromConfig(cfg config.IntelligenceConfig) SchedulePolicy {
	c := cfg.WithDefaults()
	qh := c.QuietHours
	p := SchedulePolicy{
		QuietHoursConfig: qh,
		JitterPct:        c.EffectiveJitterPct(),
	}
	if !qh.IsEnabled() {
		return p
	}
	startMin, okStart := parseClockMinutes(qh.Start)
	endMin, okEnd := parseClockMinutes(qh.End)
	if !okStart || !okEnd || startMin == endMin {
		return p
	}
	loc, err := time.LoadLocation(strings.TrimSpace(qh.Timezone))
	if err != nil || loc == nil {
		if strings.EqualFold(strings.TrimSpace(qh.Timezone), "Asia/Shanghai") {
			loc = time.FixedZone("Asia/Shanghai", 8*3600)
		} else {
			loc = time.UTC
		}
	}
	p.QuietEnabled = true
	p.Location = loc
	p.StartMinutes = startMin
	p.EndMinutes = endMin
	return p
}

func validateQuietOverride(q storage.QuietHoursOverride) error {
	if q.Multiplier == nil {
		if q.Start != "" || q.End != "" {
			return errors.New("自定义低谷窗口须同时指定倍率")
		}
		return nil
	}
	if !config.ValidQuietMultiplier(*q.Multiplier) {
		return errors.New("低谷倍率须为 0 或大于等于 1")
	}
	if q.Start != "" || q.End != "" {
		return config.ValidateQuietWindow(q.Start, q.End)
	}
	return nil
}

// forDetector 只为本次排期或趋势计算覆盖倍率和窗口，保留全局总开关、时区与抖动。
func (p SchedulePolicy) forDetector(key string, q storage.QuietHoursOverride) SchedulePolicy {
	if !p.QuietEnabled || q.Multiplier == nil {
		return p
	}
	// 全局映射供多个目标并发读取，不能原地修改。
	p.DetectorMultipliers = map[string]float64{key: *q.Multiplier}
	if q.Start != "" && q.End != "" {
		if startMin, okStart := parseClockMinutes(q.Start); okStart {
			if endMin, okEnd := parseClockMinutes(q.End); okEnd && startMin != endMin {
				p.StartMinutes = startMin
				p.EndMinutes = endMin
			}
		}
	}
	return p
}

// earlierQuietRun 在解除暂停、缩短窗口或调低倍率时收回旧策略造成的额外等待。
// 已到期任务交给派发器检查，未来任务只在新策略允许更早运行时调整。
func earlierQuietRun(old, current SchedulePolicy, key string, seconds int, next, last *time.Time, now time.Time) *time.Time {
	if next == nil || !next.After(now) || seconds <= 0 {
		return nil
	}
	active, _, oldEnd := old.QuietWindowBounds(now)
	oldMult, paused := old.DetectorMultiplier(key)
	if !active || oldMult == 1 || (paused && next.Before(oldEnd)) {
		return nil
	}
	active, _, end := current.QuietWindowBounds(now)
	mult, stillPaused := current.DetectorMultiplier(key)
	if active && oldMult == mult && oldEnd.Equal(end) {
		return nil
	}
	if active && !paused && !stillPaused && mult >= oldMult && !end.Before(oldEnd) {
		return nil
	}
	base := time.Duration(seconds) * time.Second
	candidate := now
	if active && stillPaused {
		candidate = end
	} else if !paused {
		anchor := now
		if last != nil && last.Before(now) {
			anchor = last.UTC()
		}
		wait := base
		if active && mult > 1 {
			wait = max(base, time.Duration(math.Min(float64(base)*mult, float64(end.Sub(anchor)))))
		}
		if at := anchor.Add(wait); at.After(candidate) {
			candidate = at
		}
	}
	if candidate.Before(*next) {
		return &candidate
	}
	return nil
}

func parseClockMinutes(raw string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, errH := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, errM := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func (p SchedulePolicy) loc() *time.Location {
	if p.Location != nil {
		return p.Location
	}
	return time.UTC
}

// QuietWindowBounds 返回当前低谷窗口，包含开始时刻，不含结束时刻。
func (p SchedulePolicy) QuietWindowBounds(now time.Time) (active bool, startUTC, endUTC time.Time) {
	start, end, ok := p.recentQuietWindow(now)
	if !ok || !now.Before(end) {
		return false, time.Time{}, time.Time{}
	}
	return true, start, end
}

// recentQuietWindow 返回最近已开始的窗口。按当地日历构造边界，跨夏令时也在当地设定时间恢复。
func (p SchedulePolicy) recentQuietWindow(now time.Time) (startUTC, endUTC time.Time, ok bool) {
	if !p.QuietEnabled || p.StartMinutes == p.EndMinutes {
		return time.Time{}, time.Time{}, false
	}
	loc := p.loc()
	year, month, day := now.In(loc).Date()
	at := func(day, minutes int) time.Time {
		return time.Date(year, month, day, minutes/60, minutes%60, 0, 0, loc).UTC()
	}
	start := at(day, p.StartMinutes)
	if start.After(now) {
		day--
		start = at(day, p.StartMinutes)
	}
	if p.EndMinutes < p.StartMinutes {
		day++
	}
	return start, at(day, p.EndMinutes), true
}

// DetectorMultiplier 返回指定检测器在低谷期应使用的倍率；paused 为 true 表示低谷期内暂停执行。
func (p SchedulePolicy) DetectorMultiplier(detectorKey string) (mult float64, paused bool) {
	key := strings.ToLower(strings.TrimSpace(detectorKey))
	if len(p.DetectorMultipliers) > 0 {
		if v, ok := p.DetectorMultipliers[key]; ok {
			if v <= 0 {
				return 0, true
			}
			if v < 1 {
				return 1, false
			}
			return v, false
		}
	}
	switch key {
	case DetectorKeyLiveness:
		if p.LivenessMultiplier < 1 {
			return 1, false
		}
		return p.LivenessMultiplier, false
	case storage.ProbeKindSpeed:
		if p.SpeedMultiplier < 1 {
			return 1, false
		}
		return p.SpeedMultiplier, false
	default:
		if p.HeavyMultiplier < 1 {
			return 1, false
		}
		return p.HeavyMultiplier, false
	}
}

// QuietPauseUntil 若当前处于低谷窗且指定检测器在低谷期配置为暂停（倍率 0），返回应延迟到的恢复执行时刻。
func (p SchedulePolicy) QuietPauseUntil(detectorKey string, now time.Time, base time.Duration, jitterFn func() float64) (time.Time, bool) {
	active, _, quietEnd := p.QuietWindowBounds(now)
	if !active {
		return time.Time{}, false
	}
	_, paused := p.DetectorMultiplier(detectorKey)
	if !paused {
		return time.Time{}, false
	}
	next := quietEnd
	if p.shouldApplyJitter(detectorKey) {
		// 低谷结束恢复时仅施加正向随机分散，避免所有暂停检测器在 09:00:00 整点齐发。
		spread := time.Duration(float64(base) * float64(p.JitterPct) / 100.0)
		if spread > 10*time.Minute {
			spread = 10 * time.Minute
		}
		if spread > 0 {
			next = next.Add(p.positiveSpread(spread, jitterFn))
		}
	}
	if !next.After(now.UTC()) {
		next = now.UTC().Add(time.Minute)
	}
	return next, true
}

func (p SchedulePolicy) shouldApplyJitter(detectorKey string) bool {
	if p.JitterPct <= 0 {
		return false
	}
	// liveness 保持准点节拍以防 60s 趋势格漏格；仅对重型检测与测速施加随机抖动。
	return !strings.EqualFold(strings.TrimSpace(detectorKey), DetectorKeyLiveness)
}

func (p SchedulePolicy) symmetricJitterFactor(jitterFn func() float64) float64 {
	if p.JitterPct <= 0 {
		return 1.0
	}
	pct := float64(p.JitterPct) / 100.0
	if jitterFn == nil {
		return 1.0 + (rand.Float64()*2.0-1.0)*pct
	}
	// 复用现有 jitterFn 约定（以 1.0 为中心，如 [0.9, 1.1] 或测试传入 1.0）：
	// 将偏离量按 JitterPct/10 缩放，确保 noJitter()=1.0 时严格为 1.0。
	raw := jitterFn()
	if raw <= 0 {
		return 1.0
	}
	delta := (raw - 1.0) * (float64(p.JitterPct) / 10.0)
	if delta > pct {
		delta = pct
	} else if delta < -pct {
		delta = -pct
	}
	return 1.0 + delta
}

func (p SchedulePolicy) positiveSpread(maxSpread time.Duration, jitterFn func() float64) time.Duration {
	if maxSpread <= 0 {
		return 0
	}
	if jitterFn == nil {
		return time.Duration(rand.Float64() * float64(maxSpread))
	}
	raw := jitterFn()
	if raw <= 1.0 {
		return 0
	}
	frac := (raw - 1.0) / 0.1
	if frac > 1.0 {
		frac = 1.0
	}
	return time.Duration(frac * float64(maxSpread))
}

// ComputeNormalNextRun 计算一次成功探测后的下次计划时间（整合低谷降频、边界封顶、防漂移与抖动）。
func (p SchedulePolicy) ComputeNormalNextRun(
	detectorKey string,
	base time.Duration,
	anchor *time.Time,
	now time.Time,
	jitterFn func() float64,
) time.Time {
	nowUTC := now.UTC()
	minWait := time.Duration(MinDetectorIntervalSec) * time.Second
	if base < minWait {
		base = minWait
	}

	effectiveWait := base
	quietAdjusted := false
	var quietEnd time.Time
	if active, _, we := p.QuietWindowBounds(nowUTC); active {
		quietEnd = we
		mult, paused := p.DetectorMultiplier(detectorKey)
		if paused {
			next := quietEnd
			if candidate := nowUTC.Add(base); candidate.After(next) {
				next = candidate
			}
			if p.shouldApplyJitter(detectorKey) {
				spread := time.Duration(float64(base) * float64(p.JitterPct) / 100.0)
				if spread > 10*time.Minute {
					spread = 10 * time.Minute
				}
				next = next.Add(p.positiveSpread(spread, jitterFn))
			}
			return next
		}
		if mult > 1.0 {
			quietAdjusted = true
			// 低谷测活仍按计划锚点步进，避免每轮执行耗时累积导致趋势漏格。
			if detectorKey == DetectorKeyLiveness && anchor != nil && !anchor.After(nowUTC) && nowUTC.Sub(*anchor) < base {
				nowUTC = anchor.UTC()
			}
			// 先封顶到窗口结束再转换时长，极大倍率也不会溢出。至少保留基础间隔。
			scaled := math.Min(float64(base)*mult, float64(quietEnd.Sub(nowUTC)))
			effectiveWait = max(base, time.Duration(math.Round(scaled)))
		}
	}

	applyJitter := p.shouldApplyJitter(detectorKey)
	if applyJitter {
		factor := p.symmetricJitterFactor(jitterFn)
		jittered := time.Duration(math.Round(float64(effectiveWait) * factor))
		if jittered < minWait {
			jittered = minWait
		}
		// 低谷窗口内且已触达低谷边界时，抖动后不要大幅退回低谷深处或过度拖延高峰恢复。
		if quietAdjusted && !quietEnd.IsZero() && nowUTC.Add(jittered).After(quietEnd.Add(base)) {
			jittered = quietEnd.Sub(nowUTC) + base/2
			if jittered < minWait {
				jittered = minWait
			}
		}
		return nowUTC.Add(jittered)
	}

	// 普通周期沿用原锚点防漂移步进。
	nextAt := nowUTC.Add(effectiveWait)
	if !quietAdjusted && anchor != nil && !anchor.IsZero() {
		a := anchor.UTC()
		if !a.After(nowUTC) && nowUTC.Sub(a) < effectiveWait {
			if candidate := a.Add(effectiveWait); candidate.After(nowUTC) {
				nextAt = candidate
			}
		}
	}
	return nextAt
}

// NextSpeedRunAt 计算独立测速任务的下一次执行时刻。
func (p SchedulePolicy) NextSpeedRunAt(base time.Duration, now time.Time, jitterFn func() float64) time.Time {
	return p.ComputeNormalNextRun(storage.ProbeKindSpeed, base, nil, now, jitterFn)
}

// EffectiveTrendIntervalSeconds 计算趋势条（60 格）在指定时刻应使用的有效测活间隔。
// 当低谷期拉长了测活间隔且当前 60 格窗口覆盖到低谷时段时，按低谷间隔分桶，避免凌晨及恢复过渡期出现大面积灰格。
func (p SchedulePolicy) EffectiveTrendIntervalSeconds(baseInterval int, now time.Time) int {
	if baseInterval <= 0 {
		return baseInterval
	}
	if !p.QuietEnabled {
		return baseInterval
	}
	mult, paused := p.DetectorMultiplier(DetectorKeyLiveness)
	if paused || mult <= 1.0 {
		return baseInterval
	}
	ws, we, ok := p.recentQuietWindow(now.UTC())
	if !ok {
		return baseInterval
	}
	nowUTC := now.UTC()
	normalWindowStart := nowUTC.Add(-time.Duration(TrendBucketCount) * LivenessBucketDuration(baseInterval))
	// 正常 60 格窗口 [normalWindowStart, nowUTC] 与最近一次低谷窗 [ws, we) 有交集时，改用低谷有效间隔。
	if !nowUTC.Before(ws) && normalWindowStart.Before(we) {
		scaled := int(math.Round(math.Min(float64(baseInterval)*mult, we.Sub(ws).Seconds())))
		if scaled > baseInterval {
			return scaled
		}
	}
	return baseInterval
}
