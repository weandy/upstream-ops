import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react"
import {
  AlertTriangle,
  BarChart3,
  CalendarClock,
  Clock3,
  Loader2,
  Radar,
  RefreshCw,
  SlidersHorizontal,
  Users,
} from "lucide-react"
import { Button } from "@/components/ui/button"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import {
  analyticsElapsed,
  analyticsObservedAt,
  analyticsSyncIntervalLabel,
  defaultAnalyticsSyncSeconds,
  subscriptionCacheOnly,
  usageAuditUserLabel,
  type AnalyticsReadMode as ReadMode,
  type UsageAuditSeed,
} from "@/lib/site-ops-analytics"
import type { ApiError } from "@/lib/api"
import {
  clearSiteOpsReferencePrice,
  fetchSiteOpsAnalyticsChannel,
  fetchSiteOpsAnalyticsLights,
  fetchSiteOpsAnalyticsMarket,
  fetchSiteOpsAnalyticsPricing,
  fetchSiteOpsAnalyticsSubscriptionDetail,
  fetchSiteOpsAnalyticsSubscriptions,
  fetchSiteOpsAnalyticsUserDetail,
  fetchSiteOpsAnalyticsUsers,
  isSiteOpsAuthRequiredError,
  putSiteOpsReferencePrice,
  updateSiteOpsAnalyticsConfig,
} from "@/lib/site-ops-api"
import type {
  SiteOpsAnalyticsChannelResponse,
  SiteOpsAnalyticsConfig,
  SiteOpsAnalyticsLightsResponse,
  SiteOpsAnalyticsMarketResponse,
  SiteOpsAnalyticsMeta,
  SiteOpsAnalyticsPricingResponse,
  SiteOpsAnalyticsRange,
  SiteOpsAnalyticsSubscriptionDetailResponse,
  SiteOpsAnalyticsSubscriptionsResponse,
  SiteOpsAnalyticsSubscriptionStatus,
  SiteOpsAnalyticsUserRow,
  SiteOpsAnalyticsUsersResponse,
  SiteOpsAnalyticsUserDetailResponse,
  SiteOpsInstanceView,
} from "@/lib/site-ops-types"
import { AnalyticsDetailSheet } from "./analytics-detail-sheet"
import { AnalyticsLightsBar, analyticsTime } from "./analytics-lights-bar"
import { AnalyticsMarketPanel } from "./analytics-market-panel"
import {
  AnalyticsPricingDialog,
  type PriceTarget,
  type PricingChange,
} from "./analytics-pricing-dialog"
import { AnalyticsSubscriptionsTable } from "./analytics-subscriptions-table"
import { AnalyticsUsageAudit } from "./analytics-usage-audit"
import { AnalyticsUsersTable } from "./analytics-users-table"
import { FieldQualityBadge } from "./quality-badge"

type View = "users" | "subscriptions" | "market" | "usage"
type UsageEntry = { serial: number; seed: UsageAuditSeed; queue?: number[] }
type DetailTarget = { kind: "user" | "subscription"; id: number; page: number }
type Result = SiteOpsAnalyticsMeta | SiteOpsAnalyticsPricingResponse
type Entry<T> = { data?: T; busy?: boolean; error?: string }
const conflictText = "站点配置已变更，请重新打开"

function errorMessage(err: unknown) {
  const { status, body } = (err ?? {}) as ApiError
  const code = (body as { code?: string } | undefined)?.code
  if (status === 409) return conflictText
  if (status === 502 && code === "SITE_OPS_UNAUTHORIZED") return "上游凭据已失效，请检查该站点授权。"
  if (status === 429) return "上游正在限流，请稍后重试。"
  if (status === 404) return "当前目录页找不到该记录，请重新读取。"
  if (status === 400) return "参数无效，请检查输入后重试。"
  return "读取或保存失败，请稍后重试。"
}

function useAnalyticsChannel<T extends Result>(
  onResult: (data: Result) => void,
  onError: (err: unknown) => void,
  keepWindows = false,
) {
  const sequence = useRef(0)
  const controller = useRef<AbortController | null>(null)
  const cache = useRef<Record<string, Entry<T>>>({})
  const [entries, setEntries] = useState(cache.current)
  const publish = useCallback((next: Record<string, Entry<T>>) => {
    cache.current = next
    setEntries(next)
  }, [])
  const abort = useCallback(() => {
    sequence.current++
    controller.current?.abort()
    controller.current = null
  }, [])
  useLayoutEffect(
    () => () => {
      abort()
      cache.current = {}
    },
    [abort],
  )

  const stop = useCallback(
    (clear = false) => {
      abort()
      const next = clear ? {} : { ...cache.current }
      for (const [key, entry] of Object.entries(next)) {
        if (entry.busy) next[key] = { data: entry.data }
      }
      publish(next)
    },
    [abort, publish],
  )

  const run = useCallback(
    async (
      key: string,
      request: (signal: AbortSignal) => Promise<T>,
      mode: ReadMode | "write" = "select",
    ) => {
      const old = cache.current[key]
      if (controller.current && (mode === "snapshot" || mode === "select" && old?.busy)) return
      abort()
      const seq = sequence.current
      const active = new AbortController()
      controller.current = active
      const next = keepWindows ? { ...cache.current } : {}
      for (const [other, entry] of Object.entries(next)) {
        if (entry.busy) next[other] = { data: entry.data }
      }
      const previous = old?.data
      const quietly = mode === "snapshot" && !!previous
      if (!quietly) publish({ ...next, [key]: { busy: true, data: previous } })
      try {
        const data = await request(active.signal)
        if (seq !== sequence.current) return
        onResult(data)
        publish({ ...cache.current, [key]: { data } })
        return true
      } catch (err) {
        if (seq !== sequence.current || (err as Error)?.name === "AbortError") return
        onError(err)
        if (!quietly) {
          publish({ ...cache.current, [key]: { data: previous, error: errorMessage(err) } })
        }
      } finally {
        if (seq === sequence.current) controller.current = null
      }
    },
    [abort, keepWindows, onError, onResult, publish],
  )

  return { entries, run, stop }
}

const domainLabels: Record<string, string> = {
  users: "客户目录",
  users_usage: "近期用量",
  user_concurrency: "用户并发",
  user_stats: "消耗统计",
  subscriptions: "订阅目录",
  groups: "分组目录",
  prices: "参考价",
  market_groups: "分组消耗",
  models: "模型消耗",
  model_mismatches: "路由一致性",
  channel_monitor: "通道监控",
  risk_control: "风控",
  backups: "备份",
}

function ReadState({
  entry,
  retry,
  disabled,
}: {
  entry?: Entry<SiteOpsAnalyticsMeta>
  retry: () => void
  disabled: boolean
}) {
  if (entry?.busy && !entry.data) {
    return (
      <div role="status" className="flex items-center gap-2 rounded-xl border bg-card px-3.5 py-2.5 text-xs text-muted-foreground shadow-xs">
        <Loader2 className="size-3.5 animate-spin text-primary" />
        <span>正在读取…</span>
      </div>
    )
  }
  if (entry?.error) {
    return (
      <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs text-destructive">
        <span className="inline-flex items-center gap-1.5">
          <AlertTriangle className="size-3.5 shrink-0" />
          {entry.error}
        </span>
        <Button size="sm" variant="outline" className="h-7 bg-background/80 text-xs" disabled={disabled} onClick={retry}>
          重新读取
        </Button>
      </div>
    )
  }
  const degraded = Object.entries(entry?.data?.domains ?? {}).filter(
    ([, m]) => m.quality !== "trusted",
  )
  return degraded.length ? (
    <div className="flex flex-wrap items-center gap-2 rounded-xl border border-amber-500/30 bg-amber-500/5 px-3.5 py-2 text-xs text-muted-foreground">
      {degraded.map(([key, m]) => (
        <span key={key} className="inline-flex items-center gap-1">
          {domainLabels[key] ?? key}
          <FieldQualityBadge quality={m.quality} reason={m.reason} />
        </span>
      ))}
    </div>
  ) : null
}

type Props = {
  instance: SiteOpsInstanceView
  onAuthRequired: () => void
  onComposeMail?: (userIds: number[], sourceLabel: string) => void
  onOpenRiskControl?: () => void
}

export function AnalyticsPanel(props: Props) {
  const [scopeError, setScopeError] = useState("")
  if (scopeError) {
    return (
      <div
        role="alert"
        className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-destructive/35 bg-destructive/10 px-4 py-3 text-xs text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300"
      >
        <span className="inline-flex items-center gap-2 font-medium">
          <AlertTriangle className="size-4 shrink-0" />
          {scopeError}
        </span>
        <Button size="sm" variant="outline" className="h-8 bg-background/80 text-xs text-foreground" onClick={() => setScopeError("")}>
          重新打开
        </Button>
      </div>
    )
  }
  return <AnalyticsSession {...props} onScopeError={setScopeError} />
}

function AnalyticsSession({
  instance,
  onAuthRequired,
  onComposeMail,
  onOpenRiskControl,
  onScopeError,
}: Props & { onScopeError: (message: string) => void }) {
  const { id, generation } = instance
  const [view, setView] = useState<View>("users")
  const [userQuery, setUserQuery] = useState({ page: 1, top_n: 10 })
  const [subQuery, setSubQuery] = useState<{
    page: number
    status: SiteOpsAnalyticsSubscriptionStatus
    group_id?: number
  }>({ page: 1, status: "active" })
  const [range, setRange] = useState<SiteOpsAnalyticsRange>("30d")
  const [dialog, setDialog] = useState<{ target?: PriceTarget }>()
  const [detailTarget, setDetailTarget] = useState<DetailTarget>()
  const [usageEntry, setUsageEntry] = useState<UsageEntry>()
  const [latestConfig, setLatestConfig] = useState<SiteOpsAnalyticsConfig>()
  const [observedBackoff, setObservedBackoff] = useState(0)
  const [now, setNow] = useState(Date.now)
  const backoff = Math.max(observedBackoff, Date.parse(instance.backoff_until ?? "") || 0)
  const backingOff = backoff > now

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])

  const received = useCallback(
    (data: Result) => {
      if (data.generation !== generation || data.instance_id !== id) {
        throw Object.assign(new Error(conflictText), { status: 409 })
      }
      if ("config" in data) setLatestConfig(data.config)
      if ("analytics_config" in data && data.analytics_config) {
        setLatestConfig(data.analytics_config as SiteOpsAnalyticsConfig)
      }
      if ("backoff_until" in data && data.backoff_until) {
        const until = Date.parse(data.backoff_until)
        if (Number.isFinite(until)) {
          setNow(Date.now())
          setObservedBackoff((previous) => Math.max(previous, until))
        }
      }
    },
    [id, generation],
  )

  const failed = useCallback(
    (err: unknown) => {
      if (isSiteOpsAuthRequiredError(err)) onAuthRequired()
      const api = err as ApiError
      if (api?.status === 502 && (api.body as { code?: string })?.code === "SITE_OPS_UNAUTHORIZED") {
        onScopeError(errorMessage(err))
      }
    },
    [onAuthRequired, onScopeError],
  )

  const readFailed = useCallback(
    (err: unknown) => {
      if ((err as ApiError)?.status === 409) onScopeError(conflictText)
      else failed(err)
    },
    [failed, onScopeError],
  )

  const lights = useAnalyticsChannel<SiteOpsAnalyticsLightsResponse>(received, readFailed)
  const channel = useAnalyticsChannel<SiteOpsAnalyticsChannelResponse>(received, readFailed)
  const users = useAnalyticsChannel<SiteOpsAnalyticsUsersResponse>(received, readFailed)
  const subscriptions = useAnalyticsChannel<SiteOpsAnalyticsSubscriptionsResponse>(
    received,
    readFailed,
  )
  const market = useAnalyticsChannel<SiteOpsAnalyticsMarketResponse>(received, readFailed, true)
  const pricing = useAnalyticsChannel<SiteOpsAnalyticsPricingResponse>(received, failed)
  const details = useAnalyticsChannel<SiteOpsAnalyticsUserDetailResponse | SiteOpsAnalyticsSubscriptionDetailResponse>(received, readFailed)

  const userKey = (q: typeof userQuery) => `${q.page}:${q.top_n}`
  const subKey = (q: typeof subQuery) => `${q.page}:${q.status}:${q.group_id ?? ""}`
  const u = users.entries[userKey(userQuery)]
  const s = subscriptions.entries[subKey(subQuery)]
  const m = market.entries[range]
  const price = pricing.entries.pricing
  const detail = detailTarget && details.entries[`${detailTarget.kind}:${detailTarget.id}`]
  const repricing = useRef(new Set<string>())

  const auditUsers = new Map<number, SiteOpsAnalyticsUserRow>()
  if (view === "usage" || detailTarget?.kind === "user") {
    for (const entry of Object.values(users.entries)) {
      for (const user of entry.data?.users.items ?? []) {
        if (user.email || !auditUsers.has(user.user_id)) auditUsers.set(user.user_id, user)
      }
    }
    if (detail?.data && "user" in detail.data) {
      const user = detail.data.user
      if (user.email || !auditUsers.has(user.user_id)) auditUsers.set(user.user_id, user)
    }
  }
  const auditUserLabel = (id: number) => usageAuditUserLabel(id, auditUsers.get(id))

  function readUsers(q = userQuery, mode: ReadMode = "select") {
    if (mode !== "snapshot") setUserQuery(q)
    const key = userKey(q)
    if (repricing.current.delete("usr:" + key) && mode === "select") {
      mode = "reprice"
    }
    void users.run(
      key,
      (signal) =>
        fetchSiteOpsAnalyticsUsers(
          id,
          { ...q, force: mode === "refresh", cache_only: subscriptionCacheOnly(mode, backingOff) },
          { signal },
        ),
      mode,
    )
  }

  function readSubscriptions(q = subQuery, mode: ReadMode = "select") {
    if (mode !== "snapshot") setSubQuery(q)
    const key = subKey(q)
    if (
      repricing.current.delete("sub:" + key) &&
      mode === "select"
    ) {
      mode = "reprice"
    }
    const cacheOnly = subscriptionCacheOnly(mode, backingOff)
    void subscriptions.run(
      key,
      (signal) =>
        fetchSiteOpsAnalyticsSubscriptions(
          id,
          { ...q, force: mode === "refresh", cache_only: cacheOnly },
          { signal },
        ),
      mode,
    )
  }

  function readMarket(r = range, mode: ReadMode = "select") {
    if (mode !== "snapshot") setRange(r)
    if (repricing.current.delete(r) && mode === "select") {
      mode = "reprice"
    }
    void market.run(
      r,
      (signal) =>
        fetchSiteOpsAnalyticsMarket(
          id,
          { range: r, force: mode === "refresh", cache_only: subscriptionCacheOnly(mode, backingOff) },
          { signal },
        ),
      mode,
    )
  }

  function readLights() {
    void lights.run(
      "lights",
      (signal) => fetchSiteOpsAnalyticsLights(id, { force: true }, { signal }),
      "refresh",
    )
  }

  function readDetail(target: DetailTarget, keyPage = 1, force = false) {
    setDetailTarget(target)
    void details.run(
      `${target.kind}:${target.id}`,
      (signal) => target.kind === "user"
        ? fetchSiteOpsAnalyticsUserDetail(id, target.id, { user_page: target.page, key_page: keyPage, force }, { signal })
        : fetchSiteOpsAnalyticsSubscriptionDetail(id, target.id, { subscription_page: target.page, force }, { signal }),
      force ? "refresh" : "select",
    )
  }

  function checkChannel() {
    void channel.run(
      "channel",
      (signal) => fetchSiteOpsAnalyticsChannel(id, { force: true }, { signal }),
      "refresh",
    )
  }

  function switchView(next: View) {
    if (next === view) return
    if (view === "users") users.stop()
    if (view === "subscriptions") subscriptions.stop()
    if (view === "market") market.stop()
    if (view === "usage") setUsageEntry(undefined)
    setView(next)
    if (next === "users") readUsers(userQuery, "select")
    if (next === "subscriptions") readSubscriptions(subQuery, "select")
    if (next === "market") readMarket(range, "select")
  }

  function openUsage(seed: UsageAuditSeed, queue?: number[]) {
    setUsageEntry((previous) => ({ serial: (previous?.serial ?? 0) + 1, seed, queue }))
    closeDetail()
    switchView("usage")
  }

  function closeDetail() {
    details.stop(true)
    setDetailTarget(undefined)
  }

  function refreshView() {
    readLights()
    if (view === "users") readUsers(userQuery, "refresh")
    if (view === "subscriptions") readSubscriptions(subQuery, "refresh")
    if (view === "market") readMarket(range, "refresh")
  }

  function openPricing(target?: PriceTarget) {
    setDialog({ target })
    void pricing.run("pricing", (signal) => fetchSiteOpsAnalyticsPricing(id, { signal }), "refresh")
  }

  async function save(change: PricingChange) {
    if (!price?.data || price.busy) return
    const original = price.data
    const saved = await pricing.run(
      "pricing",
      async (signal) => {
        if (change.kind === "config") {
          const config = await updateSiteOpsAnalyticsConfig(id, change.input, { signal })
          return { ...original, config }
        }
        if (change.kind === "price") {
          await putSiteOpsReferencePrice(id, change.target.scope, change.target.id, change.input, {
            signal,
          })
        } else {
          await clearSiteOpsReferencePrice(
            id,
            change.target.scope,
            change.target.id,
            change.generation,
            { signal },
          )
        }
        return original
      },
      "write",
    )
    if (!saved) return
    setDialog(undefined)
    pricing.stop(true)
    if (u?.data) repricing.current.add("usr:" + userKey(userQuery))
    if (s?.data) repricing.current.add("sub:" + subKey(subQuery))
    for (const [r, entry] of Object.entries(market.entries)) {
      if (entry.data) repricing.current.add(r)
    }
    if (view === "users" && (u?.data || u?.busy)) readUsers(userQuery, "reprice")
    if (view === "subscriptions" && (s?.data || s?.busy)) readSubscriptions(subQuery, "reprice")
    if (view === "market" && (m?.data || m?.busy)) readMarket(range, "reprice")
  }

  const visible = view === "users" ? u : view === "subscriptions" ? s : view === "market" ? m : undefined
  const activeConfig = latestConfig ?? visible?.data?.analytics_config ??
    u?.data?.analytics_config ?? s?.data?.analytics_config ?? m?.data?.analytics_config
  const syncSeconds = activeConfig?.sync_interval_seconds ?? defaultAnalyticsSyncSeconds
  const runLights = lights.run
  const runUsers = users.run
  const runSubscriptions = subscriptions.run
  const runMarket = market.run
  const { page: userPage, top_n: userTop } = userQuery
  const { page: subPage, status: subStatus, group_id: subGroup } = subQuery

  const backingOffRef = useRef(backingOff)
  useLayoutEffect(() => {
    backingOffRef.current = backingOff
  }, [backingOff])

  useEffect(() => {
    let mounted = true
    queueMicrotask(() => {
      if (!mounted) return
      const cache_only = backingOffRef.current
      void runLights(
        "lights",
        (signal) => fetchSiteOpsAnalyticsLights(id, { cache_only }, { signal }),
        "select",
      )
      void runUsers(
        "1:10",
        (signal) =>
          fetchSiteOpsAnalyticsUsers(id, { page: 1, top_n: 10, cache_only }, { signal }),
        "select",
      )
    })
    return () => {
      mounted = false
    }
  }, [id, runLights, runUsers])

  useEffect(() => {
    const poll = () => {
      if (document.visibilityState !== "visible") return
      const cache_only = true
      void runLights("lights", (signal) => fetchSiteOpsAnalyticsLights(id, { cache_only }, { signal }), "snapshot")
      if (userPage === 1) {
        void runUsers("1:" + userTop, (signal) =>
          fetchSiteOpsAnalyticsUsers(id, { page: 1, top_n: userTop, cache_only }, { signal }), "snapshot")
      }
      if (view === "subscriptions" && subPage === 1) {
        void runSubscriptions("1:" + subStatus + ":" + (subGroup ?? ""), (signal) =>
          fetchSiteOpsAnalyticsSubscriptions(id, { page: 1, status: subStatus, group_id: subGroup, cache_only }, { signal }), "snapshot")
      }
      void runMarket(range, (signal) => fetchSiteOpsAnalyticsMarket(id, { range, cache_only }, { signal }), "snapshot")
    }
    const timer = window.setInterval(poll, 10_000)
    document.addEventListener("visibilitychange", poll)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener("visibilitychange", poll)
    }
  }, [id, range, runLights, runMarket, runSubscriptions, runUsers, subGroup, subPage, subStatus, userPage, userTop, view])

  const lightData = lights.entries.lights?.data
  const riskAt = analyticsObservedAt(lightData, ["risk_control"])
  const backupAt = analyticsObservedAt(lightData, ["backups"])
  const usersAt = analyticsObservedAt(u?.data, ["users", "users_usage"])
  const subsAt = analyticsObservedAt(s?.data ?? u?.data ?? m?.data, ["subscriptions"])
  const marketAt = analyticsObservedAt(m?.data, ["models", "model_mismatches", "market_groups"])
  const visibleAt = view === "users" ? usersAt : view === "subscriptions" ? subsAt : view === "market" ? marketAt : undefined
  const latest = Math.max(riskAt ?? -Infinity, backupAt ?? -Infinity, visibleAt ?? -Infinity)
  const latestTime = Number.isFinite(latest) ? new Date(latest).toISOString() : undefined

  return (
    <div className="min-w-0 space-y-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Tooltip>
          <TooltipTrigger asChild>
            <div tabIndex={0} className="inline-flex flex-wrap items-center gap-x-2 gap-y-1 rounded-xl border bg-card px-3.5 py-2 text-xs shadow-xs transition-colors hover:border-border/80">
              <Clock3 className="size-3.5 text-primary" aria-hidden />
              <span className="font-medium text-foreground">
                上次同步：
                {latestTime ? (
                  <time dateTime={latestTime} className="tabular-nums">
                    {analyticsTime(latestTime)}（{analyticsElapsed(latest, now)}）
                  </time>
                ) : (
                  "暂无快照"
                )}
              </span>
              <span className="text-muted-foreground">
                · 自动同步：{analyticsSyncIntervalLabel(syncSeconds)}
              </span>
            </div>
          </TooltipTrigger>
          <TooltipContent>
            <ul className="space-y-1 text-xs tabular-nums">
              {([["风控", riskAt], ["备份", backupAt], ["客户", usersAt],
                ["订阅", subsAt], ["大盘", marketAt]] as const).map(([label, at]) => (
                <li key={label}>{label}：{analyticsTime(at === undefined ? undefined : new Date(at).toISOString())}</li>
              ))}
            </ul>
          </TooltipContent>
        </Tooltip>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            className="h-8 gap-1.5 text-xs"
            onClick={() => openPricing()}
          >
            <SlidersHorizontal className="size-3.5" />
            同步与预测设置
          </Button>
          <Button
            size="sm"
            variant="outline"
            className="h-8 gap-1.5 text-xs"
            disabled={backingOff || lights.entries.lights?.busy || visible?.busy}
            onClick={refreshView}
          >
            <RefreshCw className={`size-3.5 ${visible?.busy ? "animate-spin" : ""}`} />
            {view === "usage" ? "刷新站点灯" : "刷新数据"}
          </Button>
        </div>
      </div>

      {backingOff && (
        <div role="status" className="flex items-center gap-2 rounded-xl border border-amber-500/40 bg-amber-500/10 px-3.5 py-2.5 text-xs text-amber-800 tabular-nums dark:text-amber-200">
          <AlertTriangle className="size-3.5 shrink-0" />
          <span>
            上游触发限流退避至 {analyticsTime(new Date(backoff).toISOString())} · 剩余{" "}
            {Math.ceil((backoff - now) / 1000)} 秒
          </span>
        </div>
      )}

      <AnalyticsLightsBar
        data={lights.entries.lights?.data}
        channel={channel.entries.channel?.data}
        config={activeConfig}
        busy={!!channel.entries.channel?.busy}
        disabled={backingOff}
        onCheck={checkChannel}
        onOpenRiskControl={onOpenRiskControl}
      />

      <ReadState entry={lights.entries.lights} retry={readLights} disabled={backingOff} />
      <ReadState entry={channel.entries.channel} retry={checkChannel} disabled={backingOff} />

      <Tabs value={view} onValueChange={(value) => switchView(value as View)} className="space-y-3.5">
        <TabsList className="h-auto w-fit max-w-full flex-wrap justify-start gap-1 rounded-xl border bg-muted/40 p-1">
          <TabsTrigger value="users" className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-xs data-[state=active]:shadow-xs">
            <Users className="size-3.5" />
            客户与订阅总览
          </TabsTrigger>
          <TabsTrigger value="subscriptions" className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-xs data-[state=active]:shadow-xs">
            <CalendarClock className="size-3.5" />
            订阅周期预测
          </TabsTrigger>
          <TabsTrigger value="market" className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-xs data-[state=active]:shadow-xs">
            <BarChart3 className="size-3.5" />
            模型与分组
          </TabsTrigger>
          <TabsTrigger value="usage" className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-xs data-[state=active]:shadow-xs">
            <Radar className="size-3.5" />
            调用排查
          </TabsTrigger>
        </TabsList>

        <ReadState
          entry={visible}
          disabled={backingOff}
          retry={() => {
            if (view === "users") readUsers(userQuery, "refresh")
            if (view === "subscriptions") readSubscriptions(subQuery, "refresh")
            if (view === "market") readMarket(range, "refresh")
          }}
        />

        <TabsContent value="users" className="mt-0">
          {u?.data && (
            <AnalyticsUsersTable
              data={u.data}
              onComposeMail={onComposeMail}
              onUsageAudit={(queue) => openUsage({ userId: queue[0] }, queue)}
              disabled={backingOff}
              onPage={(page) => readUsers({ ...userQuery, page })}
              onTop={(top_n) => readUsers({ ...userQuery, top_n })}
              onDetail={(id) => readDetail({ kind: "user", id, page: userQuery.page })}
            />
          )}
        </TabsContent>

        <TabsContent value="subscriptions" className="mt-0">
          {s?.data && (
            <AnalyticsSubscriptionsTable
              data={s.data}
              status={subQuery.status}
              group={subQuery.group_id}
              disabled={backingOff}
              onPage={(page) => readSubscriptions({ ...subQuery, page })}
              onStatus={(status) => readSubscriptions({ ...subQuery, status, page: 1 })}
              onGroup={(group_id) => readSubscriptions({ ...subQuery, group_id, page: 1 })}
              onDetail={(id) => readDetail({ kind: "subscription", id, page: subQuery.page })}
            />
          )}
        </TabsContent>

        <TabsContent value="market" className="mt-0">
          <AnalyticsMarketPanel
            data={m?.data}
            range={range}
            disabled={backingOff}
            onRange={(r) => readMarket(r)}
            onPrice={(gid) => openPricing({ scope: "group", id: gid })}
          />
        </TabsContent>
        <TabsContent value="usage" className="mt-0">
          {view === "usage" && <AnalyticsUsageAudit
            key={usageEntry?.serial ?? 0}
            instance={instance}
            seed={usageEntry?.seed}
            queue={usageEntry?.queue}
            autoRun={!!usageEntry}
            userLabel={auditUserLabel}
            onSiteLookup={(lookup) => openUsage({ lookup })}
            onError={readFailed}
          />}
        </TabsContent>
      </Tabs>

      {detailTarget && (
        <AnalyticsDetailSheet
          key={detailTarget.kind + ":" + detailTarget.id}
          id={detailTarget.id}
          kind={detailTarget.kind}
          data={detail?.data}
          busy={!!detail?.busy}
          error={detail?.error}
          onKeyPage={(page) => readDetail(detailTarget, page)}
          onRefresh={backingOff ? undefined : () => {
            const data = detail?.data
            readDetail(detailTarget, data && "api_keys" in data ? data.api_keys.page : 1, true)
          }}
          onClose={closeDetail}
          auditInstance={instance}
          auditUserLabel={auditUserLabel}
          onAuditSiteLookup={(lookup) => openUsage({ lookup })}
          onAuditError={readFailed}
        />
      )}

      {dialog && (
        <AnalyticsPricingDialog
          initial={dialog.target}
          data={price?.data}
          busy={!!price?.busy}
          error={price?.error}
          onSave={(change) => {
            void save(change)
          }}
          onClose={() => {
            pricing.stop(true)
            setDialog(undefined)
          }}
        />
      )}
    </div>
  )
}
