import type { ProbeLivenessSample } from "./api-types"
import { formatBeijingTime } from "./format"

const DAY = 86_400_000
export const speedPeriods = ["最近 24h", "今日白天", "今日晚高峰", "昨日白天", "昨日晚高峰"] as const

export function speedTimeRange(period: string, now = new Date()) {
  if (period === "最近 24h") {
    return { from: new Date(now.getTime() - DAY).toISOString(), to: now.toISOString() }
  }
  const day = formatBeijingTime(now.getTime() - (period.startsWith("昨日") ? DAY : 0)).slice(0, 10)
  const peak = period.endsWith("晚高峰")
  if (peak || period.endsWith("白天")) {
    return {
      from: day + (peak ? "T20:00:00+08:00" : "T09:00:00+08:00"),
      to: day + (peak ? "T23:00:00+08:00" : "T18:00:00+08:00"),
    }
  }
  const start = new Date(period + "T00:00:00+08:00")
  return { from: start.toISOString(), to: new Date(start.getTime() + DAY).toISOString() }
}

export function referenceTPS(sample: Pick<ProbeLivenessSample, "success" | "visible_tokens" | "latency_ms" | "usage_estimated" | "tps_invalid_reason">) {
  if (!sample.success || !sample.visible_tokens || sample.visible_tokens < 0 || sample.latency_ms <= 0) return ""
  if (sample.tps_invalid_reason === "hidden_reasoning_unsplit") return ""
  const estimated = sample.usage_estimated || sample.tps_invalid_reason === "estimated_usage"
  return (estimated ? "约 " : "") + (sample.visible_tokens * 1000 / sample.latency_ms).toFixed(1)
}
