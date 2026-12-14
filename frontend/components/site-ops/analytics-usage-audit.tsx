import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
} from "react"
import {
  AlertTriangle,
  BarChart3,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  ChevronsLeft,
  ChevronsRight,
  Clock3,
  Coins,
  Copy,
  Database,
  Fingerprint,
  Globe,
  Info,
  KeyRound,
  Layers,
  Loader2,
  MonitorSmartphone,
  Network,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldAlert,
  Sparkles,
  Users,
  X,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { ApiError } from "@/lib/api"
import { copyText } from "@/lib/clipboard"
import { decimal, formatTokens, money } from "@/lib/format"
import {
  formatUsageAuditAPIKey,
  hasMeaningfulUsageAuditGap,
  matchesUsageAuditDraft,
  newUsageAuditFilterState,
  resolveUsageAuditWindow,
  usageAuditClientLabels,
  usageAuditUserDisplay,
  type UsageAuditDraft,
  type UsageAuditPreset,
} from "@/lib/site-ops-analytics"
import {
  ensureSiteOpsUsageAuditSync,
  fetchSiteOpsUsageAuditBreakdown,
  fetchSiteOpsUsageAuditFilterOptions,
  fetchSiteOpsUsageAuditStatus,
  isSiteOpsAuthRequiredError,
  querySiteOpsUsageAudit,
  searchSiteOpsUsageAuditUsers,
} from "@/lib/site-ops-api"
import type {
  IPLocation,
  SiteOpsInstanceView,
  SiteOpsUsageAuditClientBucket,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditClue,
  SiteOpsUsageAuditDimension,
  SiteOpsUsageAuditFilterField,
  SiteOpsUsageAuditFilterOptionsResponse,
  SiteOpsUsageAuditFilters,
  SiteOpsUsageAuditIPBucket,
  SiteOpsUsageAuditItem,
  SiteOpsUsageAuditQueryResponse,
  SiteOpsUsageAuditStatusResponse,
  SiteOpsUsageAuditUABucket,
  SiteOpsUsageAuditUser,
  SiteOpsUsageAuditUserBucket,
  SiteOpsUsageAuditWindow,
} from "@/lib/site-ops-types"
import { analyticsTime } from "./analytics-lights-bar"
import { IPGeoDisplay, resolveIPMeta } from "./ip-geo-display"
import { UsageAuditAnomaliesPanel } from "./usage-audit-anomalies-panel"

type Props = {
  instance: Pick<SiteOpsInstanceView, "id" | "generation" | "cred_gen" | "enabled">
  readOnly?: boolean
  draft?: UsageAuditDraft | null
  onConsumeDraft?: (nonce: string) => void
  onComposeMail?: (userIds: number[], sourceLabel: string) => void
  onAuthRequired: () => void
}

interface AuditFilterFields {
  users: SiteOpsUsageAuditUser[]
  apiKeyId: string
  groupId: string
  model: string
  upstreamModel: string
  inboundEndpoint: string
  billingType: "" | "0" | "1"
  ip: string
  ipRawExact: string
  ipAmbiguous: boolean
  ua: string
  uaMode: "substring" | "exact" | "exclude"
  clientFamily: "" | SiteOpsUsageAuditClientFamily
}

interface AuditAppliedFilters extends AuditFilterFields {
  preset: UsageAuditPreset
  customStartDate: string
  customEndDate: string
}

interface ActiveQuerySpec {
  window: SiteOpsUsageAuditWindow
  filters: SiteOpsUsageAuditFilters
  page: number
  pageSize: number
  snapshot?: string
  silent?: boolean
  seq: number
}

interface ExtraBreakdowns {
  snapshot: string
  ip?: SiteOpsUsageAuditIPBucket[]
  ua?: SiteOpsUsageAuditUABucket[]
  client?: SiteOpsUsageAuditClientBucket[]
  user?: SiteOpsUsageAuditUserBucket[]
  clues?: SiteOpsUsageAuditClue[]
  ipMeta?: Record<string, IPLocation>
  pages: Partial<Record<SiteOpsUsageAuditDimension, number>>
}

const POLL_INTERVAL_MS = 3000
const DEFAULT_PAGE_SIZE = 50
const BREAKDOWN_PAGE_SIZE = 50
const PAGE_SIZE_OPTIONS = [20, 50, 100, 200] as const

const auditUAModes = {
  substring: { label: "包含关键词", placeholder: "UA 含此关键词" },
  exact: { label: "完全匹配", placeholder: "整段 UA 完全一致" },
  exclude: { label: "排除关键词", placeholder: "UA 不含此关键词" },
} satisfies Record<AuditFilterFields["uaMode"], { label: string; placeholder: string }>

const selectClass =
  "h-8 w-full min-w-0 rounded-md border border-input bg-background px-2.5 text-xs shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

const presets: ReadonlyArray<{ key: UsageAuditPreset; label: string }> = [
  { key: "today", label: "今日" },
  { key: "24h", label: "近 24 小时" },
  { key: "7d", label: "近 7 天" },
  { key: "30d", label: "近 30 天" },
  { key: "custom", label: "自定义" },
]

const familyDotCls: Partial<Record<SiteOpsUsageAuditClientFamily, string>> = {
  claude_code: "bg-amber-500",
  codex_cli: "bg-emerald-500",
  cursor: "bg-indigo-500",
  cherry_studio: "bg-sky-500",
  cline: "bg-violet-500",
  roo_code: "bg-violet-500",
  opencode: "bg-cyan-500",
  aider: "bg-violet-500",
  lobechat: "bg-sky-500",
  chatbox: "bg-sky-500",
  nextchat: "bg-sky-500",
  anthropic_sdk: "bg-orange-500",
  openai_sdk: "bg-orange-500",
  curl: "bg-rose-500",
  python_http: "bg-rose-500",
  go_http: "bg-rose-500",
  node_http: "bg-rose-500",
  browser: "bg-sky-500",
  other: "bg-rose-500",
  missing: "bg-rose-500",
}

function clientFamilyBadgeCls(family: SiteOpsUsageAuditClientFamily | string): string {
  switch (family) {
    case "claude_code":
      return "border-amber-500/35 bg-amber-500/12 text-amber-800 hover:bg-amber-500/20 dark:border-amber-400/35 dark:bg-amber-400/15 dark:text-amber-300"
    case "codex_cli":
      return "border-emerald-500/35 bg-emerald-500/12 text-emerald-800 hover:bg-emerald-500/20 dark:border-emerald-400/35 dark:bg-emerald-400/15 dark:text-emerald-300"
    case "cursor":
      return "border-indigo-500/35 bg-indigo-500/12 text-indigo-800 hover:bg-indigo-500/20 dark:border-indigo-400/35 dark:bg-indigo-400/15 dark:text-indigo-300"
    case "opencode":
      return "border-cyan-500/35 bg-cyan-500/12 text-cyan-800 hover:bg-cyan-500/20 dark:border-cyan-400/35 dark:bg-cyan-400/15 dark:text-cyan-300"
    case "cline":
    case "roo_code":
    case "aider":
      return "border-violet-500/35 bg-violet-500/12 text-violet-800 hover:bg-violet-500/20 dark:border-violet-400/35 dark:bg-violet-400/15 dark:text-violet-300"
    case "cherry_studio":
    case "lobechat":
    case "chatbox":
    case "nextchat":
    case "browser":
      return "border-sky-500/35 bg-sky-500/12 text-sky-800 hover:bg-sky-500/20 dark:border-sky-400/35 dark:bg-sky-400/15 dark:text-sky-300"
    case "anthropic_sdk":
    case "openai_sdk":
      return "border-orange-500/35 bg-orange-500/12 text-orange-800 hover:bg-orange-500/20 dark:border-orange-400/35 dark:bg-orange-400/15 dark:text-orange-300"
    default:
      // curl / python_http / go_http / node_http / other / missing
      return "border-rose-500/35 bg-rose-500/12 text-rose-800 hover:bg-rose-500/20 dark:border-rose-400/35 dark:bg-rose-400/15 dark:text-rose-300"
  }
}

const auditClientProducts = [
  { name: "Codex Desktop", pattern: /\bcodex[-_ ]desktop\b(?:\s*[/ ]\s*v?([0-9][^\s()]*))?/i },
  { name: "Codex VSCode", pattern: /\bcodex[-_ ]vscode\b(?:\s*[/ ]\s*v?([0-9][^\s()]*))?/i },
  { name: "Codex CLI", pattern: /\bcodex(?:[-_ ]cli(?:_rs)?)?\b(?:\s*[/ ]\s*v?([0-9][^\s()]*))?/i },
  { name: "Claude Code", pattern: /\bclaude[-_ ](?:code|cli)\b(?:\s*[/ ]\s*v?([0-9][^\s()]*))?/i },
] as const

function usageAuditClientDetails({ ua_raw, client_family, client_version }: SiteOpsUsageAuditItem) {
  const familyLabel = usageAuditClientLabels[client_family] ?? client_family
  // 同一 UA 可能同时出现 CLI 与 Desktop 标识，按 Desktop > VSCode > CLI 的优先级识别。
  const product = auditClientProducts.find((rule) => rule.pattern.test(ua_raw))
  const name = product?.name ?? familyLabel
  const version = (product ? product.pattern.exec(ua_raw)?.[1] : undefined) ?? client_version

  const platform = [
    { name: "iOS", pattern: /\b(?:iPhone|iPad|iPod|iOS)\b/i },
    { name: "Android", pattern: /\bAndroid\b/i },
    { name: "Windows", pattern: /\b(?:Windows(?:_NT)?|Win32|Win64)\b/i },
    { name: "macOS", pattern: /\b(?:Macintosh|Mac OS X|macOS|Darwin)\b/i },
    { name: "Linux", pattern: /\bLinux\b/i },
  ].find(({ pattern }) => pattern.test(ua_raw))?.name ?? ""

  const reportedArch = /\b(?:x86[_-]64|amd64|x64|arm64|aarch64|x86|i[3-6]86)\b/i.exec(ua_raw)?.[0].toLowerCase()
  const arch = reportedArch ?? /\b(?:Win64|WOW64)\b/i.exec(ua_raw)?.[0].toLowerCase()
  const architecture = /^(?:x86[_-]64|amd64|x64|win64|wow64)$/.test(arch ?? "") ? "x86_64" : arch
  return {
    label: version ? `${name} ${version}` : name,
    familyLabel,
    platformLabel: platform && architecture ? `${platform} · ${architecture}` : platform,
  }
}

type ChipTone = "emerald" | "indigo" | "sky" | "violet" | "amber"

const CHIP_TONE_CLASSES: Record<ChipTone, string> = {
  emerald:
    "border-emerald-500/40 bg-emerald-500/10 text-emerald-900 dark:border-emerald-400/35 dark:bg-emerald-400/15 dark:text-emerald-200",
  indigo:
    "border-indigo-500/40 bg-indigo-500/10 text-indigo-900 dark:border-indigo-400/35 dark:bg-indigo-400/15 dark:text-indigo-200",
  sky:
    "border-sky-500/40 bg-sky-500/10 text-sky-900 dark:border-sky-400/35 dark:bg-sky-400/15 dark:text-sky-200",
  violet:
    "border-violet-500/40 bg-violet-500/10 text-violet-900 dark:border-violet-400/35 dark:bg-violet-400/15 dark:text-violet-200",
  amber:
    "border-amber-500/40 bg-amber-500/10 text-amber-900 dark:border-amber-400/35 dark:bg-amber-400/15 dark:text-amber-200",
}

const reasonCodeLabels: Record<string, string> = {
  SITE_OPS_INSTANCE_DISABLED: "站点已停用",
  SITE_OPS_RATE_LIMITED: "上游触发限流（429），正在退避等待",
  SITE_OPS_UNAUTHORIZED: "上游凭据已失效（401），请更新 Admin Key",
  SITE_OPS_FORBIDDEN: "上游 Admin Key 缺少调用日志读取权限（403）",
  SITE_OPS_UNSUPPORTED_ROUTE: "上游站点版本不支持调用记录接口",
  SITE_OPS_DISABLED: "上游站点未开启运维接口",
  SITE_OPS_UPSTREAM_ERROR: "上游站点返回临时错误，等待自动重试",
  SITE_OPS_QUEUE_TIMEOUT: "上游请求队列繁忙超时，等待自动重试",
  SITE_OPS_ORIGIN_NOT_ALLOWED: "目标站点地址被安全策略拦截",
  SITE_OPS_REDIRECT_BLOCKED: "目标站点发生非法重定向",
  SITE_OPS_USAGE_AUDIT_PAGE_DRIFT: "上游分页发生漂移，正在重新核对当日数据",
  SITE_OPS_USAGE_AUDIT_INCOMPLETE: "所选时间窗尚未完全同步到本地缓存",
  SITE_OPS_USAGE_AUDIT_EXPIRED: "部分时段已超出本地日志保留期限",
}

const userStateLabels: Record<SiteOpsUsageAuditUser["state"], string> = {
  active: "",
  deleted: "已删除",
  missing: "未找到",
  pending: "待同步",
}

function errorCodeOf(error: unknown): string | undefined {
  const { body } = (error ?? {}) as Partial<ApiError>
  return (body as { code?: string } | undefined)?.code
}

function isAuthError(error: unknown): boolean {
  const { status } = (error ?? {}) as Partial<ApiError>
  return status === 401 || isSiteOpsAuthRequiredError(error)
}

function isSnapshotExpiredError(error: unknown): boolean {
  const { status } = (error ?? {}) as Partial<ApiError>
  return status === 409 && errorCodeOf(error) === "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED"
}

function usageAuditError(error: unknown): string {
  const { status } = (error ?? {}) as Partial<ApiError>
  const code = errorCodeOf(error)
  if (isAuthError(error)) return "调用排查需要管理员登录鉴权或本机直连访问。"
  if (code === "SITE_OPS_GENERATION_MISMATCH") return "站点实例配置或凭据已变更，请刷新站点后重新查看。"
  if (code === "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED") return "查询快照已过期，请重新查询。"
  if (code === "SITE_OPS_USAGE_AUDIT_MOVED") return "调用排查接口已升级，请刷新页面。"
  if (code === "SITE_OPS_INVALID_INPUT" || status === 400) return "筛选条件无效，请检查日期范围、ID 或 IP / CIDR 格式。"
  if (code === "SITE_OPS_INSTANCE_NOT_FOUND" || status === 404) return "找不到当前站点实例。"
  if (code === "SITE_OPS_UNSUPPORTED_ROUTE" || status === 501) return "上游站点版本不支持调用排查接口。"
  return "读取调用排查数据失败，请稍后重试。"
}

function reasonText(code?: string): string {
  if (!code) return ""
  return reasonCodeLabels[code] ?? code
}

function windowKeyOf(win: SiteOpsUsageAuditWindow): string {
  return `${win.from}|${win.to}`
}

function filterFingerprint(win: SiteOpsUsageAuditWindow, filters: SiteOpsUsageAuditFilters): string {
  return `${windowKeyOf(win)}::${JSON.stringify(filters)}`
}

function newExtendedFilterState(now = new Date()): AuditAppliedFilters {
  const base = newUsageAuditFilterState(now)
  return {
    ...base,
    upstreamModel: "",
    inboundEndpoint: "",
    ipAmbiguous: false,
  }
}

function stateFromDraft(draft: UsageAuditDraft): AuditAppliedFilters {
  const base = newExtendedFilterState()
  const users: SiteOpsUsageAuditUser[] = Array.from(new Set(draft.userIds ?? []))
    .filter((uid) => /^[1-9]\d{0,18}$/.test(uid))
    .map((uid) => ({ user_id: uid, email: "", state: "pending" }))
  return {
    ...base,
    preset: draft.preset ?? (users.length > 0 || draft.apiKeyId ? "7d" : "24h"),
    users,
    apiKeyId: draft.apiKeyId ?? "",
    ip: draft.ip ?? "",
    ipRawExact: draft.ipRawExact ?? "",
    ua: draft.uaExact ?? "",
    uaMode: draft.uaExact ? "exact" : "substring",
  }
}

function parsePositiveDecimalID(value: string): string | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  if (!/^[1-9]\d{0,18}$/.test(trimmed)) return undefined
  return trimmed
}

function buildAuditAPIFilters(
  state: AuditAppliedFilters,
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
  const upstreamModel = state.upstreamModel.trim()
  if ([...upstreamModel].length > 256) {
    return { error: "上游模型筛选内容过长。" }
  }
  const inboundEndpoint = state.inboundEndpoint.trim()
  if ([...inboundEndpoint].length > 256) {
    return { error: "入口路径筛选内容过长。" }
  }
  const ua = state.uaMode === "exact" ? state.ua : state.ua.trim()
  if (ua && [...ua].length > (state.uaMode === "exact" ? 2048 : 512)) {
    return { error: "UA 筛选内容过长。" }
  }
  const userIds = Array.from(
    new Set(state.users.map((u) => u.user_id).filter((v) => /^[1-9]\d{0,18}$/.test(v))),
  )
  if (userIds.length > 500) {
    return { error: "单次最多筛选 500 位客户。" }
  }

  const filters: SiteOpsUsageAuditFilters = {}
  if (userIds.length > 0) filters.user_ids = userIds
  if (apiKeyID) filters.api_key_id = apiKeyID
  if (groupID) filters.group_id = groupID
  if (model) filters.model = model
  if (upstreamModel) filters.upstream_model = upstreamModel
  if (inboundEndpoint) filters.inbound_endpoint = inboundEndpoint
  if (state.billingType === "0") filters.billing_type = 0
  if (state.billingType === "1") filters.billing_type = 1
  if (ipRawExact) {
    filters.ip_raw_exact = ipRawExact
  } else if (ip) {
    filters.ip = ip
  }
  if (state.ipAmbiguous) {
    filters.ip_ambiguous = true
  }
  if (ua) {
    if (state.uaMode === "exact") filters.ua_exact = ua
    else {
      filters.ua = ua
      if (state.uaMode === "exclude") filters.ua_exclude = true
    }
  }
  if (state.clientFamily) filters.client_family = state.clientFamily

  return { filters }
}

function mergeUserIntoMap(
  current: Record<string, SiteOpsUsageAuditUser>,
  incoming: SiteOpsUsageAuditUser[],
): Record<string, SiteOpsUsageAuditUser> {
  if (!incoming.length) return current
  let changed = false
  let next = current
  for (const user of incoming) {
    if (!user.user_id) continue
    const prev = next[user.user_id]
    const shouldReplace =
      !prev ||
      (!prev.email && Boolean(user.email)) ||
      (prev.email === user.email &&
        prev.state !== user.state &&
        (prev.state === "pending" || user.state !== "pending")) ||
      (Boolean(user.email) && prev.email !== user.email)
    if (shouldReplace) {
      if (!changed) {
        next = { ...current }
        changed = true
      }
      next[user.user_id] = user
    }
  }
  return next
}

function fallbackWindow(): SiteOpsUsageAuditWindow {
  const now = new Date()
  return {
    from: new Date(now.getTime() - 24 * 3_600_000).toISOString(),
    to: now.toISOString(),
  }
}

function useTransientCopy() {
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const timerRef = useRef<number | null>(null)
  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current)
    }
  }, [])
  const copy = useCallback(async (key: string, text: string) => {
    try {
      await copyText(text)
      setCopiedKey(key)
      if (timerRef.current !== null) window.clearTimeout(timerRef.current)
      timerRef.current = window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur))
      }, 1400)
    } catch {
      // ignore clipboard errors
    }
  }, [])
  return { copiedKey, copy }
}

export function AnalyticsUsageAudit({
  instance,
  readOnly = false,
  draft,
  onConsumeDraft,
  onComposeMail,
  onAuthRequired,
}: Props) {
  const { id, generation, cred_gen, enabled } = instance

  const [initialBootstrap] = useState(() => {
    const matched = matchesUsageAuditDraft(draft, instance)
    const state = matched ? stateFromDraft(draft) : newExtendedFilterState()
    const resolved = resolveUsageAuditWindow(state.preset, state.customStartDate, state.customEndDate, new Date())
    const win = "window" in resolved ? resolved.window : fallbackWindow()
    const built = buildAuditAPIFilters(state)
    const apiFilters = "filters" in built ? built.filters : {}
    return {
      matchedNonce: matched ? draft.nonce : null,
      state,
      spec: {
        window: win,
        filters: apiFilters,
        page: 1,
        pageSize: DEFAULT_PAGE_SIZE,
        seq: 1,
      } as ActiveQuerySpec,
    }
  })

  const [viewMode, setViewMode] = useState<"explore" | "anomalies">("explore")
  const [anomalyFlaggedCount, setAnomalyFlaggedCount] = useState<number | null>(null)

  // 单一真相源：仅存放已提交生效的条件
  const [appliedFilters, setAppliedFilters] = useState<AuditAppliedFilters>(initialBootstrap.state)
  const [activeSpec, setActiveSpec] = useState<ActiveQuerySpec>(initialBootstrap.spec)

  // 顶部自定义日期栏的独立草稿（不污染 appliedFilters）
  const [customEditorOpen, setCustomEditorOpen] = useState(initialBootstrap.state.preset === "custom")
  const [customStartDraft, setCustomStartDraft] = useState(initialBootstrap.state.customStartDate)
  const [customEndDraft, setCustomEndDraft] = useState(initialBootstrap.state.customEndDate)

  const [distributionsExpanded, setDistributionsExpanded] = useState(false)
  const [fullDataKey, setFullDataKey] = useState<string>("")

  const [queryData, setQueryData] = useState<SiteOpsUsageAuditQueryResponse>()
  const [syncStatus, setSyncStatus] = useState<SiteOpsUsageAuditStatusResponse>()
  const [extraBreakdowns, setExtraBreakdowns] = useState<ExtraBreakdowns | null>(null)
  const [loadingDim, setLoadingDim] = useState<Partial<Record<SiteOpsUsageAuditDimension, boolean>>>({})
  const [queryBusy, setQueryBusy] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [syncActionBusy, setSyncActionBusy] = useState(false)
  const [error, setError] = useState("")
  const [userDir, setUserDir] = useState<Record<string, SiteOpsUsageAuditUser>>({})
  const [dirResolveTick, setDirResolveTick] = useState(0)
  const [syncCheckTick, setSyncCheckTick] = useState(0)

  const { copiedKey, copy } = useTransientCopy()

  const authRef = useRef(onAuthRequired)
  const consumeRef = useRef(onConsumeDraft)
  useEffect(() => {
    authRef.current = onAuthRequired
    consumeRef.current = onConsumeDraft
  }, [onAuthRequired, onConsumeDraft])

  const consumedNonceRef = useRef<string | null>(initialBootstrap.matchedNonce)
  const ensuredWindowKeyRef = useRef<string>("")
  const lastQueriedSpecSeqRef = useRef<number>(0)
  const lastQueriedRevRef = useRef<string>("")
  const lastQueriedCompleteRef = useRef<boolean>(false)
  const pendingRefreshRevRef = useRef<string>("")
  const lastDirReadyRef = useRef<string | null>(null)
  const lastDirStateRef = useRef<string>("")
  const attemptedResolveRef = useRef<Set<string>>(new Set())
  const breakdownControllersRef = useRef<Partial<Record<SiteOpsUsageAuditDimension, AbortController>>>({})
  const ensureActionControllerRef = useRef<AbortController | null>(null)
  const userDirRef = useRef(userDir)
  useEffect(() => {
    userDirRef.current = userDir
  }, [userDir])

  // Consume initial draft on mount
  useEffect(() => {
    if (initialBootstrap.matchedNonce) {
      consumeRef.current?.(initialBootstrap.matchedNonce)
    }
  }, [initialBootstrap.matchedNonce])

  // Consume subsequent drafts delivered while mounted
  useEffect(() => {
    if (!matchesUsageAuditDraft(draft, instance)) return
    if (consumedNonceRef.current === draft.nonce) return
    consumedNonceRef.current = draft.nonce
    consumeRef.current?.(draft.nonce)

    const nextState = stateFromDraft(draft)
    const resolved = resolveUsageAuditWindow(nextState.preset, nextState.customStartDate, nextState.customEndDate, new Date())
    const win = "window" in resolved ? resolved.window : fallbackWindow()
    const built = buildAuditAPIFilters(nextState)
    const apiFilters = "filters" in built ? built.filters : {}
    setViewMode("explore")
    setAppliedFilters(nextState)
    setCustomEditorOpen(nextState.preset === "custom")
    setCustomStartDraft(nextState.customStartDate)
    setCustomEndDraft(nextState.customEndDate)
    setError("")
    ensuredWindowKeyRef.current = ""
    setActiveSpec((prev) => ({
      window: win,
      filters: apiFilters,
      page: 1,
      pageSize: prev.pageSize,
      seq: prev.seq + 1,
    }))
  }, [draft, instance])

  // Cleanup controllers on unmount
  useEffect(() => {
    const controllers = breakdownControllersRef.current
    return () => {
      for (const ctrl of Object.values(controllers)) ctrl?.abort()
      ensureActionControllerRef.current?.abort()
    }
  }, [])

  // Primary query effect driven by activeSpec
  useEffect(() => {
    if (viewMode !== "explore") return
    if (lastQueriedSpecSeqRef.current === activeSpec.seq) return
    const controller = new AbortController()
    const currentFp = filterFingerprint(activeSpec.window, activeSpec.filters)

    if (!activeSpec.snapshot) {
      for (const [dim, ctrl] of Object.entries(breakdownControllersRef.current)) {
        ctrl?.abort()
        delete breakdownControllersRef.current[dim as SiteOpsUsageAuditDimension]
      }
      setLoadingDim({})
    }

    if (activeSpec.silent) {
      setRefreshing(true)
    } else {
      setQueryBusy(true)
      setError("")
    }

    const payload = {
      generation,
      cred_gen,
      window: activeSpec.window,
      filters: activeSpec.filters,
      page: activeSpec.page,
      page_size: activeSpec.pageSize,
      snapshot: activeSpec.snapshot,
      scope: "full" as const,
    }

    async function runQuery() {
      let res: SiteOpsUsageAuditQueryResponse
      try {
        res = await querySiteOpsUsageAudit(id, payload, controller.signal)
      } catch (err) {
        if (controller.signal.aborted) return
        if (payload.snapshot && isSnapshotExpiredError(err)) {
          res = await querySiteOpsUsageAudit(
            id,
            { ...payload, snapshot: undefined },
            controller.signal,
          )
        } else {
          throw err
        }
      }
      if (controller.signal.aborted) return
      if (res.instance_id !== String(id) || res.generation !== generation || res.cred_gen !== cred_gen) {
        throw Object.assign(new Error("generation mismatch"), {
          status: 409,
          body: { code: "SITE_OPS_GENERATION_MISMATCH" },
        })
      }

      lastQueriedSpecSeqRef.current = activeSpec.seq
      lastQueriedRevRef.current = res.data_revision
      lastQueriedCompleteRef.current = res.coverage.complete
      pendingRefreshRevRef.current = ""

      const discoveredUsers: SiteOpsUsageAuditUser[] = [...(res.user_buckets?.items ?? [])]
      for (const clue of res.clues?.items ?? []) {
        if ("users" in clue && clue.users?.length) {
          discoveredUsers.push(...clue.users)
        }
      }
      if (discoveredUsers.length > 0) {
        setUserDir((prev) => mergeUserIntoMap(prev, discoveredUsers))
      }

      setQueryData(res)
      setFullDataKey(`${currentFp}::${res.data_revision}`)
      setExtraBreakdowns((prev) => (prev && prev.snapshot === res.snapshot ? prev : null))
      setError("")

      if (res.total_pages > 0 && res.page > res.total_pages) {
        setActiveSpec((prev) =>
          prev.seq === activeSpec.seq
            ? {
                ...prev,
                page: res.total_pages,
                snapshot: res.snapshot || undefined,
                silent: true,
                seq: prev.seq + 1,
              }
            : prev,
        )
      }
    }

    void runQuery()
      .catch((err) => {
        if (controller.signal.aborted) return
        if (isAuthError(err)) authRef.current()
        setError(usageAuditError(err))
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setQueryBusy(false)
          setRefreshing(false)
        }
      })

    return () => {
      controller.abort()
    }
  }, [viewMode, activeSpec, id, generation, cred_gen])

  // Check sync status whenever active window changes
  const activeWindowFrom = activeSpec.window.from
  const activeWindowTo = activeSpec.window.to
  useEffect(() => {
    const controller = new AbortController()
    const win: SiteOpsUsageAuditWindow = { from: activeWindowFrom, to: activeWindowTo }
    const wKey = windowKeyOf(win)

    async function checkStatus() {
      const res = await fetchSiteOpsUsageAuditStatus(
        id,
        { generation, cred_gen, window: win },
        controller.signal,
      )
      if (controller.signal.aborted) return
      lastDirReadyRef.current = res.directory.last_success_at
      lastDirStateRef.current = res.directory.state
      setSyncStatus(res)

      const hasRealGap = hasMeaningfulUsageAuditGap(res, win, res.last_success_at)
      if (enabled && hasRealGap && ensuredWindowKeyRef.current !== wKey) {
        ensuredWindowKeyRef.current = wKey
        const ensured = await ensureSiteOpsUsageAuditSync(
          id,
          { generation, cred_gen, window: win, recheck: false },
          controller.signal,
        )
        if (!controller.signal.aborted) {
          setSyncStatus(ensured)
        }
      }
    }

    void checkStatus().catch((err) => {
      if (controller.signal.aborted) return
      if (isAuthError(err)) authRef.current()
    })

    return () => {
      controller.abort()
    }
  }, [id, generation, cred_gen, enabled, activeWindowFrom, activeWindowTo, syncCheckTick])

  // Background polling while sync/backfill/directory is running
  const shouldPoll = Boolean(
    enabled &&
      syncStatus &&
      (syncStatus.status === "queued" ||
        syncStatus.status === "running" ||
        syncStatus.status === "retry_wait" ||
        syncStatus.status === "backoff" ||
        syncStatus.directory.state === "syncing"),
  )

  useEffect(() => {
    if (!shouldPoll) return
    let active = true
    let inFlight: AbortController | null = null
    const win: SiteOpsUsageAuditWindow = { from: activeWindowFrom, to: activeWindowTo }

    const pollOnce = async () => {
      if (!active || document.visibilityState !== "visible") return
      inFlight?.abort()
      const controller = new AbortController()
      inFlight = controller
      try {
        const res = await fetchSiteOpsUsageAuditStatus(
          id,
          { generation, cred_gen, window: win },
          controller.signal,
        )
        if (!active || controller.signal.aborted) return
        setSyncStatus(res)

        const dirProgressed =
          res.directory.last_success_at !== lastDirReadyRef.current ||
          (lastDirStateRef.current !== "ready" && res.directory.state === "ready")
        if (dirProgressed) {
          lastDirReadyRef.current = res.directory.last_success_at
          lastDirStateRef.current = res.directory.state
          attemptedResolveRef.current.clear()
          setDirResolveTick((t) => t + 1)
        }

        const revChanged =
          lastQueriedRevRef.current !== "" &&
          res.data_revision !== lastQueriedRevRef.current &&
          res.data_revision !== pendingRefreshRevRef.current
        const becameComplete =
          !lastQueriedCompleteRef.current &&
          res.complete &&
          pendingRefreshRevRef.current !== `complete:${res.data_revision}`

        if (revChanged || becameComplete) {
          pendingRefreshRevRef.current = revChanged ? res.data_revision : `complete:${res.data_revision}`
          setActiveSpec((prev) => ({
            ...prev,
            snapshot: undefined,
            silent: true,
            seq: prev.seq + 1,
          }))
        }
      } catch (err) {
        if (!active || controller.signal.aborted) return
        if (isAuthError(err)) authRef.current()
      }
    }

    const timer = window.setInterval(() => {
      void pollOnce()
    }, POLL_INTERVAL_MS)

    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        void pollOnce()
      }
    }
    document.addEventListener("visibilitychange", onVisibilityChange)

    return () => {
      active = false
      window.clearInterval(timer)
      document.removeEventListener("visibilitychange", onVisibilityChange)
      inFlight?.abort()
    }
  }, [shouldPoll, id, generation, cred_gen, activeWindowFrom, activeWindowTo])

  // Auto-resolve unknown/pending user_ids appearing in items or appliedFilters.users
  useEffect(() => {
    const needed = new Set<string>()
    for (const user of appliedFilters.users) {
      const known = userDirRef.current[user.user_id]
      if ((!known || (!known.email && known.state === "pending")) && !attemptedResolveRef.current.has(user.user_id)) {
        needed.add(user.user_id)
      }
    }
    if (queryData) {
      for (const item of queryData.items) {
        const known = userDirRef.current[item.user_id]
        if ((!known || (!known.email && known.state === "pending")) && !attemptedResolveRef.current.has(item.user_id)) {
          needed.add(item.user_id)
        }
      }
    }
    if (needed.size === 0) return

    const batch = Array.from(needed).slice(0, 200)
    for (const uid of batch) attemptedResolveRef.current.add(uid)

    const controller = new AbortController()
    void searchSiteOpsUsageAuditUsers(
      id,
      { generation, cred_gen, user_ids: batch, page: 1, page_size: batch.length },
      controller.signal,
    )
      .then((res) => {
        if (controller.signal.aborted) return
        if (res.items.length > 0) {
          setUserDir((prev) => mergeUserIntoMap(prev, res.items))
        }
      })
      .catch((err) => {
        if (controller.signal.aborted) return
        for (const uid of batch) attemptedResolveRef.current.delete(uid)
        if (isAuthError(err)) authRef.current()
      })

    return () => {
      controller.abort()
    }
  }, [queryData, appliedFilters.users, dirResolveTick, id, generation, cred_gen])

  const commitFilters = useCallback(
    (
      nextState: AuditAppliedFilters,
      opts?: { reanchorWindow?: boolean; resetEnsured?: boolean },
    ): boolean => {
      const built = buildAuditAPIFilters(nextState)
      if ("error" in built) {
        setError(built.error)
        return false
      }
      let nextWin = activeSpec.window
      if (opts?.reanchorWindow || nextState.preset === "custom") {
        const resolved = resolveUsageAuditWindow(
          nextState.preset,
          nextState.customStartDate,
          nextState.customEndDate,
          new Date(),
        )
        if ("error" in resolved) {
          setError(resolved.error)
          return false
        }
        nextWin = resolved.window
      }
      setAppliedFilters(nextState)
      setCustomStartDraft(nextState.customStartDate)
      setCustomEndDraft(nextState.customEndDate)
      if (nextState.preset !== "custom") {
        setCustomEditorOpen(false)
      }
      setError("")
      if (opts?.resetEnsured) {
        ensuredWindowKeyRef.current = ""
      }
      setActiveSpec((prev) => ({
        window: nextWin,
        filters: built.filters,
        page: 1,
        pageSize: prev.pageSize,
        snapshot: undefined,
        seq: prev.seq + 1,
      }))
      return true
    },
    [activeSpec.window],
  )

  const currentFullExpectedKey = queryData
    ? `${filterFingerprint(activeSpec.window, activeSpec.filters)}::${queryData.data_revision}`
    : ""
  const hasFullData = Boolean(queryData && fullDataKey !== "" && fullDataKey === currentFullExpectedKey)

  function handlePresetClick(preset: UsageAuditPreset) {
    if (preset === "custom") {
      setCustomStartDraft(appliedFilters.customStartDate)
      setCustomEndDraft(appliedFilters.customEndDate)
      setCustomEditorOpen(true)
      return
    }
    setCustomEditorOpen(false)
    const nextState: AuditAppliedFilters = { ...appliedFilters, preset }
    if (viewMode === "anomalies") {
      const resolved = resolveUsageAuditWindow(preset, nextState.customStartDate, nextState.customEndDate, new Date())
      if ("error" in resolved) {
        setError(resolved.error)
        return
      }
      setAppliedFilters(nextState)
      setError("")
      ensuredWindowKeyRef.current = ""
      setActiveSpec((prev) => ({
        ...prev,
        window: resolved.window,
        page: 1,
        snapshot: undefined,
        seq: prev.seq + 1,
      }))
      return
    }
    commitFilters(nextState, { reanchorWindow: true, resetEnsured: true })
  }

  function applyCustomWindow(startDate: string, endDate: string): boolean {
    const resolved = resolveUsageAuditWindow("custom", startDate, endDate, new Date())
    if ("error" in resolved) {
      setError(resolved.error)
      return false
    }
    const nextState: AuditAppliedFilters = {
      ...appliedFilters,
      preset: "custom",
      customStartDate: startDate,
      customEndDate: endDate,
    }
    if (viewMode === "anomalies") {
      setAppliedFilters(nextState)
      setCustomStartDraft(startDate)
      setCustomEndDraft(endDate)
      setCustomEditorOpen(true)
      setError("")
      ensuredWindowKeyRef.current = ""
      setActiveSpec((prev) => ({
        ...prev,
        window: resolved.window,
        page: 1,
        snapshot: undefined,
        seq: prev.seq + 1,
      }))
      return true
    }
    setCustomEditorOpen(true)
    return commitFilters(nextState, { reanchorWindow: true, resetEnsured: true })
  }

  function handleTopCustomSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    applyCustomWindow(customStartDraft, customEndDraft)
  }

  function handleJumpFromAnomaly(seed: { userId?: string; apiKeyId?: string; ip?: string }) {
    const fresh = newExtendedFilterState()
    const nextUsers: SiteOpsUsageAuditUser[] = seed.userId
      ? [userDirRef.current[seed.userId] ?? { user_id: seed.userId, email: "", state: "pending" }]
      : []
    const nextState: AuditAppliedFilters = {
      ...fresh,
      preset: appliedFilters.preset,
      customStartDate: appliedFilters.customStartDate,
      customEndDate: appliedFilters.customEndDate,
      users: nextUsers,
      apiKeyId: seed.apiKeyId ?? "",
      ip: seed.ip ?? "",
    }
    setViewMode("explore")
    commitFilters(nextState, { reanchorWindow: false })
  }

  function handleResetFilters() {
    const fresh = newExtendedFilterState()
    const nextState: AuditAppliedFilters = {
      ...fresh,
      preset: appliedFilters.preset,
      customStartDate: appliedFilters.customStartDate,
      customEndDate: appliedFilters.customEndDate,
    }
    commitFilters(nextState, { reanchorWindow: false })
  }

  async function handleSyncNow() {
    const shouldReanchor = appliedFilters.preset !== "custom"
    const resolved = shouldReanchor
      ? resolveUsageAuditWindow(
          appliedFilters.preset,
          appliedFilters.customStartDate,
          appliedFilters.customEndDate,
          new Date(),
        )
      : { window: activeSpec.window }
    if ("error" in resolved) {
      setError(resolved.error)
      return
    }
    const nextWin = resolved.window
    ensuredWindowKeyRef.current = windowKeyOf(nextWin)
    setError("")

    if (!enabled) {
      setSyncCheckTick((t) => t + 1)
      if (viewMode === "explore") {
        const built = buildAuditAPIFilters(appliedFilters)
        if ("error" in built) {
          setError(built.error)
          return
        }
        setActiveSpec((prev) => ({
          window: nextWin,
          filters: built.filters,
          page: 1,
          pageSize: prev.pageSize,
          snapshot: undefined,
          silent: Boolean(queryData),
          seq: prev.seq + 1,
        }))
      }
      return
    }

    // 整合「立即同步」与状态拉取：先同步一次，再根据最新状态/时间窗按需刷新一次查询，避免重复无快照请求
    ensureActionControllerRef.current?.abort()
    const controller = new AbortController()
    ensureActionControllerRef.current = controller
    setSyncActionBusy(true)
    try {
      const res = await ensureSiteOpsUsageAuditSync(
        id,
        { generation, cred_gen, window: nextWin, recheck: false },
        controller.signal,
      )
      if (controller.signal.aborted) return
      setSyncStatus(res)

      const windowShifted = windowKeyOf(nextWin) !== windowKeyOf(activeSpec.window)
      const revChanged = res.data_revision !== lastQueriedRevRef.current

      if (viewMode === "explore") {
        if (windowShifted || revChanged || !queryData) {
          const built = buildAuditAPIFilters(appliedFilters)
          if ("error" in built) {
            setError(built.error)
            return
          }
          pendingRefreshRevRef.current = res.data_revision
          setActiveSpec((prev) => ({
            window: nextWin,
            filters: built.filters,
            page: windowShifted ? 1 : prev.page,
            pageSize: prev.pageSize,
            snapshot: undefined,
            silent: Boolean(queryData),
            seq: prev.seq + 1,
          }))
        }
      } else if (windowShifted) {
        setActiveSpec((prev) => ({
          ...prev,
          window: nextWin,
          page: 1,
          snapshot: undefined,
          seq: prev.seq + 1,
        }))
      }
    } catch (err) {
      if (controller.signal.aborted) return
      if (isAuthError(err)) authRef.current()
      setError(usageAuditError(err))
    } finally {
      if (ensureActionControllerRef.current === controller) {
        ensureActionControllerRef.current = null
      }
      setSyncActionBusy(false)
    }
  }

  function handlePageChange(nextPage: number) {
    if (!queryData || !hasFullData || nextPage < 1 || nextPage > Math.max(queryData.total_pages, 1) || nextPage === queryData.page) {
      return
    }
    setActiveSpec((prev) => ({
      ...prev,
      page: nextPage,
      snapshot: queryData.snapshot || undefined,
      silent: false,
      seq: prev.seq + 1,
    }))
  }

  function handlePageSizeChange(nextSize: number) {
    if (nextSize === activeSpec.pageSize) return
    setActiveSpec((prev) => ({
      ...prev,
      page: 1,
      pageSize: nextSize,
      snapshot: (hasFullData && queryData?.snapshot) || undefined,
      silent: false,
      seq: prev.seq + 1,
    }))
  }

  const handleLoadMoreBreakdown = useCallback(
    async (dimension: SiteOpsUsageAuditDimension) => {
      if (!queryData?.snapshot) return
      const snap = queryData.snapshot
      const basePage =
        dimension === "ip"
          ? queryData.ip_buckets
          : dimension === "ua"
            ? queryData.ua_buckets
            : dimension === "client"
              ? queryData.client_buckets
              : dimension === "user"
                ? queryData.user_buckets
                : queryData.clues
      if (!basePage) return
      const currentLoadedPage =
        extraBreakdowns?.snapshot === snap
          ? (extraBreakdowns.pages[dimension] ?? basePage.page)
          : basePage.page
      if (currentLoadedPage >= basePage.total_pages) return

      breakdownControllersRef.current[dimension]?.abort()
      const controller = new AbortController()
      breakdownControllersRef.current[dimension] = controller
      setLoadingDim((prev) => ({ ...prev, [dimension]: true }))

      try {
        const nextPage = await fetchSiteOpsUsageAuditBreakdown<unknown>(
          id,
          {
            generation,
            cred_gen,
            snapshot: snap,
            dimension,
            page: currentLoadedPage + 1,
            page_size: BREAKDOWN_PAGE_SIZE,
          },
          controller.signal,
        )
        if (controller.signal.aborted) return

        if (dimension === "user") {
          setUserDir((prev) => mergeUserIntoMap(prev, nextPage.items as SiteOpsUsageAuditUserBucket[]))
        } else if (dimension === "clues") {
          const clueUsers: SiteOpsUsageAuditUser[] = []
          for (const c of nextPage.items as SiteOpsUsageAuditClue[]) {
            if ("users" in c && c.users?.length) clueUsers.push(...c.users)
          }
          if (clueUsers.length) setUserDir((prev) => mergeUserIntoMap(prev, clueUsers))
        }

        setExtraBreakdowns((prev) => {
          const base: ExtraBreakdowns = prev && prev.snapshot === snap ? prev : { snapshot: snap, pages: {} }
          const existing = (base[dimension] as unknown[] | undefined) ?? []
          const nextIPMeta = nextPage.ip_meta
            ? { ...(base.ipMeta ?? {}), ...nextPage.ip_meta }
            : base.ipMeta
          return {
            ...base,
            [dimension]: [...existing, ...nextPage.items],
            ipMeta: nextIPMeta,
            pages: { ...base.pages, [dimension]: nextPage.page },
          }
        })
      } catch (err) {
        if (controller.signal.aborted) return
        if (isSnapshotExpiredError(err)) {
          setActiveSpec((prev) => ({
            ...prev,
            snapshot: undefined,
            silent: true,
            seq: prev.seq + 1,
          }))
          return
        }
        if (isAuthError(err)) authRef.current()
        setError(usageAuditError(err))
      } finally {
        if (breakdownControllersRef.current[dimension] === controller) {
          delete breakdownControllersRef.current[dimension]
        }
        setLoadingDim((prev) => ({ ...prev, [dimension]: false }))
      }
    },
    [queryData, extraBreakdowns, id, generation, cred_gen],
  )

  // 基于 appliedFilters 的精准单维度切换（不夹带任何未提交草稿）
  function toggleUserFilter(user: SiteOpsUsageAuditUser) {
    setUserDir((prev) => mergeUserIntoMap(prev, [user]))
    const exists = appliedFilters.users.some((u) => u.user_id === user.user_id)
    const nextUsers = exists
      ? appliedFilters.users.filter((u) => u.user_id !== user.user_id)
      : [...appliedFilters.users, user]
    commitFilters({ ...appliedFilters, users: nextUsers })
  }

  function focusSingleUser(user: SiteOpsUsageAuditUser) {
    setUserDir((prev) => mergeUserIntoMap(prev, [user]))
    const alreadyOnly =
      appliedFilters.users.length === 1 && appliedFilters.users[0].user_id === user.user_id
    commitFilters({ ...appliedFilters, users: alreadyOnly ? [] : [user] })
  }

  function toggleIPFilter(ip: string, rawExact = false) {
    if (rawExact) {
      const same = appliedFilters.ipRawExact === ip
      commitFilters({ ...appliedFilters, ip: "", ipRawExact: same ? "" : ip })
    } else {
      const same = !appliedFilters.ipRawExact && appliedFilters.ip.trim() === ip
      commitFilters({ ...appliedFilters, ipRawExact: "", ip: same ? "" : ip })
    }
  }

  function toggleUAExactFilter(uaRaw: string) {
    const same = appliedFilters.uaMode === "exact" && appliedFilters.ua === uaRaw
    commitFilters({
      ...appliedFilters,
      ua: same ? "" : uaRaw,
      uaMode: same ? "substring" : "exact",
    })
  }

  function toggleClientFamilyFilter(family: SiteOpsUsageAuditClientFamily) {
    const same = appliedFilters.clientFamily === family
    commitFilters({ ...appliedFilters, clientFamily: same ? "" : family })
  }

  function toggleAPIKeyFilter(apiKeyId: string) {
    const same = appliedFilters.apiKeyId.trim() === apiKeyId
    commitFilters({ ...appliedFilters, apiKeyId: same ? "" : apiKeyId })
  }

  function toggleModelFilter(model: string) {
    const same = appliedFilters.model.trim() === model
    commitFilters({ ...appliedFilters, model: same ? "" : model })
  }

  function toggleUpstreamModelFilter(upstreamModel: string) {
    const same = appliedFilters.upstreamModel.trim() === upstreamModel
    commitFilters({ ...appliedFilters, upstreamModel: same ? "" : upstreamModel })
  }

  function toggleInboundEndpointFilter(endpoint: string) {
    const same = appliedFilters.inboundEndpoint.trim() === endpoint
    commitFilters({ ...appliedFilters, inboundEndpoint: same ? "" : endpoint })
  }

  function sitewideLookup(kind: "ip" | "ua", value: string) {
    if (kind === "ip") {
      commitFilters({
        ...appliedFilters,
        users: [],
        apiKeyId: "",
        ip: value,
        ipRawExact: "",
      })
    } else {
      commitFilters({
        ...appliedFilters,
        users: [],
        apiKeyId: "",
        ua: value,
        uaMode: "exact",
      })
    }
  }

  function clearUserAndKeyForSitewide() {
    commitFilters({
      ...appliedFilters,
      users: [],
      apiKeyId: "",
    })
  }

  // Merged breakdown arrays & ip_meta for current snapshot
  const activeExtra = queryData && extraBreakdowns?.snapshot === queryData.snapshot ? extraBreakdowns : null
  const mergedIPMeta = useMemo(() => {
    const base = queryData?.ip_meta
    const extra = activeExtra?.ipMeta
    if (!base && !extra) return undefined
    if (!extra) return base
    if (!base) return extra
    return { ...base, ...extra }
  }, [queryData?.ip_meta, activeExtra?.ipMeta])

  const ipBuckets = useMemo(
    () => (queryData ? [...(queryData.ip_buckets?.items ?? []), ...(activeExtra?.ip ?? [])] : []),
    [queryData, activeExtra],
  )
  const uaBuckets = useMemo(
    () => (queryData ? [...(queryData.ua_buckets?.items ?? []), ...(activeExtra?.ua ?? [])] : []),
    [queryData, activeExtra],
  )
  const clientBuckets = useMemo(
    () => (queryData ? [...(queryData.client_buckets?.items ?? []), ...(activeExtra?.client ?? [])] : []),
    [queryData, activeExtra],
  )
  const userBuckets = useMemo(
    () => (queryData ? [...(queryData.user_buckets?.items ?? []), ...(activeExtra?.user ?? [])] : []),
    [queryData, activeExtra],
  )
  const clueItems = useMemo(
    () => (queryData ? [...(queryData.clues?.items ?? []), ...(activeExtra?.clues ?? [])] : []),
    [queryData, activeExtra],
  )

  // 所有激活态与 Chips 严格读取 appliedFilters（单一真相源）
  const hasScopedUserOrKey = appliedFilters.users.length > 0 || appliedFilters.apiKeyId.trim() !== ""
  const hasTraceDimension =
    appliedFilters.ip.trim() !== "" ||
    appliedFilters.ipRawExact !== "" ||
    appliedFilters.ipAmbiguous ||
    appliedFilters.ua !== "" ||
    appliedFilters.clientFamily !== ""
  const hasModelDimension =
    appliedFilters.model.trim() !== "" ||
    appliedFilters.upstreamModel.trim() !== "" ||
    appliedFilters.inboundEndpoint.trim() !== ""
  const groupBillingActive = appliedFilters.groupId.trim() !== "" || appliedFilters.billingType !== ""
  const hasAnyFilter =
    hasScopedUserOrKey ||
    hasTraceDimension ||
    hasModelDimension ||
    groupBillingActive

  const effectiveCoverage = syncStatus ?? queryData?.coverage
  const hasRealMissingGap = hasMeaningfulUsageAuditGap(
    effectiveCoverage,
    activeSpec.window,
    syncStatus?.last_success_at,
  )
  const isEffectivelySynced = Boolean(effectiveCoverage && !hasRealMissingGap)

  const summary = hasFullData ? queryData?.summary : undefined
  const cluesCount = queryData?.clues?.total ?? 0
  const isQueryLoading = queryBusy || refreshing

  return (
    <div className="min-w-0 space-y-3.5 text-sm">
      {/* 1. 顶部紧凑时间窗 + 同步状态条 */}
      <section aria-label="调用排查控制栏" className="space-y-2.5 rounded-xl border bg-card px-4 py-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <div
              className="inline-flex rounded-lg bg-muted p-0.5"
              role="tablist"
              aria-label="调用排查视图切换"
            >
              <button
                type="button"
                role="tab"
                aria-selected={viewMode === "explore"}
                onClick={() => setViewMode("explore")}
                className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1 text-xs font-medium transition-all ${
                  viewMode === "explore"
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                <Search className="size-3.5" />
                调用明细与分布
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={viewMode === "anomalies"}
                onClick={() => setViewMode("anomalies")}
                className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1 text-xs font-medium transition-all ${
                  viewMode === "anomalies"
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                <ShieldAlert className="size-3.5" />
                异常用户分析
                {anomalyFlaggedCount !== null && anomalyFlaggedCount > 0 && (
                  <Badge
                    variant="outline"
                    className="ml-0.5 h-5 border-destructive/40 bg-destructive/10 px-1.5 font-mono text-xs text-destructive tabular-nums"
                  >
                    {anomalyFlaggedCount}
                  </Badge>
                )}
              </button>
            </div>

            <div
              className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-muted/70 p-0.5"
              role="group"
              aria-label="排查时间窗"
            >
              {presets.map((p) => {
                const active = p.key === "custom" ? customEditorOpen || appliedFilters.preset === "custom" : !customEditorOpen && appliedFilters.preset === p.key
                return (
                  <button
                    key={p.key}
                    type="button"
                    aria-pressed={active}
                    onClick={() => handlePresetClick(p.key)}
                    className={`rounded-md px-2.5 py-1 text-xs font-medium transition-all ${
                      active
                        ? "bg-background text-foreground shadow-xs"
                        : "text-muted-foreground hover:text-foreground"
                    }`}
                  >
                    {p.label}
                  </button>
                )
              })}
            </div>

            {customEditorOpen && (
              <form
                onSubmit={handleTopCustomSubmit}
                className="flex flex-wrap items-center gap-1.5"
              >
                <Input
                  type="date"
                  aria-label="开始日期"
                  required
                  className="h-8 w-36 font-mono text-xs"
                  value={customStartDraft}
                  onChange={(e) => setCustomStartDraft(e.target.value)}
                />
                <span className="text-xs text-muted-foreground">至</span>
                <Input
                  type="date"
                  aria-label="结束日期"
                  required
                  className="h-8 w-36 font-mono text-xs"
                  value={customEndDraft}
                  onChange={(e) => setCustomEndDraft(e.target.value)}
                />
                <Button type="submit" size="sm" variant="secondary" className="h-8 px-2.5 text-xs">
                  应用
                </Button>
              </form>
            )}
          </div>

          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-8 gap-1.5 bg-background px-3 text-xs"
            disabled={refreshing || queryBusy || syncActionBusy}
            onClick={() => void handleSyncNow()}
          >
            <RefreshCw
              className={`size-3.5 ${
                refreshing ||
                queryBusy ||
                syncActionBusy ||
                syncStatus?.status === "running" ||
                syncStatus?.status === "queued"
                  ? "animate-spin"
                  : ""
              }`}
            />
            立即同步
          </Button>
        </div>

        <AuditSyncStatusStrip
          enabled={enabled}
          windowRange={activeSpec.window}
          status={syncStatus}
          coverage={effectiveCoverage}
          hasRealGap={hasRealMissingGap}
        />
      </section>

      {viewMode === "anomalies" ? (
        <UsageAuditAnomaliesPanel
          instance={instance}
          readOnly={readOnly}
          windowRange={activeSpec.window}
          syncDataRevision={syncStatus?.data_revision}
          coverageComplete={isEffectivelySynced}
          onJumpToLogs={handleJumpFromAnomaly}
          onComposeMail={onComposeMail}
          onSummaryChange={setAnomalyFlaggedCount}
          onAuthRequired={onAuthRequired}
        />
      ) : (
        <>
          {error && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-4 py-3 text-xs text-destructive"
            >
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {!queryData && queryBusy && (
            <div className="flex items-center justify-center gap-2 rounded-xl border bg-card py-16 text-sm text-muted-foreground">
              <Loader2 className="size-4 animate-spin text-primary" />
              正在从本地缓存加载调用记录…
            </div>
          )}

          {queryData && (
            <>
              {/* 2. 四张带语义色标识的 KPI 卡 */}
              <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
                {/* 卡 1：调用 / 费用（靛蓝 indigo） */}
                <div className="rounded-xl border border-indigo-500/25 bg-card px-4 py-3.5 shadow-2xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-indigo-700 dark:text-indigo-300">
                      命中调用 / 费用
                    </span>
                    <span className="inline-flex size-7 items-center justify-center rounded-lg bg-indigo-500/12 text-indigo-600 dark:text-indigo-300">
                      <Coins className="size-4" />
                    </span>
                  </div>
                  <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                    {summary?.requests.toLocaleString() ?? "—"}{" "}
                    <span className="text-xs font-normal text-muted-foreground">次</span>
                  </p>
                  <p className="mt-1 font-mono text-xs text-muted-foreground tabular-nums">
                    实际消耗{" "}
                    <strong className="font-medium text-foreground">
                      {summary ? money(summary.actual_cost, { precise: true }) : "—"}
                    </strong>
                  </p>
                </div>

                {/* 卡 2：独立 IP（青蓝 sky） */}
                <div className="rounded-xl border border-sky-500/25 bg-card px-4 py-3.5 shadow-2xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-sky-700 dark:text-sky-300">
                      独立单一 IP
                    </span>
                    <span className="inline-flex size-7 items-center justify-center rounded-lg bg-sky-500/12 text-sky-600 dark:text-sky-300">
                      <Network className="size-4" />
                    </span>
                  </div>
                  <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                    {summary?.unique_ips.toLocaleString() ?? "—"}{" "}
                    <span className="text-xs font-normal text-muted-foreground">个</span>
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground tabular-nums">
                    多跳/非单 IP {summary?.ambiguous_ip_records.toLocaleString() ?? "—"} · 缺失{" "}
                    {summary?.missing_ip_records.toLocaleString() ?? "—"}
                  </p>
                </div>

                {/* 卡 3：客户端 / UA（紫罗兰 violet） */}
                <div className="rounded-xl border border-violet-500/25 bg-card px-4 py-3.5 shadow-2xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-violet-700 dark:text-violet-300">
                      客户端 / User-Agent
                    </span>
                    <span className="inline-flex size-7 items-center justify-center rounded-lg bg-violet-500/12 text-violet-600 dark:text-violet-300">
                      <Fingerprint className="size-4" />
                    </span>
                  </div>
                  <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                    {summary?.unique_user_agents.toLocaleString() ?? "—"}{" "}
                    <span className="text-xs font-normal text-muted-foreground">种 UA</span>
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground tabular-nums">
                    {summary?.unique_client_families ?? "—"} 类客户端 · 缺失{" "}
                    {summary?.missing_ua_records.toLocaleString() ?? "—"}
                  </p>
                </div>

                {/* 卡 4：涉及客户 / Token（翠绿 emerald） */}
                <div className="rounded-xl border border-emerald-500/25 bg-card px-4 py-3.5 shadow-2xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-emerald-700 dark:text-emerald-300">
                      涉及客户 / Token
                    </span>
                    <span className="inline-flex size-7 items-center justify-center rounded-lg bg-emerald-500/12 text-emerald-600 dark:text-emerald-300">
                      <Users className="size-4" />
                    </span>
                  </div>
                  <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                    {summary?.unique_users.toLocaleString() ?? "—"}{" "}
                    <span className="text-xs font-normal text-muted-foreground">位</span>
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground tabular-nums">
                    总计 {summary ? `${formatTokens(summary.total_tokens)} (${summary.total_tokens.toLocaleString()})` : "—"}
                  </p>
                </div>
              </div>

              <section
                aria-label="分布排行与排查线索"
                className="overflow-hidden rounded-xl border border-primary/35 bg-card"
              >
                <button
                  type="button"
                  aria-expanded={distributionsExpanded}
                  onClick={() => setDistributionsExpanded((expanded) => !expanded)}
                  className="grid w-full grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1.5 bg-primary/10 px-4 py-3 text-left transition-colors hover:bg-primary/15 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring sm:grid-cols-[1fr_auto_auto]"
                >
                  <span className="flex items-center gap-2 text-sm font-semibold text-primary">
                    <BarChart3 aria-hidden="true" className="size-4 shrink-0" />
                    {distributionsExpanded ? "收起分布排行与排查线索" : "查看分布排行与排查线索"}
                  </span>
                  <ChevronDown
                    aria-hidden="true"
                    className={`col-start-2 row-start-1 size-4 shrink-0 text-primary transition-transform sm:col-start-3 ${distributionsExpanded ? "rotate-180" : ""}`}
                  />
                  {hasFullData && (
                    <span className="col-span-2 flex flex-wrap items-center gap-x-3 gap-y-1 pl-6 text-xs text-muted-foreground tabular-nums sm:col-span-1 sm:col-start-2 sm:row-start-1 sm:pl-0">
                      <span>IP {queryData.ip_buckets.total.toLocaleString()}</span>
                      <span>客户端 {queryData.client_buckets.total.toLocaleString()}</span>
                      <span>客户 {queryData.user_buckets.total.toLocaleString()}</span>
                      <span className={cluesCount > 0 ? "font-medium text-amber-700 dark:text-amber-300" : ""}>
                        线索 {cluesCount.toLocaleString()}
                      </span>
                    </span>
                  )}
                </button>

                {distributionsExpanded && (
                  <div className="space-y-3 border-t bg-muted/10 p-3.5">
                    {!hasFullData ? (
                      <div className="flex items-center justify-center gap-2 py-10 text-xs text-muted-foreground">
                        {isQueryLoading ? (
                          <>
                            <Loader2 className="size-4 animate-spin text-primary" />
                            正在加载分布排行与排查线索…
                          </>
                        ) : "暂无当前筛选条件的分布数据"}
                      </div>
                    ) : (
                      <>
                        {clueItems.length > 0 && (
                          <AuditCluesSection
                            clues={clueItems}
                            total={queryData.clues?.total ?? clueItems.length}
                            userDir={userDir}
                            ipMeta={mergedIPMeta}
                            loadingMore={Boolean(loadingDim.clues)}
                            onLoadMore={() => void handleLoadMoreBreakdown("clues")}
                            onFilterIP={(ip) => toggleIPFilter(ip, false)}
                            onSiteLookupIP={(ip) => sitewideLookup("ip", ip)}
                            onFilterKey={toggleAPIKeyFilter}
                            onPickUser={focusSingleUser}
                          />
                        )}

                        <div className="grid gap-3 lg:grid-cols-2">
                          <RankCard
                            title="IP 地址分布"
                            icon={Network}
                            emptyText="所选窗口内无单一合法 IP 记录"
                            totalRequests={Math.max(queryData.summary?.requests ?? 0, 1)}
                            totalCount={queryData.ip_buckets?.total ?? 0}
                            loadingMore={Boolean(loadingDim.ip)}
                            onLoadMore={
                              ipBuckets.length < (queryData.ip_buckets?.total ?? 0)
                                ? () => void handleLoadMoreBreakdown("ip")
                                : undefined
                            }
                            rows={ipBuckets.map((b) => {
                              const active = !appliedFilters.ipRawExact && appliedFilters.ip.trim() === b.ip
                              const ipLoc = resolveIPMeta(mergedIPMeta, b.ip, b.ip_raw)
                              return {
                                id: b.ip,
                                label: b.ip,
                                subLabel: b.ip_raw && b.ip_raw !== b.ip ? `原始: ${b.ip_raw}` : undefined,
                                extraContent: ipLoc ? (
                                  <IPGeoDisplay location={ipLoc} variant="inline" className="mt-1" />
                                ) : undefined,
                                mono: true,
                                requests: b.requests,
                                cost: b.actual_cost,
                                active,
                                copyText: b.ip_raw || b.ip,
                                onSelect: () => toggleIPFilter(b.ip, false),
                                onSiteLookup: () => sitewideLookup("ip", b.ip),
                              }
                            })}
                            copiedKey={copiedKey}
                            onCopy={copy}
                          />

                          <RankCard
                            title="客户端家族分布"
                            icon={MonitorSmartphone}
                            emptyText="所选窗口内暂无客户端数据"
                            totalRequests={Math.max(queryData.summary?.requests ?? 0, 1)}
                            totalCount={queryData.client_buckets?.total ?? 0}
                            loadingMore={Boolean(loadingDim.client)}
                            onLoadMore={
                              clientBuckets.length < (queryData.client_buckets?.total ?? 0)
                                ? () => void handleLoadMoreBreakdown("client")
                                : undefined
                            }
                            rows={clientBuckets.map((b) => {
                              const active = appliedFilters.clientFamily === b.client_family
                              return {
                                id: b.client_family,
                                label: usageAuditClientLabels[b.client_family] ?? b.client_family,
                                dotClass: familyDotCls[b.client_family] ?? "bg-primary",
                                requests: b.requests,
                                cost: b.actual_cost,
                                active,
                                onSelect: () => toggleClientFamilyFilter(b.client_family),
                              }
                            })}
                            copiedKey={copiedKey}
                            onCopy={copy}
                          />

                          <RankCard
                            title="User-Agent 原值分布"
                            icon={Fingerprint}
                            emptyText="所选窗口内无上报 User-Agent"
                            totalRequests={Math.max(queryData.summary?.requests ?? 0, 1)}
                            totalCount={queryData.ua_buckets?.total ?? 0}
                            loadingMore={Boolean(loadingDim.ua)}
                            onLoadMore={
                              uaBuckets.length < (queryData.ua_buckets?.total ?? 0)
                                ? () => void handleLoadMoreBreakdown("ua")
                                : undefined
                            }
                            rows={uaBuckets.map((b) => {
                              const active = appliedFilters.uaMode === "exact" && appliedFilters.ua === b.ua_raw
                              const famLabel = usageAuditClientLabels[b.client_family] ?? b.client_family
                              return {
                                id: b.ua_raw,
                                label: b.ua_raw,
                                subLabel: `${famLabel}${b.client_version ? " " + b.client_version : ""}`,
                                mono: true,
                                requests: b.requests,
                                cost: b.actual_cost,
                                active,
                                copyText: b.ua_raw,
                                onSelect: () => toggleUAExactFilter(b.ua_raw),
                                onSiteLookup: () => sitewideLookup("ua", b.ua_raw),
                              }
                            })}
                            copiedKey={copiedKey}
                            onCopy={copy}
                          />

                          <RankCard
                            title="命中客户分布"
                            icon={Layers}
                            emptyText="所选窗口内无命中客户"
                            totalRequests={Math.max(queryData.summary?.requests ?? 0, 1)}
                            totalCount={queryData.user_buckets?.total ?? 0}
                            loadingMore={Boolean(loadingDim.user)}
                            onLoadMore={
                              userBuckets.length < (queryData.user_buckets?.total ?? 0)
                                ? () => void handleLoadMoreBreakdown("user")
                                : undefined
                            }
                            rows={userBuckets.map((b) => {
                              const resolved = userDir[b.user_id] ?? b
                              const display = usageAuditUserDisplay(b.user_id, resolved)
                              const active = appliedFilters.users.some((u) => u.user_id === b.user_id)
                              const stateNote =
                                display.state && userStateLabels[display.state]
                                  ? ` · ${userStateLabels[display.state]}`
                                  : ""
                              return {
                                id: b.user_id,
                                label: display.primary,
                                subLabel: display.secondary ? `${display.secondary}${stateNote}` : undefined,
                                mono: true,
                                requests: b.requests,
                                cost: b.actual_cost,
                                active,
                                copyText: resolved.email || b.user_id,
                                onSelect: () => toggleUserFilter(resolved),
                              }
                            })}
                            copiedKey={copiedKey}
                            onCopy={copy}
                          />
                        </div>
                      </>
                    )}
                  </div>
                )}
              </section>

              <section aria-label="调用明细" className="rounded-xl border bg-card">
                <div className="space-y-2.5 border-b px-4 py-3">
                  <div className="flex flex-wrap items-center justify-between gap-2.5">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <div className="flex items-center gap-2">
                        <h3 className="text-sm font-semibold text-foreground">调用明细</h3>
                        <span className="text-xs text-muted-foreground tabular-nums">
                          共 <strong className="font-semibold text-foreground">{queryData.total.toLocaleString()}</strong> 条 · 第{" "}
                          <strong className="font-semibold text-foreground">{queryData.page}</strong> /{" "}
                          {Math.max(queryData.total_pages, 1)} 页
                        </span>
                        {(queryBusy || refreshing) && (
                          <Loader2 className="size-3.5 animate-spin text-primary" />
                        )}
                      </div>

                      {hasScopedUserOrKey && hasTraceDimension && (
                        <Button
                          type="button"
                          size="sm"
                          variant="secondary"
                          className="h-8 gap-1.5 text-xs"
                          onClick={clearUserAndKeyForSitewide}
                        >
                          <Globe className="size-3.5 text-primary" />
                          全站反查此条件
                        </Button>
                      )}

                      {hasAnyFilter && (
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="h-8 gap-1 text-xs text-muted-foreground hover:text-foreground"
                          onClick={handleResetFilters}
                        >
                          <RotateCcw className="size-3.5" />
                          重置筛选
                        </Button>
                      )}
                    </div>

                    {/* 分页器 */}
                    <div className="flex flex-wrap items-center gap-2">
                      <label className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                        <span>每页</span>
                        <select
                          aria-label="每页条数"
                          value={activeSpec.pageSize}
                          onChange={(e) => handlePageSizeChange(Number(e.target.value))}
                          className="h-8 rounded-md border border-input bg-background px-2 text-xs text-foreground shadow-xs outline-none focus-visible:border-ring"
                        >
                          {PAGE_SIZE_OPTIONS.map((size) => (
                            <option key={size} value={size}>
                              {size} 条
                            </option>
                          ))}
                        </select>
                      </label>

                      <PaginationControls
                        page={queryData.page}
                        totalPages={queryData.total_pages}
                        disabled={!hasFullData || queryBusy}
                        onPageChange={handlePageChange}
                      />
                    </div>
                  </div>

                  <AuditFiltersBar
                    instanceId={id}
                    generation={generation}
                    credGen={cred_gen}
                    window={activeSpec.window}
                    appliedFilters={appliedFilters}
                    userDir={userDir}
                    onDiscoverUsers={(list) => setUserDir((prev) => mergeUserIntoMap(prev, list))}
                    onAuthRequired={() => authRef.current()}
                    onApplyPatch={(patch) => commitFilters({ ...appliedFilters, ...patch })}
                  />

                  {hasAnyFilter && (
                    <div className="flex flex-wrap items-center gap-1.5 border-t pt-2">
                      <span className="text-xs font-medium text-muted-foreground">已生效筛选：</span>
                      {appliedFilters.users.map((u) => {
                        const display = usageAuditUserDisplay(u.user_id, userDir[u.user_id] ?? u)
                        return (
                          <FilterChip
                            key={`u:${u.user_id}`}
                            tone="emerald"
                            label={`客户: ${display.primary}`}
                            sub={display.secondary || undefined}
                            onRemove={() => toggleUserFilter(u)}
                          />
                        )
                      })}
                      {appliedFilters.apiKeyId.trim() && (
                        <FilterChip
                          tone="emerald"
                          label={`Key #${appliedFilters.apiKeyId.trim()}`}
                          onRemove={() => commitFilters({ ...appliedFilters, apiKeyId: "" })}
                        />
                      )}
                      {appliedFilters.model.trim() && (
                        <FilterChip
                          tone="indigo"
                          label={`模型: ${appliedFilters.model.trim()}`}
                          onRemove={() => commitFilters({ ...appliedFilters, model: "" })}
                        />
                      )}
                      {appliedFilters.upstreamModel.trim() && (
                        <FilterChip
                          tone="indigo"
                          label={`上游模型: ${appliedFilters.upstreamModel.trim()}`}
                          onRemove={() => commitFilters({ ...appliedFilters, upstreamModel: "" })}
                        />
                      )}
                      {appliedFilters.inboundEndpoint.trim() && (
                        <FilterChip
                          tone="indigo"
                          label={`入口: ${appliedFilters.inboundEndpoint.trim()}`}
                          onRemove={() => commitFilters({ ...appliedFilters, inboundEndpoint: "" })}
                        />
                      )}
                      {appliedFilters.ipRawExact && (
                        <FilterChip
                          tone="sky"
                          label={`原始 IP(精确): ${appliedFilters.ipRawExact}`}
                          onRemove={() => commitFilters({ ...appliedFilters, ipRawExact: "" })}
                        />
                      )}
                      {!appliedFilters.ipRawExact && appliedFilters.ip.trim() && (
                        <FilterChip
                          tone="sky"
                          label={`IP: ${appliedFilters.ip.trim()}`}
                          onRemove={() => commitFilters({ ...appliedFilters, ip: "" })}
                        />
                      )}
                      {appliedFilters.ipAmbiguous && (
                        <FilterChip
                          tone="sky"
                          label="仅看多跳 / 非单 IP"
                          onRemove={() => commitFilters({ ...appliedFilters, ipAmbiguous: false })}
                        />
                      )}
                      {appliedFilters.clientFamily && (
                        <FilterChip
                          tone="violet"
                          label={`客户端: ${usageAuditClientLabels[appliedFilters.clientFamily]}`}
                          onRemove={() => commitFilters({ ...appliedFilters, clientFamily: "" })}
                        />
                      )}
                      {appliedFilters.ua && (
                        <FilterChip
                          tone="violet"
                          label={`UA(${auditUAModes[appliedFilters.uaMode].label}): ${appliedFilters.ua}`}
                          onRemove={() => commitFilters({ ...appliedFilters, ua: "", uaMode: "substring" })}
                        />
                      )}
                      {appliedFilters.groupId.trim() && (
                        <FilterChip
                          tone="amber"
                          label={`分组 #${appliedFilters.groupId.trim()}`}
                          onRemove={() => commitFilters({ ...appliedFilters, groupId: "" })}
                        />
                      )}
                      {appliedFilters.billingType !== "" && (
                        <FilterChip
                          tone="amber"
                          label={`计费: ${appliedFilters.billingType === "0" ? "按量余额" : "订阅套餐"}`}
                          onRemove={() => commitFilters({ ...appliedFilters, billingType: "" })}
                        />
                      )}
                    </div>
                  )}
                </div>

                <div className="overflow-x-auto">
                  <AuditRecordsTable
                    items={queryData.items}
                    coverageComplete={isEffectivelySynced}
                    hasAnyFilter={hasAnyFilter}
                    userDir={userDir}
                    ipMeta={mergedIPMeta}
                    copiedKey={copiedKey}
                    onCopy={copy}
                    onResetFilters={handleResetFilters}
                    onPickUser={focusSingleUser}
                    onFilterKey={toggleAPIKeyFilter}
                    onFilterModel={toggleModelFilter}
                    onFilterUpstreamModel={toggleUpstreamModelFilter}
                    onFilterInboundEndpoint={toggleInboundEndpointFilter}
                    onFilterIP={toggleIPFilter}
                    onFilterClientFamily={toggleClientFamilyFilter}
                    onFilterUA={toggleUAExactFilter}
                  />
                </div>

                {queryData.total_pages > 1 && (
                  <div className="flex flex-wrap items-center justify-between gap-2 border-t bg-muted/15 px-4 py-2.5 text-xs text-muted-foreground">
                    <span className="tabular-nums">
                      第 {queryData.page} / {queryData.total_pages} 页（本页 {queryData.items.length} 条，总计{" "}
                      {queryData.total.toLocaleString()} 条）
                    </span>
                    <PaginationControls
                      page={queryData.page}
                      totalPages={queryData.total_pages}
                      disabled={!hasFullData || queryBusy}
                      onPageChange={handlePageChange}
                    />
                  </div>
                )}
              </section>
            </>
          )}
        </>
      )}
    </div>
  )
}

function AuditSyncStatusStrip({
  enabled,
  windowRange,
  status,
  coverage,
  hasRealGap,
}: {
  enabled: boolean
  windowRange: SiteOpsUsageAuditWindow
  status?: SiteOpsUsageAuditStatusResponse
  coverage?: {
    complete: boolean
    missing_ranges: SiteOpsUsageAuditWindow[]
    expired_ranges: SiteOpsUsageAuditWindow[]
  }
  hasRealGap: boolean
}) {
  const syncState = status?.status
  const expiredCount = coverage?.expired_ranges.length ?? 0

  let badgeLabel = "检查中…"
  let badgeCls = "border-border bg-muted text-muted-foreground"
  let spinning = false
  let ok = false
  let detailNote = ""

  if (!enabled || syncState === "paused") {
    badgeLabel = "已停用（仅查看本地缓存）"
    badgeCls = "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
  } else if (syncState === "blocked") {
    badgeLabel = "同步受阻"
    badgeCls = "border-destructive/40 bg-destructive/10 text-destructive"
    detailNote = reasonText(status?.reason_code)
  } else if (syncState === "backoff") {
    badgeLabel = "上游限流退避"
    badgeCls = "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
    detailNote = status?.backoff_until ? `退避至 ${analyticsTime(status.backoff_until)}` : ""
  } else if (syncState === "running" || syncState === "queued") {
    spinning = true
    badgeLabel = "同步中…"
    badgeCls = "border-sky-500/40 bg-sky-500/10 text-sky-700 dark:text-sky-300"
    const p = status?.progress
    if (p?.current_date) {
      detailNote = p.total_pages
        ? `正在拉取 ${p.current_date}（${p.committed_pages}/${p.total_pages} 页）`
        : `正在拉取 ${p.current_date}（已入库 ${p.committed_pages} 页）`
    } else if (p && p.committed_pages > 0) {
      detailNote = `已入库 ${p.committed_pages} 页`
    }
  } else if (syncState === "retry_wait") {
    badgeLabel = "等待自动重试"
    badgeCls = "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
    detailNote = reasonText(status?.reason_code)
  } else if (hasRealGap) {
    badgeLabel = "有历史时段待补齐"
    badgeCls = "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
    detailNote = "点击右侧「立即同步」可补齐"
  } else if (coverage) {
    ok = true
    badgeLabel = "已同步"
    badgeCls = "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
  }

  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-2 text-xs text-muted-foreground">
      <div className="flex flex-wrap items-center gap-2 tabular-nums">
        <Badge variant="outline" className={`gap-1 px-2 py-0.5 text-xs font-medium ${badgeCls}`}>
          {spinning ? (
            <Loader2 className="size-3 animate-spin" />
          ) : ok ? (
            <CheckCircle2 className="size-3" />
          ) : (
            <Database className="size-3" />
          )}
          <span>{badgeLabel}</span>
        </Badge>

        <span className="inline-flex items-center gap-1 font-mono text-xs text-foreground">
          <Clock3 className="size-3.5 text-muted-foreground" />
          {analyticsTime(windowRange.from)} ~ {analyticsTime(windowRange.to)}
        </span>

        {detailNote && <span className="text-foreground/80">{detailNote}</span>}

        {status?.last_success_at && (
          <span>
            最近同步 {analyticsTime(status.last_success_at)}
            {enabled ? " · 每分钟自动同步" : ""}
          </span>
        )}
      </div>

      {(expiredCount > 0 || status?.directory.state === "syncing") && (
        <div className="flex flex-wrap items-center gap-2">
          {status?.directory.state === "syncing" && (
            <span className="inline-flex items-center gap-1 text-sky-700 dark:text-sky-300">
              <Loader2 className="size-3 animate-spin" />
              邮箱目录同步中
            </span>
          )}
          {expiredCount > 0 && (
            <span className="text-amber-700 dark:text-amber-300">
              超出保留期的更早时段已清理
            </span>
          )}
        </div>
      )}
    </div>
  )
}

function AuditUserPicker({
  inputId,
  instanceId,
  generation,
  credGen,
  selected,
  userDir,
  onDiscoverUsers,
  onToggleUser,
  onClearUsers,
  onAuthRequired,
}: {
  inputId: string
  instanceId: number
  generation: number
  credGen: number
  selected: SiteOpsUsageAuditUser[]
  userDir: Record<string, SiteOpsUsageAuditUser>
  onDiscoverUsers: (users: SiteOpsUsageAuditUser[]) => void
  onToggleUser: (user: SiteOpsUsageAuditUser) => void
  onClearUsers: () => void
  onAuthRequired: () => void
}) {
  const listId = inputId + "-options"
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState("")
  const [loading, setLoading] = useState(false)
  const [results, setResults] = useState<SiteOpsUsageAuditUser[]>([])
  const [dirState, setDirState] = useState<string>("")
  const [pendingUsers, setPendingUsers] = useState(0)
  const [activeIndex, setActiveIndex] = useState(-1)
  const discoverRef = useRef(onDiscoverUsers)
  const authRef = useRef(onAuthRequired)
  useEffect(() => {
    discoverRef.current = onDiscoverUsers
    authRef.current = onAuthRequired
  }, [onDiscoverUsers, onAuthRequired])

  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    const trimmed = query.trim()
    const delay = trimmed ? 220 : 0

    const timer = window.setTimeout(() => {
      setLoading(true)
      void searchSiteOpsUsageAuditUsers(
        instanceId,
        {
          generation,
          cred_gen: credGen,
          q: trimmed || undefined,
          page: 1,
          page_size: 20,
        },
        controller.signal,
      )
        .then((res) => {
          if (controller.signal.aborted) return
          setResults(res.items)
          setDirState(res.directory.state)
          setPendingUsers(res.directory.pending_users)
          setActiveIndex(-1)
          if (res.items.length > 0) discoverRef.current(res.items)
        })
        .catch((err) => {
          if (controller.signal.aborted) return
          if (isAuthError(err)) authRef.current()
        })
        .finally(() => {
          if (!controller.signal.aborted) setLoading(false)
        })
    }, delay)

    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [open, query, instanceId, generation, credGen])

  const selectedIds = useMemo(() => new Set(selected.map((u) => u.user_id)), [selected])

  const selectedNames = selected.map(
    (user) => usageAuditUserDisplay(user.user_id, userDir[user.user_id] ?? user).primary,
  )

  function closeOptions() {
    setOpen(false)
    setQuery("")
    setActiveIndex(-1)
    setLoading(false)
    setResults([])
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing) return

    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault()
      setOpen(true)
      if (!results.length) return
      const nextIndex = event.key === "ArrowDown" ? activeIndex + 1 : activeIndex - 1
      const next = nextIndex < 0 ? results.length - 1 : nextIndex % results.length
      setActiveIndex(next)
      document.getElementById(listId + "-" + next)?.scrollIntoView({ block: "nearest" })
    } else if (event.key === "Escape" && open) {
      event.preventDefault()
      closeOptions()
    } else if (event.key === "Enter" && open) {
      const user = results[activeIndex]
      if (!user) {
        closeOptions()
        return
      }
      event.preventDefault()
      onToggleUser(userDir[user.user_id] ?? user)
      setActiveIndex(-1)
    }
  }

  return (
    <div
      className="relative min-w-0 flex-1"
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget)) closeOptions()
      }}
    >
      <div className="relative flex items-center">
        <Users aria-hidden="true" className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground" />
        <Input
          id={inputId}
          role="combobox"
          autoComplete="off"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          aria-activedescendant={open && results[activeIndex] ? listId + "-" + activeIndex : undefined}
          className="h-8 bg-background pr-16 pl-8 text-xs md:text-xs"
          placeholder={
            selectedNames.length > 1
              ? "已选 " + selectedNames.length + " 位客户"
              : selectedNames[0] ?? "搜索客户邮箱"
          }
          title={selectedNames.length ? selectedNames.join("、") : undefined}
          value={query}
          onChange={(event) => {
            setQuery(event.target.value)
            setResults([])
            setActiveIndex(-1)
            setLoading(true)
            setOpen(true)
          }}
          onFocus={() => setOpen(true)}
          onClick={() => setOpen(true)}
          onKeyDown={handleKeyDown}
        />
        <div className="absolute right-1.5 flex items-center gap-1">
          {loading && <Loader2 className="size-3.5 animate-spin text-muted-foreground" />}
          {selected.length > 0 && (
            <button
              type="button"
              onClick={onClearUsers}
              className="rounded px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
              aria-label="清空已选客户"
            >
              清空
            </button>
          )}
        </div>
      </div>

      {open && (
        <div
          id={listId}
          role="listbox"
          aria-multiselectable="true"
          aria-label="客户邮箱搜索结果"
          className="absolute inset-x-0 top-full z-20 mt-1.5 max-h-48 overflow-y-auto rounded-lg border bg-popover p-1 text-popover-foreground shadow-md"
        >
          {dirState === "syncing" && (
            <div className="flex items-center gap-1.5 border-b px-2.5 py-1.5 text-xs text-sky-700 dark:text-sky-300">
              <Loader2 className="size-3 animate-spin" />
              邮箱目录同步中{pendingUsers > 0 ? `（待补全 ${pendingUsers} 位）` : ""}
            </div>
          )}

          {results.length === 0 ? (
            <div className="px-2.5 py-4 text-center text-xs text-muted-foreground">
              {loading ? "正在搜索客户邮箱…" : query.trim() ? "未找到匹配的客户邮箱" : "暂无已缓存客户记录"}
            </div>
          ) : (
            results.map((item, idx) => {
              const resolved = userDir[item.user_id] ?? item
              const display = usageAuditUserDisplay(item.user_id, resolved)
              const isSelected = selectedIds.has(item.user_id)
              const isActive = idx === activeIndex
              const stateBadge = display.state ? userStateLabels[display.state] : ""
              return (
                <button
                  key={item.user_id}
                  id={listId + "-" + idx}
                  type="button"
                  tabIndex={-1}
                  role="option"
                  aria-selected={isSelected}
                  onMouseEnter={() => setActiveIndex(idx)}
                  onMouseDown={(e) => {
                    e.preventDefault()
                  }}
                  onClick={() => onToggleUser(resolved)}
                  className={`flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors ${
                    isActive ? "bg-accent text-accent-foreground" : "hover:bg-accent/60"
                  }`}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate font-mono font-medium">{display.primary}</span>
                      {stateBadge && (
                        <Badge variant="outline" className="px-1.5 py-0 text-xs text-muted-foreground">
                          {stateBadge}
                        </Badge>
                      )}
                    </div>
                    {display.secondary && (
                      <p className="truncate font-mono text-xs text-muted-foreground">{display.secondary}</p>
                    )}
                  </div>
                  {isSelected && <Check className="size-3.5 shrink-0 text-primary" />}
                </button>
              )
            })
          )}
        </div>
      )}
    </div>
  )
}

function FilterChip({
  tone,
  label,
  sub,
  onRemove,
}: {
  tone: ChipTone
  label: string
  sub?: string
  onRemove: () => void
}) {
  return (
    <Badge
      variant="outline"
      title={sub ? `${label} (${sub})` : label}
      className={`max-w-[20rem] gap-1 overflow-hidden py-0.5 pr-1 pl-2 font-mono text-xs sm:max-w-xs ${CHIP_TONE_CLASSES[tone]}`}
    >
      <span className="min-w-0 truncate">{label}</span>
      {sub && <span className="shrink-0 text-xs opacity-75">{sub}</span>}
      <button
        type="button"
        aria-label={`移除筛选 ${label}`}
        onClick={onRemove}
        className="ml-0.5 shrink-0 rounded p-0.5 opacity-75 transition-opacity hover:bg-background/70 hover:opacity-100"
      >
        <X className="size-3" />
      </button>
    </Badge>
  )
}

function AuditCluesSection({
  clues,
  total,
  userDir,
  ipMeta,
  loadingMore,
  onLoadMore,
  onFilterIP,
  onSiteLookupIP,
  onFilterKey,
  onPickUser,
}: {
  clues: SiteOpsUsageAuditClue[]
  total: number
  userDir: Record<string, SiteOpsUsageAuditUser>
  ipMeta?: Record<string, IPLocation>
  loadingMore: boolean
  onLoadMore: () => void
  onFilterIP: (ip: string) => void
  onSiteLookupIP: (ip: string) => void
  onFilterKey: (apiKeyId: string) => void
  onPickUser: (user: SiteOpsUsageAuditUser) => void
}) {
  return (
    <section
      aria-label="排查线索"
      className="space-y-2.5 rounded-xl border border-amber-500/30 bg-amber-500/[0.04] p-3.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Sparkles className="size-4 text-amber-600 dark:text-amber-400" />
          <h3 className="text-[13px] font-semibold">排查线索</h3>
          <Badge variant="secondary" className="h-5 px-2 text-xs tabular-nums">
            {total}
          </Badge>
        </div>
        <span className="inline-flex items-center gap-1 text-xs text-muted-foreground">
          <Info className="size-3.5" />
          IP 可能为共享出口、UA 由客户端自报，请结合时间与消耗综合判断
        </span>
      </div>

      <ul className="space-y-2">
        {clues.map((clue, index) => {
          const key =
            clue.kind === "shared_ip_users"
              ? `shared:${clue.ip_addresses[0] ?? index}`
              : clue.kind === "multi_ip_key"
                ? `mip:${clue.api_key_id}`
                : clue.kind === "multi_client_family_key"
                  ? `mcf:${clue.api_key_id}`
                  : `missing:${index}`

          if (clue.kind === "shared_ip_users") {
            const ip = clue.ip_addresses[0] ?? ""
            const ipLoc = resolveIPMeta(ipMeta, ip, ip)
            return (
              <li
                key={key}
                className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/90 px-3.5 py-2.5 text-xs"
              >
                <Badge
                  variant="outline"
                  className="shrink-0 border-destructive/40 bg-destructive/10 text-xs text-destructive"
                >
                  多用户同 IP
                </Badge>
                <div className="min-w-0 flex-1 space-y-1.5 overflow-hidden">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="break-all font-mono text-[13px] font-semibold text-foreground">{ip}</span>
                    <IPGeoDisplay location={ipLoc} variant="compact" />
                    <span className="text-muted-foreground">
                      出现在 {clue.users.length} 位客户记录中：
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {clue.users.map((u) => {
                      const resolved = userDir[u.user_id] ?? u
                      const disp = usageAuditUserDisplay(u.user_id, resolved)
                      return (
                        <button
                          key={u.user_id}
                          type="button"
                          onClick={() => onPickUser(resolved)}
                          className="max-w-full truncate rounded border border-border bg-muted/40 px-2 py-0.5 font-mono text-xs transition-colors hover:border-primary/50 hover:text-primary"
                          title={`按客户 ${disp.primary}（U#${u.user_id}）筛选`}
                        >
                          {disp.primary}
                        </button>
                      )
                    })}
                  </div>
                </div>
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {clue.requests.toLocaleString()} 次
                </span>
                {ip && (
                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 px-2 text-xs"
                      onClick={() => onFilterIP(ip)}
                    >
                      筛此 IP
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-7 gap-1 px-2 text-xs"
                      onClick={() => onSiteLookupIP(ip)}
                    >
                      <Globe className="size-3.5" />
                      全站反查
                    </Button>
                  </div>
                )}
              </li>
            )
          }

          if (clue.kind === "multi_ip_key") {
            const keyDisp = formatUsageAuditAPIKey(clue.api_key_id, clue.api_key_name)
            return (
              <li
                key={key}
                className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/90 px-3.5 py-2.5 text-xs"
              >
                <Badge
                  variant="outline"
                  className="shrink-0 border-amber-500/40 bg-amber-500/10 text-xs text-amber-700 dark:text-amber-300"
                >
                  单 Key 多 IP
                </Badge>
                <div className="min-w-0 flex-1 space-y-1.5 overflow-hidden">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="break-all font-mono text-[13px] font-medium" title={keyDisp.full}>
                      {keyDisp.full}
                    </span>
                    {clue.users?.[0] && (
                      <span className="font-mono text-xs text-muted-foreground">
                        ({usageAuditUserDisplay(clue.users[0].user_id, userDir[clue.users[0].user_id] ?? clue.users[0]).primary})
                      </span>
                    )}
                    <span className="text-muted-foreground">
                      出现 {clue.ip_addresses.length} 个独立 IP
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {clue.ip_addresses.slice(0, 8).map((addr) => {
                      const addrLoc = resolveIPMeta(ipMeta, addr, addr)
                      return (
                        <span
                          key={addr}
                          className="inline-flex max-w-full flex-wrap items-center gap-1 rounded-md border border-border/70 bg-muted/40 px-2 py-0.5 font-mono text-xs text-foreground"
                        >
                          <button
                            type="button"
                            onClick={() => onFilterIP(addr)}
                            className="break-all hover:text-primary hover:underline"
                            title={`按 IP ${addr} 筛选`}
                          >
                            {addr}
                          </button>
                          <IPGeoDisplay location={addrLoc} variant="compact" />
                        </span>
                      )
                    })}
                    {clue.ip_addresses.length > 8 && (
                      <span className="px-1.5 py-0.5 text-xs text-muted-foreground">
                        等 {clue.ip_addresses.length} 个
                      </span>
                    )}
                  </div>
                </div>
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {clue.requests.toLocaleString()} 次
                </span>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-7 shrink-0 gap-1 px-2 text-xs"
                  onClick={() => onFilterKey(clue.api_key_id)}
                >
                  <KeyRound className="size-3.5" />
                  筛此 Key
                </Button>
              </li>
            )
          }

          if (clue.kind === "multi_client_family_key") {
            const keyDisp = formatUsageAuditAPIKey(clue.api_key_id, clue.api_key_name)
            return (
              <li
                key={key}
                className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/90 px-3.5 py-2.5 text-xs"
              >
                <Badge
                  variant="outline"
                  className="shrink-0 border-amber-500/40 bg-amber-500/10 text-xs text-amber-700 dark:text-amber-300"
                >
                  单 Key 多客户端
                </Badge>
                <div className="min-w-0 flex-1 break-words overflow-hidden">
                  <span className="break-all font-mono text-[13px] font-medium" title={keyDisp.full}>
                    {keyDisp.full}
                  </span>
                  {clue.users?.[0] && (
                    <span className="ml-1.5 font-mono text-xs text-muted-foreground">
                      ({usageAuditUserDisplay(clue.users[0].user_id, userDir[clue.users[0].user_id] ?? clue.users[0]).primary})
                    </span>
                  )}
                  <span className="text-muted-foreground">
                    {" "}
                    出现多种客户端家族（
                    {clue.client_families.map((f) => usageAuditClientLabels[f] ?? f).join("、")}）
                  </span>
                </div>
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {clue.requests.toLocaleString()} 次
                </span>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-7 shrink-0 gap-1 px-2 text-xs"
                  onClick={() => onFilterKey(clue.api_key_id)}
                >
                  <KeyRound className="size-3.5" />
                  筛此 Key
                </Button>
              </li>
            )
          }

          return (
            <li
              key={key}
              className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/90 px-3.5 py-2.5 text-xs"
            >
              <Badge
                variant="outline"
                className="shrink-0 border-sky-500/35 bg-sky-500/10 text-xs text-sky-700 dark:text-sky-300"
              >
                字段缺失偏高
              </Badge>
              <span className="min-w-0 flex-1 text-foreground">
                完整覆盖窗口内超过半数调用缺失 IP 或 User-Agent，建议核对反代透传头或上游采集配置。
              </span>
              <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                {clue.requests.toLocaleString()} 次
              </span>
            </li>
          )
        })}
      </ul>

      {clues.length < total && (
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={loadingMore}
          onClick={onLoadMore}
          className="h-8 w-full text-xs text-muted-foreground"
        >
          {loadingMore ? <Loader2 className="size-3.5 animate-spin" /> : <ChevronDown className="size-3.5" />}
          加载更多线索（已加载 {clues.length} / {total}）
        </Button>
      )}
    </section>
  )
}

interface RankRow {
  id: string
  label: string
  subLabel?: string
  extraContent?: ReactNode
  mono?: boolean
  dotClass?: string
  requests: number
  cost: number
  active: boolean
  copyText?: string
  onSelect?: () => void
  onSiteLookup?: () => void
}

function RankCard({
  title,
  icon: Icon,
  emptyText,
  totalRequests,
  totalCount,
  rows,
  copiedKey,
  onCopy,
  loadingMore,
  onLoadMore,
}: {
  title: string
  icon: typeof Network
  emptyText: string
  totalRequests: number
  totalCount: number
  rows: RankRow[]
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
  loadingMore: boolean
  onLoadMore?: () => void
}) {
  const [expanded, setExpanded] = useState(false)
  const visible = expanded ? rows : rows.slice(0, 6)
  const maxReqs = Math.max(...rows.map((r) => r.requests), 1)

  return (
    <section className="flex min-w-0 flex-col gap-2.5 rounded-xl border bg-card p-3.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Icon className="size-4 text-muted-foreground" />
          <h3 className="text-[13px] font-semibold">{title}</h3>
        </div>
        <Badge variant="secondary" className="h-5 px-2 text-xs tabular-nums">
          共 {totalCount.toLocaleString()} 项
        </Badge>
      </div>

      {rows.length === 0 ? (
        <p className="rounded-lg border border-dashed py-6 text-center text-xs text-muted-foreground">
          {emptyText}
        </p>
      ) : (
        <div className="space-y-1.5">
          {visible.map((row) => {
            const width = Math.max(4, Math.round((row.requests / maxReqs) * 100))
            const sharePct = (row.requests / totalRequests) * 100
            const copyId = `${title}:${row.id}`
            return (
              <div
                key={row.id}
                className={`group rounded-lg border px-3 py-2 transition-colors ${
                  row.active
                    ? "border-primary/50 bg-primary/[0.06]"
                    : "border-transparent bg-muted/25 hover:border-border hover:bg-muted/45"
                }`}
              >
                <div className="flex items-start justify-between gap-2 text-xs">
                  <div className="min-w-0 flex-1 overflow-hidden">
                    {row.onSelect ? (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <button
                            type="button"
                            onClick={row.onSelect}
                            className={`flex w-full min-w-0 items-start gap-1.5 text-left text-[13px] transition-colors hover:text-primary ${
                              row.mono ? "font-mono font-medium" : "font-medium"
                            }`}
                          >
                            {row.dotClass && (
                              <span className={`mt-1.5 size-2 shrink-0 rounded-full ${row.dotClass}`} />
                            )}
                            <span className="min-w-0 flex-1 line-clamp-2 break-all leading-snug">
                              {row.label}
                            </span>
                          </button>
                        </TooltipTrigger>
                        {row.label.length > 36 && (
                          <TooltipContent className="max-w-md break-all font-mono text-xs">
                            {row.label}
                          </TooltipContent>
                        )}
                      </Tooltip>
                    ) : (
                      <span
                        className={`flex min-w-0 items-start gap-1.5 text-[13px] ${
                          row.mono ? "font-mono font-medium" : "font-medium"
                        }`}
                      >
                        {row.dotClass && (
                          <span className={`mt-1.5 size-2 shrink-0 rounded-full ${row.dotClass}`} />
                        )}
                        <span className="min-w-0 flex-1 line-clamp-2 break-all leading-snug">
                          {row.label}
                        </span>
                      </span>
                    )}
                    {row.extraContent}
                    {row.subLabel && (
                      <p className="mt-0.5 truncate font-mono text-xs text-muted-foreground" title={row.subLabel}>
                        {row.subLabel}
                      </p>
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-1">
                    {row.copyText && (
                      <button
                        type="button"
                        title="复制"
                        aria-label={`复制 ${row.label}`}
                        onClick={() => onCopy(copyId, row.copyText!)}
                        className="rounded p-1 text-muted-foreground opacity-70 transition-all hover:bg-background hover:text-foreground hover:opacity-100"
                      >
                        {copiedKey === copyId ? (
                          <Check className="size-3.5 text-emerald-600" />
                        ) : (
                          <Copy className="size-3.5" />
                        )}
                      </button>
                    )}
                    {row.onSiteLookup && (
                      <button
                        type="button"
                        title="全站反查"
                        aria-label={`全站反查 ${row.label}`}
                        onClick={row.onSiteLookup}
                        className="rounded p-1 text-muted-foreground opacity-70 transition-all hover:bg-background hover:text-primary hover:opacity-100"
                      >
                        <Globe className="size-3.5" />
                      </button>
                    )}
                    <span className="ml-1 text-right text-xs tabular-nums">
                      <strong className="text-foreground">{row.requests.toLocaleString()}</strong>
                      <span className="text-muted-foreground"> 次 ({decimal(sharePct, 0)}%)</span>
                    </span>
                  </div>
                </div>

                <div className="mt-1.5 flex items-center gap-2">
                  <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
                    <div
                      className={`h-full rounded-full ${row.active ? "bg-primary" : "bg-primary/65"}`}
                      style={{ width: `${width}%` }}
                    />
                  </div>
                  <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                    {money(row.cost, { precise: true })}
                  </span>
                </div>
              </div>
            )
          })}
        </div>
      )}

      {(rows.length > 6 || onLoadMore) && (
        <div className="mt-auto flex flex-wrap items-center gap-1.5 pt-0.5">
          {rows.length > 6 && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 flex-1 text-xs text-muted-foreground"
              onClick={() => setExpanded((v) => !v)}
            >
              {expanded ? (
                <>
                  <ChevronUp className="size-3.5" />
                  收起排行
                </>
              ) : (
                <>
                  <ChevronDown className="size-3.5" />
                  展开已加载 {rows.length} 项
                </>
              )}
            </Button>
          )}
          {onLoadMore && (expanded || rows.length <= 6) && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={loadingMore}
              className="h-7 flex-1 text-xs"
              onClick={() => {
                setExpanded(true)
                onLoadMore()
              }}
            >
              {loadingMore ? (
                <Loader2 className="size-3.5 animate-spin" />
              ) : (
                <ChevronDown className="size-3.5" />
              )}
              加载更多（{rows.length} / {totalCount}）
            </Button>
          )}
        </div>
      )}
    </section>
  )
}

function PaginationControls({
  page,
  totalPages,
  disabled,
  onPageChange,
}: {
  page: number
  totalPages: number
  disabled: boolean
  onPageChange: (nextPage: number) => void
}) {
  const safeTotal = Math.max(totalPages, 1)
  return (
    <div className="inline-flex items-center gap-1">
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-8"
        aria-label="第一页"
        disabled={disabled || page <= 1}
        onClick={() => onPageChange(1)}
      >
        <ChevronsLeft className="size-3.5" />
      </Button>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-8"
        aria-label="上一页"
        disabled={disabled || page <= 1}
        onClick={() => onPageChange(page - 1)}
      >
        <ChevronLeft className="size-3.5" />
      </Button>
      <span className="px-2 font-mono text-xs tabular-nums">
        {page} / {safeTotal}
      </span>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-8"
        aria-label="下一页"
        disabled={disabled || page >= safeTotal}
        onClick={() => onPageChange(page + 1)}
      >
        <ChevronRight className="size-3.5" />
      </Button>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-8"
        aria-label="最后一页"
        disabled={disabled || page >= safeTotal}
        onClick={() => onPageChange(safeTotal)}
      >
        <ChevronsRight className="size-3.5" />
      </Button>
    </div>
  )
}

function auditFilterFields(filters: AuditAppliedFilters): AuditFilterFields {
  return {
    users: filters.users,
    apiKeyId: filters.apiKeyId,
    groupId: filters.groupId,
    model: filters.model,
    upstreamModel: filters.upstreamModel,
    inboundEndpoint: filters.inboundEndpoint,
    billingType: filters.billingType,
    ip: filters.ipRawExact ? "" : filters.ip,
    ipRawExact: filters.ipRawExact,
    ipAmbiguous: filters.ipAmbiguous,
    ua: filters.ua,
    uaMode: filters.uaMode,
    clientFamily: filters.clientFamily,
  }
}

const auditFilterFieldClass = "flex min-w-0 items-center gap-2"
const auditFilterLabelClass = "w-24 shrink-0 text-right text-xs text-muted-foreground"
const auditFilterInputClass = "h-8 bg-background font-mono text-xs md:text-xs"
const auditFilterSuggestionLimit = 50

type AuditFilterSuggestScope = {
  instanceId: number
  generation: number
  credGen: number
  window: SiteOpsUsageAuditWindow
  onAuthRequired: () => void
}

function AuditFilterSuggestInput({
  instanceId,
  generation,
  credGen,
  window: { from, to },
  field,
  label,
  placeholder,
  value,
  onChange,
  onSelect = onChange,
  filterOption,
  onAuthRequired,
}: AuditFilterSuggestScope & {
  field: SiteOpsUsageAuditFilterField
  label: string
  placeholder?: string
  value: string
  onChange: (value: string) => void
  onSelect?: (value: string) => void
  filterOption?: (value: string) => boolean
}) {
  const inputId = useId()
  const listId = inputId + "-options"
  const rootRef = useRef<HTMLDivElement>(null)
  const authRef = useRef(onAuthRequired)
  const [open, setOpen] = useState(false)
  const [typing, setTyping] = useState(false)
  const [activeIndex, setActiveIndex] = useState(-1)
  const q = [...value.trim()].slice(0, 200).join("")
  const request = useMemo(() => ({
    instanceId,
    input: { generation, cred_gen: credGen, window: { from, to }, field, q, limit: auditFilterSuggestionLimit },
  }), [instanceId, generation, credGen, from, to, field, q])
  const [response, setResponse] = useState<{
    request: typeof request
    result: SiteOpsUsageAuditFilterOptionsResponse | null
  } | null>(null)
  const current = response?.request === request ? response : null
  const options = current?.result?.items ?? []
  const items = filterOption ? options.filter(filterOption) : options

  useEffect(() => {
    authRef.current = onAuthRequired
  }, [onAuthRequired])

  const closeOptions = useCallback(() => {
    setOpen(false)
    setTyping(false)
    setActiveIndex(-1)
    setResponse(null)
  }, [])

  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      void fetchSiteOpsUsageAuditFilterOptions(request.instanceId, request.input, controller.signal)
        .then((result) => {
          if (controller.signal.aborted) return
          setActiveIndex(-1)
          setResponse({ request, result })
        })
        .catch((err) => {
          if (controller.signal.aborted) return
          setResponse({ request, result: null })
          if (isAuthError(err)) authRef.current()
        })
    }, typing ? 250 : 0)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [open, request, typing])

  useEffect(() => {
    if (!open) return
    function handleOutsidePointer(event: PointerEvent) {
      if (event.target instanceof Node && !rootRef.current?.contains(event.target)) closeOptions()
    }
    document.addEventListener("pointerdown", handleOutsidePointer)
    return () => document.removeEventListener("pointerdown", handleOutsidePointer)
  }, [open, closeOptions])

  function selectValue(item: string) {
    closeOptions()
    onSelect(item)
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing) return
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault()
      setOpen(true)
      if (!items.length) return
      const next = event.key === "ArrowDown"
        ? (activeIndex + 1) % items.length
        : activeIndex <= 0 ? items.length - 1 : activeIndex - 1
      setActiveIndex(next)
      document.getElementById(`${listId}-${next}`)?.scrollIntoView({ block: "nearest" })
    } else if (event.key === "Escape" && open) {
      event.preventDefault()
      event.stopPropagation()
      closeOptions()
    } else if (event.key === "Enter" && open && items[activeIndex] !== undefined) {
      event.preventDefault()
      selectValue(items[activeIndex])
    } else if (event.key === "Tab") {
      closeOptions()
    }
  }

  return (
    <div className={auditFilterFieldClass}>
      <label htmlFor={inputId} className={auditFilterLabelClass}>{label}</label>
      <div className="relative min-w-0 flex-1" ref={rootRef}>
        <Input
          id={inputId}
          role="combobox"
          autoComplete="off"
          spellCheck={false}
          aria-autocomplete="list"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          aria-activedescendant={open && items[activeIndex] !== undefined ? `${listId}-${activeIndex}` : undefined}
          className={auditFilterInputClass}
          placeholder={placeholder}
          value={value}
          onChange={(event) => {
            setActiveIndex(-1)
            setTyping(true)
            setOpen(true)
            onChange(event.target.value)
          }}
          onFocus={() => setOpen(true)}
          onClick={() => setOpen(true)}
          onKeyDown={handleKeyDown}
          onBlur={(event) => {
            if (event.relatedTarget && !rootRef.current?.contains(event.relatedTarget)) closeOptions()
          }}
        />
        {open && (
          <div className="absolute inset-x-0 top-full z-50 mt-1.5 rounded-md border bg-popover text-popover-foreground shadow-md">
            <div id={listId} role="listbox" aria-label={`${label}候选`} className="max-h-60 overflow-auto p-1">
              {items.map((item, index) => (
                <button
                  key={item}
                  id={`${listId}-${index}`}
                  type="button"
                  tabIndex={-1}
                  role="option"
                  aria-selected={index === activeIndex}
                  className={`w-full rounded px-2.5 py-1.5 text-left font-mono text-xs break-all whitespace-pre-wrap ${index === activeIndex ? "bg-accent text-accent-foreground" : ""}`}
                  onMouseEnter={() => setActiveIndex(index)}
                  onMouseDown={(event) => event.preventDefault()}
                  onClick={() => selectValue(item)}
                >
                  {item || "（空值）"}
                </button>
              ))}
            </div>
            {items.length === 0 && (
              <div role="status" className="px-2.5 pb-2 text-xs text-muted-foreground">
                {!current ? "正在加载候选…" : current.result ? "无匹配候选" : "候选加载失败"}
              </div>
            )}
            {current?.result && (
              <div className="border-t px-2.5 py-1.5 text-xs text-muted-foreground">
                {filterOption
                  ? `显示 ${items.length} 项`
                  : `共 ${current.result.total} 项${current.result.truncated ? `，显示前 ${items.length} 项` : ""}`}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

function AuditFiltersBar({
  appliedFilters,
  userDir,
  onDiscoverUsers,
  onApplyPatch,
  ...suggestScope
}: AuditFilterSuggestScope & {
  appliedFilters: AuditAppliedFilters
  userDir: Record<string, SiteOpsUsageAuditUser>
  onDiscoverUsers: (users: SiteOpsUsageAuditUser[]) => void
  onApplyPatch: (patch: AuditFilterFields) => void
}) {
  const { instanceId, generation, credGen, onAuthRequired } = suggestScope
  const userInputId = useId()
  const [draft, setDraft] = useState(() => auditFilterFields(appliedFilters))

  useEffect(() => {
    setDraft(auditFilterFields(appliedFilters))
  }, [appliedFilters])

  function updateDraft(patch: Partial<AuditFilterFields>) {
    setDraft((prev) => ({ ...prev, ...patch }))
  }

  function toggleDraftUser(user: SiteOpsUsageAuditUser) {
    setDraft((prev) => ({
      ...prev,
      users: prev.users.some((selected) => selected.user_id === user.user_id)
        ? prev.users.filter((selected) => selected.user_id !== user.user_id)
        : [...prev.users, user],
    }))
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    onApplyPatch(draft)
  }

  function resetFilters() {
    const fresh = auditFilterFields(newExtendedFilterState())
    setDraft(fresh)
    onApplyPatch(fresh)
  }

  const fieldClass = auditFilterFieldClass
  const labelClass = auditFilterLabelClass
  const inputClass = auditFilterInputClass

  return (
    <form
      aria-label="调用明细筛选"
      onSubmit={handleSubmit}
      className="space-y-3 rounded-lg border bg-muted/25 p-3 sm:p-4"
    >
      <div className="grid grid-cols-1 gap-x-4 gap-y-2.5 sm:grid-cols-2 xl:grid-cols-3">
        <div className={fieldClass}>
          <label htmlFor={userInputId} className={labelClass}>客户邮箱</label>
          <AuditUserPicker
            inputId={userInputId}
            instanceId={instanceId}
            generation={generation}
            credGen={credGen}
            selected={draft.users}
            userDir={userDir}
            onDiscoverUsers={onDiscoverUsers}
            onToggleUser={toggleDraftUser}
            onClearUsers={() => updateDraft({ users: [] })}
            onAuthRequired={onAuthRequired}
          />
        </div>
        <label className={fieldClass}>
          <span className={labelClass}>API Key</span>
          <Input
            className={inputClass}
            inputMode="numeric"
            placeholder="API Key ID"
            value={draft.apiKeyId}
            onChange={(event) => updateDraft({ apiKeyId: event.target.value })}
          />
        </label>
        <label className={fieldClass}>
          <span className={labelClass}>分组 ID</span>
          <Input
            className={inputClass}
            inputMode="numeric"
            placeholder="正整数分组 ID"
            value={draft.groupId}
            onChange={(event) => updateDraft({ groupId: event.target.value })}
          />
        </label>
        <AuditFilterSuggestInput
          {...suggestScope}
          field="model"
          label="模型"
          value={draft.model}
          onChange={(model) => updateDraft({ model })}
        />
        <AuditFilterSuggestInput
          {...suggestScope}
          field="upstream_model"
          label="上游模型"
          value={draft.upstreamModel}
          onChange={(upstreamModel) => updateDraft({ upstreamModel })}
        />
        <AuditFilterSuggestInput
          {...suggestScope}
          field="inbound_endpoint"
          label="入口路径"
          value={draft.inboundEndpoint}
          onChange={(inboundEndpoint) => updateDraft({ inboundEndpoint })}
        />
        <AuditFilterSuggestInput
          {...suggestScope}
          field="ip"
          label="IP / 网段"
          placeholder="1.2.3.4 或 10.0.0.0/24"
          value={draft.ip}
          onChange={(ip) => updateDraft({ ip, ipRawExact: "" })}
          onSelect={(value) => updateDraft({ ip: value, ipRawExact: "" })}
          filterOption={(value) => !/[,\s]/.test(value)}
        />
        <label className={fieldClass}>
          <span className={labelClass}>客户端</span>
          <select
            className={selectClass}
            value={draft.clientFamily}
            onChange={(event) =>
              updateDraft({ clientFamily: event.target.value as AuditFilterFields["clientFamily"] })
            }
          >
            <option value="">全部客户端</option>
            {Object.entries(usageAuditClientLabels).map(([family, label]) => (
              <option key={family} value={family}>{label}</option>
            ))}
          </select>
        </label>
        <AuditFilterSuggestInput
          {...suggestScope}
          field="ua"
          label="User-Agent"
          placeholder={auditUAModes[draft.uaMode].placeholder}
          value={draft.ua}
          onChange={(ua) => updateDraft({ ua })}
        />
        <label className={fieldClass}>
          <span className={labelClass}>匹配方式</span>
          <select
            className={selectClass}
            title="包含/排除按关键词做子串匹配；完全匹配要求整段 UA 一致。多个筛选条件同时满足。"
            value={draft.uaMode}
            onChange={(event) =>
              updateDraft({ uaMode: event.target.value as AuditFilterFields["uaMode"] })
            }
          >
            {Object.entries(auditUAModes).map(([mode, { label }]) => (
              <option key={mode} value={mode}>{label}</option>
            ))}
          </select>
        </label>
        <label className={fieldClass}>
          <span className={labelClass}>计费类型</span>
          <select
            className={selectClass}
            value={draft.billingType}
            onChange={(event) =>
              updateDraft({ billingType: event.target.value as AuditFilterFields["billingType"] })
            }
          >
            <option value="">全部</option>
            <option value="0">按量余额</option>
            <option value="1">订阅套餐</option>
          </select>
        </label>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">
          多个条件同时满足；UA 的「包含/排除」按关键词做子串匹配，「完全匹配」要求整段 UA 一字不差。
        </p>
        <div className="flex justify-end gap-2">
          <Button type="submit" size="sm" className="text-xs">搜索</Button>
          <Button type="button" size="sm" variant="outline" className="text-xs" onClick={resetFilters}>
            重置
          </Button>
        </div>
      </div>
    </form>
  )
}

function AuditRecordsTable({
  items,
  coverageComplete,
  hasAnyFilter,
  userDir,
  ipMeta,
  copiedKey,
  onCopy,
  onResetFilters,
  onPickUser,
  onFilterKey,
  onFilterModel,
  onFilterUpstreamModel,
  onFilterInboundEndpoint,
  onFilterIP,
  onFilterClientFamily,
  onFilterUA,
}: {
  items: SiteOpsUsageAuditItem[]
  coverageComplete: boolean
  hasAnyFilter: boolean
  userDir: Record<string, SiteOpsUsageAuditUser>
  ipMeta?: Record<string, IPLocation>
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
  onResetFilters: () => void
  onPickUser: (user: SiteOpsUsageAuditUser) => void
  onFilterKey: (apiKeyId: string) => void
  onFilterModel: (model: string) => void
  onFilterUpstreamModel: (upstreamModel: string) => void
  onFilterInboundEndpoint: (endpoint: string) => void
  onFilterIP: (ip: string, rawExact?: boolean) => void
  onFilterClientFamily: (family: SiteOpsUsageAuditClientFamily) => void
  onFilterUA: (uaRaw: string) => void
}) {
  return (
    <Table className="min-w-[74rem] table-fixed">
      <TableHeader>
        <TableRow className="bg-muted/25 hover:bg-muted/25">
          <TableHead className="w-40 text-xs font-semibold text-foreground/80">调用时间</TableHead>
          <TableHead className="w-60 text-xs font-semibold text-foreground/80">客户邮箱 / API Key</TableHead>
          <TableHead className="w-52 text-xs font-semibold text-foreground/80">模型 / 入口</TableHead>
          <TableHead className="w-56 text-xs font-semibold text-foreground/80">IP 地址 / 归属地</TableHead>
          <TableHead className="w-80 text-xs font-semibold text-foreground/80">客户端 / User-Agent</TableHead>
          <TableHead className="w-36 text-right text-xs font-semibold text-foreground/80">Tokens / 费用</TableHead>
        </TableRow>
      </TableHeader>

      <TableBody>
        {items.length === 0 ? (
          <TableRow className="hover:bg-transparent">
            <TableCell colSpan={6} className="py-14 text-center">
              <div className="mx-auto flex max-w-md flex-col items-center gap-3">
                <p className="text-sm text-muted-foreground">
                  {coverageComplete
                    ? "当前筛选条件下无匹配调用记录。"
                    : "当前已缓存区间内无匹配调用记录，后台正在回填其余时段。"}
                </p>
                {hasAnyFilter && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-8 gap-1.5 text-xs"
                    onClick={onResetFilters}
                  >
                    <RotateCcw className="size-3.5" />
                    一键重置筛选
                  </Button>
                )}
              </div>
            </TableCell>
          </TableRow>
        ) : (
          items.map((record) => {
            const ipCopyKey = `rec-ip:${record.id}`
            const uaCopyKey = `rec-ua:${record.id}`
            const resolvedUser = userDir[record.user_id] ?? {
              user_id: record.user_id,
              email: "",
              state: "pending" as const,
            }
            const userDisplay = usageAuditUserDisplay(record.user_id, resolvedUser)
            const keyDisplay = formatUsageAuditAPIKey(record.api_key_id, record.api_key_name)
            const client = usageAuditClientDetails(record)
            const ipLoc = resolveIPMeta(ipMeta, record.ip, record.ip_raw)

            return (
              <TableRow key={record.id} className="group">
                {/* 1. 调用时间 */}
                <TableCell className="py-3 align-top whitespace-normal overflow-hidden font-mono text-xs text-muted-foreground tabular-nums">
                  {analyticsTime(record.created_at)}
                </TableCell>

                {/* 2. 客户邮箱 / API Key */}
                <TableCell className="py-3 align-top whitespace-normal overflow-hidden">
                  <button
                    type="button"
                    onClick={() => onPickUser(resolvedUser)}
                    title={`点击筛选客户 ${userDisplay.primary}`}
                    className="block w-full truncate text-left font-mono text-[13px] font-medium text-foreground underline-offset-2 hover:text-primary hover:underline"
                  >
                    {userDisplay.primary}
                  </button>
                  <div className="mt-1 flex min-w-0 items-center gap-1 font-mono text-xs text-muted-foreground">
                    {userDisplay.secondary && <span className="shrink-0">{userDisplay.secondary}</span>}
                    {userDisplay.secondary && <span className="shrink-0">·</span>}
                    <button
                      type="button"
                      onClick={() => onFilterKey(record.api_key_id)}
                      className="min-w-0 truncate text-left underline-offset-2 hover:text-primary hover:underline"
                      title={`点击筛选 ${keyDisplay.full}`}
                    >
                      {keyDisplay.primary}
                      {keyDisplay.idTag ? ` (${keyDisplay.idTag})` : ""}
                    </button>
                  </div>
                </TableCell>

                {/* 3. 模型 / 入口（model / upstream_model / inbound_endpoint 均可点击筛选） */}
                <TableCell className="py-3 align-top whitespace-normal overflow-hidden">
                  {record.model ? (
                    <button
                      type="button"
                      onClick={() => onFilterModel(record.model)}
                      title={`点击按模型「${record.model}」筛选`}
                      className="block max-w-full break-all text-left font-mono text-[13px] font-medium leading-snug text-foreground underline-offset-2 hover:text-primary hover:underline"
                    >
                      {record.model}
                    </button>
                  ) : (
                    <span className="font-mono text-[13px] text-muted-foreground">—</span>
                  )}

                  {record.upstream_model && record.upstream_model !== record.model && (
                    <div className="mt-1">
                      <button
                        type="button"
                        onClick={() => onFilterUpstreamModel(record.upstream_model)}
                        title={`点击按上游模型「${record.upstream_model}」筛选`}
                        className="inline-flex max-w-full items-center rounded-md border border-amber-500/40 bg-amber-500/12 px-1.5 py-0.5 text-left font-mono text-xs leading-tight break-all text-amber-800 transition-colors hover:bg-amber-500/20 dark:border-amber-400/40 dark:bg-amber-400/15 dark:text-amber-300"
                      >
                        上游 {record.upstream_model}
                      </button>
                    </div>
                  )}

                  {record.inbound_endpoint && (
                    <div className="mt-1">
                      <button
                        type="button"
                        onClick={() => onFilterInboundEndpoint(record.inbound_endpoint)}
                        title={`点击按入口路径「${record.inbound_endpoint}」筛选`}
                        className="inline-flex max-w-full items-center rounded-md border border-cyan-500/35 bg-cyan-500/10 px-1.5 py-0.5 text-left font-mono text-xs leading-tight text-cyan-800 transition-colors hover:bg-cyan-500/20 dark:border-cyan-400/35 dark:bg-cyan-400/15 dark:text-cyan-300"
                      >
                        <span className="truncate">{record.inbound_endpoint}</span>
                      </button>
                    </div>
                  )}
                </TableCell>

                {/* 4. IP 地址 / 归属地 */}
                <TableCell className="py-3 align-top whitespace-normal overflow-hidden">
                  {record.ip_raw ? (
                    <div className="space-y-1.5">
                      <div className="flex min-w-0 items-start gap-1">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <button
                              type="button"
                              className="min-w-0 flex-1 break-all text-left font-mono text-[13px] font-medium leading-snug text-foreground underline-offset-2 hover:text-primary hover:underline"
                              onClick={() => onFilterIP(record.ip_raw, record.ip_ambiguous)}
                            >
                              {record.ip_raw}
                            </button>
                          </TooltipTrigger>
                          {record.ip_raw.length > 20 && (
                            <TooltipContent className="max-w-sm break-all font-mono text-xs">
                              {record.ip_raw}
                            </TooltipContent>
                          )}
                        </Tooltip>
                        <button
                          type="button"
                          title="复制原始 IP"
                          aria-label={`复制 IP ${record.ip_raw}`}
                          onClick={() => onCopy(ipCopyKey, record.ip_raw)}
                          className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground opacity-55 transition-opacity group-hover:opacity-100 hover:bg-muted hover:text-foreground"
                        >
                          {copiedKey === ipCopyKey ? (
                            <Check className="size-3.5 text-emerald-600" />
                          ) : (
                            <Copy className="size-3.5" />
                          )}
                        </button>
                      </div>
                      <IPGeoDisplay location={ipLoc} variant="stacked" />
                    </div>
                  ) : (
                    <span className="text-xs text-muted-foreground">—</span>
                  )}
                  {record.ip_ambiguous && (
                    <Badge
                      variant="outline"
                      className="mt-1 border-amber-500/40 bg-amber-500/12 px-1.5 py-0.5 text-xs text-amber-800 dark:text-amber-300"
                    >
                      多跳 / 非单 IP
                    </Badge>
                  )}
                </TableCell>

                {/* 5. 客户端 / User-Agent */}
                <TableCell className="py-3 align-top whitespace-normal overflow-hidden">
                  <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => onFilterClientFamily(record.client_family)}
                      title={`${client.label} · 点击按客户端家族「${client.familyLabel}」筛选`}
                      className={`inline-flex max-w-full items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-medium transition-colors ${clientFamilyBadgeCls(record.client_family)}`}
                    >
                      <span
                        className={`size-1.5 shrink-0 rounded-full ${familyDotCls[record.client_family] ?? "bg-primary"}`}
                      />
                      <span className="truncate">
                        {!record.ua_raw && record.client_family === "missing" ? "未上报 UA" : client.label}
                      </span>
                    </button>
                    {client.platformLabel && (
                      <Badge variant="secondary" className="px-2 py-0.5 text-xs font-normal text-muted-foreground">
                        {client.platformLabel}
                      </Badge>
                    )}
                    {record.ua_raw ? (
                      <div className="inline-flex shrink-0 items-center gap-1">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <button
                              type="button"
                              title="点击按完整 UA 精确筛选"
                              aria-label="按完整 UA 精确筛选"
                              className="rounded border px-1 text-xs text-muted-foreground hover:border-primary/40 hover:text-primary"
                              onClick={() => onFilterUA(record.ua_raw)}
                            >
                              UA
                            </button>
                          </TooltipTrigger>
                          <TooltipContent className="max-w-[min(28rem,calc(100vw-2rem))] font-mono text-xs">
                            <div className="max-h-48 overflow-y-auto break-all whitespace-pre-wrap">{record.ua_raw}</div>
                          </TooltipContent>
                        </Tooltip>
                        <button
                          type="button"
                          title="复制完整 UA"
                          aria-label="复制完整 UA"
                          onClick={() => onCopy(uaCopyKey, record.ua_raw)}
                          className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                        >
                          {copiedKey === uaCopyKey ? (
                            <Check className="size-3.5 text-emerald-600" />
                          ) : (
                            <Copy className="size-3.5" />
                          )}
                        </button>
                      </div>
                    ) : record.client_family !== "missing" && (
                      <span className="text-xs text-muted-foreground">未上报 UA</span>
                    )}
                  </div>
                </TableCell>

                {/* 6. Tokens / 费用 + 计费语义色标签 */}
                <TableCell className="py-3 align-top whitespace-normal overflow-hidden text-right tabular-nums">
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <span className="cursor-help font-mono text-[13px] font-semibold text-foreground">
                        {formatTokens(record.total_tokens)}
                      </span>
                    </TooltipTrigger>
                    <TooltipContent className="font-mono text-xs">
                      <div className="space-y-0.5">
                        <div>输入：{record.input_tokens.toLocaleString()}</div>
                        <div>输出：{record.output_tokens.toLocaleString()}</div>
                        <div>缓存写：{record.cache_creation_tokens.toLocaleString()}</div>
                        <div>缓存读：{record.cache_read_tokens.toLocaleString()}</div>
                      </div>
                    </TooltipContent>
                  </Tooltip>
                  <p className="mt-0.5 font-mono text-[13px] font-medium text-muted-foreground">
                    {money(record.actual_cost, { precise: true })}
                  </p>
                  {(record.billing_type === 0 || record.billing_type === 1) && (
                    <div className="mt-1 flex justify-end">
                      <span
                        className={`inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium leading-tight ${
                          record.billing_type === 1
                            ? "border-violet-500/35 bg-violet-500/12 text-violet-700 dark:border-violet-400/35 dark:bg-violet-400/15 dark:text-violet-300"
                            : "border-emerald-500/35 bg-emerald-500/12 text-emerald-700 dark:border-emerald-400/35 dark:bg-emerald-400/15 dark:text-emerald-300"
                        }`}
                      >
                        {record.billing_type === 1 ? "订阅" : "按量"}
                      </span>
                    </div>
                  )}
                </TableCell>
              </TableRow>
            )
          })
        )}
      </TableBody>
    </Table>
  )
}
