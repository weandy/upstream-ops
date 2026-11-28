import type {
  SiteOpsAccountStatusItem,
  SiteOpsAccountsStatusResponse,
  SiteOpsAnalyticsMeta,
  SiteOpsOverviewResponse,
} from "./site-ops-types"

export type AnalyticsReadMode = "select" | "refresh" | "reprice" | "snapshot"

export const defaultAnalyticsSyncSeconds = 300

export function analyticsObservedAt(data: SiteOpsAnalyticsMeta | undefined, domains: string[]) {
  const times = domains
    .map((domain) => Date.parse(data?.domains[domain]?.observed_at ?? ""))
    .filter(Number.isFinite)
  return times.length ? Math.max(...times) : undefined
}

export function analyticsElapsed(observedAt: number, now: number) {
  const seconds = Math.max(0, Math.floor((now - observedAt) / 1000))
  if (seconds < 60) return seconds + " 秒前"
  if (seconds < 3600) return Math.floor(seconds / 60) + " 分钟前"
  if (seconds < 86400) return Math.floor(seconds / 3600) + " 小时前"
  return Math.floor(seconds / 86400) + " 天前"
}

export function analyticsSyncIntervalLabel(seconds: number) {
  if (seconds === 0) return "已关闭"
  if (seconds % 3600 === 0) return "每 " + seconds / 3600 + " 小时"
  if (seconds % 60 === 0) return "每 " + seconds / 60 + " 分钟"
  return "每 " + seconds + " 秒"
}

export function parseAnalyticsSyncInterval(text: string, unit: "seconds" | "minutes") {
  const seconds = text.trim() ? Number(text) * (unit === "minutes" ? 60 : 1) : NaN
  return Number.isInteger(seconds) && (seconds === 0 || (seconds >= 60 && seconds <= 86400))
    ? seconds
    : undefined
}

export function subscriptionCacheOnly(mode: AnalyticsReadMode, backingOff: boolean) {
  return mode === "snapshot" || mode === "reprice" || (mode === "select" && backingOff)
}

export function isAbnormalAccountStatus(
  item: Pick<SiteOpsAccountStatusItem, "has_error" | "rate_limited" | "overloaded" | "schedulable" | "ops_available">,
): boolean {
  if (item.has_error || item.rate_limited || item.overloaded) return true
  return item.schedulable === true && !item.ops_available
}

export function countAbnormalAccounts(
  accounts: SiteOpsAccountsStatusResponse | undefined,
  latest: SiteOpsOverviewResponse["latest"] | undefined,
): number {
  if (accounts) {
    if (accounts.trust_state !== "trusted") return 0
    return (accounts.items ?? []).filter(isAbnormalAccountStatus).length
  }
  if (!latest || latest.field_quality?.account_availability !== "trusted") return 0
  return (
    (latest.accounts_error ?? 0) +
    (latest.accounts_rate_limited ?? 0) +
    (latest.accounts_overloaded ?? 0)
  )
}
