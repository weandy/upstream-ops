import type {
  SiteOpsAccountStatusItem,
  SiteOpsAccountsStatusResponse,
  SiteOpsAnalyticsMeta,
  SiteOpsOverviewResponse,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditCoverage,
  SiteOpsUsageAuditFilters,
  SiteOpsUsageAuditUser,
  SiteOpsUsageAuditWindow,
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

export const usageAuditClientLabels: Record<SiteOpsUsageAuditClientFamily, string> = {
  claude_code: "Claude Code",
  codex_cli: "Codex CLI",
  cursor: "Cursor",
  cherry_studio: "Cherry Studio",
  cline: "Cline",
  roo_code: "Roo Code",
  opencode: "OpenCode",
  aider: "Aider",
  lobechat: "LobeChat",
  chatbox: "Chatbox",
  nextchat: "NextChat",
  anthropic_sdk: "Anthropic SDK",
  openai_sdk: "OpenAI SDK",
  curl: "curl",
  python_http: "Python HTTP",
  go_http: "Go HTTP",
  node_http: "Node.js HTTP",
  browser: "浏览器",
  other: "其他",
  missing: "UA 缺失",
}

export type UsageAuditPreset = "today" | "24h" | "7d" | "30d" | "custom"

export interface UsageAuditDraft {
  nonce: string
  instanceId: number
  generation: number
  credGen: number
  userIds?: string[]
  apiKeyId?: string
  preset?: UsageAuditPreset
  ip?: string
  ipRawExact?: string
  uaExact?: string
}

export interface UsageAuditFilterState {
  preset: UsageAuditPreset
  customStartDate: string
  customEndDate: string
  users: SiteOpsUsageAuditUser[]
  apiKeyId: string
  groupId: string
  model: string
  billingType: "" | "0" | "1"
  ip: string
  ipRawExact: string
  ua: string
  uaMode: "substring" | "exact"
  clientFamily: "" | SiteOpsUsageAuditClientFamily
}

const auditDateFormatter = new Intl.DateTimeFormat("en", {
  timeZone: "Asia/Shanghai",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
})

export function shanghaiTodayDate(now = new Date()): string {
  const parts = auditDateFormatter.formatToParts(now)
  const part = (type: Intl.DateTimeFormatPartTypes) => parts.find((p) => p.type === type)?.value ?? ""
  return `${part("year")}-${part("month")}-${part("day")}`
}

function addDaysToYMD(ymd: string, deltaDays: number): string {
  const base = Date.parse(`${ymd}T00:00:00Z`)
  if (!Number.isFinite(base)) return ymd
  return new Date(base + deltaDays * 86_400_000).toISOString().slice(0, 10)
}

export function newUsageAuditFilterState(now = new Date()): UsageAuditFilterState {
  const today = shanghaiTodayDate(now)
  return {
    preset: "24h",
    customStartDate: addDaysToYMD(today, -6),
    customEndDate: today,
    users: [],
    apiKeyId: "",
    groupId: "",
    model: "",
    billingType: "",
    ip: "",
    ipRawExact: "",
    ua: "",
    uaMode: "substring",
    clientFamily: "",
  }
}

export function resolveUsageAuditWindow(
  preset: UsageAuditPreset,
  customStartDate: string,
  customEndDate: string,
  now = new Date(),
): { window: SiteOpsUsageAuditWindow } | { error: string } {
  if (preset === "today") {
    const today = shanghaiTodayDate(now)
    const fromMs = Date.parse(`${today}T00:00:00+08:00`)
    const toMs = Math.max(now.getTime(), fromMs + 1)
    return {
      window: {
        from: new Date(fromMs).toISOString(),
        to: new Date(toMs).toISOString(),
      },
    }
  }
  if (preset !== "custom") {
    const hours = preset === "30d" ? 30 * 24 : preset === "7d" ? 7 * 24 : 24
    const to = now.toISOString()
    const from = new Date(now.getTime() - hours * 3_600_000).toISOString()
    return { window: { from, to } }
  }
  const start = customStartDate.trim()
  const end = customEndDate.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(start) || !/^\d{4}-\d{2}-\d{2}$/.test(end)) {
    return { error: "请选择有效的自定义起止日期。" }
  }
  const fromMs = Date.parse(`${start}T00:00:00+08:00`)
  const endDayMs = Date.parse(`${end}T00:00:00+08:00`)
  if (!Number.isFinite(fromMs) || !Number.isFinite(endDayMs) || endDayMs < fromMs) {
    return { error: "结束日期不能早于开始日期。" }
  }
  const toMs = endDayMs + 86_400_000
  return {
    window: {
      from: new Date(fromMs).toISOString(),
      to: new Date(toMs).toISOString(),
    },
  }
}

function parsePositiveDecimalID(value: string): string | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  if (!/^[1-9]\d{0,18}$/.test(trimmed)) return undefined
  return trimmed
}

export function buildUsageAuditFilters(
  state: UsageAuditFilterState,
): { filters: SiteOpsUsageAuditFilters } | { error: string } {
  const apiKeyID = state.apiKeyId.trim() ? parsePositiveDecimalID(state.apiKeyId) : undefined
  if (state.apiKeyId.trim() && !apiKeyID) {
    return { error: "API Key ID 必须为正整数。" }
  }
  const groupID = state.groupId.trim() ? parsePositiveDecimalID(state.groupId) : undefined
  if (state.groupId.trim() && !groupID) {
    return { error: "分组 ID 必须为正整数。" }
  }
  const ip = state.ip.trim()
  const ipRawExact = state.ipRawExact
  if (ip && new TextEncoder().encode(ip).length > 128) {
    return { error: "IP / CIDR 筛选内容过长。" }
  }
  if (ipRawExact && new TextEncoder().encode(ipRawExact).length > 128) {
    return { error: "原文 IP 筛选内容过长。" }
  }
  const model = state.model.trim()
  if ([...model].length > 256) {
    return { error: "模型筛选内容过长。" }
  }
  const ua = state.uaMode === "exact" ? state.ua : state.ua.trim()
  if (ua && [...ua].length > (state.uaMode === "exact" ? 2048 : 512)) {
    return { error: "UA 筛选内容过长。" }
  }

  const userIds = Array.from(new Set(state.users.map((u) => u.user_id).filter((v) => /^[1-9]\d{0,18}$/.test(v))))
  if (userIds.length > 500) {
    return { error: "单次最多筛选 500 位客户。" }
  }

  const filters: SiteOpsUsageAuditFilters = {}
  if (userIds.length > 0) filters.user_ids = userIds
  if (apiKeyID) filters.api_key_id = apiKeyID
  if (groupID) filters.group_id = groupID
  if (model) filters.model = model
  if (state.billingType === "0") filters.billing_type = 0
  if (state.billingType === "1") filters.billing_type = 1
  if (ipRawExact) {
    filters.ip_raw_exact = ipRawExact
  } else if (ip) {
    filters.ip = ip
  }
  if (ua) {
    if (state.uaMode === "exact") filters.ua_exact = ua
    else filters.ua = ua
  }
  if (state.clientFamily) filters.client_family = state.clientFamily

  return { filters }
}

export function countUsageAuditAdvancedFilters(state: UsageAuditFilterState): number {
  let count = 0
  if (state.apiKeyId.trim()) count++
  if (state.groupId.trim()) count++
  if (state.model.trim()) count++
  if (state.billingType !== "") count++
  return count
}

export function usageAuditUserDisplay(
  userId: string,
  user?: Pick<SiteOpsUsageAuditUser, "email" | "state">,
): { primary: string; secondary: string; state?: SiteOpsUsageAuditUser["state"] } {
  const idTag = `U#${userId}`
  if (user?.email) {
    return { primary: user.email, secondary: idTag, state: user.state }
  }
  if (user?.state === "pending") {
    return { primary: "邮箱待同步", secondary: idTag, state: user.state }
  }
  if (user?.state === "deleted") {
    return { primary: "已删除账户", secondary: idTag, state: user.state }
  }
  if (user?.state === "missing") {
    return { primary: "未找到账户", secondary: idTag, state: user.state }
  }
  return { primary: idTag, secondary: "" }
}

export function matchesUsageAuditDraft(
  draft: UsageAuditDraft | null | undefined,
  instance: { id: number; generation: number; cred_gen: number },
): draft is UsageAuditDraft {
  return Boolean(
    draft &&
      draft.instanceId === instance.id &&
      draft.generation === instance.generation &&
      draft.credGen === instance.cred_gen,
  )
}

/** 常规每分钟增量同步允许的实时尾差容忍窗口（2 分钟）。 */
export const USAGE_AUDIT_LIVE_TAIL_GRACE_MS = 2 * 60 * 1000

/**
 * 判断覆盖缺失是否属于真正需要提示/回填的缺口。
 * 若缺失区间仅有一段、紧贴查询窗口右端（window.to），且时长与上次同步距今均在 2 分钟容忍窗口内，
 * 则属于常规每分钟后台增量同步的实时尾差，不误报「存在未缓存时段」。
 */
export function hasMeaningfulUsageAuditGap(
  coverage: Pick<SiteOpsUsageAuditCoverage, "complete" | "missing_ranges"> | undefined,
  windowRange: SiteOpsUsageAuditWindow,
  lastSuccessAt?: string | null,
): boolean {
  if (!coverage || coverage.complete) return false
  const missing = coverage.missing_ranges
  if (missing.length === 0) return false
  if (missing.length > 1) return true

  const only = missing[0]
  const missFrom = Date.parse(only.from)
  const missTo = Date.parse(only.to)
  const winTo = Date.parse(windowRange.to)
  if (!Number.isFinite(missFrom) || !Number.isFinite(missTo) || !Number.isFinite(winTo)) {
    return true
  }

  const touchesWindowEnd = Math.abs(winTo - missTo) <= 1000
  const gapDuration = missTo - missFrom
  if (!touchesWindowEnd || gapDuration > USAGE_AUDIT_LIVE_TAIL_GRACE_MS) {
    return true
  }

  if (lastSuccessAt) {
    const syncedAt = Date.parse(lastSuccessAt)
    if (Number.isFinite(syncedAt) && winTo - syncedAt > USAGE_AUDIT_LIVE_TAIL_GRACE_MS) {
      return true
    }
  }
  return false
}

export function formatUsageAuditAPIKey(
  apiKeyId: string,
  apiKeyName?: string | null,
): { primary: string; idTag: string; full: string } {
  if (!apiKeyId || apiKeyId === "0") {
    return { primary: "未绑定 Key", idTag: "#0", full: "未绑定 Key (#0)" }
  }
  if (apiKeyName) {
    return { primary: apiKeyName, idTag: `#${apiKeyId}`, full: `${apiKeyName} (#${apiKeyId})` }
  }
  return { primary: `Key #${apiKeyId}`, idTag: "", full: `Key #${apiKeyId}` }
}
