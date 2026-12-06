import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from "react"
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  ChevronsLeft,
  ChevronsRight,
  Clock3,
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
  SlidersHorizontal,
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
  buildUsageAuditFilters,
  countUsageAuditAdvancedFilters,
  formatUsageAuditAPIKey,
  hasMeaningfulUsageAuditGap,
  matchesUsageAuditDraft,
  newUsageAuditFilterState,
  resolveUsageAuditWindow,
  usageAuditClientLabels,
  usageAuditUserDisplay,
  type UsageAuditDraft,
  type UsageAuditFilterState,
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
  SiteOpsInstanceView,
  SiteOpsUsageAuditClientBucket,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditClue,
  SiteOpsUsageAuditDimension,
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
import { UsageAuditAnomaliesPanel } from "./usage-audit-anomalies-panel"

type Props = {
  instance: Pick<SiteOpsInstanceView, "id" | "generation" | "cred_gen" | "enabled">
  readOnly?: boolean
  draft?: UsageAuditDraft | null
  onConsumeDraft?: (nonce: string) => void
  onComposeMail?: (userIds: number[], sourceLabel: string) => void
  onAuthRequired: () => void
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
  cursor: "bg-sky-500",
  cherry_studio: "bg-rose-500",
  cline: "bg-violet-500",
  roo_code: "bg-indigo-500",
  opencode: "bg-teal-500",
  anthropic_sdk: "bg-orange-500",
  openai_sdk: "bg-green-500",
  curl: "bg-slate-500",
  python_http: "bg-blue-500",
  go_http: "bg-cyan-500",
  node_http: "bg-lime-500",
  browser: "bg-fuchsia-500",
  missing: "bg-muted-foreground/50",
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
      (prev.email === user.email && prev.state !== user.state && (prev.state === "pending" || user.state !== "pending")) ||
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

function stateFromDraft(draft: UsageAuditDraft): UsageAuditFilterState {
  const base = newUsageAuditFilterState()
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
    const state = matched ? stateFromDraft(draft) : newUsageAuditFilterState()
    const resolved = resolveUsageAuditWindow(state.preset, state.customStartDate, state.customEndDate, new Date())
    const win = "window" in resolved ? resolved.window : fallbackWindow()
    const built = buildUsageAuditFilters(state)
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
  const [filterState, setFilterState] = useState<UsageAuditFilterState>(initialBootstrap.state)
  const [activeSpec, setActiveSpec] = useState<ActiveQuerySpec>(initialBootstrap.spec)
  const [showAdvanced, setShowAdvanced] = useState(false)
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
  const lastDirReadyRef = useRef<string | null>(null)
  const lastDirStateRef = useRef<string>("")
  const attemptedResolveRef = useRef<Set<string>>(new Set())
  const breakdownControllersRef = useRef<Partial<Record<SiteOpsUsageAuditDimension, AbortController>>>({})
  const ensureActionControllerRef = useRef<AbortController | null>(null)
  const userDirRef = useRef(userDir)
  useEffect(() => {
    userDirRef.current = userDir
  }, [userDir])

  // Consume initial draft on mount (without mutating during render)
  useEffect(() => {
    if (initialBootstrap.matchedNonce) {
      consumeRef.current?.(initialBootstrap.matchedNonce)
    }
  }, [initialBootstrap.matchedNonce])

  // Consume any subsequent draft delivered while already mounted
  useEffect(() => {
    if (!matchesUsageAuditDraft(draft, instance)) return
    if (consumedNonceRef.current === draft.nonce) return
    consumedNonceRef.current = draft.nonce
    consumeRef.current?.(draft.nonce)

    const nextState = stateFromDraft(draft)
    const resolved = resolveUsageAuditWindow(nextState.preset, nextState.customStartDate, nextState.customEndDate, new Date())
    const win = "window" in resolved ? resolved.window : fallbackWindow()
    const built = buildUsageAuditFilters(nextState)
    const apiFilters = "filters" in built ? built.filters : {}
    setViewMode("explore")
    setFilterState(nextState)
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

  // Cleanup breakdown & manual ensure controllers on unmount
  useEffect(() => {
    const controllers = breakdownControllersRef.current
    return () => {
      for (const ctrl of Object.values(controllers)) ctrl?.abort()
      ensureActionControllerRef.current?.abort()
    }
  }, [])

  const triggerEnsure = useCallback(
    async (win: SiteOpsUsageAuditWindow, recheck: boolean, showSpinner = false) => {
      if (!enabled) return
      ensureActionControllerRef.current?.abort()
      const controller = new AbortController()
      ensureActionControllerRef.current = controller
      if (showSpinner) setSyncActionBusy(true)
      try {
        const res = await ensureSiteOpsUsageAuditSync(
          id,
          { generation, cred_gen, window: win, recheck },
          controller.signal,
        )
        if (controller.signal.aborted) return
        setSyncStatus(res)
      } catch (err) {
        if (controller.signal.aborted) return
        if (isAuthError(err)) authRef.current()
        if (showSpinner) setError(usageAuditError(err))
      } finally {
        if (ensureActionControllerRef.current === controller) {
          ensureActionControllerRef.current = null
        }
        if (showSpinner) setSyncActionBusy(false)
      }
    },
    [id, generation, cred_gen, enabled],
  )

  // Primary query effect driven by activeSpec (only runs when viewing full distribution & logs)
  useEffect(() => {
    if (viewMode !== "explore") return
    if (lastQueriedSpecSeqRef.current === activeSpec.seq) return
    const controller = new AbortController()
    // Abort stale breakdown requests whenever a fresh non-snapshot query runs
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

      const discoveredUsers: SiteOpsUsageAuditUser[] = [...res.user_buckets.items]
      for (const clue of res.clues.items) {
        if ("users" in clue && clue.users?.length) {
          discoveredUsers.push(...clue.users)
        }
      }
      if (discoveredUsers.length > 0) {
        setUserDir((prev) => mergeUserIntoMap(prev, discoveredUsers))
      }

      setQueryData(res)
      setExtraBreakdowns((prev) => (prev && prev.snapshot === res.snapshot ? prev : null))
      setError("")

      // If current page exceeded total_pages after a live refresh shrunk/shifted pages, clamp gracefully
      if (res.total_pages > 0 && res.page > res.total_pages) {
        setActiveSpec((prev) =>
          prev.seq === activeSpec.seq
            ? {
                ...prev,
                page: res.total_pages,
                snapshot: res.snapshot,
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

  // Check sync status whenever active window changes; only auto-ensure for real missing gaps (not <=2m live tail)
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

  // Active background polling while sync/backfill/directory is running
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

        const dataAdvanced =
          (lastQueriedRevRef.current !== "" && res.data_revision !== lastQueriedRevRef.current) ||
          (!lastQueriedCompleteRef.current && res.complete)
        if (dataAdvanced) {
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

  // Auto-resolve any unknown/pending user_ids appearing in queryData.items or filterState.users
  useEffect(() => {
    const needed = new Set<string>()
    for (const user of filterState.users) {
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
  }, [queryData, filterState.users, dirResolveTick, id, generation, cred_gen])

  const commitFilters = useCallback(
    (
      nextState: UsageAuditFilterState,
      opts?: { reanchorWindow?: boolean; resetEnsured?: boolean },
    ) => {
      const built = buildUsageAuditFilters(nextState)
      if ("error" in built) {
        setError(built.error)
        return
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
          return
        }
        nextWin = resolved.window
      }
      setFilterState(nextState)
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
    },
    [activeSpec.window],
  )

  function handlePresetClick(preset: UsageAuditPreset) {
    if (preset === "custom") {
      setFilterState((prev) => ({ ...prev, preset: "custom" }))
      return
    }
    const nextState: UsageAuditFilterState = { ...filterState, preset }
    if (viewMode === "anomalies") {
      const resolved = resolveUsageAuditWindow(preset, nextState.customStartDate, nextState.customEndDate, new Date())
      if ("error" in resolved) {
        setError(resolved.error)
        return
      }
      setFilterState(nextState)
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

  function handleApplyCustomWindow(event?: FormEvent<HTMLFormElement>) {
    event?.preventDefault()
    if (viewMode === "anomalies") {
      const resolved = resolveUsageAuditWindow(
        "custom",
        filterState.customStartDate,
        filterState.customEndDate,
        new Date(),
      )
      if ("error" in resolved) {
        setError(resolved.error)
        return
      }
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
    commitFilters(filterState, { reanchorWindow: true, resetEnsured: true })
  }

  function handleJumpFromAnomaly(seed: { userId?: string; apiKeyId?: string; ip?: string }) {
    const fresh = newUsageAuditFilterState()
    const nextUsers: SiteOpsUsageAuditUser[] = seed.userId
      ? [userDirRef.current[seed.userId] ?? { user_id: seed.userId, email: "", state: "pending" }]
      : []
    const nextState: UsageAuditFilterState = {
      ...fresh,
      preset: filterState.preset,
      customStartDate: filterState.customStartDate,
      customEndDate: filterState.customEndDate,
      users: nextUsers,
      apiKeyId: seed.apiKeyId ?? "",
      ip: seed.ip ?? "",
    }
    setViewMode("explore")
    commitFilters(nextState, { reanchorWindow: false })
  }

  function handleFormSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    commitFilters(filterState, {
      reanchorWindow: filterState.preset === "custom",
      resetEnsured: filterState.preset === "custom",
    })
  }

  function handleResetFilters() {
    const fresh = newUsageAuditFilterState()
    const nextState: UsageAuditFilterState = {
      ...fresh,
      preset: filterState.preset,
      customStartDate: filterState.customStartDate,
      customEndDate: filterState.customEndDate,
    }
    commitFilters(nextState, { reanchorWindow: false })
  }

  function handleSyncNow() {
    const shouldReanchor = filterState.preset !== "custom"
    const resolved = shouldReanchor
      ? resolveUsageAuditWindow(filterState.preset, filterState.customStartDate, filterState.customEndDate, new Date())
      : { window: activeSpec.window }
    if ("error" in resolved) {
      setError(resolved.error)
      return
    }
    const nextWin = resolved.window
    ensuredWindowKeyRef.current = windowKeyOf(nextWin)
    setError("")
    if (viewMode === "explore") {
      const built = buildUsageAuditFilters(filterState)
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
        seq: prev.seq + 1,
      }))
    } else {
      setActiveSpec((prev) => ({
        ...prev,
        window: nextWin,
        page: 1,
        snapshot: undefined,
        seq: prev.seq + 1,
      }))
    }
    if (enabled) {
      void triggerEnsure(nextWin, false, true)
    } else {
      setSyncCheckTick((t) => t + 1)
    }
  }

  function handlePageChange(nextPage: number) {
    if (!queryData || nextPage < 1 || nextPage > Math.max(queryData.total_pages, 1) || nextPage === queryData.page) {
      return
    }
    setActiveSpec((prev) => ({
      ...prev,
      page: nextPage,
      snapshot: queryData.snapshot,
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
      snapshot: queryData?.snapshot,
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
        const nextPage = await fetchSiteOpsUsageAuditBreakdown<any>(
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
          return {
            ...base,
            [dimension]: [...existing, ...nextPage.items],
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

  // Quick filter mutation helpers (unified filter bar <-> rankings / clues / table)
  function toggleUserFilter(user: SiteOpsUsageAuditUser) {
    setUserDir((prev) => mergeUserIntoMap(prev, [user]))
    const exists = filterState.users.some((u) => u.user_id === user.user_id)
    const nextUsers = exists
      ? filterState.users.filter((u) => u.user_id !== user.user_id)
      : [...filterState.users, user]
    commitFilters({ ...filterState, users: nextUsers })
  }

  function focusSingleUser(user: SiteOpsUsageAuditUser) {
    setUserDir((prev) => mergeUserIntoMap(prev, [user]))
    const alreadyOnly =
      filterState.users.length === 1 && filterState.users[0].user_id === user.user_id
    commitFilters({ ...filterState, users: alreadyOnly ? [] : [user] })
  }

  function toggleIPFilter(ip: string, rawExact = false) {
    if (rawExact) {
      const same = filterState.ipRawExact === ip
      commitFilters({ ...filterState, ip: "", ipRawExact: same ? "" : ip })
    } else {
      const same = !filterState.ipRawExact && filterState.ip.trim() === ip
      commitFilters({ ...filterState, ipRawExact: "", ip: same ? "" : ip })
    }
  }

  function toggleUAExactFilter(uaRaw: string) {
    const same = filterState.uaMode === "exact" && filterState.ua === uaRaw
    commitFilters({
      ...filterState,
      ua: same ? "" : uaRaw,
      uaMode: same ? "substring" : "exact",
    })
  }

  function toggleClientFamilyFilter(family: SiteOpsUsageAuditClientFamily) {
    const same = filterState.clientFamily === family
    commitFilters({ ...filterState, clientFamily: same ? "" : family })
  }

  function toggleAPIKeyFilter(apiKeyId: string) {
    const same = filterState.apiKeyId.trim() === apiKeyId
    commitFilters({ ...filterState, apiKeyId: same ? "" : apiKeyId })
  }

  function sitewideLookup(kind: "ip" | "ua", value: string) {
    if (kind === "ip") {
      commitFilters({
        ...filterState,
        users: [],
        apiKeyId: "",
        ip: value,
        ipRawExact: "",
      })
    } else {
      commitFilters({
        ...filterState,
        users: [],
        apiKeyId: "",
        ua: value,
        uaMode: "exact",
      })
    }
  }

  function clearUserAndKeyForSitewide() {
    commitFilters({
      ...filterState,
      users: [],
      apiKeyId: "",
    })
  }

  // Merged breakdown arrays for current snapshot
  const activeExtra = queryData && extraBreakdowns?.snapshot === queryData.snapshot ? extraBreakdowns : null
  const ipBuckets = useMemo(
    () => (queryData ? [...queryData.ip_buckets.items, ...(activeExtra?.ip ?? [])] : []),
    [queryData, activeExtra],
  )
  const uaBuckets = useMemo(
    () => (queryData ? [...queryData.ua_buckets.items, ...(activeExtra?.ua ?? [])] : []),
    [queryData, activeExtra],
  )
  const clientBuckets = useMemo(
    () => (queryData ? [...queryData.client_buckets.items, ...(activeExtra?.client ?? [])] : []),
    [queryData, activeExtra],
  )
  const userBuckets = useMemo(
    () => (queryData ? [...queryData.user_buckets.items, ...(activeExtra?.user ?? [])] : []),
    [queryData, activeExtra],
  )
  const clueItems = useMemo(
    () => (queryData ? [...queryData.clues.items, ...(activeExtra?.clues ?? [])] : []),
    [queryData, activeExtra],
  )

  const advancedCount = countUsageAuditAdvancedFilters(filterState)
  const hasScopedUserOrKey = filterState.users.length > 0 || filterState.apiKeyId.trim() !== ""
  const hasTraceDimension =
    filterState.ip.trim() !== "" ||
    filterState.ipRawExact !== "" ||
    filterState.ua !== "" ||
    filterState.clientFamily !== ""
  const hasAnyFilter =
    hasScopedUserOrKey ||
    hasTraceDimension ||
    filterState.groupId.trim() !== "" ||
    filterState.model.trim() !== "" ||
    filterState.billingType !== ""

  const effectiveCoverage = syncStatus ?? queryData?.coverage
  const hasRealMissingGap = hasMeaningfulUsageAuditGap(
    effectiveCoverage,
    activeSpec.window,
    syncStatus?.last_success_at,
  )
  const isEffectivelySynced = Boolean(effectiveCoverage && !hasRealMissingGap)

  return (
    <div className="min-w-0 space-y-3.5 text-sm">
      {/* 统一顶部栏：视图切换 + 时间窗 + 单一「立即同步」按钮 + 精简状态条 */}
      <section aria-label="调用排查控制栏" className="space-y-2.5 rounded-xl border bg-card px-3.5 py-3">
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
                全量分布与明细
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
                    className="ml-0.5 h-4 border-destructive/40 bg-destructive/10 px-1 font-mono text-[10px] text-destructive tabular-nums"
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
                const active = filterState.preset === p.key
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

            {filterState.preset === "custom" && (
              <form
                onSubmit={handleApplyCustomWindow}
                className="flex flex-wrap items-center gap-1.5"
              >
                <Input
                  type="date"
                  aria-label="开始日期"
                  required
                  className="h-7 w-36 font-mono text-xs"
                  value={filterState.customStartDate}
                  onChange={(e) =>
                    setFilterState((prev) => ({ ...prev, customStartDate: e.target.value }))
                  }
                />
                <span className="text-xs text-muted-foreground">至</span>
                <Input
                  type="date"
                  aria-label="结束日期"
                  required
                  className="h-7 w-36 font-mono text-xs"
                  value={filterState.customEndDate}
                  onChange={(e) =>
                    setFilterState((prev) => ({ ...prev, customEndDate: e.target.value }))
                  }
                />
                <Button type="submit" size="sm" variant="secondary" className="h-7 px-2.5 text-xs">
                  应用
                </Button>
              </form>
            )}
          </div>

          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 gap-1.5 bg-background px-2.5 text-xs"
            disabled={refreshing || queryBusy || syncActionBusy}
            onClick={handleSyncNow}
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
          {/* 统一筛选栏 */}
          <form
            className="space-y-3 rounded-xl border bg-card p-3.5"
            onSubmit={handleFormSubmit}
            autoComplete="off"
          >
            {/* 高频核心筛选（邮箱客户选择 / IP / 客户端 / UA） */}
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-12">
          <div className="md:col-span-2 xl:col-span-4">
            <span className="mb-1 block text-xs font-medium text-muted-foreground">
              客户邮箱（留空查全站）
            </span>
            <AuditUserPicker
              instanceId={id}
              generation={generation}
              credGen={cred_gen}
              selected={filterState.users}
              userDir={userDir}
              onDiscoverUsers={(list) => setUserDir((prev) => mergeUserIntoMap(prev, list))}
              onToggleUser={toggleUserFilter}
              onClearUsers={() => commitFilters({ ...filterState, users: [] })}
              onAuthRequired={() => authRef.current()}
            />
          </div>

          <label className="grid content-start gap-1 xl:col-span-3">
            <span className="text-xs font-medium text-muted-foreground">IP 地址或 CIDR</span>
            <Input
              className="h-8 font-mono text-xs"
              placeholder={filterState.ipRawExact ? `精确原文: ${filterState.ipRawExact}` : "如 1.2.3.4 或 10.0.0.0/24"}
              value={filterState.ip}
              onChange={(e) =>
                setFilterState((prev) => ({ ...prev, ip: e.target.value, ipRawExact: "" }))
              }
            />
          </label>

          <label className="grid content-start gap-1 xl:col-span-2">
            <span className="text-xs font-medium text-muted-foreground">客户端家族</span>
            <select
              className={selectClass}
              value={filterState.clientFamily}
              onChange={(e) =>
                commitFilters({
                  ...filterState,
                  clientFamily: e.target.value as UsageAuditFilterState["clientFamily"],
                })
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

          <div className="grid content-start gap-1 xl:col-span-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-muted-foreground">User-Agent 过滤</span>
              <div className="inline-flex rounded border bg-muted/50 p-0.5 text-[10px]">
                <button
                  type="button"
                  onClick={() => setFilterState((prev) => ({ ...prev, uaMode: "substring" }))}
                  className={`rounded px-1.5 py-0.5 transition-colors ${
                    filterState.uaMode === "substring"
                      ? "bg-background font-medium text-foreground shadow-2xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  包含
                </button>
                <button
                  type="button"
                  onClick={() => setFilterState((prev) => ({ ...prev, uaMode: "exact" }))}
                  className={`rounded px-1.5 py-0.5 transition-colors ${
                    filterState.uaMode === "exact"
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
                filterState.uaMode === "exact"
                  ? "完整原始 UA 字符串"
                  : "关键词，如 claude-cli / Cursor"
              }
              value={filterState.ua}
              onChange={(e) => setFilterState((prev) => ({ ...prev, ua: e.target.value }))}
            />
          </div>
        </div>

        {/* 可折叠低频筛选（API Key / 分组 / 模型 / 计费类型） */}
        {showAdvanced && (
          <div className="grid gap-3 rounded-lg border border-dashed bg-muted/20 p-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="grid gap-1">
              <span className="text-xs font-medium text-muted-foreground">API Key ID</span>
              <Input
                className="h-8 font-mono text-xs"
                inputMode="numeric"
                placeholder="正整数 Key ID"
                value={filterState.apiKeyId}
                onChange={(e) => setFilterState((prev) => ({ ...prev, apiKeyId: e.target.value }))}
              />
            </label>
            <label className="grid gap-1">
              <span className="text-xs font-medium text-muted-foreground">分组 ID</span>
              <Input
                className="h-8 font-mono text-xs"
                inputMode="numeric"
                placeholder="正整数分组 ID"
                value={filterState.groupId}
                onChange={(e) => setFilterState((prev) => ({ ...prev, groupId: e.target.value }))}
              />
            </label>
            <label className="grid gap-1">
              <span className="text-xs font-medium text-muted-foreground">模型名（精确）</span>
              <Input
                className="h-8 font-mono text-xs"
                placeholder="例如 claude-sonnet-4-5"
                value={filterState.model}
                onChange={(e) => setFilterState((prev) => ({ ...prev, model: e.target.value }))}
              />
            </label>
            <label className="grid gap-1">
              <span className="text-xs font-medium text-muted-foreground">计费类型</span>
              <select
                className={selectClass}
                value={filterState.billingType}
                onChange={(e) =>
                  commitFilters({
                    ...filterState,
                    billingType: e.target.value as UsageAuditFilterState["billingType"],
                  })
                }
              >
                <option value="">全部计费方式</option>
                <option value="0">按量余额</option>
                <option value="1">订阅套餐</option>
              </select>
            </label>
          </div>
        )}

        {/* 操作按钮 + 已激活条件标签 */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" size="sm" className="h-8 text-xs" disabled={queryBusy}>
              {queryBusy ? <Loader2 className="size-3.5 animate-spin" /> : <Search className="size-3.5" />}
              {queryBusy ? "查询中…" : "查询"}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-8 text-xs"
              onClick={() => setShowAdvanced((v) => !v)}
            >
              <SlidersHorizontal className="size-3.5" />
              更多筛选
              {advancedCount > 0 && (
                <Badge variant="secondary" className="ml-0.5 h-4 px-1 text-[10px] tabular-nums">
                  {advancedCount}
                </Badge>
              )}
              {showAdvanced ? <ChevronUp className="size-3.5" /> : <ChevronDown className="size-3.5" />}
            </Button>
            {hasAnyFilter && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                className="h-8 text-xs text-muted-foreground"
                onClick={handleResetFilters}
              >
                <RotateCcw className="size-3.5" />
                重置筛选
              </Button>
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
        </div>

        {/* 统一激活筛选条件 Chips */}
        {hasAnyFilter && (
          <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
            <span className="text-[11px] text-muted-foreground">当前筛选：</span>
            {filterState.users.map((u) => {
              const display = usageAuditUserDisplay(u.user_id, userDir[u.user_id] ?? u)
              return (
                <FilterChip
                  key={`u:${u.user_id}`}
                  label={`客户: ${display.primary}`}
                  sub={display.secondary || undefined}
                  onRemove={() => toggleUserFilter(u)}
                />
              )
            })}
            {filterState.apiKeyId.trim() && (
              <FilterChip
                label={`Key #${filterState.apiKeyId.trim()}`}
                onRemove={() => commitFilters({ ...filterState, apiKeyId: "" })}
              />
            )}
            {filterState.groupId.trim() && (
              <FilterChip
                label={`分组 #${filterState.groupId.trim()}`}
                onRemove={() => commitFilters({ ...filterState, groupId: "" })}
              />
            )}
            {filterState.model.trim() && (
              <FilterChip
                label={`模型: ${filterState.model.trim()}`}
                onRemove={() => commitFilters({ ...filterState, model: "" })}
              />
            )}
            {filterState.billingType !== "" && (
              <FilterChip
                label={`计费: ${filterState.billingType === "0" ? "按量余额" : "订阅套餐"}`}
                onRemove={() => commitFilters({ ...filterState, billingType: "" })}
              />
            )}
            {filterState.ipRawExact && (
              <FilterChip
                label={`原始 IP(精确): ${filterState.ipRawExact}`}
                onRemove={() => commitFilters({ ...filterState, ipRawExact: "" })}
              />
            )}
            {!filterState.ipRawExact && filterState.ip.trim() && (
              <FilterChip
                label={`IP: ${filterState.ip.trim()}`}
                onRemove={() => commitFilters({ ...filterState, ip: "" })}
              />
            )}
            {filterState.clientFamily && (
              <FilterChip
                label={`客户端: ${usageAuditClientLabels[filterState.clientFamily]}`}
                onRemove={() => commitFilters({ ...filterState, clientFamily: "" })}
              />
            )}
            {filterState.ua && (
              <FilterChip
                label={`UA(${filterState.uaMode === "exact" ? "精确" : "包含"}): ${filterState.ua}`}
                onRemove={() => commitFilters({ ...filterState, ua: "", uaMode: "substring" })}
              />
            )}
          </div>
        )}
      </form>

      {error && (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive"
        >
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {!queryData && queryBusy && (
        <div className="flex items-center justify-center gap-2 rounded-xl border bg-card py-14 text-xs text-muted-foreground">
          <Loader2 className="size-4 animate-spin text-primary" />
          正在从本地缓存统计调用记录…
        </div>
      )}

      {queryData && (
        <>
          {/* 4 格核心 KPI（窗口内 100% 全量聚合） */}
          <div className="grid grid-cols-2 gap-2.5 lg:grid-cols-4">
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">命中调用 / 费用</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {queryData.summary.requests.toLocaleString()}{" "}
                <span className="text-xs font-normal text-muted-foreground">次</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                实际消耗 {money(queryData.summary.actual_cost, { precise: true })}
              </p>
            </div>
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">独立单一 IP</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {queryData.summary.unique_ips.toLocaleString()}{" "}
                <span className="text-xs font-normal text-muted-foreground">个</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                多跳/非单 IP {queryData.summary.ambiguous_ip_records.toLocaleString()} · 缺失{" "}
                {queryData.summary.missing_ip_records.toLocaleString()}
              </p>
            </div>
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">独立 User-Agent</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {queryData.summary.unique_user_agents.toLocaleString()}{" "}
                <span className="text-xs font-normal text-muted-foreground">种</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                {queryData.summary.unique_client_families} 类客户端 · 缺失{" "}
                {queryData.summary.missing_ua_records.toLocaleString()}
              </p>
            </div>
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">涉及客户 / Token</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {queryData.summary.unique_users.toLocaleString()}{" "}
                <span className="text-xs font-normal text-muted-foreground">位</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                总计 {formatTokens(queryData.summary.total_tokens)} (
                {queryData.summary.total_tokens.toLocaleString()})
              </p>
            </div>
          </div>

          {/* 排查线索 */}
          {clueItems.length > 0 && (
            <AuditCluesSection
              clues={clueItems}
              total={queryData.clues.total}
              userDir={userDir}
              loadingMore={Boolean(loadingDim.clues)}
              onLoadMore={() => void handleLoadMoreBreakdown("clues")}
              onFilterIP={(ip) => toggleIPFilter(ip, false)}
              onSiteLookupIP={(ip) => sitewideLookup("ip", ip)}
              onFilterKey={toggleAPIKeyFilter}
              onPickUser={focusSingleUser}
            />
          )}

          {/* 2x2 分布排行卡片 */}
          <div className="grid gap-3 lg:grid-cols-2">
            <RankCard
              title="IP 地址分布"
              icon={Network}
              emptyText="所选窗口内无单一合法 IP 记录"
              totalRequests={Math.max(queryData.summary.requests, 1)}
              totalCount={queryData.ip_buckets.total}
              loadingMore={Boolean(loadingDim.ip)}
              onLoadMore={
                ipBuckets.length < queryData.ip_buckets.total
                  ? () => void handleLoadMoreBreakdown("ip")
                  : undefined
              }
              rows={ipBuckets.map((b) => {
                const active = !filterState.ipRawExact && filterState.ip.trim() === b.ip
                return {
                  id: b.ip,
                  label: b.ip,
                  subLabel: b.ip_raw && b.ip_raw !== b.ip ? `原始: ${b.ip_raw}` : undefined,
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
              totalRequests={Math.max(queryData.summary.requests, 1)}
              totalCount={queryData.client_buckets.total}
              loadingMore={Boolean(loadingDim.client)}
              onLoadMore={
                clientBuckets.length < queryData.client_buckets.total
                  ? () => void handleLoadMoreBreakdown("client")
                  : undefined
              }
              rows={clientBuckets.map((b) => {
                const active = filterState.clientFamily === b.client_family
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
              totalRequests={Math.max(queryData.summary.requests, 1)}
              totalCount={queryData.ua_buckets.total}
              loadingMore={Boolean(loadingDim.ua)}
              onLoadMore={
                uaBuckets.length < queryData.ua_buckets.total
                  ? () => void handleLoadMoreBreakdown("ua")
                  : undefined
              }
              rows={uaBuckets.map((b) => {
                const active = filterState.uaMode === "exact" && filterState.ua === b.ua_raw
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
              totalRequests={Math.max(queryData.summary.requests, 1)}
              totalCount={queryData.user_buckets.total}
              loadingMore={Boolean(loadingDim.user)}
              onLoadMore={
                userBuckets.length < queryData.user_buckets.total
                  ? () => void handleLoadMoreBreakdown("user")
                  : undefined
              }
              rows={userBuckets.map((b) => {
                const resolved = userDir[b.user_id] ?? b
                const display = usageAuditUserDisplay(b.user_id, resolved)
                const active = filterState.users.some((u) => u.user_id === b.user_id)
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

          {/* 标准分页调用明细表 */}
          <section className="overflow-hidden rounded-xl border bg-card">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/25 px-4 py-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="text-sm font-semibold">调用明细</h3>
                <span className="text-xs text-muted-foreground tabular-nums">
                  共 <strong className="text-foreground">{queryData.total.toLocaleString()}</strong> 条命中记录 · 第{" "}
                  <strong className="text-foreground">{queryData.page}</strong> /{" "}
                  {Math.max(queryData.total_pages, 1)} 页
                </span>
                {(queryBusy || refreshing) && (
                  <Loader2 className="size-3.5 animate-spin text-primary" />
                )}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <label className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                  <span>每页</span>
                  <select
                    aria-label="每页条数"
                    value={activeSpec.pageSize}
                    onChange={(e) => handlePageSizeChange(Number(e.target.value))}
                    className="h-7 rounded-md border border-input bg-background px-2 text-xs text-foreground shadow-xs outline-none focus-visible:border-ring"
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

            <div className="overflow-x-auto">
              <AuditRecordsTable
                items={queryData.items}
                coverageComplete={isEffectivelySynced}
                userDir={userDir}
                copiedKey={copiedKey}
                onCopy={copy}
                onPickUser={focusSingleUser}
                onFilterKey={toggleAPIKeyFilter}
                onFilterIP={toggleIPFilter}
                onFilterUA={toggleUAExactFilter}
              />
            </div>

            {queryData.total_pages > 1 && (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t bg-muted/15 px-4 py-2 text-xs text-muted-foreground">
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
    <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-2 text-[11px] text-muted-foreground">
      <div className="flex flex-wrap items-center gap-2 tabular-nums">
        <Badge variant="outline" className={`h-5 gap-1 px-1.5 text-[11px] font-medium ${badgeCls}`}>
          {spinning ? (
            <Loader2 className="size-3 animate-spin" />
          ) : ok ? (
            <CheckCircle2 className="size-3" />
          ) : (
            <Database className="size-3" />
          )}
          <span>{badgeLabel}</span>
        </Badge>

        <span className="inline-flex items-center gap-1 font-mono text-foreground">
          <Clock3 className="size-3 text-muted-foreground" />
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
  onDiscoverUsers: (users: SiteOpsUsageAuditUser[]) => void
  onToggleUser: (user: SiteOpsUsageAuditUser) => void
  onClearUsers: () => void
  onAuthRequired: () => void
}) {
  const [query, setQuery] = useState("")
  const [open, setOpen] = useState(false)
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

  // Close dropdown on outside click
  useEffect(() => {
    if (!open) return
    const onPointerDown = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setOpen(false)
      }
    }
    document.addEventListener("mousedown", onPointerDown)
    return () => document.removeEventListener("mousedown", onPointerDown)
  }, [open])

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
    if (event.key === "Escape") {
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
              : "输入客户邮箱搜索（支持多选）…"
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
              className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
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
          className="absolute z-30 mt-1 max-h-64 w-full overflow-y-auto rounded-lg border bg-popover p-1 text-popover-foreground shadow-md"
        >
          {dirState === "syncing" && (
            <div className="flex items-center gap-1.5 border-b px-2.5 py-1.5 text-[11px] text-sky-700 dark:text-sky-300">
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
                    // Prevent input blur before click registers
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
                        <Badge variant="outline" className="h-4 px-1 text-[10px] text-muted-foreground">
                          {stateBadge}
                        </Badge>
                      )}
                    </div>
                    {display.secondary && (
                      <p className="font-mono text-[10px] text-muted-foreground">{display.secondary}</p>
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
  label,
  sub,
  onRemove,
}: {
  label: string
  sub?: string
  onRemove: () => void
}) {
  return (
    <Badge
      variant="outline"
      title={sub ? `${label} (${sub})` : label}
      className="max-w-[18rem] gap-1 overflow-hidden border-primary/35 bg-primary/[0.07] py-0.5 pr-1 pl-2 font-mono text-[11px] text-foreground sm:max-w-xs"
    >
      <span className="min-w-0 truncate">{label}</span>
      {sub && <span className="shrink-0 text-[10px] text-muted-foreground">{sub}</span>}
      <button
        type="button"
        aria-label={`移除筛选 ${label}`}
        onClick={onRemove}
        className="ml-0.5 shrink-0 rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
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
      className="space-y-2 rounded-xl border border-amber-500/30 bg-amber-500/[0.04] p-3.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Sparkles className="size-4 text-amber-600 dark:text-amber-400" />
          <h3 className="text-xs font-semibold">排查线索</h3>
          <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
            {total}
          </Badge>
        </div>
        <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
          <Info className="size-3" />
          IP 可能为共享出口、UA 由客户端自报，请结合时间与消耗综合判断
        </span>
      </div>

      <ul className="space-y-1.5">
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
            return (
              <li
                key={key}
                className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/85 px-3 py-2 text-xs"
              >
                <Badge
                  variant="outline"
                  className="shrink-0 border-destructive/40 bg-destructive/10 text-[10px] text-destructive"
                >
                  多用户同 IP
                </Badge>
                <div className="min-w-0 flex-1 space-y-1 overflow-hidden">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="break-all font-mono font-semibold text-foreground">{ip}</span>
                    <span className="text-muted-foreground">
                      出现在 {clue.users.length} 位客户记录中：
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {clue.users.map((u) => {
                      const resolved = userDir[u.user_id] ?? u
                      const disp = usageAuditUserDisplay(u.user_id, resolved)
                      return (
                        <button
                          key={u.user_id}
                          type="button"
                          onClick={() => onPickUser(resolved)}
                          className="max-w-full truncate rounded border border-border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] transition-colors hover:border-primary/50 hover:text-primary"
                          title={`按客户 ${disp.primary}（U#${u.user_id}）筛选`}
                        >
                          {disp.primary}
                        </button>
                      )
                    })}
                  </div>
                </div>
                <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                  {clue.requests.toLocaleString()} 次
                </span>
                {ip && (
                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-6 px-2 text-[11px]"
                      onClick={() => onFilterIP(ip)}
                    >
                      筛此 IP
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-6 gap-1 px-2 text-[11px]"
                      onClick={() => onSiteLookupIP(ip)}
                    >
                      <Globe className="size-3" />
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
                className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/85 px-3 py-2 text-xs"
              >
                <Badge
                  variant="outline"
                  className="shrink-0 border-amber-500/40 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300"
                >
                  单 Key 多 IP
                </Badge>
                <div className="min-w-0 flex-1 space-y-1 overflow-hidden">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="break-all font-mono font-medium" title={keyDisp.full}>
                      {keyDisp.full}
                    </span>
                    {clue.users?.[0] && (
                      <span className="font-mono text-[11px] text-muted-foreground">
                        ({usageAuditUserDisplay(clue.users[0].user_id, userDir[clue.users[0].user_id] ?? clue.users[0]).primary})
                      </span>
                    )}
                    <span className="text-muted-foreground">
                      出现 {clue.ip_addresses.length} 个独立 IP
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {clue.ip_addresses.slice(0, 8).map((addr) => (
                      <span
                        key={addr}
                        className="max-w-full break-all rounded bg-muted/50 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground"
                      >
                        {addr}
                      </span>
                    ))}
                    {clue.ip_addresses.length > 8 && (
                      <span className="px-1 py-0.5 text-[10px] text-muted-foreground">
                        等 {clue.ip_addresses.length} 个
                      </span>
                    )}
                  </div>
                </div>
                <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                  {clue.requests.toLocaleString()} 次
                </span>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 gap-1 px-2 text-[11px]"
                  onClick={() => onFilterKey(clue.api_key_id)}
                >
                  <KeyRound className="size-3" />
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
                className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/85 px-3 py-2 text-xs"
              >
                <Badge
                  variant="outline"
                  className="shrink-0 border-amber-500/40 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300"
                >
                  单 Key 多客户端
                </Badge>
                <div className="min-w-0 flex-1 break-words overflow-hidden">
                  <span className="break-all font-mono font-medium" title={keyDisp.full}>
                    {keyDisp.full}
                  </span>
                  {clue.users?.[0] && (
                    <span className="ml-1.5 font-mono text-[11px] text-muted-foreground">
                      ({usageAuditUserDisplay(clue.users[0].user_id, userDir[clue.users[0].user_id] ?? clue.users[0]).primary})
                    </span>
                  )}
                  <span className="text-muted-foreground">
                    {" "}
                    出现多种客户端家族（
                    {clue.client_families.map((f) => usageAuditClientLabels[f] ?? f).join("、")}）
                  </span>
                </div>
                <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                  {clue.requests.toLocaleString()} 次
                </span>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 gap-1 px-2 text-[11px]"
                  onClick={() => onFilterKey(clue.api_key_id)}
                >
                  <KeyRound className="size-3" />
                  筛此 Key
                </Button>
              </li>
            )
          }

          return (
            <li
              key={key}
              className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/85 px-3 py-2 text-xs"
            >
              <Badge
                variant="outline"
                className="shrink-0 border-sky-500/35 bg-sky-500/10 text-[10px] text-sky-700 dark:text-sky-300"
              >
                字段缺失偏高
              </Badge>
              <span className="min-w-0 flex-1 text-foreground">
                完整覆盖窗口内超过半数调用缺失 IP 或 User-Agent，建议核对反代透传头或上游采集配置。
              </span>
              <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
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
          className="h-7 w-full text-xs text-muted-foreground"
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
          <h3 className="text-xs font-semibold">{title}</h3>
        </div>
        <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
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
                className={`group rounded-lg border px-2.5 py-2 transition-colors ${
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
                            className={`flex w-full min-w-0 items-start gap-1.5 text-left transition-colors hover:text-primary ${
                              row.mono ? "font-mono" : "font-medium"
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
                          <TooltipContent className="max-w-md break-all font-mono text-[11px]">
                            {row.label}
                          </TooltipContent>
                        )}
                      </Tooltip>
                    ) : (
                      <span
                        className={`flex min-w-0 items-start gap-1.5 ${
                          row.mono ? "font-mono" : "font-medium"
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
                    {row.subLabel && (
                      <p className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={row.subLabel}>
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
                          <Check className="size-3 text-emerald-600" />
                        ) : (
                          <Copy className="size-3" />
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
                        <Globe className="size-3" />
                      </button>
                    )}
                    <span className="ml-1 text-right text-[11px] tabular-nums">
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
                  <span className="shrink-0 font-mono text-[10px] text-muted-foreground tabular-nums">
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
        className="size-7"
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
        className="size-7"
        aria-label="上一页"
        disabled={disabled || page <= 1}
        onClick={() => onPageChange(page - 1)}
      >
        <ChevronLeft className="size-3.5" />
      </Button>
      <span className="px-1.5 font-mono text-xs tabular-nums">
        {page} / {safeTotal}
      </span>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-7"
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
        className="size-7"
        aria-label="最后一页"
        disabled={disabled || page >= safeTotal}
        onClick={() => onPageChange(safeTotal)}
      >
        <ChevronsRight className="size-3.5" />
      </Button>
    </div>
  )
}

function AuditRecordsTable({
  items,
  coverageComplete,
  userDir,
  copiedKey,
  onCopy,
  onPickUser,
  onFilterKey,
  onFilterIP,
  onFilterUA,
}: {
  items: SiteOpsUsageAuditItem[]
  coverageComplete: boolean
  userDir: Record<string, SiteOpsUsageAuditUser>
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
  onPickUser: (user: SiteOpsUsageAuditUser) => void
  onFilterKey: (apiKeyId: string) => void
  onFilterIP: (ip: string, rawExact?: boolean) => void
  onFilterUA: (uaRaw: string) => void
}) {
  const [expandedUAIds, setExpandedUAIds] = useState<Set<string>>(() => new Set())

  function toggleExpandUA(recordId: string) {
    setExpandedUAIds((prev) => {
      const next = new Set(prev)
      if (next.has(recordId)) next.delete(recordId)
      else next.add(recordId)
      return next
    })
  }

  if (!items.length) {
    return (
      <p className="py-10 text-center text-xs text-muted-foreground">
        {coverageComplete
          ? "该时间窗内无匹配调用记录。"
          : "当前已缓存区间内无匹配调用记录，后台正在回填其余时段。"}
      </p>
    )
  }

  return (
    <Table className="min-w-[66rem] table-fixed">
      <TableHeader>
        <TableRow>
          <TableHead className="w-36">调用时间</TableHead>
          <TableHead className="w-56">客户邮箱 / API Key</TableHead>
          <TableHead className="w-40">模型 / 入口</TableHead>
          <TableHead className="w-48">IP 地址</TableHead>
          <TableHead className="w-80">客户端 / User-Agent</TableHead>
          <TableHead className="w-28 text-right">Tokens / 费用</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((record) => {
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

          return (
            <TableRow key={record.id} className="group">
              <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[11px] text-muted-foreground tabular-nums">
                {analyticsTime(record.created_at)}
              </TableCell>
              <TableCell className="align-top whitespace-normal overflow-hidden">
                <button
                  type="button"
                  onClick={() => onPickUser(resolvedUser)}
                  title={`点击筛选客户 ${userDisplay.primary}`}
                  className="block w-full truncate text-left font-mono text-xs font-medium text-foreground underline-offset-2 hover:text-primary hover:underline"
                >
                  {userDisplay.primary}
                </button>
                <div className="mt-0.5 flex min-w-0 items-center gap-1 font-mono text-[11px] text-muted-foreground">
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
              <TableCell className="align-top whitespace-normal overflow-hidden break-all">
                <p className="font-mono text-xs font-medium leading-snug">{record.model || "—"}</p>
                {record.upstream_model && record.upstream_model !== record.model && (
                  <p className="mt-0.5 font-mono text-[11px] leading-snug text-amber-700 dark:text-amber-300">
                    上游 {record.upstream_model}
                  </p>
                )}
                {record.inbound_endpoint && (
                  <p className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={record.inbound_endpoint}>
                    {record.inbound_endpoint}
                  </p>
                )}
              </TableCell>
              <TableCell className="align-top whitespace-normal overflow-hidden">
                {record.ip_raw ? (
                  <div className="flex min-w-0 items-start gap-1">
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          className="min-w-0 flex-1 break-all text-left font-mono text-xs leading-snug text-foreground underline-offset-2 hover:text-primary hover:underline"
                          onClick={() => onFilterIP(record.ip_raw, record.ip_ambiguous)}
                        >
                          {record.ip_raw}
                        </button>
                      </TooltipTrigger>
                      {record.ip_raw.length > 20 && (
                        <TooltipContent className="max-w-sm break-all font-mono text-[11px]">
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
                        <Check className="size-3 text-emerald-600" />
                      ) : (
                        <Copy className="size-3" />
                      )}
                    </button>
                  </div>
                ) : (
                  <span className="text-xs text-muted-foreground">—</span>
                )}
                {record.ip_ambiguous && (
                  <Badge
                    variant="outline"
                    className="mt-1 h-4.5 border-amber-500/40 bg-amber-500/10 px-1.5 text-[10px] text-amber-700 dark:text-amber-300"
                  >
                    多跳 / 非单 IP
                  </Badge>
                )}
              </TableCell>
              <TableCell className="align-top whitespace-normal overflow-hidden">
                <div className="mb-1 flex flex-wrap items-center gap-1.5">
                  <Badge variant="outline" className="h-5 max-w-full gap-1 px-1.5 text-[10px] font-medium">
                    <span
                      className={`size-1.5 shrink-0 rounded-full ${familyDotCls[record.client_family] ?? "bg-primary"}`}
                    />
                    <span className="truncate">
                      {famLabel}
                      {record.client_version ? ` ${record.client_version}` : ""}
                    </span>
                  </Badge>
                </div>
                {record.ua_raw ? (
                  <div className="space-y-0.5">
                    <div className="flex min-w-0 items-start gap-1">
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <button
                            type="button"
                            className={`min-w-0 flex-1 break-all text-left font-mono text-[11px] leading-relaxed text-muted-foreground underline-offset-2 hover:text-primary hover:underline ${
                              isLongUA && !isUAExpanded ? "line-clamp-2" : ""
                            }`}
                            onClick={() => onFilterUA(record.ua_raw)}
                          >
                            {record.ua_raw}
                          </button>
                        </TooltipTrigger>
                        {isLongUA && !isUAExpanded && (
                          <TooltipContent className="max-w-md break-all font-mono text-[11px]">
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
                          <Check className="size-3 text-emerald-600" />
                        ) : (
                          <Copy className="size-3" />
                        )}
                      </button>
                    </div>
                    {isLongUA && (
                      <button
                        type="button"
                        onClick={() => toggleExpandUA(record.id)}
                        className="text-[10px] font-medium text-primary/80 hover:text-primary hover:underline"
                      >
                        {isUAExpanded ? "收起完整 UA" : "展开完整 UA"}
                      </button>
                    )}
                  </div>
                ) : (
                  <span className="text-[11px] text-muted-foreground">未上报 UA</span>
                )}
              </TableCell>
              <TableCell className="align-top whitespace-normal overflow-hidden text-right tabular-nums">
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span className="cursor-help font-mono text-xs font-medium">
                      {formatTokens(record.total_tokens)}
                    </span>
                  </TooltipTrigger>
                  <TooltipContent className="font-mono text-[11px]">
                    <div className="space-y-0.5">
                      <div>输入：{record.input_tokens.toLocaleString()}</div>
                      <div>输出：{record.output_tokens.toLocaleString()}</div>
                      <div>缓存写：{record.cache_creation_tokens.toLocaleString()}</div>
                      <div>缓存读：{record.cache_read_tokens.toLocaleString()}</div>
                    </div>
                  </TooltipContent>
                </Tooltip>
                <p className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                  {money(record.actual_cost, { precise: true })}
                </p>
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
