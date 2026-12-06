import { useCallback, useEffect, useRef, useState } from "react"
import {
  AlertTriangle,
  ArrowLeft,
  Check,
  ChevronDown,
  ChevronUp,
  Clock3,
  Copy,
  ExternalLink,
  FileText,
  Fingerprint,
  Globe,
  KeyRound,
  Loader2,
  Mail,
  Network,
  ShieldAlert,
  Sparkles,
  Users,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { ApiError } from "@/lib/api"
import { copyText } from "@/lib/clipboard"
import { formatTokens, money } from "@/lib/format"
import {
  formatUsageAuditAPIKey,
  hasMeaningfulUsageAuditGap,
  usageAuditClientLabels,
  usageAuditUserDisplay,
} from "@/lib/site-ops-analytics"
import {
  fetchSiteOpsUsageAuditAnomalyUserDetail,
  isSiteOpsAuthRequiredError,
} from "@/lib/site-ops-api"
import type {
  SiteOpsUsageAuditAnomalyConfigInput,
  SiteOpsUsageAuditAnomalyDetailResult,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditWindow,
} from "@/lib/site-ops-types"
import {
  anomalyErrorMessage,
  buildAnomalyEvidenceReport,
  formatAnomalyBillingTypes,
  usageAuditAnomalyPresetLabels,
  usageAuditAnomalyRuleMap,
  usageAuditAnomalySeverityMeta,
} from "@/lib/site-ops-usage-audit-anomalies"
import { analyticsTime } from "./analytics-lights-bar"

type Props = {
  open: boolean
  onOpenChange: (open: boolean) => void
  instanceId: number
  generation: number
  credGen: number
  windowRange: SiteOpsUsageAuditWindow
  initialUserId: string | null
  snapshot?: string
  configOverride?: SiteOpsUsageAuditAnomalyConfigInput
  onJumpToLogs: (seed: { userId?: string; apiKeyId?: string; ip?: string }) => void
  onComposeMail?: (userIds: number[], sourceLabel: string) => void
  onAuthRequired: () => void
  onSnapshotExpired?: () => void
}

function errorCodeOf(error: unknown): string | undefined {
  const { body } = (error ?? {}) as Partial<ApiError>
  return (body as { code?: string } | undefined)?.code
}

function isAuthErr(error: unknown): boolean {
  const { status } = (error ?? {}) as Partial<ApiError>
  return status === 401 || isSiteOpsAuthRequiredError(error)
}

function isSnapExpired(error: unknown): boolean {
  const { status } = (error ?? {}) as Partial<ApiError>
  return status === 409 && errorCodeOf(error) === "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED"
}

function clientFamilyLabel(family: string): string {
  return usageAuditClientLabels[family as SiteOpsUsageAuditClientFamily] ?? family
}

export function UsageAuditAnomalyDetailDialog({
  open,
  onOpenChange,
  instanceId,
  generation,
  credGen,
  windowRange,
  initialUserId,
  snapshot,
  configOverride,
  onJumpToLogs,
  onComposeMail,
  onAuthRequired,
  onSnapshotExpired,
}: Props) {
  const [history, setHistory] = useState<string[]>([])
  const [detail, setDetail] = useState<SiteOpsUsageAuditAnomalyDetailResult | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState("")
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const [samplesExpanded, setSamplesExpanded] = useState(false)
  const [expandedSampleUAIds, setExpandedSampleUAIds] = useState<Set<string>>(() => new Set())

  const copyTimerRef = useRef<number | null>(null)
  const authRef = useRef(onAuthRequired)
  const snapExpiredRef = useRef(onSnapshotExpired)
  useEffect(() => {
    authRef.current = onAuthRequired
    snapExpiredRef.current = onSnapshotExpired
  }, [onAuthRequired, onSnapshotExpired])

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current)
    }
  }, [])

  // Reset history stack whenever modal opens for a new initial user
  useEffect(() => {
    if (open && initialUserId) {
      setHistory([initialUserId])
      setSamplesExpanded(false)
      setExpandedSampleUAIds(new Set())
    } else if (!open) {
      setHistory([])
      setDetail(null)
      setError("")
      setExpandedSampleUAIds(new Set())
    }
  }, [open, initialUserId])

  const activeUserId = history.length > 0 ? history[history.length - 1] : null

  // Fetch dossier whenever activeUserId changes while open
  useEffect(() => {
    if (!open || !activeUserId) return
    const controller = new AbortController()
    setLoading(true)
    setError("")

    const basePayload = {
      generation,
      cred_gen: credGen,
      window: windowRange,
      user_id: activeUserId,
      snapshot,
      config_override: configOverride,
    }

    async function loadDetail() {
      try {
        return await fetchSiteOpsUsageAuditAnomalyUserDetail(instanceId, basePayload, controller.signal)
      } catch (err) {
        if (controller.signal.aborted) throw err
        if (basePayload.snapshot && isSnapExpired(err)) {
          snapExpiredRef.current?.()
          return await fetchSiteOpsUsageAuditAnomalyUserDetail(
            instanceId,
            { ...basePayload, snapshot: undefined },
            controller.signal,
          )
        }
        throw err
      }
    }

    void loadDetail()
      .then((res) => {
        if (controller.signal.aborted) return
        setDetail(res)
        setError("")
      })
      .catch((err) => {
        if (controller.signal.aborted) return
        if (isAuthErr(err)) authRef.current()
        setDetail(null)
        setError(anomalyErrorMessage(err))
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })

    return () => {
      controller.abort()
    }
  }, [open, activeUserId, instanceId, generation, credGen, windowRange, snapshot, configOverride])

  const handleCopy = useCallback(async (key: string, text: string) => {
    try {
      await copyText(text)
      setCopiedKey(key)
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current)
      copyTimerRef.current = window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur))
      }, 1500)
    } catch {
      // ignore clipboard errors
    }
  }, [])

  function pivotToSibling(userId: string) {
    if (!userId || userId === activeUserId) return
    setHistory((prev) => [...prev, userId])
    setSamplesExpanded(false)
    setExpandedSampleUAIds(new Set())
  }

  function stepBack() {
    setHistory((prev) => (prev.length > 1 ? prev.slice(0, -1) : prev))
    setSamplesExpanded(false)
    setExpandedSampleUAIds(new Set())
  }

  function toggleSampleUA(id: string) {
    setExpandedSampleUAIds((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const userDisplay = detail
    ? usageAuditUserDisplay(detail.user_id, detail)
    : activeUserId
      ? { primary: `U#${activeUserId}`, secondary: "" }
      : { primary: "异常用户详情", secondary: "" }

  const numericUserId = detail ? Number(detail.user_id) : NaN
  const canComposeMail = Boolean(
    onComposeMail && detail && Number.isSafeInteger(numericUserId) && numericUserId > 0,
  )

  const maxHourReqs = detail
    ? Math.max(...detail.hourly_activity.map((h) => h.requests), 1)
    : 1

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[90dvh] w-[96vw] max-w-5xl flex-col gap-0 overflow-hidden p-0 sm:max-w-5xl">
        {/* 固定头部 */}
        <DialogHeader className="shrink-0 space-y-2.5 border-b bg-muted/20 px-5 py-4 pr-12 text-left">
          <div className="flex flex-wrap items-center gap-2">
            {history.length > 1 && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={stepBack}
                className="h-6 gap-1 px-2 text-xs text-muted-foreground"
              >
                <ArrowLeft className="size-3.5" />
                返回上一位
              </Button>
            )}
            <DialogTitle className="flex flex-wrap items-center gap-2 text-base">
              <ShieldAlert className="size-4 shrink-0 text-primary" />
              <span className="font-mono break-all">{userDisplay.primary}</span>
              {userDisplay.secondary && (
                <Badge variant="secondary" className="font-mono text-[11px]">
                  {userDisplay.secondary}
                </Badge>
              )}
              {detail && detail.reasons.length > 0 && (
                <Badge
                  variant="outline"
                  className={`text-[11px] font-semibold tabular-nums ${
                    usageAuditAnomalySeverityMeta[detail.severity].badgeCls
                  }`}
                >
                  {usageAuditAnomalySeverityMeta[detail.severity].label} · {detail.risk_score} / 100 分
                </Badge>
              )}
              {detail && detail.reasons.length === 0 && (
                <Badge variant="outline" className="text-[11px] text-muted-foreground">
                  当前阈值未触发异常
                </Badge>
              )}
              {detail && detail.billing_types.length > 0 && (
                <Badge
                  variant="outline"
                  className={
                    detail.billing_types.includes(1)
                      ? "border-violet-500/40 bg-violet-500/10 text-[11px] text-violet-700 dark:text-violet-300"
                      : "text-[11px] text-muted-foreground"
                  }
                >
                  {formatAnomalyBillingTypes(detail.billing_types)}
                </Badge>
              )}
            </DialogTitle>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2">
            <DialogDescription className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums">
              <span className="inline-flex items-center gap-1">
                <Clock3 className="size-3.5" />
                {analyticsTime(windowRange.from)} ~ {analyticsTime(windowRange.to)}
              </span>
              {detail && (
                <span>
                  规则档位：
                  {usageAuditAnomalyPresetLabels[detail.effective_config.preset] ??
                    detail.effective_config.preset}
                </span>
              )}
              {detail && hasMeaningfulUsageAuditGap(detail.coverage, detail.window) && (
                <span className="text-amber-700 dark:text-amber-300">
                  （仍有历史时段同步中，当前基于已缓存日志分析）
                </span>
              )}
            </DialogDescription>

            {detail && (
              <div className="flex flex-wrap items-center gap-1.5">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 gap-1.5 bg-background px-2.5 text-xs"
                  onClick={() => void handleCopy("report", buildAnomalyEvidenceReport(detail))}
                >
                  {copiedKey === "report" ? (
                    <Check className="size-3.5 text-emerald-600" />
                  ) : (
                    <Copy className="size-3.5" />
                  )}
                  {copiedKey === "report" ? "已复制摘要" : "复制取证摘要"}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 gap-1.5 bg-background px-2.5 text-xs"
                  onClick={() => {
                    onJumpToLogs({ userId: detail.user_id })
                    onOpenChange(false)
                  }}
                >
                  <ExternalLink className="size-3.5" />
                  查全部调用明细
                </Button>
                {canComposeMail && (
                  <Button
                    type="button"
                    size="sm"
                    variant="secondary"
                    className="h-7 gap-1.5 px-2.5 text-xs"
                    onClick={() => {
                      onComposeMail?.([numericUserId], "异常排查")
                      onOpenChange(false)
                    }}
                  >
                    <Mail className="size-3.5" />
                    发提醒邮件
                  </Button>
                )}
              </div>
            )}
          </div>
        </DialogHeader>

        {/* 可滚动正文 */}
        <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-sm">
          {loading && (
            <div className="flex items-center justify-center gap-2 py-16 text-xs text-muted-foreground">
              <Loader2 className="size-4 animate-spin text-primary" />
              正在加载该用户的完整取证详情…
            </div>
          )}

          {!loading && error && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-4 py-3 text-xs text-destructive"
            >
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {!loading && detail && (
            <>
              {/* 5 格核心指标 */}
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-5">
                <div className="rounded-xl border bg-card px-3 py-2.5">
                  <p className="text-[11px] text-muted-foreground">调用 / 实耗</p>
                  <p className="mt-1 text-base font-bold tabular-nums">
                    {detail.requests.toLocaleString()} <span className="text-[11px] font-normal text-muted-foreground">次</span>
                  </p>
                  <p className="font-mono text-[11px] text-muted-foreground tabular-nums">
                    {money(detail.actual_cost, { precise: true })} · {formatTokens(detail.total_tokens)}
                  </p>
                </div>
                <div className="rounded-xl border bg-card px-3 py-2.5">
                  <p className="text-[11px] text-muted-foreground">独立 IP / 网段</p>
                  <p className="mt-1 text-base font-bold tabular-nums">
                    {detail.unique_ips} <span className="text-[11px] font-normal text-muted-foreground">IP</span>
                  </p>
                  <p className="text-[11px] text-muted-foreground tabular-nums">
                    {detail.unique_subnets} 个独立 /24·/48 网段
                  </p>
                </div>
                <div className="rounded-xl border bg-card px-3 py-2.5">
                  <p className="text-[11px] text-muted-foreground">客户端 / Key</p>
                  <p className="mt-1 text-base font-bold tabular-nums">
                    {detail.unique_client_families} <span className="text-[11px] font-normal text-muted-foreground">类客户端</span>
                  </p>
                  <p className="text-[11px] text-muted-foreground tabular-nums">
                    {detail.unique_uas} 种原始 UA · {detail.unique_keys} 把 Key
                  </p>
                </div>
                <div className="rounded-xl border bg-card px-3 py-2.5">
                  <p className="text-[11px] text-muted-foreground">24h 活跃覆盖</p>
                  <p className="mt-1 text-base font-bold tabular-nums">
                    {detail.max_active_hours_24h} <span className="text-[11px] font-normal text-muted-foreground">/ 24 小时</span>
                  </p>
                  <p className="text-[11px] text-muted-foreground tabular-nums">
                    最长连续活跃 {detail.max_consecutive_hours} 小时
                  </p>
                </div>
                <div className="rounded-xl border bg-card px-3 py-2.5">
                  <p className="text-[11px] text-muted-foreground">10 分钟峰值</p>
                  <p className="mt-1 text-base font-bold tabular-nums">
                    {detail.peak_10m_requests.toLocaleString()}{" "}
                    <span className="text-[11px] font-normal text-muted-foreground">次</span>
                  </p>
                  <p className="truncate font-mono text-[10px] text-muted-foreground tabular-nums">
                    {detail.peak_10m_window
                      ? `${money(detail.peak_10m_window.actual_cost, { precise: true })}`
                      : "无峰值记录"}
                  </p>
                </div>
              </div>

              {/* 1. 命中异常原因 */}
              <section className="space-y-2 rounded-xl border bg-card p-3.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Sparkles className="size-4 text-amber-600 dark:text-amber-400" />
                    <h3 className="text-xs font-semibold">命中异常原因</h3>
                    <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                      {detail.reasons.length} 项
                    </Badge>
                  </div>
                  <span className="text-[11px] text-muted-foreground tabular-nums">
                    活跃时段 {analyticsTime(detail.first_seen_at)} ~ {analyticsTime(detail.last_seen_at)}
                  </span>
                </div>

                {detail.reasons.length === 0 ? (
                  <p className="rounded-lg border border-dashed py-4 text-center text-xs text-muted-foreground">
                    该用户在当前生效阈值下未命中异常规则，以下展示其在所选时间窗内的完整行为画像与关联信息。
                  </p>
                ) : (
                  <div className="grid gap-2 md:grid-cols-2">
                    {detail.reasons.map((reason) => {
                      const meta = usageAuditAnomalyRuleMap[reason.kind]
                      const sev = usageAuditAnomalySeverityMeta[reason.severity]
                      return (
                        <div
                          key={reason.kind}
                          className="rounded-lg border bg-muted/20 p-3 text-xs"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-1.5">
                            <div className="flex items-center gap-1.5">
                              <Badge variant="outline" className={`h-5 px-1.5 text-[10px] ${sev.badgeCls}`}>
                                {sev.label}
                              </Badge>
                              <span className="font-semibold text-foreground">
                                {meta?.label ?? reason.title}
                              </span>
                            </div>
                            <Badge variant="secondary" className="h-5 px-1.5 font-mono text-[10px] tabular-nums">
                              +{reason.score} 分
                            </Badge>
                          </div>
                          <p className="mt-1.5 leading-relaxed text-muted-foreground">{reason.summary}</p>
                        </div>
                      )
                    })}
                  </div>
                )}
              </section>

              {/* 2. 24 小时活跃分布（北京时间） */}
              <section className="space-y-2.5 rounded-xl border bg-card p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Clock3 className="size-4 text-muted-foreground" />
                    <h3 className="text-xs font-semibold">24 小时活跃分布（北京时间）</h3>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground tabular-nums">
                    <span>24h 最大活跃 {detail.max_active_hours_24h} 小时</span>
                    <span>·</span>
                    <span>最长连续 {detail.max_consecutive_hours} 小时</span>
                    {detail.peak_10m_window && (
                      <>
                        <span>·</span>
                        <span>
                          峰值 10 分钟：{analyticsTime(detail.peak_10m_window.start_at)} ~{" "}
                          {analyticsTime(detail.peak_10m_window.end_at)}（{detail.peak_10m_window.requests} 次）
                        </span>
                      </>
                    )}
                  </div>
                </div>

                <div className="rounded-lg border bg-muted/15 px-3 pt-4 pb-2">
                  <div className="grid h-24 grid-cols-24 items-end gap-1">
                    {detail.hourly_activity.map((slot) => {
                      const pct = slot.requests > 0 ? Math.max(10, Math.round((slot.requests / maxHourReqs) * 100)) : 4
                      const barCls =
                        slot.requests === 0
                          ? "bg-muted-foreground/15"
                          : slot.requests >= maxHourReqs * 0.75
                            ? "bg-amber-500"
                            : "bg-primary/75"
                      return (
                        <Tooltip key={slot.hour}>
                          <TooltipTrigger asChild>
                            <div className="flex h-full flex-col items-center justify-end">
                              <div
                                className={`w-full rounded-t-xs transition-all hover:opacity-85 ${barCls}`}
                                style={{ height: `${pct}%` }}
                              />
                            </div>
                          </TooltipTrigger>
                          <TooltipContent className="font-mono text-[11px]">
                            <div className="space-y-0.5">
                              <div className="font-semibold">
                                {String(slot.hour).padStart(2, "0")}:00 – {String(slot.hour).padStart(2, "0")}:59
                              </div>
                              <div>调用：{slot.requests.toLocaleString()} 次</div>
                              <div>消耗：{money(slot.actual_cost, { precise: true })}</div>
                              <div>活跃天数：{slot.active_days} 天</div>
                            </div>
                          </TooltipContent>
                        </Tooltip>
                      )
                    })}
                  </div>
                  <div className="mt-1.5 flex justify-between font-mono text-[10px] text-muted-foreground tabular-nums">
                    <span>00:00</span>
                    <span>06:00</span>
                    <span>12:00</span>
                    <span>18:00</span>
                    <span>23:59</span>
                  </div>
                </div>
              </section>

              {/* 3. 短时跨网段并发时段（Collision Windows） */}
              {detail.collision_windows.length > 0 && (
                <section className="space-y-2.5 rounded-xl border border-destructive/25 bg-destructive/[0.02] p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Network className="size-4 text-destructive" />
                      <h3 className="text-xs font-semibold">短时跨网段并发时段（实锤证据）</h3>
                      <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                        展示最严重的 {detail.collision_windows.length} 个时段
                      </Badge>
                    </div>
                    <span className="text-[11px] text-muted-foreground">
                      同一 Key 在 10 分钟桶内同时跨多个 /24（IPv6 /48）网段请求
                    </span>
                  </div>

                  <div className="space-y-2">
                    {detail.collision_windows.map((cw, idx) => {
                      const keyDisp = formatUsageAuditAPIKey(cw.api_key_id, cw.api_key_name)
                      return (
                        <div
                          key={`${cw.api_key_id}:${cw.start_at}:${idx}`}
                          className="rounded-lg border bg-background p-3 text-xs"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-2">
                            <div className="flex min-w-0 flex-wrap items-center gap-2">
                              <span className="font-mono font-semibold tabular-nums">
                                {analyticsTime(cw.start_at)} ~ {analyticsTime(cw.end_at)}
                              </span>
                              {cw.api_key_id !== "0" ? (
                                <button
                                  type="button"
                                  title={`筛选该 Key 明细：${keyDisp.full}`}
                                  onClick={() => {
                                    onJumpToLogs({ userId: detail.user_id, apiKeyId: cw.api_key_id })
                                    onOpenChange(false)
                                  }}
                                  className="inline-flex max-w-xs min-w-0 items-center gap-1 rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] hover:border-primary/50 hover:text-primary"
                                >
                                  <KeyRound className="size-3 shrink-0" />
                                  <span className="truncate">{keyDisp.primary}</span>
                                  {keyDisp.idTag && (
                                    <span className="shrink-0 text-[10px] text-muted-foreground">
                                      ({keyDisp.idTag})
                                    </span>
                                  )}
                                </button>
                              ) : (
                                <Badge variant="outline" className="font-mono text-[10px]">
                                  无 Key
                                </Badge>
                              )}
                            </div>
                            <div className="flex shrink-0 flex-wrap items-center gap-1.5 tabular-nums">
                              <Badge variant="outline" className="border-destructive/40 bg-destructive/10 text-[10px] text-destructive">
                                {cw.subnet_count} 网段 / {cw.ip_count} IP
                              </Badge>
                              <span className="font-mono text-[11px] text-muted-foreground">
                                {cw.requests} 次
                              </span>
                            </div>
                          </div>

                          <div className="mt-2 grid gap-1.5 sm:grid-cols-2">
                            {cw.ips.map((entry) => {
                              const ipKey = `cw-ip:${idx}:${entry.ip}`
                              return (
                                <div
                                  key={entry.ip}
                                  className="min-w-0 overflow-hidden rounded-md border bg-muted/20 px-2.5 py-2"
                                >
                                  <div className="flex items-start justify-between gap-2">
                                    <span className="min-w-0 flex-1 break-all font-mono text-[11px] font-medium leading-snug text-foreground">
                                      {entry.ip_raw || entry.ip}
                                    </span>
                                    <div className="flex shrink-0 items-center gap-1">
                                      <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                                        {entry.requests} 次
                                      </span>
                                      <button
                                        type="button"
                                        title="复制原始 IP"
                                        onClick={() => void handleCopy(ipKey, entry.ip_raw || entry.ip)}
                                        className="rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
                                      >
                                        {copiedKey === ipKey ? (
                                          <Check className="size-3 text-emerald-600" />
                                        ) : (
                                          <Copy className="size-3" />
                                        )}
                                      </button>
                                    </div>
                                  </div>
                                  <div className="mt-1 flex flex-wrap items-center gap-1">
                                    <Badge
                                      variant="secondary"
                                      className="h-auto max-w-full break-all px-1 py-0 font-mono text-[10px] leading-4"
                                    >
                                      {entry.subnet}
                                    </Badge>
                                    {entry.client_families.map((fam) => (
                                      <Badge key={fam} variant="outline" className="h-4 px-1 text-[10px]">
                                        {clientFamilyLabel(fam)}
                                      </Badge>
                                    ))}
                                  </div>
                                  {entry.ua_samples.length > 0 && (
                                    <div className="mt-1.5 space-y-1">
                                      {entry.ua_samples.map((ua, uIdx) => {
                                        const uaCopyKey = `cw-ua:${idx}:${entry.ip}:${uIdx}`
                                        return (
                                          <div
                                            key={`${uIdx}:${ua}`}
                                            className="flex min-w-0 items-start gap-1"
                                          >
                                            <Tooltip>
                                              <TooltipTrigger asChild>
                                                <p className="min-w-0 flex-1 line-clamp-2 break-all font-mono text-[10px] leading-snug text-muted-foreground">
                                                  {ua}
                                                </p>
                                              </TooltipTrigger>
                                              <TooltipContent className="max-w-md break-all font-mono text-[11px]">
                                                {ua}
                                              </TooltipContent>
                                            </Tooltip>
                                            <button
                                              type="button"
                                              title="复制原始 UA"
                                              onClick={() => void handleCopy(uaCopyKey, ua)}
                                              className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
                                            >
                                              {copiedKey === uaCopyKey ? (
                                                <Check className="size-3 text-emerald-600" />
                                              ) : (
                                                <Copy className="size-3" />
                                              )}
                                            </button>
                                          </div>
                                        )
                                      })}
                                    </div>
                                  )}
                                </div>
                              )
                            })}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                </section>
              )}

              {/* 4. 同 IP 多账号关联（Shared IPs） */}
              {detail.shared_ips.length > 0 && (
                <section className="space-y-2.5 rounded-xl border bg-card p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Users className="size-4 text-amber-600 dark:text-amber-400" />
                      <h3 className="text-xs font-semibold">同 IP 多账号关联</h3>
                      <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                        {detail.shared_ips.length} 个共享 IP
                      </Badge>
                    </div>
                    <span className="text-[11px] text-muted-foreground">
                      点击关联账号邮箱可直接在当前窗口内切换查看其取证详情
                    </span>
                  </div>

                  <div className="space-y-2">
                    {detail.shared_ips.map((sip) => {
                      const copyId = `sip:${sip.ip}`
                      return (
                        <div key={sip.ip} className="min-w-0 overflow-hidden rounded-lg border bg-muted/15 p-3 text-xs">
                          <div className="flex flex-wrap items-start justify-between gap-2">
                            <div className="min-w-0 flex-1 space-y-0.5">
                              <div className="flex min-w-0 items-start gap-1.5">
                                <span className="min-w-0 break-all font-mono font-semibold leading-snug text-foreground">
                                  {sip.ip_raw || sip.ip}
                                </span>
                                <button
                                  type="button"
                                  title="复制 IP"
                                  onClick={() => void handleCopy(copyId, sip.ip_raw || sip.ip)}
                                  className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
                                >
                                  {copiedKey === copyId ? (
                                    <Check className="size-3 text-emerald-600" />
                                  ) : (
                                    <Copy className="size-3" />
                                  )}
                                </button>
                              </div>
                              <p className="text-[11px] text-muted-foreground tabular-nums">
                                本人 {sip.user_requests} 次 / 该 IP 总计 {sip.total_requests} 次 · 关联{" "}
                                {sip.other_users.length} 位其他客户
                              </p>
                            </div>
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-6 shrink-0 gap-1 bg-background px-2 text-[11px]"
                              onClick={() => {
                                onJumpToLogs({ ip: sip.ip })
                                onOpenChange(false)
                              }}
                            >
                              <Globe className="size-3" />
                              全站反查此 IP
                            </Button>
                          </div>

                          <div className="mt-2 grid gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
                            {sip.other_users.map((peer) => {
                              const disp = usageAuditUserDisplay(peer.user_id, peer)
                              return (
                                <button
                                  key={peer.user_id}
                                  type="button"
                                  onClick={() => pivotToSibling(peer.user_id)}
                                  className="flex min-w-0 flex-col overflow-hidden rounded-md border bg-background px-2.5 py-2 text-left transition-colors hover:border-primary/50 hover:bg-primary/[0.04]"
                                >
                                  <div className="flex min-w-0 items-center justify-between gap-2">
                                    <span
                                      className="min-w-0 flex-1 truncate font-mono font-medium text-foreground"
                                      title={disp.primary}
                                    >
                                      {disp.primary}
                                    </span>
                                    <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                                      {peer.requests} 次
                                    </span>
                                  </div>
                                  <div className="mt-0.5 flex min-w-0 items-center justify-between gap-2 font-mono text-[10px] text-muted-foreground">
                                    <span className="shrink-0">{disp.secondary || `U#${peer.user_id}`}</span>
                                    <span className="truncate">{analyticsTime(peer.last_seen_at)}</span>
                                  </div>
                                </button>
                              )
                            })}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                </section>
              )}

              {/* 5. 按 API Key 归属拆分 */}
              {detail.key_breakdowns.length > 0 && (
                <section className="space-y-2.5 rounded-xl border bg-card p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <KeyRound className="size-4 text-muted-foreground" />
                      <h3 className="text-xs font-semibold">按 API Key 拆分归属</h3>
                      <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                        {detail.key_breakdowns.length} 把 Key
                      </Badge>
                    </div>
                    <span className="text-[11px] text-muted-foreground">
                      快速定位具体是哪一把 Key 出现共享或泄露
                    </span>
                  </div>

                  <div className="space-y-2">
                    {detail.key_breakdowns.map((kb) => {
                      const keyDisp = formatUsageAuditAPIKey(kb.api_key_id, kb.api_key_name)
                      return (
                        <div key={kb.api_key_id} className="min-w-0 overflow-hidden rounded-lg border bg-muted/15 p-3 text-xs">
                          <div className="flex flex-wrap items-start justify-between gap-2">
                            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                              <span className="break-all font-mono font-semibold text-foreground">
                                {kb.api_key_id === "0" ? "未绑定 Key (#0)" : keyDisp.primary}
                              </span>
                              {kb.api_key_id !== "0" && keyDisp.idTag && (
                                <Badge
                                  variant="outline"
                                  className="h-4.5 shrink-0 px-1.5 font-mono text-[10px] text-muted-foreground"
                                >
                                  {keyDisp.idTag}
                                </Badge>
                              )}
                              <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                                {kb.requests.toLocaleString()} 次 · {money(kb.actual_cost, { precise: true })} ·{" "}
                                {kb.unique_ips} IP（{kb.unique_subnets} 网段）· {kb.unique_uas} UA
                              </span>
                            </div>
                            {kb.api_key_id !== "0" && (
                              <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                className="h-6 shrink-0 gap-1 px-2 text-[11px]"
                                onClick={() => {
                                  onJumpToLogs({ userId: detail.user_id, apiKeyId: kb.api_key_id })
                                  onOpenChange(false)
                                }}
                              >
                                <ExternalLink className="size-3" />
                                查此 Key 明细
                              </Button>
                            )}
                          </div>

                          {(kb.triggered_rules.length > 0 || kb.client_families.length > 0) && (
                            <div className="mt-2 flex flex-wrap items-center gap-1.5">
                              {kb.triggered_rules.map((rule) => (
                                <Badge
                                  key={rule}
                                  variant="outline"
                                  className="h-5 border-destructive/35 bg-destructive/10 px-1.5 text-[10px] text-destructive"
                                >
                                  {usageAuditAnomalyRuleMap[rule]?.shortLabel ?? rule}
                                </Badge>
                              ))}
                              {kb.client_families.map((fam) => (
                                <Badge key={fam} variant="secondary" className="h-5 px-1.5 text-[10px]">
                                  {clientFamilyLabel(fam)}
                                </Badge>
                              ))}
                            </div>
                          )}

                          {(kb.top_ips.length > 0 || kb.top_uas.length > 0) && (
                            <div className="mt-2 grid gap-2 border-t pt-2 lg:grid-cols-2">
                              <div className="min-w-0 space-y-1">
                                <p className="text-[10px] font-medium text-muted-foreground">主要 IP</p>
                                {kb.top_ips.slice(0, 4).map((b) => (
                                  <div
                                    key={b.ip}
                                    className="flex min-w-0 items-start justify-between gap-2 font-mono text-[11px]"
                                  >
                                    <span className="min-w-0 flex-1 break-all leading-snug">
                                      {b.ip_raw || b.ip}
                                    </span>
                                    <span className="shrink-0 text-muted-foreground tabular-nums">
                                      {b.requests} 次
                                    </span>
                                  </div>
                                ))}
                              </div>
                              <div className="min-w-0 space-y-1">
                                <p className="text-[10px] font-medium text-muted-foreground">主要 User-Agent 原值</p>
                                {kb.top_uas.slice(0, 3).map((b, uaIdx) => {
                                  const kbUaCopy = `kb-ua:${kb.api_key_id}:${uaIdx}`
                                  return (
                                    <div
                                      key={b.ua_raw}
                                      className="flex min-w-0 items-start justify-between gap-2 font-mono text-[10px]"
                                    >
                                      <Tooltip>
                                        <TooltipTrigger asChild>
                                          <span className="min-w-0 flex-1 line-clamp-2 break-all leading-snug text-muted-foreground">
                                            {b.ua_raw}
                                          </span>
                                        </TooltipTrigger>
                                        <TooltipContent className="max-w-md break-all font-mono text-[11px]">
                                          {b.ua_raw}
                                        </TooltipContent>
                                      </Tooltip>
                                      <div className="flex shrink-0 items-center gap-1">
                                        <span className="text-foreground tabular-nums">
                                          {b.requests} 次
                                        </span>
                                        <button
                                          type="button"
                                          title="复制原始 UA"
                                          onClick={() => void handleCopy(kbUaCopy, b.ua_raw)}
                                          className="rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
                                        >
                                          {copiedKey === kbUaCopy ? (
                                            <Check className="size-3 text-emerald-600" />
                                          ) : (
                                            <Copy className="size-3" />
                                          )}
                                        </button>
                                      </div>
                                    </div>
                                  )
                                })}
                              </div>
                            </div>
                          )}
                        </div>
                      )
                    })}
                  </div>
                </section>
              )}

              {/* 6. Top IP 与 Top UA 原值 */}
              {(detail.top_ips.length > 0 || detail.top_uas.length > 0) && (
                <div className="grid gap-3 lg:grid-cols-2">
                  <section className="min-w-0 space-y-2 overflow-hidden rounded-xl border bg-card p-3.5">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5">
                        <Network className="size-3.5 text-muted-foreground" />
                        <h3 className="text-xs font-semibold">用户 Top IP（原值）</h3>
                      </div>
                      <span className="text-[11px] text-muted-foreground tabular-nums">
                        前 {detail.top_ips.length} 项
                      </span>
                    </div>
                    <div className="max-h-52 space-y-1 overflow-y-auto pr-1">
                      {detail.top_ips.map((b) => {
                        const ck = `top-ip:${b.ip}`
                        return (
                          <div
                            key={b.ip}
                            className="flex min-w-0 items-start justify-between gap-2 rounded-md bg-muted/25 px-2.5 py-1.5 text-xs"
                          >
                            <span className="min-w-0 flex-1 break-all font-mono text-[11px] leading-snug">
                              {b.ip_raw || b.ip}
                            </span>
                            <div className="flex shrink-0 items-center gap-1.5 tabular-nums">
                              <span className="font-mono text-[11px] text-muted-foreground">
                                {b.requests} 次 · {money(b.actual_cost, { precise: true })}
                              </span>
                              <button
                                type="button"
                                title="复制 IP"
                                onClick={() => void handleCopy(ck, b.ip_raw || b.ip)}
                                className="rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
                              >
                                {copiedKey === ck ? (
                                  <Check className="size-3 text-emerald-600" />
                                ) : (
                                  <Copy className="size-3" />
                                )}
                              </button>
                            </div>
                          </div>
                        )
                      })}
                    </div>
                  </section>

                  <section className="min-w-0 space-y-2 overflow-hidden rounded-xl border bg-card p-3.5">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5">
                        <Fingerprint className="size-3.5 text-muted-foreground" />
                        <h3 className="text-xs font-semibold">用户 Top User-Agent（原值）</h3>
                      </div>
                      <span className="text-[11px] text-muted-foreground tabular-nums">
                        前 {detail.top_uas.length} 项
                      </span>
                    </div>
                    <div className="max-h-52 space-y-1 overflow-y-auto pr-1">
                      {detail.top_uas.map((b) => {
                        const ck = `top-ua:${b.ua_raw}`
                        return (
                          <div
                            key={b.ua_raw}
                            className="flex min-w-0 items-start justify-between gap-2 rounded-md bg-muted/25 px-2.5 py-1.5 text-xs"
                          >
                            <div className="min-w-0 flex-1">
                              <Tooltip>
                                <TooltipTrigger asChild>
                                  <p className="line-clamp-2 break-all font-mono text-[11px] leading-snug">
                                    {b.ua_raw}
                                  </p>
                                </TooltipTrigger>
                                <TooltipContent className="max-w-md break-all font-mono text-[11px]">
                                  {b.ua_raw}
                                </TooltipContent>
                              </Tooltip>
                              <p className="mt-0.5 text-[10px] text-muted-foreground">
                                {clientFamilyLabel(b.client_family)}
                                {b.client_version ? ` ${b.client_version}` : ""}
                              </p>
                            </div>
                            <div className="flex shrink-0 items-center gap-1 tabular-nums">
                              <span className="font-mono text-[11px] text-muted-foreground">
                                {b.requests} 次
                              </span>
                              <button
                                type="button"
                                title="复制 UA"
                                onClick={() => void handleCopy(ck, b.ua_raw)}
                                className="rounded p-0.5 text-muted-foreground hover:bg-background hover:text-foreground"
                              >
                                {copiedKey === ck ? (
                                  <Check className="size-3 text-emerald-600" />
                                ) : (
                                  <Copy className="size-3" />
                                )}
                              </button>
                            </div>
                          </div>
                        )
                      })}
                    </div>
                  </section>
                </div>
              )}

              {/* 7. 原始调用证据样本 */}
              {detail.evidence_samples.length > 0 && (
                <section className="overflow-hidden rounded-xl border bg-card">
                  <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/20 px-3.5 py-2.5">
                    <div className="flex items-center gap-2">
                      <FileText className="size-4 text-muted-foreground" />
                      <h3 className="text-xs font-semibold">代表性原始调用证据样本</h3>
                      <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                        {detail.evidence_samples.length} 条
                      </Badge>
                    </div>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 gap-1 px-2 text-xs text-muted-foreground"
                      onClick={() => setSamplesExpanded((v) => !v)}
                    >
                      {samplesExpanded ? (
                        <>
                          <ChevronUp className="size-3.5" />
                          收起样本表
                        </>
                      ) : (
                        <>
                          <ChevronDown className="size-3.5" />
                          展开全部 {detail.evidence_samples.length} 条样本
                        </>
                      )}
                    </Button>
                  </div>

                  <div className="overflow-x-auto">
                    <Table className="min-w-[64rem] table-fixed">
                      <TableHeader>
                        <TableRow>
                          <TableHead className="w-36">时间</TableHead>
                          <TableHead className="w-36">Key</TableHead>
                          <TableHead className="w-36">模型</TableHead>
                          <TableHead className="w-48">原始 IP</TableHead>
                          <TableHead className="w-72">原始 User-Agent</TableHead>
                          <TableHead className="w-28 text-right">费用</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {(samplesExpanded
                          ? detail.evidence_samples
                          : detail.evidence_samples.slice(0, 6)
                        ).map((row) => {
                          const ipKey = `ev-ip:${row.id}`
                          const uaKey = `ev-ua:${row.id}`
                          const keyDisp = formatUsageAuditAPIKey(row.api_key_id, row.api_key_name)
                          const uaExpanded = expandedSampleUAIds.has(row.id)
                          const isLongUA = Boolean(row.ua_raw && row.ua_raw.length > 68)
                          return (
                            <TableRow key={row.id} className="text-xs">
                              <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[11px] text-muted-foreground tabular-nums">
                                {analyticsTime(row.created_at)}
                              </TableCell>
                              <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[11px]">
                                {row.api_key_id && row.api_key_id !== "0" ? (
                                  <div className="min-w-0 space-y-0.5">
                                    <p className="truncate font-medium text-foreground" title={keyDisp.full}>
                                      {keyDisp.primary}
                                    </p>
                                    {keyDisp.idTag && (
                                      <p className="text-[10px] text-muted-foreground">{keyDisp.idTag}</p>
                                    )}
                                  </div>
                                ) : (
                                  <span className="text-muted-foreground">—</span>
                                )}
                              </TableCell>
                              <TableCell className="align-top whitespace-normal overflow-hidden break-all font-mono text-[11px]">
                                {row.model || "—"}
                              </TableCell>
                              <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[11px]">
                                {row.ip_raw ? (
                                  <div className="flex min-w-0 items-start gap-1">
                                    <span className="min-w-0 flex-1 break-all leading-snug">
                                      {row.ip_raw}
                                    </span>
                                    <button
                                      type="button"
                                      title="复制 IP"
                                      onClick={() => void handleCopy(ipKey, row.ip_raw)}
                                      className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                                    >
                                      {copiedKey === ipKey ? (
                                        <Check className="size-3 text-emerald-600" />
                                      ) : (
                                        <Copy className="size-3" />
                                      )}
                                    </button>
                                  </div>
                                ) : (
                                  <span className="text-muted-foreground">—</span>
                                )}
                                {row.ip_ambiguous && (
                                  <Badge
                                    variant="outline"
                                    className="mt-0.5 h-4 border-amber-500/40 bg-amber-500/10 px-1 text-[9px] text-amber-700 dark:text-amber-300"
                                  >
                                    多跳
                                  </Badge>
                                )}
                              </TableCell>
                              <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[10px] leading-snug text-muted-foreground">
                                <div className="flex min-w-0 flex-col gap-1">
                                  <div className="flex items-center justify-between gap-1.5">
                                    <span className="inline-block max-w-full truncate rounded border px-1 py-0 text-[9px] text-foreground">
                                      {clientFamilyLabel(row.client_family)}
                                    </span>
                                    {row.ua_raw && (
                                      <button
                                        type="button"
                                        title="复制原始 UA"
                                        onClick={() => void handleCopy(uaKey, row.ua_raw)}
                                        className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                                      >
                                        {copiedKey === uaKey ? (
                                          <Check className="size-3 text-emerald-600" />
                                        ) : (
                                          <Copy className="size-3" />
                                        )}
                                      </button>
                                    )}
                                  </div>
                                  {row.ua_raw ? (
                                    <div className="min-w-0">
                                      <Tooltip>
                                        <TooltipTrigger asChild>
                                          <p
                                            className={`break-all leading-snug ${
                                              uaExpanded ? "" : "line-clamp-2"
                                            }`}
                                          >
                                            {row.ua_raw}
                                          </p>
                                        </TooltipTrigger>
                                        <TooltipContent className="max-w-md break-all font-mono text-[11px]">
                                          {row.ua_raw}
                                        </TooltipContent>
                                      </Tooltip>
                                      {isLongUA && (
                                        <button
                                          type="button"
                                          onClick={() => toggleSampleUA(row.id)}
                                          className="mt-0.5 font-sans text-[10px] text-primary hover:underline"
                                        >
                                          {uaExpanded ? "收起完整 UA" : "展开完整 UA"}
                                        </button>
                                      )}
                                    </div>
                                  ) : (
                                    <span>未上报 UA</span>
                                  )}
                                </div>
                              </TableCell>
                              <TableCell className="align-top whitespace-normal overflow-hidden text-right font-mono text-[11px] tabular-nums">
                                <div>{money(row.actual_cost, { precise: true })}</div>
                                <div className="text-[10px] text-muted-foreground">
                                  {formatTokens(row.total_tokens)}
                                </div>
                              </TableCell>
                            </TableRow>
                          )
                        })}
                      </TableBody>
                    </Table>
                  </div>
                </section>
              )}
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
