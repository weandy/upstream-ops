import { useEffect, useMemo, useState } from "react"
import {
  Activity,
  AlertTriangle,
  Bell,
  Check,
  ChevronDown,
  Clock3,
  Globe,
  MoreHorizontal,
  PauseCircle,
  PencilLine,
  Plus,
  RefreshCw,
  Search,
  Trash2,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { decimal, formatBeijingRelative, formatBeijingTime } from "@/lib/format"
import type {
  SiteOpsInstanceSummaryItem,
  SiteOpsInstanceView,
  SiteOpsSummaryResponse,
} from "@/lib/site-ops-types"
import { InstanceStatusBadge, instanceStatusDotClass } from "./quality-badge"

const OVERVIEW_OPEN_STORAGE_KEY = "siteops:multi-site-overview:open"

function displayHost(rawUrl: string): string {
  try {
    return new URL(rawUrl).host
  } catch {
    return rawUrl
  }
}

function readStoredOverviewOpen(): boolean {
  try {
    return window.localStorage.getItem(OVERVIEW_OPEN_STORAGE_KEY) === "1"
  } catch {
    return false
  }
}

function writeStoredOverviewOpen(open: boolean) {
  try {
    window.localStorage.setItem(OVERVIEW_OPEN_STORAGE_KEY, open ? "1" : "0")
  } catch {
    // 隐私模式或禁用存储时静默忽略
  }
}

function isBackingOff(backoffUntil?: string | null, nowMs = Date.now()): boolean {
  if (!backoffUntil) return false
  const ts = Date.parse(backoffUntil)
  return Number.isFinite(ts) && ts > nowMs
}

function healthScoreToneClass(score?: number | null): string {
  if (score == null || !Number.isFinite(score)) return "text-muted-foreground"
  if (score >= 90) return "text-emerald-700 dark:text-emerald-300"
  if (score >= 70) return "text-amber-700 dark:text-amber-300"
  return "text-destructive"
}

function isInstanceAnomalous(
  instance: SiteOpsInstanceView,
  summaryItem: SiteOpsInstanceSummaryItem | undefined,
  nowMs: number,
): boolean {
  if (
    instance.last_status === "degraded" ||
    instance.last_status === "offline" ||
    instance.last_status === "auth_error"
  ) {
    return true
  }
  if ((summaryItem?.active_alert_count ?? 0) > 0) return true
  if (isBackingOff(summaryItem?.backoff_until ?? instance.backoff_until, nowMs)) return true
  return false
}

export function InstanceSwitcher({
  instances,
  summary,
  selected,
  readOnly,
  busy,
  refreshing,
  onSelect,
  onAdd,
  onEdit,
  onDelete,
  onDiagnose,
  onRefresh,
}: {
  instances: SiteOpsInstanceView[]
  summary: SiteOpsSummaryResponse
  selected: SiteOpsInstanceView
  readOnly: boolean
  busy: boolean
  refreshing: boolean
  onSelect: (id: number) => void
  onAdd: () => void
  onEdit: () => void
  onDelete: () => void
  onDiagnose: () => void
  onRefresh: () => void
}) {
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [searchText, setSearchText] = useState("")
  const [overviewOpen, setOverviewOpen] = useState<boolean>(readStoredOverviewOpen)
  const [overviewFilter, setOverviewFilter] = useState<"all" | "anomaly">("all")
  const [nowMs, setNowMs] = useState(() => Date.now())

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 30_000)
    return () => window.clearInterval(timer)
  }, [])

  const summaryMap = useMemo(() => {
    const map = new Map<number, SiteOpsInstanceSummaryItem>()
    for (const item of summary.instances ?? []) {
      map.set(item.id, item)
    }
    return map
  }, [summary.instances])

  const selectedSummary = summaryMap.get(selected.id)
  const selectedHost = displayHost(selected.base_url)
  const selectedHealth = selectedSummary?.health_score ?? selected.last_health_score
  const selectedAlerts = selectedSummary?.active_alert_count ?? 0
  const selectedBackoffUntil = selectedSummary?.backoff_until ?? selected.backoff_until
  const selectedBackingOff = isBackingOff(selectedBackoffUntil, nowMs)

  const totalCount = summary.total_count ?? instances.length
  const onlineCount =
    summary.online_count ??
    instances.filter((item) => item.enabled && item.last_status === "online").length
  const anomalyCount =
    summary.degraded_count != null || summary.offline_count != null
      ? (summary.degraded_count ?? 0) + (summary.offline_count ?? 0)
      : instances.filter(
          (item) =>
            item.enabled &&
            (item.last_status === "degraded" ||
              item.last_status === "offline" ||
              item.last_status === "auth_error"),
        ).length
  const disabledCount =
    summary.disabled_count ?? instances.filter((item) => !item.enabled).length
  const pendingCount =
    summary.pending_count ??
    instances.filter((item) => item.enabled && item.last_status === "pending").length

  const filteredDropdownInstances = useMemo(() => {
    const query = searchText.trim().toLowerCase()
    if (!query) return instances
    return instances.filter((item) => {
      const host = displayHost(item.base_url).toLowerCase()
      return (
        item.name.toLowerCase().includes(query) ||
        host.includes(query) ||
        item.slug.toLowerCase().includes(query) ||
        String(item.id).includes(query)
      )
    })
  }, [instances, searchText])

  const anomalyInstances = useMemo(
    () => instances.filter((item) => isInstanceAnomalous(item, summaryMap.get(item.id), nowMs)),
    [instances, summaryMap, nowMs],
  )

  const overviewCards = overviewFilter === "anomaly" ? anomalyInstances : instances

  function toggleOverview() {
    setOverviewOpen((prev) => {
      const next = !prev
      writeStoredOverviewOpen(next)
      return next
    })
  }

  function handleSelectSite(nextId: number) {
    setPopoverOpen(false)
    setSearchText("")
    onSelect(nextId)
  }

  return (
    <section
      aria-label="站点上下文与切换栏"
      className="overflow-hidden rounded-xl border bg-card shadow-xs"
    >
      {/* 紧凑 1 行站点上下文栏（约 54px） */}
      <div className="flex min-h-[54px] flex-wrap items-center justify-between gap-2 px-3 py-2 sm:px-3.5">
        {/* 左侧：可搜索站点下拉切换器 */}
        <div className="flex min-w-0 flex-1 items-center gap-2 sm:flex-initial">
          <Popover
            open={popoverOpen}
            onOpenChange={(open) => {
              setPopoverOpen(open)
              if (!open) setSearchText("")
            }}
          >
            <PopoverTrigger asChild>
              <button
                type="button"
                aria-label="切换站点"
                className="group flex min-w-0 max-w-full items-center gap-2 rounded-lg border border-border/80 bg-background px-2.5 py-1.5 text-left transition-colors hover:border-primary/40 hover:bg-muted/35 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span
                  aria-hidden="true"
                  className={`size-2 shrink-0 rounded-full ${instanceStatusDotClass(selected.last_status)}`}
                />
                <span
                  id="site-ops-selected-name"
                  className="max-w-36 truncate text-sm font-semibold tracking-tight text-foreground sm:max-w-48"
                >
                  {selected.name}
                </span>
                <span
                  className="hidden max-w-40 truncate font-mono text-xs text-muted-foreground md:inline-flex md:items-center md:gap-1"
                  title={selected.base_url}
                >
                  <Globe className="size-3 shrink-0 opacity-65" />
                  {selectedHost}
                </span>
                {selectedHealth != null && Number.isFinite(selectedHealth) && (
                  <span
                    className={`hidden rounded-md bg-muted/60 px-1.5 py-0.5 text-xs font-semibold tabular-nums lg:inline-block ${healthScoreToneClass(selectedHealth)}`}
                    title="站点健康分"
                  >
                    {decimal(selectedHealth, 0)}分
                  </span>
                )}
                {selectedAlerts > 0 && (
                  <Badge
                    variant="destructive"
                    className="h-5 gap-1 px-1.5 text-xs font-medium tabular-nums"
                  >
                    <Bell className="size-3" />
                    {selectedAlerts}
                  </Badge>
                )}
                {!selected.enabled && (
                  <Badge
                    variant="outline"
                    className="h-5 gap-1 border-amber-500/40 bg-amber-500/10 px-1.5 text-xs text-amber-700 dark:text-amber-300"
                  >
                    <PauseCircle className="size-3" />
                    已停用
                  </Badge>
                )}
                {selectedBackingOff && (
                  <Badge
                    variant="outline"
                    className="hidden h-5 gap-1 border-amber-500/40 bg-amber-500/10 px-1.5 text-xs text-amber-700 sm:inline-flex dark:text-amber-300"
                  >
                    <AlertTriangle className="size-3" />
                    退避中
                  </Badge>
                )}
                <ChevronDown className="ml-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-180" />
              </button>
            </PopoverTrigger>
            <PopoverContent align="start" className="w-80 p-0 sm:w-96">
              <div className="border-b p-2">
                <div className="relative">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={searchText}
                    onChange={(e) => setSearchText(e.target.value)}
                    placeholder="搜索站点名、Host 或标识…"
                    aria-label="搜索站点"
                    className="h-8 pl-8 text-xs"
                    autoFocus
                  />
                </div>
              </div>
              <div className="max-h-72 overflow-y-auto p-1.5">
                {filteredDropdownInstances.length === 0 ? (
                  <p className="py-6 text-center text-xs text-muted-foreground">
                    没有匹配的站点
                  </p>
                ) : (
                  <div className="space-y-0.5">
                    {filteredDropdownInstances.map((instance) => {
                      const item = summaryMap.get(instance.id)
                      const active = instance.id === selected.id
                      const score = item?.health_score ?? instance.last_health_score
                      const alerts = item?.active_alert_count ?? 0
                      const backingOff = isBackingOff(
                        item?.backoff_until ?? instance.backoff_until,
                        nowMs,
                      )
                      return (
                        <button
                          key={instance.id}
                          type="button"
                          onClick={() => handleSelectSite(instance.id)}
                          className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left transition-colors ${
                            active
                              ? "bg-primary/10 text-foreground"
                              : "hover:bg-muted/60 text-foreground"
                          }`}
                        >
                          <div className="flex min-w-0 items-center gap-2">
                            <span
                              aria-hidden="true"
                              className={`size-2 shrink-0 rounded-full ${instanceStatusDotClass(instance.last_status)}`}
                            />
                            <div className="min-w-0">
                              <div className="flex items-center gap-1.5">
                                <span className="truncate text-[13px] font-medium">
                                  {instance.name}
                                </span>
                                {!instance.enabled && (
                                  <span className="rounded bg-muted px-1 py-0.5 text-[11px] text-muted-foreground">
                                    停用
                                  </span>
                                )}
                                {backingOff && (
                                  <span className="rounded bg-amber-500/15 px-1 py-0.5 text-[11px] text-amber-700 dark:text-amber-300">
                                    退避
                                  </span>
                                )}
                              </div>
                              <div className="truncate font-mono text-xs text-muted-foreground">
                                {displayHost(instance.base_url)}
                              </div>
                            </div>
                          </div>
                          <div className="flex shrink-0 items-center gap-1.5">
                            {score != null && Number.isFinite(score) && (
                              <span
                                className={`text-xs font-semibold tabular-nums ${healthScoreToneClass(score)}`}
                              >
                                {decimal(score, 0)}分
                              </span>
                            )}
                            {alerts > 0 && (
                              <Badge
                                variant="destructive"
                                className="h-5 px-1.5 text-xs tabular-nums"
                              >
                                {alerts}
                              </Badge>
                            )}
                            <Check
                              className={`size-3.5 shrink-0 text-primary ${active ? "opacity-100" : "opacity-0"}`}
                            />
                          </div>
                        </button>
                      )
                    })}
                  </div>
                )}
              </div>
            </PopoverContent>
          </Popover>

          {/* 中间：多站点显式可折叠总览开关 */}
          {instances.length > 1 && (
            <Button
              type="button"
              size="sm"
              variant={overviewOpen ? "secondary" : "outline"}
              aria-expanded={overviewOpen}
              onClick={toggleOverview}
              className={`h-8 gap-1.5 rounded-lg px-2.5 text-xs font-medium tabular-nums ${
                anomalyCount > 0 && !overviewOpen
                  ? "border-amber-500/40 bg-amber-500/5 hover:bg-amber-500/10"
                  : ""
              }`}
            >
              <span>全部站点 ({totalCount})</span>
              <span className="text-muted-foreground">·</span>
              <span className="text-emerald-700 dark:text-emerald-300">{onlineCount} 在线</span>
              <span className="text-muted-foreground">/</span>
              <span
                className={
                  anomalyCount > 0
                    ? "font-semibold text-destructive"
                    : "text-muted-foreground"
                }
              >
                {anomalyCount} 异常
              </span>
              <ChevronDown
                className={`size-3.5 text-muted-foreground transition-transform ${
                  overviewOpen ? "rotate-180" : ""
                }`}
              />
            </Button>
          )}
        </div>

        {/* 右侧：采集快照 + ··· 更多菜单 + 全局添加站点 */}
        <div className="flex shrink-0 items-center gap-1.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-8 gap-1.5 text-xs font-medium"
                disabled={readOnly || busy}
                onClick={onRefresh}
              >
                <RefreshCw className={`size-3.5 ${refreshing ? "animate-spin" : ""}`} />
                采集快照
              </Button>
            </TooltipTrigger>
            <TooltipContent side="bottom" className="space-y-0.5 text-xs tabular-nums">
              <p>版本：{selected.last_version || "无数据"}</p>
              <p>最近观测：{formatBeijingTime(selected.last_observed_at)}</p>
              <p>最近验证：{formatBeijingTime(selected.last_verified_at)}</p>
            </TooltipContent>
          </Tooltip>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="outline"
                size="icon-sm"
                className="size-8"
                aria-label="更多站点操作"
              >
                <MoreHorizontal className="size-4" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-40">
              <DropdownMenuItem disabled={readOnly || busy} onSelect={onEdit}>
                <PencilLine className="size-4" />
                编辑站点
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={onDiagnose}>
                <Activity className="size-4" />
                能力诊断
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                disabled={readOnly || busy}
                onSelect={onDelete}
                className="text-destructive focus:bg-destructive/10 focus:text-destructive"
              >
                <Trash2 className="size-4" />
                删除站点
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>

          <Button
            type="button"
            size="sm"
            className="h-8 gap-1.5 text-xs font-medium"
            disabled={readOnly}
            onClick={onAdd}
          >
            <Plus className="size-3.5" />
            添加站点
          </Button>
        </div>
      </div>

      {/* 显式可折叠多站点总览面板 */}
      {instances.length > 1 && overviewOpen && (
        <div className="space-y-3 border-t bg-muted/15 px-3.5 py-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <div className="inline-flex gap-0.5 rounded-lg border bg-muted/50 p-0.5">
                <button
                  type="button"
                  onClick={() => setOverviewFilter("all")}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                    overviewFilter === "all"
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  全部 ({instances.length})
                </button>
                <button
                  type="button"
                  onClick={() => setOverviewFilter("anomaly")}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                    overviewFilter === "anomaly"
                      ? "bg-background text-foreground shadow-xs"
                      : anomalyInstances.length > 0
                        ? "text-amber-700 hover:text-foreground dark:text-amber-300"
                        : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  仅异常 ({anomalyInstances.length})
                </button>
              </div>
              {(disabledCount > 0 || pendingCount > 0) && (
                <span className="text-xs text-muted-foreground tabular-nums">
                  {disabledCount > 0 ? `停用 ${disabledCount}` : ""}
                  {disabledCount > 0 && pendingCount > 0 ? " · " : ""}
                  {pendingCount > 0 ? `待观测 ${pendingCount}` : ""}
                </span>
              )}
            </div>
            <span className="text-xs text-muted-foreground">点击任意站点卡片直接切换</span>
          </div>

          {overviewCards.length === 0 ? (
            <div className="rounded-lg border border-dashed bg-background/60 px-4 py-5 text-center text-xs text-muted-foreground">
              当前所有站点状态正常，暂无异常站点。
            </div>
          ) : (
            <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
              {overviewCards.map((instance) => {
                const item = summaryMap.get(instance.id)
                const active = instance.id === selected.id
                const score = item?.health_score ?? instance.last_health_score
                const qps = item?.qps_current
                const alerts = item?.active_alert_count ?? 0
                const backoffUntil = item?.backoff_until ?? instance.backoff_until
                const backingOff = isBackingOff(backoffUntil, nowMs)
                const observedAt = item?.last_observed_at ?? instance.last_observed_at

                return (
                  <button
                    key={instance.id}
                    type="button"
                    onClick={() => onSelect(instance.id)}
                    aria-current={active ? "true" : undefined}
                    className={`flex flex-col gap-2.5 rounded-xl border bg-card p-3 text-left transition-all hover:border-primary/45 hover:shadow-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
                      active
                        ? "border-primary/50 bg-primary/[0.03] ring-1 ring-primary/20"
                        : "border-border/80"
                    }`}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex items-center gap-1.5">
                          <span
                            aria-hidden="true"
                            className={`size-2 shrink-0 rounded-full ${instanceStatusDotClass(instance.last_status)}`}
                          />
                          <strong className="truncate text-[13px] font-semibold text-foreground">
                            {instance.name}
                          </strong>
                        </div>
                        <p className="truncate font-mono text-xs text-muted-foreground">
                          {displayHost(instance.base_url)}
                        </p>
                      </div>
                      <InstanceStatusBadge status={instance.last_status} />
                    </div>

                    <div className="grid grid-cols-3 gap-1.5 text-xs tabular-nums">
                      <div className="rounded-md bg-muted/40 px-2 py-1.5">
                        <div className="text-[11px] text-muted-foreground">健康分</div>
                        <div className={`mt-0.5 text-[13px] font-semibold ${healthScoreToneClass(score)}`}>
                          {score != null && Number.isFinite(score) ? decimal(score, 0) : "—"}
                        </div>
                      </div>
                      <div className="rounded-md bg-muted/40 px-2 py-1.5">
                        <div className="text-[11px] text-muted-foreground">QPS</div>
                        <div className="mt-0.5 text-[13px] font-semibold text-foreground">
                          {qps != null && Number.isFinite(qps) ? decimal(qps) : "—"}
                        </div>
                      </div>
                      <div
                        className={`rounded-md px-2 py-1.5 ${
                          alerts > 0 ? "bg-destructive/10" : "bg-muted/40"
                        }`}
                      >
                        <div className="text-[11px] text-muted-foreground">活跃告警</div>
                        <div
                          className={`mt-0.5 text-[13px] font-semibold ${
                            alerts > 0 ? "text-destructive" : "text-foreground"
                          }`}
                        >
                          {alerts}
                        </div>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-1.5 text-xs text-muted-foreground">
                      <span
                        className="inline-flex items-center gap-1 tabular-nums"
                        title={formatBeijingTime(observedAt)}
                      >
                        <Clock3 className="size-3 opacity-70" />
                        {observedAt ? formatBeijingRelative(observedAt, nowMs) : "未观测"}
                      </span>
                      {backingOff ? (
                        <Badge
                          variant="outline"
                          className="h-5 border-amber-500/40 bg-amber-500/10 px-1.5 text-[11px] text-amber-700 tabular-nums dark:text-amber-300"
                        >
                          退避至 {formatBeijingTime(backoffUntil, { withSeconds: false }).slice(11)}
                        </Badge>
                      ) : !instance.enabled ? (
                        <Badge variant="outline" className="h-5 px-1.5 text-[11px] text-muted-foreground">
                          轮询关闭
                        </Badge>
                      ) : null}
                    </div>
                  </button>
                )
              })}
            </div>
          )}
        </div>
      )}
    </section>
  )
}
