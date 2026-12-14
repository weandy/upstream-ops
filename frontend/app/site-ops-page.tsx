import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import { useSearchParams } from "react-router-dom"
import {
  Activity,
  AlertTriangle,
  Bell,
  Coins,
  FileWarning,
  Loader2,
  Mail,
  Plus,
  Radar,
  RefreshCw,
  Server,
  ServerCog,
  ShieldAlert,
  ShieldCheck,
  Users,
} from "lucide-react"
import { toast } from "sonner"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { useConfirm } from "@/components/ui/confirm-dialog"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { AccountEfficiencyPanel } from "@/components/site-ops/account-efficiency-panel"
import { AnalyticsPanel } from "@/components/site-ops/analytics-panel"
import { AnalyticsUsageAudit } from "@/components/site-ops/analytics-usage-audit"
import { AccountsStatusPanel } from "@/components/site-ops/accounts-status-panel"
import { CapabilityDrawer } from "@/components/site-ops/capability-drawer"
import { EventsTimelinePanel } from "@/components/site-ops/events-timeline-panel"
import { GroupsMatrixPanel } from "@/components/site-ops/groups-matrix-panel"
import { InstanceFormDialog } from "@/components/site-ops/instance-form-dialog"
import { InstanceSwitcher } from "@/components/site-ops/instance-switcher"
import { MailPanel } from "@/components/site-ops/mail-panel"
import { OpsErrorsPanel } from "@/components/site-ops/ops-errors-panel"
import { mailRequestId, clearMailDraft, confirmMailDiscard, leaveMailDraft } from "@/lib/site-ops-mail-state"
import type { SiteOpsMailDraft } from "@/lib/site-ops-mail-types"
import { OverviewPanel } from "@/components/site-ops/overview-panel"
import { PoolForecastPanel } from "@/components/site-ops/pool-forecast-panel"
import { RiskControlPanel } from "@/components/site-ops/risk-control-panel"
import { TrendsPanel } from "@/components/site-ops/trends-panel"
import { formatBeijingTime } from "@/lib/format"
import { useRefreshTick } from "@/lib/refresh-context"
import { countAbnormalAccounts, type UsageAuditDraft } from "@/lib/site-ops-analytics"
import {
  deleteSiteOpsInstance,
  fetchSiteOpsAccountsEfficiency,
  fetchSiteOpsAccountsStatus,
  fetchSiteOpsEvents,
  fetchSiteOpsGroups,
  fetchSiteOpsInstances,
  fetchSiteOpsOverview,
  fetchSiteOpsPoolForecast,
  fetchSiteOpsSummary,
  fetchSiteOpsTrends,
  isSiteOpsAuthRequiredError,
  previewSiteOpsDailyReport,
  probeSiteOpsInstance,
  refreshSiteOpsInstance,
  sendSiteOpsDailyReport,
  updateSiteOpsAccountCost,
} from "@/lib/site-ops-api"
import type {
  SiteOpsAccountsEfficiencyResponse,
  SiteOpsAccountsStatusResponse,
  SiteOpsEventsResponse,
  SiteOpsGroupsResponse,
  SiteOpsInstanceView,
  SiteOpsOverviewResponse,
  SiteOpsPoolForecastResponse,
  SiteOpsProbeReport,
  SiteOpsRefreshResult,
  SiteOpsSummaryResponse,
  SiteOpsTrendRange,
  SiteOpsTrendsResponse,
  SiteOpsUpdateAccountCostInput,
} from "@/lib/site-ops-types"

interface InstanceDetails {
  id: number
  range: SiteOpsTrendRange
  overview?: SiteOpsOverviewResponse
  overviewError?: string
  trends?: SiteOpsTrendsResponse
  trendsError?: string
  groups?: SiteOpsGroupsResponse
  groupsError?: string
}

interface ForecastSectionState {
  id: number
  data?: SiteOpsPoolForecastResponse
  error?: string
}

interface EfficiencySectionState {
  id: number
  data?: SiteOpsAccountsEfficiencyResponse
  error?: string
}

interface AccountsSectionState {
  id: number
  data?: SiteOpsAccountsStatusResponse
  error?: string
}

interface EventsSectionState {
  id: number
  data?: SiteOpsEventsResponse
  error?: string
}

type Action = "refresh" | "probe"
type DetailSection =
  | "analytics"
  | "usage-audit"
  | "risk-control"
  | "mail"
  | "overview"
  | "ops-errors"
  | "accounts"
  | "forecast"
  | "events"

const VALID_SECTIONS = new Set<DetailSection>([
  "analytics",
  "usage-audit",
  "risk-control",
  "mail",
  "overview",
  "ops-errors",
  "accounts",
  "forecast",
  "events",
])

function parseSectionParam(raw: string | null): DetailSection {
  if (raw && VALID_SECTIONS.has(raw as DetailSection)) {
    return raw as DetailSection
  }
  return "analytics"
}

function resolveSiteIdFromParam(
  instances: SiteOpsInstanceView[],
  siteParam: string | null,
): number | null {
  if (!siteParam) return null
  const trimmed = siteParam.trim()
  if (!trimmed) return null
  const byId = instances.find((item) => String(item.id) === trimmed)
  if (byId) return byId.id
  const bySlug = instances.find((item) => item.slug && item.slug === trimmed)
  return bySlug ? bySlug.id : null
}

function notifyRefreshOutcome(result: SiteOpsRefreshResult) {
  const message = result.message?.trim()
  switch (result.outcome) {
    case "updated":
      toast.success(message || "站点快照已更新")
      return
    case "verified_unchanged":
      toast.info(message || "快照已验证，数据无变更")
      return
    case "partial":
      toast.warning(message || "部分数据采集成功，可通过能力诊断查看受限接口")
      return
    case "backoff": {
      const retryText = result.retry_at
        ? `上游限流退避中，预计 ${formatBeijingTime(result.retry_at)} 后重试`
        : message || "上游限流退避中，请稍后再试"
      toast.warning(retryText)
      return
    }
    case "failed":
      toast.error(message || "站点快照采集失败，请检查连通性与凭据")
      return
    default:
      if (result.snapshot) {
        toast.success(message || "站点快照已更新")
      } else {
        toast.warning(message || "采集未返回新样本")
      }
  }
}

function ReadState({ error, loading, empty }: { error?: string; loading: boolean; empty: string }) {
  if (error) {
    return (
      <div
        role="alert"
        className="flex items-center gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs text-destructive"
      >
        <AlertTriangle className="size-4 shrink-0" />
        <span>{error}</span>
      </div>
    )
  }
  if (loading) {
    return (
      <div
        role="status"
        className="flex items-center gap-2 rounded-xl border bg-card px-4 py-3 text-xs text-muted-foreground shadow-xs"
      >
        <Loader2 className="size-3.5 animate-spin text-primary" />
        <span>正在加载…</span>
      </div>
    )
  }
  return (
    <div
      role="status"
      className="rounded-xl border border-dashed bg-muted/15 px-4 py-6 text-center text-xs text-muted-foreground"
    >
      {empty}
    </div>
  )
}

export default function SiteOpsPage() {
  const tick = useRefreshTick()
  const [searchParams, setSearchParams] = useSearchParams()
  const { confirm, dialog: confirmDialog } = useConfirm()
  const [reload, setReload] = useState(0)
  const [blocked, setBlocked] = useState(false)
  const [catalog, setCatalog] = useState<{ summary: SiteOpsSummaryResponse; instances: SiteOpsInstanceView[] } | null>(null)
  const [catalogError, setCatalogError] = useState("")
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [activeSection, setActiveSection] = useState<DetailSection>(() =>
    parseSectionParam(searchParams.get("tab")),
  )
  const [mailDraft, setMailDraft] = useState<SiteOpsMailDraft | null>(null)
  const [usageAuditDraft, setUsageAuditDraft] = useState<UsageAuditDraft | null>(null)
  const [mailBadge, setMailBadge] = useState<{ scope: string; id: number } | null>(null)
  const dirtyMail = useRef(false)
  const editingScope = useRef<SiteOpsInstanceView | null>(null)
  const initialSiteParam = useRef(searchParams.get("site"))
  const onMailDirty = useCallback((dirty: boolean) => { dirtyMail.current = dirty }, [])
  const consumeMailDraft = useCallback((nonce: string) => setMailDraft((current) => clearMailDraft(current, nonce)), [])
  const consumeUsageAuditDraft = useCallback((nonce: string) => {
    setUsageAuditDraft((current) => (current?.nonce === nonce ? null : current))
  }, [])
  const [range, setRange] = useState<SiteOpsTrendRange>("6h")
  const [details, setDetails] = useState<InstanceDetails | null>(null)
  const [loadingDetails, setLoadingDetails] = useState(false)
  const [forecastState, setForecastState] = useState<ForecastSectionState | null>(null)
  const [loadingForecast, setLoadingForecast] = useState(false)
  const [forecastReload, setForecastReload] = useState(0)
  const [efficiencyState, setEfficiencyState] = useState<EfficiencySectionState | null>(null)
  const [loadingEfficiency, setLoadingEfficiency] = useState(false)
  const [efficiencyReload, setEfficiencyReload] = useState(0)
  const [accountsState, setAccountsState] = useState<AccountsSectionState | null>(null)
  const [loadingAccounts, setLoadingAccounts] = useState(false)
  const [accountsReload, setAccountsReload] = useState(0)
  const [eventsState, setEventsState] = useState<EventsSectionState | null>(null)
  const [loadingEvents, setLoadingEvents] = useState(false)
  const [eventsReload, setEventsReload] = useState(0)
  const [form, setForm] = useState<{ instance: SiteOpsInstanceView | null } | null>(null)
  const [drawerId, setDrawerId] = useState<number | null>(null)
  const [report, setReport] = useState<SiteOpsProbeReport>()
  const [activeAction, setActiveAction] = useState<{ id: number; action: Action | "delete" } | null>(null)
  const [notice, setNotice] = useState<{ id: number; action: Action | "delete"; message: string; error: boolean } | null>(null)
  const catalogRequest = useRef(0)
  const detailRequest = useRef(0)
  const forecastRequest = useRef(0)
  const efficiencyRequest = useRef(0)
  const accountsRequest = useRef(0)
  const eventsRequest = useRef(0)

  const selected = useMemo(
    () => catalog?.instances.find((instance) => instance.id === selectedId) ?? catalog?.instances[0],
    [catalog?.instances, selectedId],
  )
  const selectedSummary = useMemo(
    () => catalog?.summary.instances?.find((item) => item.id === selected?.id),
    [catalog?.summary.instances, selected?.id],
  )
  const mailScopeKey = selected ? `${selected.id}:${selected.generation}:${selected.cred_gen}` : ""
  const updateMailBadge = useCallback((batchId: number | null) => {
    setMailBadge(batchId === null ? null : { scope: mailScopeKey, id: batchId })
  }, [mailScopeKey])
  const id = selected?.id
  useEffect(() => { editingScope.current = selected ?? null }, [selected])
  const readOnly = false

  const syncUrlParams = useCallback(
    (nextSiteId: number | null | undefined, nextTab: DetailSection) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev)
          if (nextSiteId != null) {
            next.set("site", String(nextSiteId))
          } else {
            next.delete("site")
          }
          next.set("tab", nextTab)
          if (next.toString() === prev.toString()) return prev
          return next
        },
        { replace: true },
      )
    },
    [setSearchParams],
  )

  useEffect(() => {
    if (selected?.id == null) return
    syncUrlParams(selected.id, activeSection)
  }, [selected?.id, activeSection, syncUrlParams])

  const currentDetails = details?.id === id ? details : (loadingDetails ? details : null)
  const detailsTransitioning = details != null && id !== undefined && details.id !== id
  const currentTrends = currentDetails?.range === range ? currentDetails : null
  const currentForecast = forecastState?.id === id ? forecastState : (loadingForecast ? forecastState : null)
  const forecastTransitioning = forecastState != null && id !== undefined && forecastState.id !== id
  const currentEfficiency = efficiencyState?.id === id ? efficiencyState : (loadingEfficiency ? efficiencyState : null)
  const efficiencyTransitioning = efficiencyState != null && id !== undefined && efficiencyState.id !== id
  const currentAccounts = accountsState?.id === id ? accountsState : (loadingAccounts ? accountsState : null)
  const accountsTransitioning = accountsState != null && id !== undefined && accountsState.id !== id
  const currentEvents = eventsState?.id === id ? eventsState : (loadingEvents ? eventsState : null)
  const eventsTransitioning = eventsState != null && id !== undefined && eventsState.id !== id
  const currentNotice = notice?.id === id ? notice : null

  const matchedForecast = id !== undefined && forecastState?.id === id ? forecastState : null
  const matchedAccounts = id !== undefined && accountsState?.id === id ? accountsState : null
  const matchedDetails = id !== undefined && details?.id === id ? details : null
  const matchedEvents = id !== undefined && eventsState?.id === id ? eventsState : null

  const forecastRiskCount =
    (matchedForecast?.data?.will_exhaust_high_count ?? 0) +
    (matchedForecast?.data?.exhausted_count ?? 0)

  const abnormalAccountsCount =
    matchedAccounts || matchedDetails
      ? countAbnormalAccounts(
          matchedAccounts?.data,
          matchedDetails?.overview?.latest,
        )
      : (selectedSummary?.accounts_error ?? 0)

  const firingEventsCount =
    matchedEvents?.data
      ? matchedEvents.data.firing_count
      : (selectedSummary?.active_alert_count ?? 0)

  const requireAuth = useCallback(() => {
    catalogRequest.current += 1
    detailRequest.current += 1
    forecastRequest.current += 1
    efficiencyRequest.current += 1
    accountsRequest.current += 1
    eventsRequest.current += 1
    setMailDraft(null)
    setUsageAuditDraft(null)
    setMailBadge(null)
    setBlocked(true)
    setCatalog(null)
    setDetails(null)
    setForecastState(null)
    setEfficiencyState(null)
    setAccountsState(null)
    setEventsState(null)
    setReport(undefined)
    setNotice(null)
    setForm(null)
    setDrawerId(null)
  }, [])

  // 目录加载：仅在首次加载与显式 reload 时拉取，不随 30s tick 静默轮询
  useEffect(() => {
    const sequence = ++catalogRequest.current
    Promise.all([fetchSiteOpsSummary(), fetchSiteOpsInstances()])
      .then(([summary, instances]) => {
        if (sequence !== catalogRequest.current) return
        const list = instances ?? []
        const previous = editingScope.current
        const next = list.find((item) => item.id === previous?.id)
        if (previous && (next?.generation !== previous.generation || next.cred_gen !== previous.cred_gen)) {
          if (!leaveMailDraft(dirtyMail.current, confirmMailDiscard)) return
          setMailDraft(null)
          setUsageAuditDraft(null)
        }
        setCatalog({ summary, instances: list })
        setCatalogError("")
        setBlocked(false)
        setSelectedId((current) => {
          if (current != null && list.some((instance) => instance.id === current)) return current
          const fromParam = resolveSiteIdFromParam(list, initialSiteParam.current)
          initialSiteParam.current = null
          if (fromParam != null) return fromParam
          return list[0]?.id ?? null
        })
      })
      .catch((err: unknown) => {
        if (sequence !== catalogRequest.current) return
        if (isSiteOpsAuthRequiredError(err)) {
          requireAuth()
        } else {
          setCatalogError("无法加载站点列表，请重试。")
          setCatalog(null)
          setDetails(null)
          setForm(null)
          setDrawerId(null)
        }
      })
    return () => { catalogRequest.current += 1 }
  }, [reload, requireAuth])

  // 站点监控（overview/trends/groups）：仅在 activeSection === "overview" 时响应全局 30s tick
  useEffect(() => {
    if (id === undefined || blocked || activeSection !== "overview") return
    const sequence = ++detailRequest.current
    setLoadingDetails(true)
    function checkAccess<T>(request: Promise<T>) {
      return request.catch((err: unknown) => {
        if (sequence === detailRequest.current && isSiteOpsAuthRequiredError(err)) requireAuth()
        throw err
      })
    }
    Promise.allSettled([
      checkAccess(fetchSiteOpsOverview(id)),
      checkAccess(fetchSiteOpsTrends(id, range)),
      checkAccess(fetchSiteOpsGroups(id)),
    ]).then(([overview, trends, groups]) => {
      if (sequence !== detailRequest.current) return
      setDetails({
        id,
        range,
        overview: overview.status === "fulfilled" ? overview.value : undefined,
        overviewError: overview.status === "rejected" ? "无法加载实时总览。" : undefined,
        trends: trends.status === "fulfilled" ? trends.value : undefined,
        trendsError: trends.status === "rejected" ? "无法加载历史趋势。" : undefined,
        groups: groups.status === "fulfilled" ? groups.value : undefined,
        groupsError: groups.status === "rejected" ? "无法加载分组容量。" : undefined,
      })
      setLoadingDetails(false)
    })
    return () => { detailRequest.current += 1 }
  }, [id, range, activeSection, tick, reload, blocked, requireAuth])

  useEffect(() => {
    if (id === undefined || blocked || activeSection !== "forecast") return
    const sequence = ++forecastRequest.current
    setLoadingForecast(true)
    fetchSiteOpsPoolForecast(id)
      .then((data) => {
        if (sequence !== forecastRequest.current) return
        setForecastState({ id, data })
      })
      .catch((err: unknown) => {
        if (sequence !== forecastRequest.current) return
        if (isSiteOpsAuthRequiredError(err)) {
          requireAuth()
        } else {
          setForecastState((current) => ({
            id,
            data: current?.id === id ? current.data : undefined,
            error: "无法加载号池周期预测，请重试。",
          }))
        }
      })
      .finally(() => {
        if (sequence === forecastRequest.current) setLoadingForecast(false)
      })
    return () => { forecastRequest.current += 1 }
  }, [id, activeSection, reload, forecastReload, blocked, requireAuth])

  useEffect(() => {
    if (id === undefined || blocked || activeSection !== "forecast") return
    const sequence = ++efficiencyRequest.current
    setLoadingEfficiency(true)
    fetchSiteOpsAccountsEfficiency(id)
      .then((data) => {
        if (sequence !== efficiencyRequest.current) return
        setEfficiencyState({ id, data })
      })
      .catch((err: unknown) => {
        if (sequence !== efficiencyRequest.current) return
        if (isSiteOpsAuthRequiredError(err)) {
          requireAuth()
        } else {
          setEfficiencyState((current) => ({
            id,
            data: current?.id === id ? current.data : undefined,
            error: "无法加载单号成本效率，请重试。",
          }))
        }
      })
      .finally(() => {
        if (sequence === efficiencyRequest.current) setLoadingEfficiency(false)
      })
    return () => { efficiencyRequest.current += 1 }
  }, [id, activeSection, reload, efficiencyReload, blocked, requireAuth])

  useEffect(() => {
    if (id === undefined || blocked || activeSection !== "accounts") return
    const sequence = ++accountsRequest.current
    setLoadingAccounts(true)
    fetchSiteOpsAccountsStatus(id)
      .then((data) => {
        if (sequence !== accountsRequest.current) return
        setAccountsState({ id, data })
      })
      .catch((err: unknown) => {
        if (sequence !== accountsRequest.current) return
        if (isSiteOpsAuthRequiredError(err)) {
          requireAuth()
        } else {
          setAccountsState((current) => ({
            id,
            data: current?.id === id ? current.data : undefined,
            error: "无法加载账号状态，请重试。",
          }))
        }
      })
      .finally(() => {
        if (sequence === accountsRequest.current) setLoadingAccounts(false)
      })
    return () => { accountsRequest.current += 1 }
  }, [id, activeSection, reload, accountsReload, blocked, requireAuth])

  useEffect(() => {
    if (id === undefined || blocked || activeSection !== "events") return
    const sequence = ++eventsRequest.current
    setLoadingEvents(true)
    fetchSiteOpsEvents(id)
      .then((data) => {
        if (sequence !== eventsRequest.current) return
        setEventsState({ id, data })
      })
      .catch((err: unknown) => {
        if (sequence !== eventsRequest.current) return
        if (isSiteOpsAuthRequiredError(err)) {
          requireAuth()
        } else {
          setEventsState((current) => ({
            id,
            data: current?.id === id ? current.data : undefined,
            error: "无法加载事件列表，请重试。",
          }))
        }
      })
      .finally(() => {
        if (sequence === eventsRequest.current) setLoadingEvents(false)
      })
    return () => { eventsRequest.current += 1 }
  }, [id, activeSection, reload, eventsReload, blocked, requireAuth])

  function selectInstance(nextId: number) {
    if (nextId === id || !leaveMailDraft(dirtyMail.current, confirmMailDiscard)) return
    setMailDraft(null)
    setUsageAuditDraft(null)
    detailRequest.current += 1
    forecastRequest.current += 1
    efficiencyRequest.current += 1
    accountsRequest.current += 1
    eventsRequest.current += 1
    setSelectedId(nextId)
    setDrawerId(null)
    setNotice(null)
  }

  function changeSection(next: DetailSection) {
    if (next === activeSection) return
    if (!leaveMailDraft(dirtyMail.current, confirmMailDiscard)) return
    setActiveSection(next)
  }

  function changeRange(nextRange: SiteOpsTrendRange) {
    if (nextRange === range) return
    detailRequest.current += 1
    setRange(nextRange)
  }

  function onSaved(instance: SiteOpsInstanceView) {
    catalogRequest.current += 1
    selectInstance(instance.id)
    setReport((current) => (current?.instance_id === instance.id ? undefined : current))
    setCatalog((current) =>
      current && {
        ...current,
        instances: current.instances.some((item) => item.id === instance.id)
          ? current.instances.map((item) => (item.id === instance.id ? instance : item))
          : [...current.instances, instance],
      },
    )
    setForm(null)
    setReload((current) => current + 1)
  }

  async function runAction(action: Action) {
    if (id === undefined || activeAction || (readOnly && action === "refresh")) return
    setActiveAction({ id, action })
    setNotice(null)
    try {
      if (action === "probe") {
        setReport(await probeSiteOpsInstance(id))
      } else {
        const result = await refreshSiteOpsInstance(id)
        notifyRefreshOutcome(result)
      }
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        requireAuth()
      } else if (action === "probe") {
        setNotice({ id, action, message: "能力探测失败，请重试。", error: true })
        toast.error("能力探测失败，请重试。")
      } else {
        toast.error("站点采集失败，请重试。")
      }
    } finally {
      setActiveAction(null)
      setReload((current) => current + 1)
    }
  }

  async function deleteInstance(instance: SiteOpsInstanceView) {
    if (readOnly || activeAction) return
    const { id: deletedId, name } = instance
    setActiveAction({ id: deletedId, action: "delete" })
    try {
      const confirmed = await confirm({
        title: "删除自有站点？",
        description: `将从运维列表移除「${name}」并停止采集该站点。`,
        confirmLabel: "删除站点",
        destructive: true,
      })
      if (!confirmed || !leaveMailDraft(dirtyMail.current, confirmMailDiscard)) return

      setNotice(null)
      const result = await deleteSiteOpsInstance(deletedId)
      if (!result.deleted) {
        toast.error("删除未确认，正在重新加载站点列表。")
        setReload((current) => current + 1)
        return
      }
      catalogRequest.current += 1
      detailRequest.current += 1
      forecastRequest.current += 1
      efficiencyRequest.current += 1
      accountsRequest.current += 1
      eventsRequest.current += 1
      setCatalog((current) =>
        current && {
          ...current,
          instances: current.instances.filter((item) => item.id !== deletedId),
        },
      )
      setMailDraft(null)
      setUsageAuditDraft(null)
      setSelectedId((current) => (current === deletedId ? null : current))
      setDetails((current) => (current?.id === deletedId ? null : current))
      setForecastState((current) => (current?.id === deletedId ? null : current))
      setEfficiencyState((current) => (current?.id === deletedId ? null : current))
      setAccountsState((current) => (current?.id === deletedId ? null : current))
      setEventsState((current) => (current?.id === deletedId ? null : current))
      setDrawerId((current) => (current === deletedId ? null : current))
      setReport((current) => (current?.instance_id === deletedId ? undefined : current))
      setForm((current) => (current?.instance?.id === deletedId ? null : current))
      toast.success(`已删除站点「${name}」`)
      setReload((current) => current + 1)
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        requireAuth()
      } else {
        setNotice({ id: deletedId, action: "delete", message: "站点删除失败，请重试。", error: true })
        toast.error("站点删除失败，请重试。")
      }
    } finally {
      setActiveAction(null)
    }
  }

  function openDiagnoseDrawer() {
    if (!selected) return
    setReport(undefined)
    setDrawerId(selected.id)
  }

  return (
    <div className="space-y-4 pb-8">
      <h1 className="sr-only">自有站点运维</h1>

      {blocked ? (
        <Card className="rounded-xl border-amber-500/35 bg-amber-500/5 shadow-xs">
          <CardContent role="status" className="flex items-start gap-3.5 py-5">
            <div className="flex size-9 shrink-0 items-center justify-center rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300">
              <ShieldAlert className="size-4.5" />
            </div>
            <div className="space-y-2">
              <h2 className="text-sm font-semibold">当前操作需要开启管理鉴权</h2>
              <p className="text-xs leading-relaxed text-muted-foreground">
                请在部署配置中设置 <code className="rounded bg-muted px-1 py-0.5 font-mono text-xs">auth.enabled: true</code> 并登录后重试。
              </p>
              <Button size="sm" variant="outline" className="h-8 text-xs" onClick={() => setReload((current) => current + 1)}>
                重新检查
              </Button>
            </div>
          </CardContent>
        </Card>
      ) : !catalog ? (
        <div className="flex flex-wrap items-center gap-3">
          <ReadState error={catalogError || undefined} loading={!catalogError} empty="" />
          {catalogError && (
            <Button size="sm" variant="outline" className="h-8 text-xs" onClick={() => setReload((current) => current + 1)}>
              <RefreshCw className="size-3.5" />
              重试
            </Button>
          )}
        </div>
      ) : (
        <>
          {!selected ? (
            <Card className="rounded-xl border-dashed bg-muted/10 shadow-none">
              <CardContent className="flex flex-col items-center space-y-3 py-10 text-center">
                <div className="flex size-11 items-center justify-center rounded-xl border bg-background text-primary shadow-xs">
                  <ServerCog className="size-5" />
                </div>
                <div className="space-y-1">
                  <h2 className="text-base font-semibold">还没有自有站点</h2>
                  <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
                    添加自有 Sub2API 站点的公网地址与 Admin API Key，开始采集运行指标、客户分析与号池容量。
                  </p>
                </div>
                <Button size="sm" className="gap-1.5" disabled={readOnly} onClick={() => setForm({ instance: null })}>
                  <Plus className="size-4" />
                  添加自有站点
                </Button>
              </CardContent>
            </Card>
          ) : (
            <div className="space-y-4">
              <InstanceSwitcher
                instances={catalog.instances}
                summary={catalog.summary}
                selected={selected}
                readOnly={readOnly}
                busy={activeAction !== null}
                refreshing={activeAction?.id === selected.id && activeAction.action === "refresh"}
                onSelect={selectInstance}
                onAdd={() => { if (leaveMailDraft(dirtyMail.current, confirmMailDiscard)) setForm({ instance: null }) }}
                onEdit={() => { if (leaveMailDraft(dirtyMail.current, confirmMailDiscard)) setForm({ instance: selected }) }}
                onDelete={() => { void deleteInstance(selected) }}
                onDiagnose={openDiagnoseDrawer}
                onRefresh={() => { void runAction("refresh") }}
              />

              <section
                aria-labelledby="site-ops-selected-name"
                className="space-y-4"
              >
                {currentNotice?.action === "delete" && (
                  <div role="alert" className="flex items-center gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs text-destructive">
                    <AlertTriangle className="size-3.5 shrink-0" />
                    <span>{currentNotice.message}</span>
                  </div>
                )}

                <Tabs
                  value={activeSection}
                  onValueChange={(value) => changeSection(value as DetailSection)}
                  className="gap-4"
                >
                  <TabsList className="h-auto w-fit max-w-full flex-wrap items-center justify-start gap-1 rounded-xl border bg-muted/40 p-1">
                    {/* 分组 1：运营排查 */}
                    <span
                      aria-hidden="true"
                      className="hidden select-none px-1.5 text-xs font-medium text-muted-foreground/80 xl:inline"
                    >
                      运营排查
                    </span>
                    <TabsTrigger
                      value="analytics"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Users className="size-3.5" />
                      客户与订阅
                    </TabsTrigger>
                    <TabsTrigger
                      value="usage-audit"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Radar className="size-3.5" />
                      调用排查
                    </TabsTrigger>
                    <TabsTrigger
                      value="risk-control"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <ShieldCheck className="size-3.5" />
                      风控中心
                    </TabsTrigger>
                    <TabsTrigger
                      value="mail"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Mail className="size-3.5" />
                      营销邮件
                      {activeSection === "mail" && mailBadge?.scope === mailScopeKey && (
                        <Badge variant="secondary" className="ml-0.5 h-5 px-1.5 text-xs tabular-nums">
                          活跃 #{mailBadge.id}
                        </Badge>
                      )}
                    </TabsTrigger>

                    <span
                      aria-hidden="true"
                      className="mx-1 hidden h-5 w-px bg-border/80 sm:inline-block"
                    />

                    {/* 分组 2：监控容量 */}
                    <span
                      aria-hidden="true"
                      className="hidden select-none px-1.5 text-xs font-medium text-muted-foreground/80 xl:inline"
                    >
                      监控容量
                    </span>
                    <TabsTrigger
                      value="overview"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Activity className="size-3.5" />
                      站点监控
                    </TabsTrigger>
                    <TabsTrigger
                      value="ops-errors"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <FileWarning className="size-3.5" />
                      错误明细
                    </TabsTrigger>
                    <TabsTrigger
                      value="accounts"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Server className="size-3.5" />
                      上游账号
                      {abnormalAccountsCount > 0 ? (
                        <Badge
                          variant="outline"
                          className="ml-0.5 h-5 border-amber-500/40 bg-amber-500/10 px-1.5 text-xs text-amber-700 tabular-nums dark:text-amber-300"
                        >
                          {abnormalAccountsCount}
                        </Badge>
                      ) : null}
                    </TabsTrigger>
                    <TabsTrigger
                      value="forecast"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Coins className="size-3.5" />
                      号池成本
                      {forecastRiskCount > 0 ? (
                        <Badge
                          variant="destructive"
                          className="ml-0.5 h-5 px-1.5 text-xs tabular-nums"
                        >
                          {forecastRiskCount}
                        </Badge>
                      ) : null}
                    </TabsTrigger>
                    <TabsTrigger
                      value="events"
                      className="flex-none gap-1.5 rounded-lg px-3 py-1.5 text-[13px] font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs"
                    >
                      <Bell className="size-3.5" />
                      告警日报
                      {firingEventsCount > 0 ? (
                        <Badge
                          variant="destructive"
                          className="ml-0.5 h-5 px-1.5 text-xs tabular-nums"
                        >
                          {firingEventsCount}
                        </Badge>
                      ) : null}
                    </TabsTrigger>
                  </TabsList>

                  <TabsContent
                    value="overview"
                    className={`space-y-5 transition-opacity duration-150 ${
                      detailsTransitioning ? "pointer-events-none opacity-60" : ""
                    }`}
                  >
                    {currentDetails?.overview
                      ? (
                        <OverviewPanel
                          overview={currentDetails.overview}
                          onOpenOpsErrors={() => changeSection("ops-errors")}
                        />
                      )
                      : <ReadState error={currentDetails?.overviewError} loading={loadingDetails || !currentDetails} empty="暂无实时总览。" />}
                    <TrendsPanel
                      range={range}
                      onRangeChange={changeRange}
                      points={currentTrends?.trends?.points}
                      error={currentTrends?.trendsError}
                      loading={loadingDetails || !currentTrends}
                    />
                    {currentDetails?.groups
                      ? <GroupsMatrixPanel data={currentDetails.groups} />
                      : <ReadState error={currentDetails?.groupsError} loading={loadingDetails || !currentDetails} empty="暂无分组容量。" />}
                  </TabsContent>

                  <TabsContent value="ops-errors">
                    <OpsErrorsPanel
                      instanceId={selected.id}
                      onAuthRequired={requireAuth}
                    />
                  </TabsContent>

                  <TabsContent
                    value="forecast"
                    className={`space-y-5 transition-opacity duration-150 ${
                      forecastTransitioning || efficiencyTransitioning ? "pointer-events-none opacity-60" : ""
                    }`}
                  >
                    <PoolForecastPanel
                      data={currentForecast?.data}
                      loading={loadingForecast}
                      error={currentForecast?.error}
                      onReload={() => setForecastReload((current) => current + 1)}
                    />
                    <AccountEfficiencyPanel
                      data={currentEfficiency?.data}
                      loading={loadingEfficiency}
                      error={currentEfficiency?.error}
                      onReload={() => setEfficiencyReload((current) => current + 1)}
                      onSaveCost={async (accountId: number, input: SiteOpsUpdateAccountCostInput) => {
                        try {
                          await updateSiteOpsAccountCost(selected.id, accountId, input)
                          setEfficiencyReload((current) => current + 1)
                        } catch (err) {
                          if (isSiteOpsAuthRequiredError(err)) requireAuth()
                          throw err
                        }
                      }}
                    />
                  </TabsContent>

                  <TabsContent
                    value="accounts"
                    className={`transition-opacity duration-150 ${
                      accountsTransitioning ? "pointer-events-none opacity-60" : ""
                    }`}
                  >
                    <AccountsStatusPanel
                      data={currentAccounts?.data}
                      loading={loadingAccounts}
                      error={currentAccounts?.error}
                      onRefresh={() => setAccountsReload((current) => current + 1)}
                    />
                  </TabsContent>

                  <TabsContent
                    value="events"
                    className={`transition-opacity duration-150 ${
                      eventsTransitioning ? "pointer-events-none opacity-60" : ""
                    }`}
                  >
                    <EventsTimelinePanel
                      instanceId={selected.id}
                      instanceName={selected.name}
                      data={currentEvents?.data}
                      loading={loadingEvents}
                      error={currentEvents?.error}
                      onReload={() => setEventsReload((current) => current + 1)}
                      onPreviewReport={async () => {
                        try {
                          return await previewSiteOpsDailyReport(selected.id)
                        } catch (err) {
                          if (isSiteOpsAuthRequiredError(err)) requireAuth()
                          throw err
                        }
                      }}
                      onSendReport={async () => {
                        try {
                          return await sendSiteOpsDailyReport(selected.id)
                        } catch (err) {
                          if (isSiteOpsAuthRequiredError(err)) requireAuth()
                          throw err
                        }
                      }}
                    />
                  </TabsContent>

                  {selected && activeSection === "analytics" && !blocked && (
                    <TabsContent value="analytics">
                      <AnalyticsPanel
                        key={`${selected.id}:${selected.generation}:${selected.cred_gen}`}
                        instance={selected}
                        onComposeMail={(userIds, sourceLabel) => {
                          setMailDraft({
                            nonce: mailRequestId(),
                            instanceId: selected.id,
                            generation: selected.generation,
                            credGen: selected.cred_gen,
                            userIds,
                            sourceLabel,
                          })
                          setActiveSection("mail")
                        }}
                        onOpenUsageAudit={(seed) => {
                          setUsageAuditDraft({
                            nonce: mailRequestId(),
                            instanceId: selected.id,
                            generation: selected.generation,
                            credGen: selected.cred_gen,
                            ...seed,
                          })
                          setActiveSection("usage-audit")
                        }}
                        onOpenRiskControl={() => setActiveSection("risk-control")}
                        onOpenDiagnose={openDiagnoseDrawer}
                        onAuthRequired={requireAuth}
                      />
                    </TabsContent>
                  )}

                  {selected && activeSection === "usage-audit" && !blocked && (
                    <TabsContent value="usage-audit">
                      <AnalyticsUsageAudit
                        key={`${selected.id}:${selected.generation}:${selected.cred_gen}`}
                        instance={selected}
                        readOnly={readOnly}
                        draft={usageAuditDraft}
                        onConsumeDraft={consumeUsageAuditDraft}
                        onComposeMail={(userIds, sourceLabel) => {
                          setMailDraft({
                            nonce: mailRequestId(),
                            instanceId: selected.id,
                            generation: selected.generation,
                            credGen: selected.cred_gen,
                            userIds,
                            sourceLabel,
                          })
                          setActiveSection("mail")
                        }}
                        onAuthRequired={requireAuth}
                      />
                    </TabsContent>
                  )}

                  {selected && activeSection === "risk-control" && !blocked && (
                    <TabsContent value="risk-control">
                      <RiskControlPanel
                        key={`${selected.id}:${selected.generation}:${selected.cred_gen}`}
                        instance={selected}
                        onAuthRequired={requireAuth}
                      />
                    </TabsContent>
                  )}

                  {selected && activeSection === "mail" && !blocked && (
                    <TabsContent value="mail">
                      <MailPanel
                        key={`${selected.id}:${selected.generation}:${selected.cred_gen}`}
                        instance={selected}
                        draft={mailDraft}
                        onActiveBatch={updateMailBadge}
                        onConsume={consumeMailDraft}
                        onDirty={onMailDirty}
                      />
                    </TabsContent>
                  )}
                </Tabs>
              </section>

              {drawerId === selected.id && (
                <CapabilityDrawer
                  instance={selected}
                  report={report?.instance_id === selected.id ? report : undefined}
                  busy={activeAction?.id === selected.id && activeAction.action === "probe"}
                  probeDisabled={readOnly || activeAction !== null}
                  error={currentNotice?.action === "probe" ? currentNotice.message : undefined}
                  onClose={() => setDrawerId(null)}
                  onProbe={() => { void runAction("probe") }}
                />
              )}
            </div>
          )}
          {form && !readOnly && (
            <InstanceFormDialog
              instance={form.instance}
              onClose={() => setForm(null)}
              onSaved={onSaved}
              onAuthRequired={requireAuth}
            />
          )}
        </>
      )}
      {confirmDialog}
    </div>
  )
}
