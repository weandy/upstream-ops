package intelligence

import (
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
	overrideKey  string
	override     config.QuietHoursRule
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

func normalizeQuietOverride(q storage.QuietHoursOverride) (storage.QuietHoursOverride, error) {
	if q.Mode == "" || q.Mode == "inherit" {
		return storage.QuietHoursOverride{}, nil
	}
	if q.Mode != config.QuietInterval {
		q.IntervalSeconds = 0
	}
	rule := config.QuietHoursRule{Mode: q.Mode, IntervalSeconds: q.IntervalSeconds}
	return q, rule.Validate()
}

// forDetector 在策略副本上记录本目标的特例，所有目标共用只读规则和时间窗。
func (p SchedulePolicy) forDetector(key string, q storage.QuietHoursOverride) SchedulePolicy {
	p.overrideKey = key
	p.override = config.QuietHoursRule{Mode: q.Mode, IntervalSeconds: q.IntervalSeconds}
	return p
}

func (p SchedulePolicy) rule(key string) config.QuietHoursRule {
	rule := p.Rules[key]
	if key == p.overrideKey && p.override.Mode != "" && p.override.Mode != "inherit" {
		rule = p.override
	}
	if rule.Mode == "" || rule.Validate() != nil {
		return config.QuietHoursRule{Mode: config.QuietSame}
	}
	return rule
}

// quietInterval 在窗口结束时恢复平时节奏，同时保证两次计划之间至少相隔一个平时周期。
func quietInterval(rule config.QuietHoursRule, base, remaining time.Duration) time.Duration {
	if rule.Mode != config.QuietInterval {
		return base
	}
	return max(base, min(time.Duration(rule.IntervalSeconds)*time.Second, remaining))
}

// earlierQuietRun 只收回旧低谷策略增加的等待，已到期任务留给派发器。
func earlierQuietRun(old, current SchedulePolicy, key string, seconds int, next, last *time.Time, now time.Time) *time.Time {
	if next == nil || !next.After(now) || seconds <= 0 {
		return nil
	}
	active, _, oldEnd := old.QuietWindowBounds(now)
	prev := old.rule(key)
	paused := prev.Mode == config.QuietPause
	if !active || (paused && next.Before(oldEnd)) || prev.Mode == config.QuietSame ||
		(prev.Mode == config.QuietInterval && prev.IntervalSeconds <= seconds) {
		return nil
	}
	active, _, end := current.QuietWindowBounds(now)
	rule := current.rule(key)
	if !active {
		rule = config.QuietHoursRule{Mode: config.QuietSame}
	}
	base := time.Duration(max(seconds, MinDetectorIntervalSec)) * time.Second
	candidate := now
	switch {
	case rule.Mode == config.QuietPause:
		if !paused || !end.Before(oldEnd) {
			return nil
		}
		candidate = end
	case paused:
		// 已到期后被暂停的任务可以立即恢复，刚执行过的任务仍保留基础间隔。
		if last != nil && last.Add(base).After(now) {
			candidate = last.Add(base)
		}
	default:
		if active && rule.IntervalSeconds >= prev.IntervalSeconds && !end.Before(oldEnd) {
			return nil
		}
		anchor := now
		if last != nil && last.Before(now) {
			anchor = last.UTC()
		}
		wait := quietInterval(rule, base, end.Sub(anchor))
		if at := anchor.Add(wait); at.After(now) {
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

// QuietPauseUntil 返回低谷暂停任务的恢复时刻。
func (p SchedulePolicy) QuietPauseUntil(detectorKey string, now time.Time, base time.Duration, jitterFn func() float64) (time.Time, bool) {
	active, _, quietEnd := p.QuietWindowBounds(now)
	if !active || p.rule(detectorKey).Mode != config.QuietPause {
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

	active, _, end := p.QuietWindowBounds(nowUTC)
	rule := p.rule(detectorKey)
	if active && rule.Mode == config.QuietPause {
		next, _ := p.QuietPauseUntil(detectorKey, nowUTC, base, jitterFn)
		if earliest := nowUTC.Add(base); earliest.After(next) {
			return earliest
		}
		return next
	}

	fixed := active && rule.Mode == config.QuietInterval
	jitter := p.shouldApplyJitter(detectorKey)
	// 测活始终沿用计划锚点，避免探测耗时累积造成趋势漏格。
	if !jitter && (!fixed || detectorKey == DetectorKeyLiveness) &&
		anchor != nil && !anchor.After(nowUTC) && nowUTC.Sub(*anchor) < base {
		nowUTC = anchor.UTC()
	}
	wait := base
	if fixed {
		wait = quietInterval(rule, base, end.Sub(nowUTC))
	}
	if jitter {
		wait = max(minWait, time.Duration(math.Round(float64(wait)*p.symmetricJitterFactor(jitterFn))))
		if fixed {
			// 抖动也必须遵守平时周期下限和恢复边界。
			wait = max(base, min(wait, end.Sub(nowUTC)))
		}
	}
	return nowUTC.Add(wait)
}

// NextSpeedRunAt 计算独立测速任务的下一次执行时刻。
func (p SchedulePolicy) NextSpeedRunAt(base time.Duration, now time.Time, jitterFn func() float64) time.Time {
	return p.ComputeNormalNextRun(storage.ProbeKindSpeed, base, nil, now, jitterFn)
}

// EffectiveTrendIntervalSeconds 计算趋势条（60 格）在指定时刻应使用的有效测活间隔。
// 当低谷期拉长了测活间隔且当前 60 格窗口覆盖到低谷时段时，按低谷间隔分桶，避免凌晨及恢复过渡期出现大面积灰格。
func (p SchedulePolicy) EffectiveTrendIntervalSeconds(baseInterval int, now time.Time) int {
	if baseInterval <= 0 || !p.QuietEnabled {
		return baseInterval
	}
	rule := p.rule(DetectorKeyLiveness)
	if rule.Mode != config.QuietInterval || rule.IntervalSeconds <= baseInterval {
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
		return int(quietInterval(rule, LivenessBucketDuration(baseInterval), we.Sub(ws)) / time.Second)
	}
	return baseInterval
}
