import assert from "node:assert/strict"
import test from "node:test"

const {
  buildAnomalyActivityView,
  effectiveAnomalySubscriptionBoost,
} = await import(new URL("./site-ops-usage-audit-activity.ts", import.meta.url).href)

test("仅在手动配置非零订阅加权且命中非共享规则时返回加权分", () => {
  const base = {
    billing_types: [1],
    reasons: [{ kind: "concurrent_ip_subnets" as const }],
    effective_config: {
      preset: "standard" as const,
      thresholds: { subscription_boost: 0 },
    },
  }
  assert.equal(effectiveAnomalySubscriptionBoost(base), 0)
  assert.equal(
    effectiveAnomalySubscriptionBoost({
      ...base,
      effective_config: { preset: "custom", thresholds: { subscription_boost: 10 } },
    }),
    10,
  )
  // 仅命中 shared_ip_users 时不加订阅分（与后端 engine 一致）
  assert.equal(
    effectiveAnomalySubscriptionBoost({
      ...base,
      reasons: [{ kind: "shared_ip_users" as const }],
      effective_config: { preset: "custom", thresholds: { subscription_boost: 10 } },
    }),
    0,
  )
})

test("活跃分布视图按今日、近 24h 真实时序、多日按日下钻与作息汇总正确切换", () => {
  const emptyHours = () => Array.from({ length: 24 }, (_, hour) => ({ hour, requests: 0, actual_cost: 0 }))
  const day13Hours = emptyHours()
  day13Hours[21] = { hour: 21, requests: 5, actual_cost: 0.5 }
  day13Hours[22] = { hour: 22, requests: 12, actual_cost: 1.2 }
  const day14Hours = emptyHours()
  day14Hours[0] = { hour: 0, requests: 3, actual_cost: 0.3 }
  day14Hours[10] = { hour: 10, requests: 40, actual_cost: 4.0 }
  day14Hours[21] = { hour: 21, requests: 8, actual_cost: 0.8 }

  const daily = [
    { date: "2026-12-13", requests: 17, actual_cost: 1.7, active_hours: 2, hours: day13Hours },
    { date: "2026-12-14", requests: 51, actual_cost: 5.1, active_hours: 3, hours: day14Hours },
  ]
  const hourly = Array.from({ length: 24 }, (_, hour) => ({
    hour,
    requests: day13Hours[hour].requests + day14Hours[hour].requests,
    actual_cost: day13Hours[hour].actual_cost + day14Hours[hour].actual_cost,
    active_days: (day13Hours[hour].requests > 0 ? 1 : 0) + (day14Hours[hour].requests > 0 ? 1 : 0),
  }))

  // 1. 今日模式：00:00 ~ 23:59，未到的小时标 future
  const todayView = buildAnomalyActivityView(
    { daily_activity: [daily[1]], hourly_activity: hourly },
    { from: "2026-12-13T16:00:00.000Z", to: "2026-12-14T13:50:00.000Z" },
    { now: new Date("2026-12-14T13:50:00.000Z") },
  )
  assert.equal(todayView.mode, "single_day")
  assert.equal(todayView.title, "今日时段分布")
  assert.equal(todayView.bars.length, 24)
  assert.equal(todayView.bars[10].requests, 40)
  assert.equal(todayView.bars[21].future, false)
  assert.equal(todayView.bars[22].future, true)

  // 2. 近 24 小时滚动跨日：严格按真实先后顺序，不把昨天排在今天右边，且不混合两天 21 点
  const rollingView = buildAnomalyActivityView(
    { daily_activity: daily, hourly_activity: hourly },
    { from: "2026-12-13T13:50:00.000Z", to: "2026-12-14T13:50:00.000Z" },
    { now: new Date("2026-12-14T13:50:00.000Z") },
  )
  assert.equal(rollingView.mode, "rolling_24h")
  assert.equal(rollingView.title, "近 24 小时分布")
  assert.equal(rollingView.bars.length, 25)
  assert.equal(rollingView.bars[0].date, "2026-12-13")
  assert.equal(rollingView.bars[0].hour, 21)
  assert.equal(rollingView.bars[0].requests, 5)
  assert.equal(rollingView.bars[rollingView.bars.length - 1].date, "2026-12-14")
  assert.equal(rollingView.bars[rollingView.bars.length - 1].hour, 21)
  assert.equal(rollingView.bars[rollingView.bars.length - 1].requests, 8)

  // 3. 多天模式（7d）：默认每日分布 -> 点击某天下钻 -> 切回作息汇总
  const sevenDays = [
    { date: "2026-12-08", requests: 100, actual_cost: 5, active_hours: 6, hours: emptyHours() },
    { date: "2026-12-09", requests: 0, actual_cost: 0, active_hours: 0, hours: emptyHours() },
    { date: "2026-12-10", requests: 51, actual_cost: 5.1, active_hours: 3, hours: day14Hours },
  ]
  const multiDaily = buildAnomalyActivityView(
    { daily_activity: sevenDays, hourly_activity: hourly },
    { from: "2026-12-07T16:00:00.000Z", to: "2026-12-10T16:00:00.000Z" },
  )
  assert.equal(multiDaily.mode, "multi_day_daily")
  assert.equal(multiDaily.title, "每日活跃分布")
  assert.equal(multiDaily.bars.length, 3)
  assert.equal(multiDaily.bars[2].clickable, true)
  assert.equal(multiDaily.bars[2].date, "2026-12-10")

  const drill = buildAnomalyActivityView(
    { daily_activity: sevenDays, hourly_activity: hourly },
    { from: "2026-12-07T16:00:00.000Z", to: "2026-12-10T16:00:00.000Z" },
    { selectedDate: "2026-12-10" },
  )
  assert.equal(drill.mode, "day_drilldown")
  assert.equal(drill.title, "12-10 时段分布")
  assert.equal(drill.canGoBack, true)
  assert.equal(drill.bars.length, 24)
  assert.equal(drill.bars[10].requests, 40)

  const profile = buildAnomalyActivityView(
    { daily_activity: sevenDays, hourly_activity: hourly },
    { from: "2026-12-07T16:00:00.000Z", to: "2026-12-10T16:00:00.000Z" },
    { multiDayMode: "profile" },
  )
  assert.equal(profile.mode, "multi_day_profile")
  assert.equal(profile.title, "作息分布（汇总）")
  assert.equal(profile.bars.length, 24)
  assert.equal(profile.bars[21].activeDays, 2)
})
