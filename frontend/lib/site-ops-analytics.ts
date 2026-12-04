import type {
  SiteOpsAccountStatusItem,
  SiteOpsAccountsStatusResponse,
  SiteOpsAnalyticsMeta,
  SiteOpsAnalyticsUserRow,
  SiteOpsOverviewResponse,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditRecord,
  SiteOpsUsageAuditRequest,
  SiteOpsUsageAuditResponse,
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

export type UsageAuditLookup = { kind: "ip" | "ua"; value: string }
export type UsageAuditLocalFilter =
  | (UsageAuditLookup & { ambiguous?: boolean })
  | { kind: "client_family"; value: SiteOpsUsageAuditClientFamily }

export type UsageAuditSeed = { userId?: number; apiKeyId?: number; lookup?: UsageAuditLookup }

export interface UsageAuditForm {
  mode: "user" | "site"
  userId: string
  apiKeyId: string
  groupId: string
  preset: "today" | "7d" | "31d" | "custom"
  startDate: string
  endDate: string
  model: string
  billingType: "" | "0" | "1"
  ip: string
  ua: string
  uaMode: "substring" | "exact"
  clientFamily: "" | SiteOpsUsageAuditClientFamily
}

export function newUsageAuditForm(seed?: UsageAuditSeed): UsageAuditForm {
  return {
    mode: seed?.userId ? "user" : "site",
    userId: seed?.userId?.toString() ?? "",
    apiKeyId: seed?.apiKeyId?.toString() ?? "",
    groupId: "",
    preset: seed?.userId ? "7d" : "today",
    startDate: "",
    endDate: "",
    model: "",
    billingType: "",
    ip: seed?.lookup?.kind === "ip" ? seed.lookup.value : "",
    ua: seed?.lookup?.kind === "ua" ? seed.lookup.value : "",
    uaMode: seed?.lookup?.kind === "ua" ? "exact" : "substring",
    clientFamily: "",
  }
}

const auditDateFormatter = new Intl.DateTimeFormat("en", {
  timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit",
})

function auditPresetDates(now: Date, days: number) {
  const parts = auditDateFormatter.formatToParts(now)
  const part = (type: Intl.DateTimeFormatPartTypes) => parts.find((p) => p.type === type)?.value
  const end = new Date([part("year"), part("month"), part("day")].join("-") + "T00:00:00Z")
  const start = new Date(end)
  start.setUTCDate(start.getUTCDate() - days + 1)
  return { start_date: start.toISOString().slice(0, 10), end_date: end.toISOString().slice(0, 10) }
}

export function buildUsageAuditRequest(
  scope: Pick<SiteOpsUsageAuditRequest, "generation" | "cred_gen">,
  form: UsageAuditForm,
  now: Date,
): { request: SiteOpsUsageAuditRequest } | { error: string } {
  function positiveID(value: string): number | undefined {
    const number = Number(value)
    return /^\d+$/.test(value) && Number.isSafeInteger(number) && number > 0 ? number : undefined
  }
  const userID = form.mode === "user" ? positiveID(form.userId.trim()) : undefined
  const keyID = form.mode === "user" ? positiveID(form.apiKeyId.trim()) : undefined
  const groupID = positiveID(form.groupId.trim())
  if (form.mode === "user" && !userID) return { error: "请输入有效的用户 ID。" }
  if (form.mode === "user" && form.apiKeyId.trim() && !keyID) return { error: "请输入有效的 API Key ID。" }
  if (form.groupId.trim() && !groupID) return { error: "请输入有效的分组 ID。" }

  const days = form.preset === "31d" ? 31 : form.preset === "7d" ? 7 : 1
  const dates = form.preset === "custom"
    ? { start_date: form.startDate, end_date: form.endDate }
    : auditPresetDates(now, days)
  const width = (Date.parse(dates.end_date) - Date.parse(dates.start_date)) / 86400000 + 1
  const maxDays = form.mode === "user" ? 31 : 7
  if (!Number.isInteger(width) || width < 1 || width > maxDays) {
    return { error: "请选择有效的起止日期，最多 " + maxDays + " 个自然日。" }
  }
  const ua = form.uaMode === "exact" ? form.ua : form.ua.trim()
  if ([...ua].length > (form.uaMode === "exact" ? 2048 : 512)) return { error: "UA 筛选内容过长。" }
  if ([...form.model.trim()].length > 256 || new TextEncoder().encode(form.ip.trim()).length > 128) {
    return { error: "模型或 IP 筛选内容过长。" }
  }
  const request: SiteOpsUsageAuditRequest = {
    ...scope,
    ...dates,
    user_id: userID,
    api_key_id: keyID,
    group_id: groupID,
    billing_type: form.billingType === "" ? undefined : form.billingType === "0" ? 0 : 1,
    model: form.model.trim() || undefined,
    ip: form.ip.trim() || undefined,
    ua: form.uaMode === "substring" ? ua || undefined : undefined,
    ua_exact: form.uaMode === "exact" ? ua || undefined : undefined,
    client_family: form.clientFamily || undefined,
  }
  return { request }
}

export function nextUsageAuditRequest(
  request: SiteOpsUsageAuditRequest,
  result: Pick<SiteOpsUsageAuditResponse, "has_more" | "next_page" | "start_date" | "end_date">,
): SiteOpsUsageAuditRequest | undefined {
  if (!result.has_more || result.next_page === null) return undefined
  return { ...request, page: result.next_page, start_date: result.start_date, end_date: result.end_date }
}

export function filterUsageAuditRecords(records: SiteOpsUsageAuditRecord[], filter?: UsageAuditLocalFilter) {
  if (!filter) return records
  const field = filter.kind === "ip" ? "ip_address" : filter.kind === "ua" ? "user_agent" : "client_family"
  return records.filter((record) => record[field] === filter.value)
}

export function usageAuditUserLabel(userId: number, user?: Pick<SiteOpsAnalyticsUserRow, "email" | "email_masked">) {
  return user?.email || user?.email_masked || "U#" + userId
}
