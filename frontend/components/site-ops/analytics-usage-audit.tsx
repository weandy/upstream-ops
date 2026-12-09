import {
  useCallback,
  useEffect,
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
  Filter,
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
  SlidersHorizontal,
  Sparkles,
  Users,
  X,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { Switch } from "@/components/ui/switch"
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
  SiteOpsUsageAuditFilters,
  SiteOpsUsageAuditIPBucket,
  SiteOpsUsageAuditItem,
  SiteOpsUsageAuditQueryResponse,
  SiteOpsUsageAuditQueryScope,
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

interface AuditAppliedFilters {
  preset: UsageAuditPreset
  customStartDate: string
  customEndDate: string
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
  uaMode: "substring" | "exact"
  clientFamily: "" | SiteOpsUsageAuditClientFamily
}

interface ActiveQuerySpec {
  window: SiteOpsUsageAuditWindow
  filters: SiteOpsUsageAuditFilters
  page: number
  pageSize: number
  scope: SiteOpsUsageAuditQueryScope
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

const selectClass =
  "h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

const presets: ReadonlyArray<{ key: UsageAuditPreset; label: string }> = [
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
    else filters.ua = ua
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
        scope: "detail" as SiteOpsUsageAuditQueryScope,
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

  // 分布排行 & 排查线索默认折叠；展开后按需请求 scope="full"
  const [distributionsExpanded, setDistributionsExpanded] = useState(false)
  const [fullDataKey, setFullDataKey] = useState<string>("")
  const [fullLoading, setFullLoading] = useState(false)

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

  const distributionsExpandedRef = useRef(distributionsExpanded)
  useEffect(() => {
    distributionsExpandedRef.current = distributionsExpanded
  }, [distributionsExpanded])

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
      scope: distributionsExpandedRef.current ? "full" : "detail",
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

    if (activeSpec.scope === "full") {
      setFullLoading(true)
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
      scope: activeSpec.scope,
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
      if (activeSpec.scope === "full") {
        setFullDataKey(`${currentFp}::${res.data_revision}`)
      }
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
          setFullLoading(false)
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
            scope: distributionsExpandedRef.current ? "full" : "detail",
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
      opts?: { reanchorWindow?: boolean; resetEnsured?: boolean; forceScope?: SiteOpsUsageAuditQueryScope },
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
      const nextScope = opts?.forceScope ?? (distributionsExpandedRef.current ? "full" : "detail")
      setActiveSpec((prev) => ({
        window: nextWin,
        filters: built.filters,
        page: 1,
        pageSize: prev.pageSize,
        scope: nextScope,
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

  const handleToggleDistributions = useCallback(
    (forceOpen?: boolean) => {
      const nextOpen = forceOpen !== undefined ? forceOpen : !distributionsExpanded
      setDistributionsExpanded(nextOpen)
      if (nextOpen && !hasFullData) {
        setActiveSpec((prev) => ({
          ...prev,
          scope: "full",
          snapshot: undefined,
          silent: Boolean(queryData),
          seq: prev.seq + 1,
        }))
      }
    },
    [distributionsExpanded, hasFullData, queryData],
  )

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
          scope: distributionsExpandedRef.current ? "full" : "detail",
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
            scope: distributionsExpandedRef.current ? "full" : "detail",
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
    if (!queryData || nextPage < 1 || nextPage > Math.max(queryData.total_pages, 1) || nextPage === queryData.page) {
      return
    }
    setActiveSpec((prev) => ({
      ...prev,
      page: nextPage,
      scope: distributionsExpandedRef.current ? "full" : "detail",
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
      scope: distributionsExpandedRef.current ? "full" : "detail",
      snapshot: queryData?.snapshot || undefined,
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
            scope: "full",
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
  const moreConditionCount =
    (appliedFilters.groupId.trim() !== "" ? 1 : 0) + (appliedFilters.billingType !== "" ? 1 : 0)
  const hasAnyFilter =
    hasScopedUserOrKey ||
    hasTraceDimension ||
    hasModelDimension ||
    moreConditionCount > 0

  const effectiveCoverage = syncStatus ?? queryData?.coverage
  const hasRealMissingGap = hasMeaningfulUsageAuditGap(
    effectiveCoverage,
    activeSpec.window,
    syncStatus?.last_success_at,
  )
  const isEffectivelySynced = Boolean(effectiveCoverage && !hasRealMissingGap)

  const totalHits = hasFullData && queryData ? (queryData.summary?.requests ?? queryData.total) : (queryData?.total ?? 0)
  const cluesCount = hasFullData && queryData ? (queryData.clues?.total ?? 0) : 0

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
                    {totalHits.toLocaleString()}{" "}
                    <span className="text-xs font-normal text-muted-foreground">次</span>
                  </p>
                  {hasFullData ? (
                    <p className="mt-1 font-mono text-xs text-muted-foreground tabular-nums">
                      实际消耗{" "}
                      <strong className="font-medium text-foreground">
                        {money(queryData.summary.actual_cost, { precise: true })}
                      </strong>
                    </p>
                  ) : (
                    <div className="mt-1 flex items-center justify-between gap-1 text-xs text-muted-foreground">
                      <span>当前条件总命中</span>
                      <button
                        type="button"
                        onClick={() => handleToggleDistributions(true)}
                        className="font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                      >
                        展开看总消耗
                      </button>
                    </div>
                  )}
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
                  {hasFullData ? (
                    <>
                      <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                        {queryData.summary.unique_ips.toLocaleString()}{" "}
                        <span className="text-xs font-normal text-muted-foreground">个</span>
                      </p>
                      <p className="mt-1 text-xs text-muted-foreground tabular-nums">
                        多跳/非单 IP {queryData.summary.ambiguous_ip_records.toLocaleString()} · 缺失{" "}
                        {queryData.summary.missing_ip_records.toLocaleString()}
                      </p>
                    </>
                  ) : (
                    <KPIDeferredHint
                      loading={fullLoading}
                      toneCls="text-sky-600 dark:text-sky-400"
                      onExpand={() => handleToggleDistributions(true)}
                    />
                  )}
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
                  {hasFullData ? (
                    <>
                      <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                        {queryData.summary.unique_user_agents.toLocaleString()}{" "}
                        <span className="text-xs font-normal text-muted-foreground">种 UA</span>
                      </p>
                      <p className="mt-1 text-xs text-muted-foreground tabular-nums">
                        {queryData.summary.unique_client_families} 类客户端 · 缺失{" "}
                        {queryData.summary.missing_ua_records.toLocaleString()}
                      </p>
                    </>
                  ) : (
                    <KPIDeferredHint
                      loading={fullLoading}
                      toneCls="text-violet-600 dark:text-violet-400"
                      onExpand={() => handleToggleDistributions(true)}
                    />
                  )}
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
                  {hasFullData ? (
                    <>
                      <p className="mt-1.5 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                        {queryData.summary.unique_users.toLocaleString()}{" "}
                        <span className="text-xs font-normal text-muted-foreground">位</span>
                      </p>
                      <p className="mt-1 text-xs text-muted-foreground tabular-nums">
                        总计 {formatTokens(queryData.summary.total_tokens)} (
                        {queryData.summary.total_tokens.toLocaleString()})
                      </p>
                    </>
                  ) : (
                    <KPIDeferredHint
                      loading={fullLoading}
                      toneCls="text-emerald-600 dark:text-emerald-400"
                      onExpand={() => handleToggleDistributions(true)}
                    />
                  )}
                </div>
              </div>

              {/* 3. 默认折叠的「分布排行 & 排查线索」面板 */}
              <section
                aria-label="分布排行与排查线索"
                className="overflow-hidden rounded-xl border bg-card"
              >
                <button
                  type="button"
                  aria-expanded={distributionsExpanded}
                  onClick={() => handleToggleDistributions()}
                  className="flex w-full flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-left transition-colors hover:bg-muted/35"
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <BarChart3 className="size-4 text-primary" />
                    <span className="text-[13px] font-semibold text-foreground">
                      {distributionsExpanded ? "收起分布排行与排查线索 ▴" : "展开分布排行与排查线索 ▾"}
                    </span>
                    {hasFullData && cluesCount > 0 && (
                      <Badge
                        variant="outline"
                        className="border-amber-500/45 bg-amber-500/12 px-2 py-0.5 text-xs font-medium text-amber-800 tabular-nums dark:border-amber-400/40 dark:bg-amber-400/15 dark:text-amber-300"
                      >
                        <Sparkles className="mr-1 size-3" />
                        {cluesCount} 条排查线索
                      </Badge>
                    )}
                    {hasFullData && cluesCount === 0 && (
                      <Badge variant="secondary" className="px-2 py-0.5 text-xs tabular-nums">
                        IP {queryData.ip_buckets?.total ?? 0} · 客户端 {queryData.client_buckets?.total ?? 0} · 客户{" "}
                        {queryData.user_buckets?.total ?? 0}
                      </Badge>
                    )}
                    {!hasFullData && !fullLoading && (
                      <span className="text-xs text-muted-foreground">
                        按需加载 IP / 客户端 / UA / 客户排行与异常共享线索
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-2 text-xs text-muted-foreground">
                    {fullLoading && (
                      <span className="inline-flex items-center gap-1.5 text-primary">
                        <Loader2 className="size-3.5 animate-spin" />
                        加载全量分布…
                      </span>
                    )}
                    {distributionsExpanded ? (
                      <ChevronUp className="size-4" />
                    ) : (
                      <ChevronDown className="size-4" />
                    )}
                  </div>
                </button>

                {distributionsExpanded && (
                  <div className="space-y-3 border-t bg-muted/10 p-3.5">
                    {fullLoading && !hasFullData ? (
                      <div className="flex items-center justify-center gap-2 py-10 text-xs text-muted-foreground">
                        <Loader2 className="size-4 animate-spin text-primary" />
                        正在聚合全量分布排行与共享线索…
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

              {/* 4. 「调用明细」核心区紧贴首屏（吸顶紧凑工具栏 + 6 列表头就近筛选） */}
              <section aria-label="调用明细" className="rounded-xl border bg-card">
                {/* 吸顶紧凑工具栏 */}
                <div className="sticky top-0 z-20 space-y-2.5 rounded-t-xl border-b bg-card/95 px-4 py-3 backdrop-blur supports-[backdrop-filter]:bg-card/85">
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

                      {/* 快捷客户邮箱搜索 */}
                      <div className="w-64 sm:w-72">
                        <AuditUserPicker
                          instanceId={id}
                          generation={generation}
                          credGen={cred_gen}
                          selected={appliedFilters.users}
                          userDir={userDir}
                          onDiscoverUsers={(list) => setUserDir((prev) => mergeUserIntoMap(prev, list))}
                          onToggleUser={toggleUserFilter}
                          onClearUsers={() => commitFilters({ ...appliedFilters, users: [] })}
                          onAuthRequired={() => authRef.current()}
                        />
                      </div>

                      {/* 更多条件 Popover（分组 ID / 计费类型等） */}
                      <MoreFiltersPopover
                        appliedFilters={appliedFilters}
                        activeCount={moreConditionCount}
                        onApply={(patch) => commitFilters({ ...appliedFilters, ...patch })}
                      />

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
                        disabled={queryBusy}
                        onPageChange={handlePageChange}
                      />
                    </div>
                  </div>

                  {/* 按维度分色的已生效条件 Chips（严格读取 appliedFilters） */}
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
                          label={`UA(${appliedFilters.uaMode === "exact" ? "精确" : "包含"}): ${appliedFilters.ua}`}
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

                {/* 表格区（6 列表头漏斗 Popover；零命中也保留完整表头） */}
                <div className="overflow-x-auto">
                  <AuditRecordsTable
                    instanceId={id}
                    generation={generation}
                    credGen={cred_gen}
                    items={queryData.items}
                    coverageComplete={isEffectivelySynced}
                    hasAnyFilter={hasAnyFilter}
                    appliedFilters={appliedFilters}
                    userDir={userDir}
                    ipMeta={mergedIPMeta}
                    copiedKey={copiedKey}
                    onCopy={copy}
                    onDiscoverUsers={(list) => setUserDir((prev) => mergeUserIntoMap(prev, list))}
                    onAuthRequired={() => authRef.current()}
                    onApplyPatch={(patch) => commitFilters({ ...appliedFilters, ...patch })}
                    onSelectPreset={handlePresetClick}
                    onApplyCustomWindow={applyCustomWindow}
                    onResetFilters={handleResetFilters}
                    onPickUser={focusSingleUser}
                    onToggleUser={toggleUserFilter}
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
                      disabled={queryBusy}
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

function KPIDeferredHint({
  loading,
  toneCls,
  onExpand,
}: {
  loading: boolean
  toneCls: string
  onExpand: () => void
}) {
  return (
    <div className="mt-2.5 flex items-center justify-between gap-2">
      <span className="text-xs text-muted-foreground">
        {loading ? "正在聚合…" : "默认折叠以加速明细"}
      </span>
      <button
        type="button"
        disabled={loading}
        onClick={onExpand}
        className={`inline-flex shrink-0 items-center gap-1 text-xs font-medium hover:underline disabled:opacity-60 ${toneCls}`}
      >
        {loading ? <Loader2 className="size-3 animate-spin" /> : null}
        展开分布查看
      </button>
    </div>
  )
}

function MoreFiltersPopover({
  appliedFilters,
  activeCount,
  onApply,
}: {
  appliedFilters: AuditAppliedFilters
  activeCount: number
  onApply: (patch: Partial<AuditAppliedFilters>) => boolean
}) {
  const [open, setOpen] = useState(false)
  const [groupDraft, setGroupDraft] = useState(appliedFilters.groupId)
  const [billingDraft, setBillingDraft] = useState<AuditAppliedFilters["billingType"]>(
    appliedFilters.billingType,
  )

  function handleOpenChange(nextOpen: boolean) {
    if (nextOpen) {
      setGroupDraft(appliedFilters.groupId)
      setBillingDraft(appliedFilters.billingType)
    }
    setOpen(nextOpen)
  }

  function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const ok = onApply({ groupId: groupDraft, billingType: billingDraft })
    if (ok) setOpen(false)
  }

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          size="sm"
          variant={activeCount > 0 ? "secondary" : "outline"}
          className={`h-8 gap-1.5 text-xs ${
            activeCount > 0 ? "border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-200" : ""
          }`}
        >
          <SlidersHorizontal className="size-3.5" />
          更多条件
          {activeCount > 0 && (
            <Badge variant="secondary" className="h-4.5 px-1.5 text-xs tabular-nums">
              {activeCount}
            </Badge>
          )}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-3.5">
        <form onSubmit={handleSubmit} className="space-y-3">
          <div className="flex items-center justify-between">
            <span className="text-xs font-semibold text-foreground">更多筛选条件</span>
            {activeCount > 0 && (
              <button
                type="button"
                onClick={() => {
                  onApply({ groupId: "", billingType: "" })
                  setOpen(false)
                }}
                className="text-xs text-muted-foreground hover:text-foreground"
              >
                清空
              </button>
            )}
          </div>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">分组 ID</span>
            <Input
              className="h-8 font-mono text-xs"
              inputMode="numeric"
              placeholder="正整数分组 ID"
              value={groupDraft}
              onChange={(e) => setGroupDraft(e.target.value)}
            />
          </label>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">计费类型</span>
            <select
              className={selectClass}
              value={billingDraft}
              onChange={(e) => setBillingDraft(e.target.value as AuditAppliedFilters["billingType"])}
            >
              <option value="">全部计费方式</option>
              <option value="0">按量余额</option>
              <option value="1">订阅套餐</option>
            </select>
          </label>

          <div className="flex items-center justify-end gap-1.5 border-t pt-2.5">
            <Button type="button" size="sm" variant="ghost" className="h-7 text-xs" onClick={() => setOpen(false)}>
              取消
            </Button>
            <Button type="submit" size="sm" className="h-7 text-xs">
              应用
            </Button>
          </div>
        </form>
      </PopoverContent>
    </Popover>
  )
}

function ColumnFilterButton({
  label,
  active,
  open,
  onOpenChange,
  align = "start",
  contentClassName,
  children,
}: {
  label: string
  active: boolean
  open: boolean
  onOpenChange: (open: boolean) => void
  align?: "start" | "center" | "end"
  contentClassName?: string
  children: ReactNode
}) {
  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          title={`筛选「${label}」`}
          aria-label={`筛选 ${label}`}
          className={`relative inline-flex size-6 shrink-0 items-center justify-center rounded-md border transition-colors ${
            active
              ? "border-primary/40 bg-primary/12 text-primary hover:bg-primary/20"
              : "border-transparent text-muted-foreground hover:border-border hover:bg-muted hover:text-foreground"
          }`}
        >
          <Filter className="size-3.5" />
          {active && (
            <span
              aria-hidden="true"
              className="absolute -top-0.5 -right-0.5 size-2 rounded-full bg-primary ring-2 ring-card"
            />
          )}
        </button>
      </PopoverTrigger>
      <PopoverContent align={align} className={contentClassName ?? "w-72 p-3.5"}>
        {children}
      </PopoverContent>
    </Popover>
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
  instanceId,
  generation,
  credGen,
  selected,
  userDir,
  inlineDropdown = false,
  onDiscoverUsers,
  onToggleUser,
  onClearUsers,
  onAuthRequired,
}: {
  instanceId: number
  generation: number
  credGen: number
  selected: SiteOpsUsageAuditUser[]
  userDir: Record<string, SiteOpsUsageAuditUser>
  inlineDropdown?: boolean
  onDiscoverUsers: (users: SiteOpsUsageAuditUser[]) => void
  onToggleUser: (user: SiteOpsUsageAuditUser) => void
  onClearUsers: () => void
  onAuthRequired: () => void
}) {
  const [query, setQuery] = useState("")
  const [open, setOpen] = useState(inlineDropdown)
  const [loading, setLoading] = useState(false)
  const [results, setResults] = useState<SiteOpsUsageAuditUser[]>([])
  const [dirState, setDirState] = useState<string>("")
  const [pendingUsers, setPendingUsers] = useState(0)
  const [activeIndex, setActiveIndex] = useState(0)
  const containerRef = useRef<HTMLDivElement | null>(null)
  const discoverRef = useRef(onDiscoverUsers)
  const authRef = useRef(onAuthRequired)
  useEffect(() => {
    discoverRef.current = onDiscoverUsers
    authRef.current = onAuthRequired
  }, [onDiscoverUsers, onAuthRequired])

  // Close floating dropdown on outside click
  useEffect(() => {
    if (inlineDropdown || !open) return
    const onPointerDown = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setOpen(false)
      }
    }
    document.addEventListener("mousedown", onPointerDown)
    return () => document.removeEventListener("mousedown", onPointerDown)
  }, [inlineDropdown, open])

  // Debounced user email search when dropdown is open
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
          setActiveIndex(0)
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

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (!open && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      setOpen(true)
      return
    }
    if (!open) return
    if (event.key === "Escape" && !inlineDropdown) {
      event.preventDefault()
      setOpen(false)
    } else if (event.key === "ArrowDown") {
      event.preventDefault()
      setActiveIndex((idx) => (results.length ? (idx + 1) % results.length : 0))
    } else if (event.key === "ArrowUp") {
      event.preventDefault()
      setActiveIndex((idx) => (results.length ? (idx - 1 + results.length) % results.length : 0))
    } else if (event.key === "Enter" && results[activeIndex]) {
      event.preventDefault()
      onToggleUser(results[activeIndex])
    }
  }

  return (
    <div ref={containerRef} className="relative">
      <div className="relative flex items-center">
        <Users className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground" />
        <Input
          className="h-8 pr-16 pl-8 text-xs"
          placeholder={
            selected.length > 0
              ? `已选 ${selected.length} 位客户，输入邮箱继续添加…`
              : "搜索客户邮箱（支持多选）…"
          }
          value={query}
          onFocus={() => setOpen(true)}
          onChange={(e) => {
            setQuery(e.target.value)
            if (!open) setOpen(true)
          }}
          onKeyDown={handleKeyDown}
        />
        <div className="absolute right-1.5 flex items-center gap-1">
          {loading && <Loader2 className="size-3.5 animate-spin text-muted-foreground" />}
          {selected.length > 0 && (
            <button
              type="button"
              onClick={onClearUsers}
              className="rounded px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
              title="清空已选客户，恢复全站范围"
            >
              清空
            </button>
          )}
        </div>
      </div>

      {open && (
        <div
          role="listbox"
          aria-label="客户邮箱搜索结果"
          className={
            inlineDropdown
              ? "mt-1.5 max-h-48 w-full overflow-y-auto rounded-lg border bg-background p-1 text-foreground"
              : "absolute z-30 mt-1 max-h-64 w-full overflow-y-auto rounded-lg border bg-popover p-1 text-popover-foreground shadow-md"
          }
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
                  type="button"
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
                      <p className="font-mono text-xs text-muted-foreground">{display.secondary}</p>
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

type ColumnFilterKey = "time" | "user" | "model" | "ip" | "ua" | "billing"

function AuditRecordsTable({
  instanceId,
  generation,
  credGen,
  items,
  coverageComplete,
  hasAnyFilter,
  appliedFilters,
  userDir,
  ipMeta,
  copiedKey,
  onCopy,
  onDiscoverUsers,
  onAuthRequired,
  onApplyPatch,
  onSelectPreset,
  onApplyCustomWindow,
  onResetFilters,
  onPickUser,
  onToggleUser,
  onFilterKey,
  onFilterModel,
  onFilterUpstreamModel,
  onFilterInboundEndpoint,
  onFilterIP,
  onFilterClientFamily,
  onFilterUA,
}: {
  instanceId: number
  generation: number
  credGen: number
  items: SiteOpsUsageAuditItem[]
  coverageComplete: boolean
  hasAnyFilter: boolean
  appliedFilters: AuditAppliedFilters
  userDir: Record<string, SiteOpsUsageAuditUser>
  ipMeta?: Record<string, IPLocation>
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
  onDiscoverUsers: (users: SiteOpsUsageAuditUser[]) => void
  onAuthRequired: () => void
  onApplyPatch: (patch: Partial<AuditAppliedFilters>) => boolean
  onSelectPreset: (preset: UsageAuditPreset) => void
  onApplyCustomWindow: (startDate: string, endDate: string) => boolean
  onResetFilters: () => void
  onPickUser: (user: SiteOpsUsageAuditUser) => void
  onToggleUser: (user: SiteOpsUsageAuditUser) => void
  onFilterKey: (apiKeyId: string) => void
  onFilterModel: (model: string) => void
  onFilterUpstreamModel: (upstreamModel: string) => void
  onFilterInboundEndpoint: (endpoint: string) => void
  onFilterIP: (ip: string, rawExact?: boolean) => void
  onFilterClientFamily: (family: SiteOpsUsageAuditClientFamily) => void
  onFilterUA: (uaRaw: string) => void
}) {
  const [expandedUAIds, setExpandedUAIds] = useState<Set<string>>(() => new Set())
  const [openCol, setOpenCol] = useState<ColumnFilterKey | null>(null)

  // 各列独立的局部草稿状态（打开对应 Popover 时才从 appliedFilters 同步，应用时仅提交该列字段）
  const [colStartDate, setColStartDate] = useState(appliedFilters.customStartDate)
  const [colEndDate, setColEndDate] = useState(appliedFilters.customEndDate)
  const [colApiKeyId, setColApiKeyId] = useState(appliedFilters.apiKeyId)
  const [colModel, setColModel] = useState(appliedFilters.model)
  const [colUpstreamModel, setColUpstreamModel] = useState(appliedFilters.upstreamModel)
  const [colInboundEndpoint, setColInboundEndpoint] = useState(appliedFilters.inboundEndpoint)
  const [colIP, setColIP] = useState(appliedFilters.ip)
  const [colIPAmbiguous, setColIPAmbiguous] = useState(appliedFilters.ipAmbiguous)
  const [colClientFamily, setColClientFamily] = useState<AuditAppliedFilters["clientFamily"]>(
    appliedFilters.clientFamily,
  )
  const [colUA, setColUA] = useState(appliedFilters.ua)
  const [colUAMode, setColUAMode] = useState<AuditAppliedFilters["uaMode"]>(appliedFilters.uaMode)

  function handleColOpenChange(col: ColumnFilterKey, nextOpen: boolean) {
    if (!nextOpen) {
      setOpenCol((cur) => (cur === col ? null : cur))
      return
    }
    if (col === "time") {
      setColStartDate(appliedFilters.customStartDate)
      setColEndDate(appliedFilters.customEndDate)
    } else if (col === "user") {
      setColApiKeyId(appliedFilters.apiKeyId)
    } else if (col === "model") {
      setColModel(appliedFilters.model)
      setColUpstreamModel(appliedFilters.upstreamModel)
      setColInboundEndpoint(appliedFilters.inboundEndpoint)
    } else if (col === "ip") {
      setColIP(appliedFilters.ipRawExact ? "" : appliedFilters.ip)
      setColIPAmbiguous(appliedFilters.ipAmbiguous)
    } else if (col === "ua") {
      setColClientFamily(appliedFilters.clientFamily)
      setColUA(appliedFilters.ua)
      setColUAMode(appliedFilters.uaMode)
    }
    setOpenCol(col)
  }

  function toggleExpandUA(recordId: string) {
    setExpandedUAIds((prev) => {
      const next = new Set(prev)
      if (next.has(recordId)) next.delete(recordId)
      else next.add(recordId)
      return next
    })
  }

  // 6 列表头激活态严格从 appliedFilters 计算
  const timeActive = appliedFilters.preset !== "24h"
  const userActive = appliedFilters.users.length > 0 || appliedFilters.apiKeyId.trim() !== ""
  const modelActive =
    appliedFilters.model.trim() !== "" ||
    appliedFilters.upstreamModel.trim() !== "" ||
    appliedFilters.inboundEndpoint.trim() !== ""
  const ipActive =
    appliedFilters.ip.trim() !== "" ||
    appliedFilters.ipRawExact !== "" ||
    appliedFilters.ipAmbiguous
  const uaActive = appliedFilters.clientFamily !== "" || appliedFilters.ua !== ""
  const billingActive = appliedFilters.billingType !== ""

  return (
    <Table className="min-w-[74rem] table-fixed">
      <TableHeader>
        <TableRow className="bg-muted/25 hover:bg-muted/25">
          {/* 1. 调用时间 */}
          <TableHead className="w-40 text-xs font-semibold text-foreground/80">
            <div className="flex items-center justify-between gap-1">
              <span>调用时间</span>
              <ColumnFilterButton
                label="调用时间"
                active={timeActive}
                open={openCol === "time"}
                onOpenChange={(v) => handleColOpenChange("time", v)}
                contentClassName="w-72 p-3.5"
              >
                <div className="space-y-3">
                  <div className="text-xs font-semibold text-foreground">快捷切换时间窗</div>
                  <div className="grid grid-cols-3 gap-1.5">
                    {(
                      [
                        { key: "24h", label: "近 24 小时" },
                        { key: "7d", label: "近 7 天" },
                        { key: "30d", label: "近 30 天" },
                      ] as const
                    ).map((p) => (
                      <Button
                        key={p.key}
                        type="button"
                        size="sm"
                        variant={appliedFilters.preset === p.key ? "default" : "outline"}
                        className="h-7 px-2 text-xs"
                        onClick={() => {
                          onSelectPreset(p.key)
                          setOpenCol(null)
                        }}
                      >
                        {p.label}
                      </Button>
                    ))}
                  </div>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      if (onApplyCustomWindow(colStartDate, colEndDate)) {
                        setOpenCol(null)
                      }
                    }}
                    className="space-y-2 border-t pt-2.5"
                  >
                    <div className="text-xs font-medium text-muted-foreground">自定义日期范围</div>
                    <div className="grid gap-2">
                      <label className="grid gap-1">
                        <span className="text-xs text-muted-foreground">开始日期</span>
                        <Input
                          type="date"
                          required
                          className="h-8 font-mono text-xs"
                          value={colStartDate}
                          onChange={(e) => setColStartDate(e.target.value)}
                        />
                      </label>
                      <label className="grid gap-1">
                        <span className="text-xs text-muted-foreground">结束日期</span>
                        <Input
                          type="date"
                          required
                          className="h-8 font-mono text-xs"
                          value={colEndDate}
                          onChange={(e) => setColEndDate(e.target.value)}
                        />
                      </label>
                    </div>
                    <div className="flex justify-end gap-1.5 pt-1">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 text-xs"
                        onClick={() => setOpenCol(null)}
                      >
                        取消
                      </Button>
                      <Button type="submit" size="sm" className="h-7 text-xs">
                        应用时间窗
                      </Button>
                    </div>
                  </form>
                </div>
              </ColumnFilterButton>
            </div>
          </TableHead>

          {/* 2. 客户邮箱 / API Key */}
          <TableHead className="w-60 text-xs font-semibold text-foreground/80">
            <div className="flex items-center justify-between gap-1">
              <span>客户邮箱 / API Key</span>
              <ColumnFilterButton
                label="客户邮箱 / API Key"
                active={userActive}
                open={openCol === "user"}
                onOpenChange={(v) => handleColOpenChange("user", v)}
                contentClassName="w-80 p-3.5"
              >
                <div className="space-y-3">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-foreground">按客户邮箱 / API Key 筛选</span>
                    {userActive && (
                      <button
                        type="button"
                        onClick={() => {
                          onApplyPatch({ users: [], apiKeyId: "" })
                          setOpenCol(null)
                        }}
                        className="text-xs text-muted-foreground hover:text-foreground"
                      >
                        清空此列
                      </button>
                    )}
                  </div>

                  <div className="space-y-1.5">
                    <span className="text-xs font-medium text-muted-foreground">多选客户邮箱</span>
                    <AuditUserPicker
                      instanceId={instanceId}
                      generation={generation}
                      credGen={credGen}
                      selected={appliedFilters.users}
                      userDir={userDir}
                      inlineDropdown
                      onDiscoverUsers={onDiscoverUsers}
                      onToggleUser={onToggleUser}
                      onClearUsers={() => onApplyPatch({ users: [] })}
                      onAuthRequired={onAuthRequired}
                    />
                  </div>

                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      if (onApplyPatch({ apiKeyId: colApiKeyId })) {
                        setOpenCol(null)
                      }
                    }}
                    className="space-y-2 border-t pt-2.5"
                  >
                    <label className="grid gap-1">
                      <span className="text-xs font-medium text-muted-foreground">API Key ID（正整数）</span>
                      <Input
                        className="h-8 font-mono text-xs"
                        inputMode="numeric"
                        placeholder="如 1024"
                        value={colApiKeyId}
                        onChange={(e) => setColApiKeyId(e.target.value)}
                      />
                    </label>
                    <div className="flex justify-end gap-1.5">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 text-xs"
                        onClick={() => setOpenCol(null)}
                      >
                        关闭
                      </Button>
                      <Button type="submit" size="sm" className="h-7 text-xs">
                        应用 Key
                      </Button>
                    </div>
                  </form>
                </div>
              </ColumnFilterButton>
            </div>
          </TableHead>

          {/* 3. 模型 / 入口 */}
          <TableHead className="w-52 text-xs font-semibold text-foreground/80">
            <div className="flex items-center justify-between gap-1">
              <span>模型 / 入口</span>
              <ColumnFilterButton
                label="模型 / 入口"
                active={modelActive}
                open={openCol === "model"}
                onOpenChange={(v) => handleColOpenChange("model", v)}
                contentClassName="w-76 p-3.5"
              >
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (
                      onApplyPatch({
                        model: colModel,
                        upstreamModel: colUpstreamModel,
                        inboundEndpoint: colInboundEndpoint,
                      })
                    ) {
                      setOpenCol(null)
                    }
                  }}
                  className="space-y-2.5"
                >
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-foreground">按模型 / 入口精确筛选</span>
                    {modelActive && (
                      <button
                        type="button"
                        onClick={() => {
                          onApplyPatch({ model: "", upstreamModel: "", inboundEndpoint: "" })
                          setOpenCol(null)
                        }}
                        className="text-xs text-muted-foreground hover:text-foreground"
                      >
                        清空此列
                      </button>
                    )}
                  </div>
                  <label className="grid gap-1">
                    <span className="text-xs font-medium text-muted-foreground">请求模型（model）</span>
                    <Input
                      className="h-8 font-mono text-xs"
                      placeholder="例如 claude-sonnet-4-5"
                      value={colModel}
                      onChange={(e) => setColModel(e.target.value)}
                    />
                  </label>
                  <label className="grid gap-1">
                    <span className="text-xs font-medium text-muted-foreground">上游模型（upstream_model）</span>
                    <Input
                      className="h-8 font-mono text-xs"
                      placeholder="实际转发上游模型名"
                      value={colUpstreamModel}
                      onChange={(e) => setColUpstreamModel(e.target.value)}
                    />
                  </label>
                  <label className="grid gap-1">
                    <span className="text-xs font-medium text-muted-foreground">入口路径（inbound_endpoint）</span>
                    <Input
                      className="h-8 font-mono text-xs"
                      placeholder="例如 /v1/messages"
                      value={colInboundEndpoint}
                      onChange={(e) => setColInboundEndpoint(e.target.value)}
                    />
                  </label>
                  <div className="flex justify-end gap-1.5 border-t pt-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 text-xs"
                      onClick={() => setOpenCol(null)}
                    >
                      取消
                    </Button>
                    <Button type="submit" size="sm" className="h-7 text-xs">
                      应用
                    </Button>
                  </div>
                </form>
              </ColumnFilterButton>
            </div>
          </TableHead>

          {/* 4. IP 地址 / 归属地 */}
          <TableHead className="w-56 text-xs font-semibold text-foreground/80">
            <div className="flex items-center justify-between gap-1">
              <span>IP 地址 / 归属地</span>
              <ColumnFilterButton
                label="IP 地址 / 归属地"
                active={ipActive}
                open={openCol === "ip"}
                onOpenChange={(v) => handleColOpenChange("ip", v)}
                contentClassName="w-76 p-3.5"
              >
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    const trimmed = colIP.trim()
                    const patch: Partial<AuditAppliedFilters> = {
                      ipAmbiguous: colIPAmbiguous,
                    }
                    if (trimmed) {
                      patch.ip = trimmed
                      patch.ipRawExact = ""
                    } else if (!appliedFilters.ipRawExact) {
                      patch.ip = ""
                    }
                    if (onApplyPatch(patch)) {
                      setOpenCol(null)
                    }
                  }}
                  className="space-y-3"
                >
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-foreground">按 IP / 网段筛选</span>
                    {ipActive && (
                      <button
                        type="button"
                        onClick={() => {
                          onApplyPatch({ ip: "", ipRawExact: "", ipAmbiguous: false })
                          setOpenCol(null)
                        }}
                        className="text-xs text-muted-foreground hover:text-foreground"
                      >
                        清空此列
                      </button>
                    )}
                  </div>

                  {appliedFilters.ipRawExact && (
                    <div className="flex items-center justify-between gap-2 rounded-md border border-sky-500/35 bg-sky-500/10 px-2.5 py-1.5 text-xs">
                      <span className="min-w-0 truncate font-mono text-sky-800 dark:text-sky-200">
                        精确原文：{appliedFilters.ipRawExact}
                      </span>
                      <button
                        type="button"
                        onClick={() => onApplyPatch({ ipRawExact: "" })}
                        className="shrink-0 text-sky-700 hover:underline dark:text-sky-300"
                      >
                        清除
                      </button>
                    </div>
                  )}

                  <label className="grid gap-1">
                    <span className="text-xs font-medium text-muted-foreground">IP 地址或 CIDR</span>
                    <Input
                      className="h-8 font-mono text-xs"
                      placeholder="如 1.2.3.4 或 10.0.0.0/24"
                      value={colIP}
                      onChange={(e) => setColIP(e.target.value)}
                    />
                  </label>

                  <label className="flex cursor-pointer items-center justify-between gap-2 rounded-lg border bg-muted/25 px-3 py-2">
                    <div className="space-y-0.5">
                      <div className="text-xs font-medium text-foreground">仅看多跳 / 非单 IP</div>
                      <div className="text-xs text-muted-foreground">筛选含多级代理链的异常 IP 原文</div>
                    </div>
                    <Switch checked={colIPAmbiguous} onCheckedChange={setColIPAmbiguous} />
                  </label>

                  <div className="flex justify-end gap-1.5 border-t pt-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 text-xs"
                      onClick={() => setOpenCol(null)}
                    >
                      取消
                    </Button>
                    <Button type="submit" size="sm" className="h-7 text-xs">
                      应用
                    </Button>
                  </div>
                </form>
              </ColumnFilterButton>
            </div>
          </TableHead>

          {/* 5. 客户端 / User-Agent */}
          <TableHead className="w-80 text-xs font-semibold text-foreground/80">
            <div className="flex items-center justify-between gap-1">
              <span>客户端 / User-Agent</span>
              <ColumnFilterButton
                label="客户端 / User-Agent"
                active={uaActive}
                open={openCol === "ua"}
                onOpenChange={(v) => handleColOpenChange("ua", v)}
                align="end"
                contentClassName="w-80 p-3.5"
              >
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (
                      onApplyPatch({
                        clientFamily: colClientFamily,
                        ua: colUA,
                        uaMode: colUAMode,
                      })
                    ) {
                      setOpenCol(null)
                    }
                  }}
                  className="space-y-3"
                >
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-foreground">按客户端 / User-Agent 筛选</span>
                    {uaActive && (
                      <button
                        type="button"
                        onClick={() => {
                          onApplyPatch({ clientFamily: "", ua: "", uaMode: "substring" })
                          setOpenCol(null)
                        }}
                        className="text-xs text-muted-foreground hover:text-foreground"
                      >
                        清空此列
                      </button>
                    )}
                  </div>

                  <label className="grid gap-1">
                    <span className="text-xs font-medium text-muted-foreground">客户端家族</span>
                    <select
                      className={selectClass}
                      value={colClientFamily}
                      onChange={(e) =>
                        setColClientFamily(e.target.value as AuditAppliedFilters["clientFamily"])
                      }
                    >
                      <option value="">全部客户端</option>
                      {Object.entries(usageAuditClientLabels).map(([family, label]) => (
                        <option key={family} value={family}>
                          {label}
                        </option>
                      ))}
                    </select>
                  </label>

                  <div className="grid gap-1.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-muted-foreground">User-Agent 过滤</span>
                      <div className="inline-flex rounded border bg-muted/50 p-0.5 text-xs">
                        <button
                          type="button"
                          onClick={() => setColUAMode("substring")}
                          className={`rounded px-2 py-0.5 transition-colors ${
                            colUAMode === "substring"
                              ? "bg-background font-medium text-foreground shadow-2xs"
                              : "text-muted-foreground hover:text-foreground"
                          }`}
                        >
                          包含
                        </button>
                        <button
                          type="button"
                          onClick={() => setColUAMode("exact")}
                          className={`rounded px-2 py-0.5 transition-colors ${
                            colUAMode === "exact"
                              ? "bg-background font-medium text-foreground shadow-2xs"
                              : "text-muted-foreground hover:text-foreground"
                          }`}
                        >
                          精确
                        </button>
                      </div>
                    </div>
                    <Input
                      className="h-8 font-mono text-xs"
                      spellCheck={false}
                      placeholder={
                        colUAMode === "exact" ? "完整原始 UA 字符串" : "关键词，如 claude-cli / Cursor"
                      }
                      value={colUA}
                      onChange={(e) => setColUA(e.target.value)}
                    />
                  </div>

                  <div className="flex justify-end gap-1.5 border-t pt-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 text-xs"
                      onClick={() => setOpenCol(null)}
                    >
                      取消
                    </Button>
                    <Button type="submit" size="sm" className="h-7 text-xs">
                      应用
                    </Button>
                  </div>
                </form>
              </ColumnFilterButton>
            </div>
          </TableHead>

          {/* 6. Tokens / 费用 */}
          <TableHead className="w-36 text-right text-xs font-semibold text-foreground/80">
            <div className="flex items-center justify-end gap-1.5">
              <span>Tokens / 费用</span>
              <ColumnFilterButton
                label="计费类型"
                active={billingActive}
                open={openCol === "billing"}
                onOpenChange={(v) => handleColOpenChange("billing", v)}
                align="end"
                contentClassName="w-56 p-3"
              >
                <div className="space-y-2">
                  <div className="text-xs font-semibold text-foreground">按计费类型筛选</div>
                  <div className="grid gap-1.5">
                    {(
                      [
                        { value: "", label: "全部计费方式", desc: "按量余额 + 订阅套餐" },
                        { value: "0", label: "按量余额", desc: "仅按量扣费调用" },
                        { value: "1", label: "订阅套餐", desc: "仅套餐额度调用" },
                      ] as const
                    ).map((opt) => {
                      const selected = appliedFilters.billingType === opt.value
                      return (
                        <button
                          key={opt.value || "all"}
                          type="button"
                          onClick={() => {
                            onApplyPatch({ billingType: opt.value })
                            setOpenCol(null)
                          }}
                          className={`flex items-center justify-between gap-2 rounded-md border px-2.5 py-2 text-left text-xs transition-colors ${
                            selected
                              ? "border-primary/50 bg-primary/10 text-foreground"
                              : "border-transparent bg-muted/35 text-foreground hover:border-border hover:bg-muted/60"
                          }`}
                        >
                          <div>
                            <div className="font-medium">{opt.label}</div>
                            <div className="text-xs text-muted-foreground">{opt.desc}</div>
                          </div>
                          {selected && <Check className="size-3.5 shrink-0 text-primary" />}
                        </button>
                      )
                    })}
                  </div>
                </div>
              </ColumnFilterButton>
            </div>
          </TableHead>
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
            const famLabel = usageAuditClientLabels[record.client_family] ?? record.client_family
            const isLongUA = record.ua_raw.length > 68
            const isUAExpanded = expandedUAIds.has(record.id)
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
                  <div className="mb-1.5 flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => onFilterClientFamily(record.client_family)}
                      title={`点击按客户端「${famLabel}」筛选`}
                      className={`inline-flex max-w-full items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-medium transition-colors ${clientFamilyBadgeCls(record.client_family)}`}
                    >
                      <span
                        className={`size-1.5 shrink-0 rounded-full ${familyDotCls[record.client_family] ?? "bg-primary"}`}
                      />
                      <span className="truncate">
                        {famLabel}
                        {record.client_version ? ` ${record.client_version}` : ""}
                      </span>
                    </button>
                  </div>
                  {record.ua_raw ? (
                    <div className="space-y-1">
                      <div className="flex min-w-0 items-start gap-1">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <button
                              type="button"
                              className={`min-w-0 flex-1 break-all text-left font-mono text-xs leading-relaxed text-muted-foreground underline-offset-2 hover:text-primary hover:underline ${
                                isLongUA && !isUAExpanded ? "line-clamp-2" : ""
                              }`}
                              onClick={() => onFilterUA(record.ua_raw)}
                            >
                              {record.ua_raw}
                            </button>
                          </TooltipTrigger>
                          {isLongUA && !isUAExpanded && (
                            <TooltipContent className="max-w-md break-all font-mono text-xs">
                              {record.ua_raw}
                            </TooltipContent>
                          )}
                        </Tooltip>
                        <button
                          type="button"
                          title="复制完整 UA"
                          aria-label="复制完整 UA"
                          onClick={() => onCopy(uaCopyKey, record.ua_raw)}
                          className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground opacity-55 transition-opacity group-hover:opacity-100 hover:bg-muted hover:text-foreground"
                        >
                          {copiedKey === uaCopyKey ? (
                            <Check className="size-3.5 text-emerald-600" />
                          ) : (
                            <Copy className="size-3.5" />
                          )}
                        </button>
                      </div>
                      {isLongUA && (
                        <button
                          type="button"
                          onClick={() => toggleExpandUA(record.id)}
                          className="text-xs font-medium text-primary/85 hover:text-primary hover:underline"
                        >
                          {isUAExpanded ? "收起完整 UA" : "展开完整 UA"}
                        </button>
                      )}
                    </div>
                  ) : (
                    <span className="text-xs text-muted-foreground">未上报 UA</span>
                  )}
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
