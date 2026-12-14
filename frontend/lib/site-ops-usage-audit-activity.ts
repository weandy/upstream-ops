import type {
  SiteOpsUsageAuditAnomalyDay,
  SiteOpsUsageAuditAnomalyHour,
  SiteOpsUsageAuditAnomalyRuleKind,
  SiteOpsUsageAuditWindow,
} from "./site-ops-types"

const SHANGHAI_OFFSET_MS = 8 * 3_600_000
const HOUR_MS = 3_600_000
const DAY_MS = 86_400_000

export type AnomalyActivityMultiDayMode = "daily" | "profile"

export type AnomalyActivityViewMode =
  | "single_day"
  | "rolling_24h"
  | "multi_day_daily"
  | "day_drilldown"
  | "multi_day_profile"

export interface AnomalyActivityBar {
  key: string
  date?: string
  hour?: number
  label: string
  tooltipTitle: string
  requests: number
  actualCost: number
  activeDays?: number
  activeHours?: number
  future: boolean
  clickable: boolean
  dayBoundary?: boolean
}

export interface AnomalyActivityView {
  mode: AnomalyActivityViewMode
  title: string
  subtitle: string
  canGoBack: boolean
  canToggleMultiDayMode: boolean
  selectedDate: string | null
  axisLabels: string[]
  bars: AnomalyActivityBar[]
  maxRequests: number
}

interface SubscriptionBoostInput {
  billing_types: number[]
  reasons: ReadonlyArray<{ kind: SiteOpsUsageAuditAnomalyRuleKind }>
  effective_config: {
    thresholds: {
      subscription_boost: number
    }
  }
}

/** 计算当前用户实际生效的订阅套餐加权分（仅当配置 > 0 且命中非共享 IP 规则时生效）。 */
export function effectiveAnomalySubscriptionBoost(detail: SubscriptionBoostInput): number {
  const boost = detail.effective_config?.thresholds?.subscription_boost ?? 0
  if (boost <= 0) return 0
  if (!detail.billing_types?.includes(1)) return 0
  const hasNonShared = detail.reasons?.some((r) => r.kind !== "shared_ip_users") ?? false
  return hasNonShared ? boost : 0
}

function pad2(n: number): string {
  return String(n).padStart(2, "0")
}

function shanghaiPartsFromMs(ms: number): { date: string; shortDate: string; hour: number } {
  const d = new Date(ms + SHANGHAI_OFFSET_MS)
  const y = d.getUTCFullYear()
  const m = pad2(d.getUTCMonth() + 1)
  const day = pad2(d.getUTCDate())
  return {
    date: `${y}-${m}-${day}`,
    shortDate: `${m}-${day}`,
    hour: d.getUTCHours(),
  }
}

function shortDateOf(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5, 10) : ymd
}

function formatHourRange(hour: number): string {
  const h = pad2(hour)
  return `${h}:00 – ${h}:59`
}

function pickSparseLabels(labels: string[], maxTicks = 5): string[] {
  if (labels.length <= maxTicks) return labels
  const out: string[] = []
  for (let i = 0; i < maxTicks; i++) {
    const idx = Math.round((i * (labels.length - 1)) / (maxTicks - 1))
    out.push(labels[idx])
  }
  return out
}

function buildDayHourlyBars(
  day: SiteOpsUsageAuditAnomalyDay | undefined,
  dateStr: string,
  cutoffHour: number | null,
): AnomalyActivityBar[] {
  const shortDate = shortDateOf(dateStr)
  const byHour = new Map<number, { requests: number; actual_cost: number }>()
  for (const h of day?.hours ?? []) {
    byHour.set(h.hour, h)
  }
  return Array.from({ length: 24 }, (_, hour) => {
    const slot = byHour.get(hour)
    const future = cutoffHour !== null && hour > cutoffHour
    return {
      key: `${dateStr}:${hour}`,
      date: dateStr,
      hour,
      label: `${pad2(hour)}:00`,
      tooltipTitle: `${shortDate} ${formatHourRange(hour)}`,
      requests: slot?.requests ?? 0,
      actualCost: slot?.actual_cost ?? 0,
      future,
      clickable: false,
    }
  })
}

function buildProfileHourlyBars(hourly: ReadonlyArray<SiteOpsUsageAuditAnomalyHour>): AnomalyActivityBar[] {
  const byHour = new Map<number, SiteOpsUsageAuditAnomalyHour>()
  for (const h of hourly) {
    byHour.set(h.hour, h)
  }
  return Array.from({ length: 24 }, (_, hour) => {
    const slot = byHour.get(hour)
    return {
      key: `profile:${hour}`,
      hour,
      label: `${pad2(hour)}:00`,
      tooltipTitle: formatHourRange(hour),
      requests: slot?.requests ?? 0,
      actualCost: slot?.actual_cost ?? 0,
      activeDays: slot?.active_days ?? 0,
      future: false,
      clickable: false,
    }
  })
}

function buildRolling24hBars(
  fromMs: number,
  toMs: number,
  daily: ReadonlyArray<SiteOpsUsageAuditAnomalyDay>,
): AnomalyActivityBar[] {
  const lookup = new Map<string, { requests: number; actual_cost: number }>()
  for (const day of daily) {
    for (const h of day.hours ?? []) {
      lookup.set(`${day.date}:${h.hour}`, h)
    }
  }
  const startHourMs = Math.floor((fromMs + SHANGHAI_OFFSET_MS) / HOUR_MS) * HOUR_MS - SHANGHAI_OFFSET_MS
  const endEffectiveMs = Math.max(fromMs, toMs - 1)
  const endHourMs = Math.floor((endEffectiveMs + SHANGHAI_OFFSET_MS) / HOUR_MS) * HOUR_MS - SHANGHAI_OFFSET_MS
  const count = Math.min(48, Math.max(1, Math.round((endHourMs - startHourMs) / HOUR_MS) + 1))

  const bars: AnomalyActivityBar[] = []
  let prevDate = ""
  for (let i = 0; i < count; i++) {
    const slotMs = startHourMs + i * HOUR_MS
    const { date, shortDate, hour } = shanghaiPartsFromMs(slotMs)
    const hit = lookup.get(`${date}:${hour}`)
    const dayBoundary = prevDate !== "" && prevDate !== date
    prevDate = date
    bars.push({
      key: `${date}:${hour}`,
      date,
      hour,
      label: dayBoundary || i === 0 || i === count - 1 ? `${shortDate} ${pad2(hour)}:00` : `${pad2(hour)}:00`,
      tooltipTitle: `${shortDate} ${formatHourRange(hour)}`,
      requests: hit?.requests ?? 0,
      actualCost: hit?.actual_cost ?? 0,
      future: false,
      clickable: false,
      dayBoundary,
    })
  }
  return bars
}

export interface BuildAnomalyActivityOptions {
  selectedDate?: string | null
  multiDayMode?: AnomalyActivityMultiDayMode
  now?: Date
}

/**
 * 根据时间窗形态构建活跃分布图视图模型：
 * - 单自然日（含今日）：00:00 ~ 23:59（未到达的未来小时标灰）
 * - 跨日 <= 25h（近 24 小时）：按真实时间先后排列（不把昨天排到今天右边）
 * - 多天窗口（7d / 30d / 多日自定义）：默认按日分布并支持点击下钻当日 24h，可切作息汇总
 */
export function buildAnomalyActivityView(
  detail: {
    hourly_activity: ReadonlyArray<SiteOpsUsageAuditAnomalyHour>
    daily_activity?: ReadonlyArray<SiteOpsUsageAuditAnomalyDay>
  },
  windowRange: SiteOpsUsageAuditWindow,
  options: BuildAnomalyActivityOptions = {},
): AnomalyActivityView {
  const nowMs = (options.now ?? new Date()).getTime()
  const fromMs = Date.parse(windowRange.from)
  const toMs = Date.parse(windowRange.to)
  const validWindow = Number.isFinite(fromMs) && Number.isFinite(toMs) && toMs > fromMs
  const daily = detail.daily_activity ?? []

  // 若后端暂未返回 daily_activity（向后兼容旧数据），降级为原 24 小时作息汇总。
  if (!validWindow || daily.length === 0) {
    const bars = buildProfileHourlyBars(detail.hourly_activity)
    return {
      mode: "multi_day_profile",
      title: "作息分布（汇总）",
      subtitle: "北京时间 · 00:00–23:59",
      canGoBack: false,
      canToggleMultiDayMode: false,
      selectedDate: null,
      axisLabels: ["00:00", "06:00", "12:00", "18:00", "23:59"],
      bars,
      maxRequests: Math.max(...bars.map((b) => b.requests), 1),
    }
  }

  const startParts = shanghaiPartsFromMs(fromMs)
  const endParts = shanghaiPartsFromMs(Math.max(fromMs, toMs - 1))
  const todayParts = shanghaiPartsFromMs(nowMs)
  const spanMs = toMs - fromMs

  // 1. 单自然日（今日 或 自定义选定单日）
  if (startParts.date === endParts.date) {
    const isToday = startParts.date === todayParts.date
    const cutoffHour = isToday ? todayParts.hour : null
    const dayEntry = daily.find((d) => d.date === startParts.date) ?? daily[0]
    const bars = buildDayHourlyBars(dayEntry, startParts.date, cutoffHour)
    return {
      mode: "single_day",
      title: isToday ? "今日时段分布" : `${startParts.shortDate} 时段分布`,
      subtitle: isToday ? "北京时间 · 今日 00:00 至今" : `北京时间 · ${startParts.date}`,
      canGoBack: false,
      canToggleMultiDayMode: false,
      selectedDate: null,
      axisLabels: ["00:00", "06:00", "12:00", "18:00", "23:59"],
      bars,
      maxRequests: Math.max(...bars.map((b) => b.requests), 1),
    }
  }

  // 2. 跨日滚动 24 小时（时长 <= 25h，覆盖相邻两天）
  if (spanMs <= DAY_MS + HOUR_MS) {
    const bars = buildRolling24hBars(fromMs, toMs, daily)
    const boundaryIdx = bars.findIndex((b) => b.dayBoundary)
    const axisLabels =
      boundaryIdx > 0 && boundaryIdx < bars.length - 1
        ? [bars[0].label, bars[boundaryIdx].label, bars[bars.length - 1].label]
        : pickSparseLabels(
            bars.map((b) => b.label),
            4,
          )
    return {
      mode: "rolling_24h",
      title: "近 24 小时分布",
      subtitle: "北京时间 · 按实际时序排列",
      canGoBack: false,
      canToggleMultiDayMode: false,
      selectedDate: null,
      axisLabels,
      bars,
      maxRequests: Math.max(...bars.map((b) => b.requests), 1),
    }
  }

  // 3. 多天窗口：若已点选某一天，则下钻展示该日 24 小时柱状图
  const selectedDay = options.selectedDate ? daily.find((d) => d.date === options.selectedDate) : undefined
  if (selectedDay) {
    const isToday = selectedDay.date === todayParts.date
    const bars = buildDayHourlyBars(selectedDay, selectedDay.date, isToday ? todayParts.hour : null)
    return {
      mode: "day_drilldown",
      title: `${shortDateOf(selectedDay.date)} 时段分布`,
      subtitle: `北京时间 · 当日 ${selectedDay.requests.toLocaleString()} 次 · 活跃 ${selectedDay.active_hours} 小时`,
      canGoBack: true,
      canToggleMultiDayMode: false,
      selectedDate: selectedDay.date,
      axisLabels: ["00:00", "06:00", "12:00", "18:00", "23:59"],
      bars,
      maxRequests: Math.max(...bars.map((b) => b.requests), 1),
    }
  }

  // 4. 多天窗口：作息汇总模式
  if (options.multiDayMode === "profile") {
    const bars = buildProfileHourlyBars(detail.hourly_activity)
    return {
      mode: "multi_day_profile",
      title: "作息分布（汇总）",
      subtitle: `北京时间 · ${daily.length} 天同钟点累加`,
      canGoBack: false,
      canToggleMultiDayMode: true,
      selectedDate: null,
      axisLabels: ["00:00", "06:00", "12:00", "18:00", "23:59"],
      bars,
      maxRequests: Math.max(...bars.map((b) => b.requests), 1),
    }
  }

  // 5. 多天窗口默认：每日活跃分布（每根日期柱可点击下钻）
  const bars: AnomalyActivityBar[] = daily.map((d) => ({
    key: d.date,
    date: d.date,
    label: shortDateOf(d.date),
    tooltipTitle: d.date,
    requests: d.requests,
    actualCost: d.actual_cost,
    activeHours: d.active_hours,
    future: false,
    clickable: true,
  }))
  return {
    mode: "multi_day_daily",
    title: "每日活跃分布",
    subtitle: "北京时间 · 点击日期查看当日 24h",
    canGoBack: false,
    canToggleMultiDayMode: true,
    selectedDate: null,
    axisLabels: pickSparseLabels(
      bars.map((b) => b.label),
      Math.min(bars.length, 6),
    ),
    bars,
    maxRequests: Math.max(...bars.map((b) => b.requests), 1),
  }
}
