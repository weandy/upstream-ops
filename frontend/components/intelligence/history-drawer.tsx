import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import { toast } from "sonner"
import {
  Activity,
  BrainCircuit,
  Calendar,
  ChevronDown,
  ChevronRight,
  Fingerprint,
  Image as ImageIcon,
  Loader2,
  Play,
  SlidersHorizontal,
} from "lucide-react"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { apiFetch } from "@/lib/api"
import { dateTime, formatDurationMS, fullDateTime } from "@/lib/format"
import type {
  DetectorRunResult,
  ProbeIntelligenceRun,
  ProbeTarget,
  TargetOverview,
} from "@/lib/api-types"
import {
  FAMILY_META,
  formatSuccessRateClass,
  PelicanSandboxFrame,
  statusBadgeProps,
  TrendStrip,
  trendWindowLabel,
} from "@/components/intelligence/shared"
import { PerformanceTrendChart } from "@/components/intelligence/performance-trend-chart"
import { cn } from "@/lib/utils"

interface HistoryDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  target: ProbeTarget | null
  initialTab?: string
  onChanged: () => void
}

interface ParsedFingerprintDetail {
  claimed_model?: string
  claimed_rank?: number
  claimed_in_bank?: boolean
  family_prediction?: string
  probability?: number
  top_candidates?: Array<{
    id: string
    display_name?: string
    probability: number
  }>
}

interface ParsedCandyDetail {
  answer?: string
  reasoning?: string
  passed?: boolean
}

interface ParsedCustomDetail {
  match_mode?: string
  expected?: string
  reason?: string
  answer?: string
}

function safeJSON<T>(raw?: string): T | null {
  if (!raw || !raw.trim()) return null
  try {
    return JSON.parse(raw) as T
  } catch {
    return null
  }
}

export function HistoryDrawer({
  open,
  onOpenChange,
  target,
  initialTab = "liveness",
  onChanged,
}: HistoryDrawerProps) {
  const [tab, setTab] = useState(initialTab)
  const [overview, setOverview] = useState<TargetOverview | null>(null)
  const [runs, setRuns] = useState<ProbeIntelligenceRun[]>([])
  const [runsFor, setRunsFor] = useState("")
  const [runningKey, setRunningKey] = useState<string | null>(null)
  const [trendRefreshKey, setTrendRefreshKey] = useState(0)
  const requestSeq = useRef(0)

  useEffect(() => {
    if (open) setTab(initialTab || "liveness")
  }, [open, initialTab])

  const loadData = useCallback(async () => {
    if (!target) return
    const seq = ++requestSeq.current
    const targetId = target.id
    const detector = tab
    try {
      const ov = await apiFetch<TargetOverview>(
        `/intelligence/targets/${targetId}/overview`,
      )
      if (seq !== requestSeq.current) return
      setOverview(ov)
      if (detector === "liveness") {
        setRuns([])
        setRunsFor("")
        return
      }
      const list = await apiFetch<ProbeIntelligenceRun[]>(
        `/intelligence/targets/${targetId}/runs?detector=${encodeURIComponent(detector)}&limit=48`,
      )
      if (seq !== requestSeq.current) return
      setRuns(Array.isArray(list) ? list : [])
      setRunsFor(`${targetId}:${detector}`)
    } catch (err) {
      if (seq !== requestSeq.current) return
      toast.error(err instanceof Error ? err.message : "加载历史失败")
    }
  }, [target, tab])

  useEffect(() => {
    if (!open || !target) {
      requestSeq.current += 1
      setOverview(null)
      setRuns([])
      setRunsFor("")
      return
    }
    setRuns([])
    setRunsFor("")
    setOverview((current) =>
      current?.target.id === target.id ? current : null,
    )
    void loadData()
  }, [open, target, tab, loadData])

  async function handleRunDetector(detectorKey: string) {
    if (!target) return
    setRunningKey(detectorKey)
    try {
      const res = await apiFetch<DetectorRunResult>(
        `/intelligence/targets/${target.id}/run`,
        {
          method: "POST",
          body: JSON.stringify({ detector_key: detectorKey }),
        },
      )
      if (res.status === "normal") {
        toast.success(`${detectorKey} 检测通过：${res.summary}`)
      } else if (res.status === "suspected") {
        toast.warning(`${detectorKey} 疑似异常：${res.summary}`)
      } else {
        toast.error(`${detectorKey} 探测失败：${res.error_message || res.summary}`)
      }
      await loadData()
      setTrendRefreshKey((k) => k + 1)
      onChanged()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "执行检测失败")
    } finally {
      setRunningKey(null)
    }
  }

  const family = target ? FAMILY_META[target.family] ?? FAMILY_META.other : FAMILY_META.other
  const overviewReady = Boolean(target && overview?.target.id === target.id)
  const perf = overviewReady ? overview?.performance : undefined
  const recentSamples = overviewReady ? (overview?.recent_samples ?? []) : []
  const runsKey = target ? `${target.id}:${tab}` : ""
  const runsReady = runsFor === runsKey
  const visibleRuns = runsReady ? runs : []

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className="flex w-full flex-col gap-0 p-0 sm:max-w-3xl"
      >
        <SheetHeader className="border-b border-border px-5 py-4">
          <div className="flex flex-wrap items-center gap-2 pr-6">
            <Badge variant="outline" className={cn("text-[11px]", family.badgeClass)}>
              {family.label}
            </Badge>
            <SheetTitle>{target?.name ?? "监测历史"}</SheetTitle>
            {target?.slug ? (
              <span className="font-mono text-xs text-muted-foreground">
                /{target.slug}
              </span>
            ) : null}
          </div>
          <SheetDescription>
            查看近 24 小时性能聚合、60 分钟趋势与各插拔检测项历史记录，支持即时手动单测。
          </SheetDescription>

          {perf ? (
            <div className="mt-2 space-y-2">
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                <MetricTile
                  label="24h TPS"
                  value={perf.tps > 0 ? perf.tps.toFixed(1) : "—"}
                />
                <MetricTile
                  label="平均首字 TTFT"
                  value={
                    perf.avg_first_token_ms > 0
                      ? formatDurationMS(perf.avg_first_token_ms)
                      : "—"
                  }
                />
                <MetricTile
                  label="平均总延迟"
                  value={
                    perf.avg_latency_ms > 0
                      ? formatDurationMS(perf.avg_latency_ms)
                      : "—"
                  }
                />
                <MetricTile
                  label={`24h 成功率 (${perf.success_count}/${perf.sample_count})`}
                  value={
                    perf.sample_count > 0
                      ? `${perf.success_rate.toFixed(1)}%`
                      : "—"
                  }
                  valueClass={formatSuccessRateClass(
                    perf.success_rate,
                    perf.sample_count,
                  )}
                />
              </div>
              <div className="rounded-lg border border-border/70 bg-muted/15 px-3 py-2">
                <p className="mb-1 text-[10px] text-muted-foreground">
                  {trendWindowLabel(overview?.trend_window_minutes)}
                </p>
                <TrendStrip
                  buckets={overview?.trend ?? []}
                  showAxis
                  windowMinutes={overview?.trend_window_minutes || 60}
                />
              </div>
            </div>
          ) : null}
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col px-5 py-3">
          <Tabs
            value={tab}
            onValueChange={setTab}
            className="flex min-h-0 flex-1 flex-col"
          >
            <div className="flex flex-wrap items-center justify-between gap-2 pb-3">
              <TabsList className="h-auto flex-wrap justify-start">
                <TabsTrigger value="liveness" className="gap-1.5 text-xs">
                  <Activity className="size-3.5" />
                  主动测活
                </TabsTrigger>
                <TabsTrigger value="candy" className="gap-1.5 text-xs">
                  <BrainCircuit className="size-3.5" />
                  Candy
                </TabsTrigger>
                <TabsTrigger value="lmfpd" className="gap-1.5 text-xs">
                  <Fingerprint className="size-3.5" />
                  数字指纹
                </TabsTrigger>
                <TabsTrigger value="pelican" className="gap-1.5 text-xs">
                  <ImageIcon className="size-3.5" />
                  画鹈鹕
                </TabsTrigger>
                <TabsTrigger value="custom_prompt" className="gap-1.5 text-xs">
                  <SlidersHorizontal className="size-3.5" />
                  自定义题
                </TabsTrigger>
              </TabsList>

              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={runningKey !== null || !target}
                onClick={() => handleRunDetector(tab)}
                className="h-8 gap-1.5 text-xs"
              >
                {runningKey === tab ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <Play className="size-3.5" />
                )}
                {runningKey === tab ? "探测中..." : "立即测本项"}
              </Button>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto pr-1">
              <TabsContent value="liveness" className="mt-0 space-y-3">
                {target ? (
                  <PerformanceTrendChart
                    targetID={target.id}
                    refreshKey={trendRefreshKey}
                  />
                ) : null}
                {!overviewReady ? (
                  <PendingHint />
                ) : recentSamples.length === 0 ? (
                  <EmptyHint text="暂无主动测活记录。请先在插件配置中为 liveness 设置模型并开启，或点右上角立即测本项。" />
                ) : (
                  <div className="overflow-x-auto rounded-lg border border-border">
                    <table className="w-full text-left text-xs">
                      <thead className="border-b border-border bg-muted/40 text-muted-foreground">
                        <tr>
                          <th className="px-3 py-2 font-medium">状态</th>
                          <th className="px-3 py-2 font-medium">模型</th>
                          <th className="px-3 py-2 font-medium">首字</th>
                          <th className="px-3 py-2 font-medium">总耗时</th>
                          <th className="px-3 py-2 font-medium">TPS</th>
                          <th className="px-3 py-2 font-medium">时间</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-border">
                        {recentSamples.map((s) => (
                          <tr key={s.id} className="hover:bg-muted/20">
                            <td className="px-3 py-2">
                              <Badge
                                variant="outline"
                                className={cn(
                                  "text-[10px]",
                                  s.success
                                    ? "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                                    : "border-rose-500/30 bg-rose-500/15 text-rose-700 dark:text-rose-300",
                                )}
                              >
                                {s.success
                                  ? `OK ${s.http_status || 200}`
                                  : `${s.error_class} ${s.http_status || ""}`.trim()}
                              </Badge>
                              {!s.success && s.error_message ? (
                                <p className="mt-1 max-w-xs truncate text-[11px] text-rose-600 dark:text-rose-400">
                                  {s.error_message}
                                </p>
                              ) : null}
                            </td>
                            <td className="px-3 py-2 font-mono">{s.model_name}</td>
                            <td className="px-3 py-2 font-mono">
                              {s.first_token_ms > 0
                                ? formatDurationMS(s.first_token_ms)
                                : "—"}
                            </td>
                            <td className="px-3 py-2 font-mono">
                              {formatDurationMS(s.latency_ms)}
                            </td>
                            <td className="px-3 py-2 font-mono">
                              {s.tps > 0 ? s.tps.toFixed(1) : "—"}
                            </td>
                            <td className="px-3 py-2 font-mono text-muted-foreground">
                              {dateTime(s.observed_at)}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </TabsContent>

              <TabsContent value="candy" className="mt-0 space-y-2.5">
                <RunStatusStrip runs={visibleRuns} />
                {!runsReady ? (
                  <PendingHint />
                ) : visibleRuns.length === 0 ? (
                  <EmptyHint text="暂无 Candy 智力题检测记录。" />
                ) : (
                  visibleRuns.map((r) => {
                    const st = statusBadgeProps(r.status)
                    const detail = safeJSON<ParsedCandyDetail>(r.detail_json)
                    return (
                      <div
                        key={r.id}
                        className="rounded-lg border border-border bg-card p-3 text-xs"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge variant="outline" className={st.className}>
                              {st.label}
                            </Badge>
                            <span className="font-medium text-foreground">
                              {r.summary}
                            </span>
                            {r.reused_from_run_id ? (
                              <Badge variant="secondary" className="text-[10px]">
                                同源复用
                              </Badge>
                            ) : null}
                          </div>
                          <span className="font-mono text-muted-foreground">
                            {formatDurationMS(r.latency_ms)} ·{" "}
                            {fullDateTime(r.observed_at)}
                          </span>
                        </div>
                        <p className="mt-1 font-mono text-[11px] text-muted-foreground">
                          模型：{r.model_name} · 首字：
                          {formatDurationMS(r.first_token_ms)} · 输出：
                          {r.output_tokens} tokens
                        </p>
                        {r.error_message ? (
                          <pre className="mt-2 whitespace-pre-wrap rounded-md border border-rose-500/20 bg-rose-500/5 p-2 font-mono text-[11px] text-rose-700 dark:text-rose-300">
                            {r.error_message}
                          </pre>
                        ) : detail?.answer ? (
                          <pre className="mt-2 whitespace-pre-wrap rounded-md border border-border bg-muted/30 p-2 font-mono text-[11px]">
                            {detail.answer}
                          </pre>
                        ) : null}
                      </div>
                    )
                  })
                )}
              </TabsContent>

              <TabsContent value="lmfpd" className="mt-0 space-y-2.5">
                <div className="rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
                  数字指纹基于 3 轮 1-355 随机整数分布统计特征与参考库比对，排名与概率仅供参考，不作为绝对身份证明。
                </div>
                <RunStatusStrip runs={visibleRuns} />
                {!runsReady ? (
                  <PendingHint />
                ) : visibleRuns.length === 0 ? (
                  <EmptyHint text="暂无 lmfpd 数字指纹检测记录。" />
                ) : (
                  visibleRuns.map((r) => {
                    const st = statusBadgeProps(r.status)
                    const detail = safeJSON<ParsedFingerprintDetail>(r.detail_json)
                    const topK = (detail?.top_candidates ?? []).slice(0, 6)
                    return (
                      <div
                        key={r.id}
                        className="rounded-lg border border-border bg-card p-3 text-xs"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge variant="outline" className={st.className}>
                              {st.label}
                            </Badge>
                            <span className="font-medium">{r.summary}</span>
                            {r.claimed_rank ? (
                              <Badge variant="secondary" className="font-mono text-[10px]">
                                声称排名 #{r.claimed_rank}
                              </Badge>
                            ) : null}
                          </div>
                          <span className="font-mono text-muted-foreground">
                            {formatDurationMS(r.latency_ms)} ·{" "}
                            {fullDateTime(r.observed_at)}
                          </span>
                        </div>
                        <p className="mt-1 font-mono text-[11px] text-muted-foreground">
                          模型：{r.model_name} · 输出：{r.output_tokens} tokens
                        </p>
                        {r.error_message ? (
                          <p className="mt-2 text-rose-600 dark:text-rose-400">
                            {r.error_message}
                          </p>
                        ) : null}
                        {topK.length > 0 ? (
                          <div className="mt-2.5 space-y-1.5">
                            {topK.map((cand, idx) => {
                              const pct = Math.min(
                                100,
                                Math.max(0, cand.probability * 100),
                              )
                              return (
                                <div
                                  key={`${cand.id}-${idx}`}
                                  className="grid grid-cols-[24px_minmax(130px,1.2fr)_1fr_48px] items-center gap-2 font-mono text-[11px]"
                                >
                                  <span className="text-muted-foreground">
                                    #{idx + 1}
                                  </span>
                                  <span className="truncate text-foreground">
                                    {cand.display_name || cand.id}
                                  </span>
                                  <div className="h-2 overflow-hidden rounded-full bg-muted">
                                    <div
                                      className={cn(
                                        "h-full rounded-full",
                                        idx === 0
                                          ? "bg-emerald-500"
                                          : "bg-foreground/40",
                                      )}
                                      style={{ width: `${pct.toFixed(1)}%` }}
                                    />
                                  </div>
                                  <span className="text-right text-muted-foreground">
                                    {pct.toFixed(1)}%
                                  </span>
                                </div>
                              )
                            })}
                          </div>
                        ) : null}
                      </div>
                    )
                  })
                )}
              </TabsContent>

              <TabsContent value="pelican" className="mt-0 space-y-2.5">
                <PelicanDayGroupedGallery
                  runs={visibleRuns}
                  runsReady={runsReady}
                />
              </TabsContent>

              <TabsContent value="custom_prompt" className="mt-0 space-y-2.5">
                <RunStatusStrip runs={visibleRuns} />
                {!runsReady ? (
                  <PendingHint />
                ) : visibleRuns.length === 0 ? (
                  <EmptyHint text="暂无自定义智力题记录。请在插件配置中编写题目与校验规则后开启。" />
                ) : (
                  visibleRuns.map((r) => {
                    const st = statusBadgeProps(r.status)
                    const detail = safeJSON<ParsedCustomDetail>(r.detail_json)
                    return (
                      <div
                        key={r.id}
                        className="rounded-lg border border-border bg-card p-3 text-xs"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge variant="outline" className={st.className}>
                              {st.label}
                            </Badge>
                            <span className="font-medium">{r.summary}</span>
                          </div>
                          <span className="font-mono text-muted-foreground">
                            {formatDurationMS(r.latency_ms)} ·{" "}
                            {fullDateTime(r.observed_at)}
                          </span>
                        </div>
                        {detail?.expected ? (
                          <p className="mt-1 text-[11px] text-muted-foreground">
                            规则：{detail.match_mode} · 期望：{detail.expected}
                          </p>
                        ) : null}
                        {r.error_message ? (
                          <pre className="mt-2 whitespace-pre-wrap rounded-md border border-rose-500/20 bg-rose-500/5 p-2 font-mono text-[11px] text-rose-700 dark:text-rose-300">
                            {r.error_message}
                          </pre>
                        ) : detail?.answer ? (
                          <pre className="mt-2 whitespace-pre-wrap rounded-md border border-border bg-muted/30 p-2 font-mono text-[11px]">
                            {detail.answer}
                          </pre>
                        ) : null}
                      </div>
                    )
                  })
                )}
              </TabsContent>
            </div>
          </Tabs>
        </div>
      </SheetContent>
    </Sheet>
  )
}

function MetricTile({
  label,
  value,
  valueClass,
}: {
  label: string
  value: string
  valueClass?: string
}) {
  return (
    <div className="rounded-lg border border-border bg-muted/30 px-3 py-2">
      <p className="truncate text-[11px] text-muted-foreground">{label}</p>
      <p className={cn("mt-0.5 font-mono text-sm font-semibold", valueClass)}>
        {value}
      </p>
    </div>
  )
}

function RunStatusStrip({ runs }: { runs: ProbeIntelligenceRun[] }) {
  if (runs.length === 0) return null
  return (
    <div className="flex flex-wrap gap-1 rounded-lg border border-border bg-muted/20 p-2">
      {runs.map((r) => (
        <span
          key={r.id}
          title={`${fullDateTime(r.observed_at)} · ${r.summary}`}
          className={cn(
            "h-5 w-3 rounded-[3px]",
            r.status === "normal"
              ? "bg-emerald-500/85"
              : r.status === "suspected"
                ? "bg-amber-500/90"
                : "bg-rose-500/90",
          )}
        />
      ))}
    </div>
  )
}

function PendingHint() {
  return (
    <div className="flex items-center justify-center py-12 text-sm text-muted-foreground">
      <Loader2 className="mr-2 size-4 animate-spin" />
      加载记录中...
    </div>
  )
}

function EmptyHint({ text }: { text: string }) {
  return (
    <div className="rounded-lg border border-dashed border-border px-4 py-10 text-center text-xs text-muted-foreground">
      {text}
    </div>
  )
}

const pelicanDateFmt = new Intl.DateTimeFormat("en", {
  timeZone: "Asia/Shanghai",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
})

const pelicanWeekdayFmt = new Intl.DateTimeFormat("zh-CN", {
  timeZone: "Asia/Shanghai",
  weekday: "short",
})

function shanghaiDayKey(date: Date): string {
  const parts = pelicanDateFmt.formatToParts(date)
  const get = (t: Intl.DateTimeFormatPartTypes) => parts.find((p) => p.type === t)?.value ?? ""
  return `${get("year")}-${get("month")}-${get("day")}`
}

interface PelicanDayGroup {
  date: string
  label: string
  shortLabel: string
  weekday: string
  items: ProbeIntelligenceRun[]
  normalCount: number
  failedCount: number
}

function PelicanDayGroupedGallery({
  runs,
  runsReady,
}: {
  runs: ProbeIntelligenceRun[]
  runsReady: boolean
}) {
  const [selectedDay, setSelectedDay] = useState<string>("all")
  const [onlyNormal, setOnlyNormal] = useState(false)
  const [collapsedDays, setCollapsedDays] = useState<Set<string>>(() => new Set())

  const { dayGroups, totalItems, reusedHidden } = useMemo(() => {
    let reused = 0
    const nonReused: ProbeIntelligenceRun[] = []
    for (const r of runs) {
      if (r.reused_from_run_id != null) {
        reused++
        continue
      }
      if (onlyNormal && r.status !== "normal") continue
      nonReused.push(r)
    }

    const now = new Date()
    const todayKey = shanghaiDayKey(now)
    const yesterdayKey = shanghaiDayKey(new Date(now.getTime() - 86_400_000))

    const groups: PelicanDayGroup[] = []
    const byDate = new Map<string, PelicanDayGroup>()

    for (const r of nonReused) {
      const ms = Date.parse(r.observed_at)
      const d = Number.isFinite(ms) ? new Date(ms) : now
      const dateKey = shanghaiDayKey(d)
      let g = byDate.get(dateKey)
      if (!g) {
        const label = dateKey === todayKey ? "今天" : dateKey === yesterdayKey ? "昨天" : dateKey
        const shortLabel =
          dateKey === todayKey ? "今天" : dateKey === yesterdayKey ? "昨天" : dateKey.slice(5)
        g = {
          date: dateKey,
          label,
          shortLabel,
          weekday: pelicanWeekdayFmt.format(d),
          items: [],
          normalCount: 0,
          failedCount: 0,
        }
        byDate.set(dateKey, g)
        groups.push(g)
      }
      g.items.push(r)
      if (r.status === "normal") g.normalCount++
      else g.failedCount++
    }

    return { dayGroups: groups, totalItems: nonReused.length, reusedHidden: reused }
  }, [runs, onlyNormal])

  const effectiveDay =
    selectedDay !== "all" && dayGroups.some((g) => g.date === selectedDay) ? selectedDay : "all"

  const visibleGroups =
    effectiveDay === "all" ? dayGroups : dayGroups.filter((g) => g.date === effectiveDay)

  function toggleCollapse(date: string) {
    setCollapsedDays((prev) => {
      const next = new Set(prev)
      if (next.has(date)) next.delete(date)
      else next.add(date)
      return next
    })
  }

  if (!runsReady) return <PendingHint />

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
        <div className="flex flex-wrap items-center gap-2">
          <span>
            共 <strong className="text-foreground">{totalItems}</strong> 幅 ·{" "}
            <strong className="text-foreground">{dayGroups.length}</strong> 天（UTC+8 按日分组）
          </span>
          {reusedHidden > 0 && (
            <span className="text-[11px] opacity-80">已隐藏 {reusedHidden} 条缓存复用副本</span>
          )}
        </div>
        <button
          type="button"
          onClick={() => setOnlyNormal((v) => !v)}
          className={cn(
            "rounded-md border px-2 py-0.5 text-[11px] transition-colors",
            onlyNormal
              ? "border-primary/50 bg-primary/10 font-medium text-primary"
              : "border-border bg-background text-muted-foreground hover:text-foreground",
          )}
        >
          {onlyNormal ? "仅看成功画面（已开）" : "仅看成功画面"}
        </button>
      </div>

      {dayGroups.length === 0 ? (
        <EmptyHint text={onlyNormal ? "当前没有成功的画鹈鹕 SVG 记录。" : "暂无画鹈鹕 SVG 记录。"} />
      ) : (
        <>
          {/* 日期快速切换条（对齐公开页 /embed/pelican 设计） */}
          {dayGroups.length > 1 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setSelectedDay("all")}
                className={cn(
                  "inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] tabular-nums transition-colors",
                  effectiveDay === "all"
                    ? "border-primary bg-primary text-primary-foreground font-medium"
                    : "border-border bg-background text-muted-foreground hover:text-foreground",
                )}
              >
                全部
                <span className="font-mono text-[10px] opacity-85">{totalItems}</span>
              </button>
              {dayGroups.map((g) => {
                const active = effectiveDay === g.date
                return (
                  <button
                    key={g.date}
                    type="button"
                    onClick={() => setSelectedDay(g.date)}
                    className={cn(
                      "inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] tabular-nums transition-colors",
                      active
                        ? "border-primary bg-primary text-primary-foreground font-medium"
                        : "border-border bg-background text-muted-foreground hover:text-foreground",
                    )}
                  >
                    <span>{g.shortLabel}</span>
                    <span className="font-mono text-[10px] opacity-85">{g.items.length}</span>
                  </button>
                )
              })}
            </div>
          )}

          {/* 按自然日分组的可折叠画廊 */}
          <div className="space-y-3">
            {visibleGroups.map((group) => {
              const collapsed = effectiveDay === "all" && collapsedDays.has(group.date)
              return (
                <section
                  key={group.date}
                  className="overflow-hidden rounded-xl border border-border bg-card/60"
                >
                  <button
                    type="button"
                    onClick={() => toggleCollapse(group.date)}
                    className="flex w-full items-center justify-between gap-2 border-b border-border/70 bg-muted/25 px-3.5 py-2 text-left text-xs transition-colors hover:bg-muted/45"
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      {collapsed ? (
                        <ChevronRight className="size-3.5 text-muted-foreground" />
                      ) : (
                        <ChevronDown className="size-3.5 text-muted-foreground" />
                      )}
                      <Calendar className="size-3.5 text-primary" />
                      <span className="font-semibold text-foreground">{group.label}</span>
                      <span className="text-muted-foreground">{group.weekday}</span>
                      {group.label !== group.date && (
                        <span className="font-mono text-[11px] text-muted-foreground">
                          {group.date}
                        </span>
                      )}
                    </div>
                    <div className="flex items-center gap-1.5 tabular-nums">
                      <Badge variant="secondary" className="h-5 px-1.5 text-[10px]">
                        {group.items.length} 幅
                      </Badge>
                      {group.failedCount > 0 && (
                        <Badge
                          variant="outline"
                          className="h-5 border-rose-500/35 bg-rose-500/10 px-1.5 text-[10px] text-rose-700 dark:text-rose-300"
                        >
                          {group.failedCount} 异常
                        </Badge>
                      )}
                    </div>
                  </button>

                  {!collapsed && (
                    <div className="grid gap-3 p-3 sm:grid-cols-2">
                      {group.items.map((r) => {
                        const st = statusBadgeProps(r.status)
                        return (
                          <div
                            key={r.id}
                            className="overflow-hidden rounded-xl border border-border bg-card"
                          >
                            {r.status === "normal" ? (
                              <PelicanSandboxFrame
                                runUUID={r.run_uuid}
                                className="rounded-none border-0 border-b"
                              />
                            ) : (
                              <div className="flex aspect-[4/3] items-center justify-center border-b border-border bg-muted/30 p-4 text-center text-xs text-muted-foreground">
                                {r.error_message || r.summary}
                              </div>
                            )}
                            <div className="space-y-1 p-3 text-xs">
                              <div className="flex items-center justify-between gap-2">
                                <Badge variant="outline" className={st.className}>
                                  {st.label}
                                </Badge>
                                <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                                  {formatDurationMS(r.latency_ms)} · {dateTime(r.observed_at)}
                                </span>
                              </div>
                              <p className="truncate font-mono text-[11px] text-muted-foreground">
                                {r.model_name} · {r.output_tokens} tokens
                              </p>
                            </div>
                          </div>
                        )
                      })}
                    </div>
                  )}
                </section>
              )
            })}
          </div>
        </>
      )}
    </div>
  )
}
