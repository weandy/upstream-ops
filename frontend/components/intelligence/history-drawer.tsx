import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react"
import { toast } from "sonner"
import {
  Activity,
  BrainCircuit,
  Calendar,
  ChevronDown,
  ChevronRight,
  DatabaseZap,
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
import {
  formatRunElapsed,
  runIntelligenceManualJob,
} from "@/lib/intelligence-run"
import {
  dateTime,
  formatDurationMS,
  formatTokens,
  fullDateTime,
  money,
} from "@/lib/format"
import type {
  ManualRunJob,
  ProbeIntelligenceRun,
  ProbeLivenessSample,
  ProbeProtocol,
  ProbeTarget,
  TargetOverview,
} from "@/lib/api-types"
import {
  FAMILY_META,
  formatPromptCacheCardBadge,
  formatPromptCacheCompatNote,
  formatPromptCachePercent,
  formatPromptCacheRoundDisplay,
  formatPromptCacheRoundName,
  formatSuccessRateClass,
  getPromptCacheReasonCode,
  isPromptCacheHitRateAvailable,
  isPromptCacheV2,
  parsePromptCacheDetail,
  PelicanSandboxFrame,
  PROMPT_CACHE_ANOMALY_LABELS,
  PROMPT_CACHE_CONTROL_MODE_LABELS,
  PROMPT_CACHE_CONTROL_REASON_LABELS,
  PROMPT_CACHE_REASON_LABELS,
  PROMPT_CACHE_SESSION_MODE_LABELS,
  PROMPT_CACHE_USAGE_SEMANTIC_LABELS,
  PROTOCOL_LABELS,
  statusBadgeProps,
  TrendStrip,
  trendWindowLabel,
  TPSMetric,
  TPSNote,
  tpsReason,
} from "@/components/intelligence/shared"
import { referenceTPS } from "@/lib/speed"
import { SpeedHistory } from "@/components/intelligence/speed-history"
import { PerformanceTrendChart } from "@/components/intelligence/performance-trend-chart"
import { cn } from "@/lib/utils"

export type HistoryJob = Pick<ManualRunJob, "target_id" | "status" | "completed" | "total">

interface HistoryDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  target: ProbeTarget | null
  initialTab?: string
  onJobChange: (job: HistoryJob | null) => void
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
  onJobChange,
  onChanged,
}: HistoryDrawerProps) {
  const [tab, setTab] = useState(initialTab)
  const [overview, setOverview] = useState<TargetOverview | null>(null)
  const [runs, setRuns] = useState<ProbeIntelligenceRun[]>([])
  const [runsFor, setRunsFor] = useState("")
  const [runningKey, setRunningKey] = useState<string | null>(null)
  const [runningRetest, setRunningRetest] = useState<string | null>(null)
  const [runningJob, setRunningJob] = useState<ManualRunJob | null>(null)
  const [trendRefreshKey, setTrendRefreshKey] = useState(0)
  const requestSeq = useRef(0)
  const runPollCtrlRef = useRef<AbortController | null>(null)

  useEffect(() => {
    return () => {
      runPollCtrlRef.current?.abort()
      runPollCtrlRef.current = null
    }
  }, [])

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
      if (detector === "liveness" || detector === "speed") {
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

  const DETECTOR_NAMES: Record<string, string> = {
    liveness: "主动测活",
    candy: "Candy",
    lmfpd: "数字指纹",
    pelican: "画鹈鹕",
    custom_prompt: "自定义题",
    prompt_cache: "提示词缓存",
  }

  async function handleSpeed() {
    if (!target) return
    const seq = requestSeq.current
    setRunningKey("speed")
    onJobChange({ target_id: target.id, status: "running", completed: 0, total: 1 })
    try {
      const sample = await apiFetch<ProbeLivenessSample>(
        `/intelligence/targets/${target.id}/speed`,
        { method: "POST" },
      )
      if (!sample.success) {
        toast.error(sample.error_message || "标准测速失败")
      } else if (sample.tps > 0) {
        toast.success(`${target.name} 标准测速 ${sample.tps.toFixed(1)} tok/s`)
      } else {
        toast.warning(`${target.name} 测速缺测，${tpsReason(sample.tps_invalid_reason)}`)
      }
      if (seq === requestSeq.current) {
        setTrendRefreshKey((key) => key + 1)
        await loadData()
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "标准测速失败")
    } finally {
      setRunningKey(null)
      onJobChange(null)
      onChanged()
    }
  }

  async function handleRunDetector(detectorKey: string, retestOf?: string) {
    if (!target) return
    runPollCtrlRef.current?.abort()
    const controller = new AbortController()
    runPollCtrlRef.current = controller
    setRunningKey(detectorKey)
    setRunningRetest(retestOf ?? null)
    setRunningJob(null)
    const label = (DETECTOR_NAMES[detectorKey] ?? detectorKey) + (retestOf ? "复测" : "检测")
    try {
      const job = await runIntelligenceManualJob({
        targetId: target.id,
        detectorKey,
        retestOf,
        signal: controller.signal,
        onProgress: (nextJob) => {
          setRunningJob(nextJob)
          onJobChange(nextJob)
        },
      })
      const res = job.result
      if (!res) {
        toast.error(`${label}失败：未返回检测结果`)
      } else if (res.status === "normal") {
        toast.success(`${label}通过：${res.summary}`)
      } else if (res.status === "suspected") {
        toast.warning(`${label}：${res.summary}`)
      } else if (res.status === "abnormal") {
        toast.error(`${label}：${res.summary}`)
      } else if (res.status === "unobservable" || res.status === "unsupported") {
        toast.info(`${label}：${res.summary || statusBadgeProps(res.status).label}`)
      } else {
        toast.error(`${label}失败：${res.error_message || res.summary}`)
      }
      await loadData()
      if (!retestOf) setTrendRefreshKey((k) => k + 1)
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") {
        return
      }
      toast.error(err instanceof Error ? err.message : "执行检测失败")
    } finally {
      if (runPollCtrlRef.current === controller) {
        runPollCtrlRef.current = null
        setRunningKey(null)
        setRunningRetest(null)
        setRunningJob(null)
        onJobChange(null)
        onChanged()
      }
    }
  }

  function renderRetest(run: ProbeIntelligenceRun) {
    return (
      <RunRetestControls
        run={run}
        disabled={runningKey !== null}
        running={runningRetest === run.run_uuid}
        elapsedMs={runningJob?.elapsed_ms ?? 0}
        onRetest={() => void handleRunDetector(run.detector_key, run.run_uuid)}
      />
    )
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
            轻量测活统计可用率与延迟。标准测速单独请求 280–300 词英文段落。
          </SheetDescription>

          {perf ? (
            <div className="mt-2 space-y-2">
              <div className="grid grid-cols-3 gap-2 sm:grid-cols-[1.5fr_1fr_1fr_1fr]">
                <div className="col-span-3 grid sm:col-span-1"><TPSMetric stats={perf} /></div>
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
              <TPSNote />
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
                <TabsTrigger value="speed" className="text-xs">标准测速</TabsTrigger>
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
                <TabsTrigger value="prompt_cache" className="gap-1.5 text-xs">
                  <DatabaseZap className="size-3.5" />
                  提示词缓存
                </TabsTrigger>
              </TabsList>

              <div className="flex items-center gap-2">
                {(tab === "liveness" || tab === "speed") && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={runningKey !== null || !target}
                    onClick={handleSpeed}
                    className="h-8 gap-1.5 text-xs"
                  >
                    {runningKey === "speed" && <Loader2 className="size-3.5 animate-spin" />}
                    {runningKey === "speed" ? "测速中..." : "立即测速"}
                  </Button>
                )}
                {tab !== "speed" && <Button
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
                  {runningKey === tab
                    ? runningJob && runningJob.elapsed_ms >= 1000
                      ? `探测中 ${formatRunElapsed(runningJob.elapsed_ms)}`
                      : "探测中..."
                    : tab === "liveness" ? "立即测活" : "立即测本项"}
                </Button>}
              </div>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto pr-1">
              <TabsContent value="speed" className="mt-0">
                {target && <SpeedHistory key={target.id} targetID={target.id} refreshKey={trendRefreshKey} />}
              </TabsContent>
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
                  <EmptyHint text="暂无记录。请在主动测活配置中设置模型，再点击立即测活或立即测速。" />
                ) : (
                  <div className="overflow-x-auto rounded-lg border border-border">
                    <table className="w-full text-left text-xs">
                      <thead className="border-b border-border bg-muted/40 text-muted-foreground">
                        <tr>
                          <th className="px-3 py-2 font-medium">类型</th>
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
                              <Badge variant={s.probe_kind === "speed" ? "default" : "secondary"} className="whitespace-nowrap text-[10px]">
                                {s.probe_kind === "speed" ? "测速" : "测活"}
                              </Badge>
                            </td>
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
                            <td className="px-3 py-2 font-mono">
                              {s.model_name}
                              {(s.reasoning_tokens ?? 0) > 0 && (
                                <p className="whitespace-nowrap text-[11px] text-muted-foreground">思考 {s.reasoning_tokens} token</p>
                              )}
                            </td>
                            <td className="px-3 py-2 font-mono">
                              {s.first_token_ms > 0
                                ? formatDurationMS(s.first_token_ms)
                                : "—"}
                            </td>
                            <td className="px-3 py-2 font-mono">
                              {formatDurationMS(s.latency_ms)}
                            </td>
                            <td className="px-3 py-2 font-mono">
                              <SampleTPS sample={s} />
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
                          {formatOutputTokensWithReasoning(r.output_tokens, r.reasoning_tokens)}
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
                        {renderRetest(r)}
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
                          模型：{r.model_name} · 输出：{formatOutputTokensWithReasoning(r.output_tokens, r.reasoning_tokens)}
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
                        {renderRetest(r)}
                      </div>
                    )
                  })
                )}
              </TabsContent>

              <TabsContent value="pelican" className="mt-0 space-y-2.5">
                <PelicanDayGroupedGallery
                  runs={visibleRuns}
                  runsReady={runsReady}
                  renderRetest={renderRetest}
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
                        {renderRetest(r)}
                      </div>
                    )
                  })
                )}
              </TabsContent>
              <TabsContent value="prompt_cache" className="mt-0 space-y-2.5">
                <PromptCacheHistoryPanel
                  runs={visibleRuns}
                  runsReady={runsReady}
                />
              </TabsContent>
            </div>
          </Tabs>
        </div>
      </SheetContent>
    </Sheet>
  )
}

function SampleTPS({ sample }: { sample: ProbeLivenessSample }) {
  const suspect = sample.stream_verdict === "suspect_buffered" || sample.tps_invalid_reason === "suspect_buffered"
  const rate = referenceTPS(sample)
  const reference = rate ? `端到端参考吞吐 ${rate} tok/s` : ""
  const delivery = sample.delivery_group_count && sample.peak200_ratio != null
    ? `Peak200 ${(sample.peak200_ratio * 100).toFixed(1)}% · ${sample.delivery_group_count} 组` : ""
  const details = sample.visible_chunk_count ? [
    `正文 ${sample.visible_tokens ?? 0} token · ${sample.visible_chunk_count} 批`,
    `跨度 ${((sample.visible_span_us ?? 0) / 1000).toFixed(2)} ms`,
    delivery && `200 ms 集中度 ${delivery}（按 20 ms 间隔分组）`,
    delivery && `稳态跨度（20%–85%）${((sample.steady_span_us ?? 0) / 1000).toFixed(2)} ms`,
    reference,
    `批间隔 P50 ${(sample.itl_p50_ms ?? 0).toFixed(2)} ms · 小于 5 ms 占比 ${Math.round((sample.sub5ms_burst_ratio ?? 0) * 100)}%`,
  ].filter(Boolean).join("\n") : undefined
  return (
    <span title={details} className={cn(details && "cursor-help")}>
      {suspect ? (
        <Badge variant="destructive" className="whitespace-nowrap text-[10px]">疑似假流式攒包</Badge>
      ) : sample.tps > 0 ? sample.tps.toFixed(1) : tpsReason(sample.tps_invalid_reason)}
      {delivery && <span className="block whitespace-nowrap text-[10px] text-muted-foreground">{delivery}</span>}
      {reference && <span className="block whitespace-nowrap text-[10px] text-muted-foreground">{reference}</span>}
    </span>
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

function RunRetestControls({
  run,
  disabled,
  running,
  elapsedMs,
  onRetest,
}: {
  run: ProbeIntelligenceRun
  disabled: boolean
  running: boolean
  elapsedMs: number
  onRetest: () => void
}) {
  if (!run.can_retest && !run.retests?.length) return null
  return (
    <div className="mt-2 space-y-2 border-t border-border/70 pt-2">
      {run.can_retest && (
        <Button type="button" variant="outline" size="sm" disabled={disabled} onClick={onRetest}>
          {running && <Loader2 className="size-3.5 animate-spin" aria-hidden="true" />}
          {running ? "复测中 " + formatRunElapsed(elapsedMs) : "复测"}
        </Button>
      )}
      {(run.retests ?? []).map((attempt) => {
        const status = statusBadgeProps(attempt.status)
        return (
          <details key={attempt.id} className="rounded-md bg-muted/30 px-2 py-1.5">
            <summary className="cursor-pointer">
              复测 · {fullDateTime(attempt.observed_at)} ·{" "}
              <Badge variant="outline" className={status.className}>{status.label}</Badge>
              {" "}{attempt.summary}
            </summary>
            <p className="mt-1 font-mono text-[11px] text-muted-foreground">
              {attempt.model_name} · {formatDurationMS(attempt.latency_ms)} · {formatOutputTokensWithReasoning(attempt.output_tokens, attempt.reasoning_tokens)}
            </p>
            {attempt.error_message && <p className="mt-1 whitespace-pre-wrap">{attempt.error_message}</p>}
            {run.detector_key === "pelican" && attempt.status === "normal" && (
              <PelicanSandboxFrame runUUID={attempt.run_uuid} className="mt-2" />
            )}
          </details>
        )
      })}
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
          title={`${fullDateTime(r.observed_at)} · ${statusBadgeProps(r.status).label} · ${r.summary}`}
          className={cn(
            "h-5 w-3 rounded-[3px]",
            r.status === "normal"
              ? "bg-emerald-500/85"
              : r.status === "suspected"
                ? "bg-amber-500/90"
                : r.status === "abnormal"
                  ? "bg-rose-500/90"
                  : r.status === "unobservable"
                    ? "bg-slate-400/80 dark:bg-slate-500/80"
                    : r.status === "unsupported"
                      ? "bg-muted-foreground/40"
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
  renderRetest,
}: {
  runs: ProbeIntelligenceRun[]
  runsReady: boolean
  renderRetest: (run: ProbeIntelligenceRun) => ReactNode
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
                                {r.model_name} · {formatOutputTokensWithReasoning(r.output_tokens, r.reasoning_tokens)}
                              </p>
                              {renderRetest(r)}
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

function formatOutputTokensWithReasoning(outputTokens: number, reasoningTokens?: number): string {
  if (reasoningTokens && reasoningTokens > 0) {
    return `${outputTokens} tokens（思考 ${reasoningTokens}）`
  }
  return `${outputTokens} tokens`
}

function roundToneClass(tone: "emerald" | "amber" | "rose" | "muted"): string {
  switch (tone) {
    case "emerald":
      return "text-emerald-600 dark:text-emerald-400"
    case "amber":
      return "text-amber-600 dark:text-amber-400"
    case "rose":
      return "text-rose-600 dark:text-rose-400"
    default:
      return "text-muted-foreground"
  }
}

function PromptCacheHistoryPanel({
  runs,
  runsReady,
}: {
  runs: ProbeIntelligenceRun[]
  runsReady: boolean
}) {
  const [toggledIDs, setToggledIDs] = useState<Record<number, boolean>>({})
  const [techExpandedIDs, setTechExpandedIDs] = useState<Record<number, boolean>>({})

  function isExpanded(id: number, index: number): boolean {
    if (id in toggledIDs) return toggledIDs[id]
    return index === 0
  }

  function toggleCard(id: number, index: number) {
    const next = !isExpanded(id, index)
    setToggledIDs((prev) => ({ ...prev, [id]: next }))
  }

  function toggleTech(id: number) {
    setTechExpandedIDs((prev) => ({ ...prev, [id]: !prev[id] }))
  }

  return (
    <div className="space-y-2.5">
      <div className="rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
        <p className="leading-5">
          每次检测先发出 1 次基准请求，再连续发出多次相同开头的重复请求，检查上游提示词缓存率、连续命中稳定性与首次响应耗时。定时通知默认关闭，上游未返回缓存字段时不会误报。
        </p>
        <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
          <span className="inline-flex items-center gap-1">
            <span className="size-2 rounded-xs bg-emerald-500/85" />
            缓存正常
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="size-2 rounded-xs bg-amber-500/90" />
            未命中 / 不稳定
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="size-2 rounded-xs bg-rose-500/90" />
            数据可疑 / 出错
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="size-2 rounded-xs bg-slate-400/80 dark:bg-slate-500/80" />
            无缓存字段 / 暂无法判定
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="size-2 rounded-xs bg-muted-foreground/40" />
            不支持
          </span>
        </div>
      </div>

      <RunStatusStrip runs={runs} />

      {!runsReady ? (
        <PendingHint />
      ) : runs.length === 0 ? (
        <EmptyHint text="暂无提示词缓存检测记录。请在插件配置中开启「提示词缓存」，或点击右上角「立即测本项」。" />
      ) : (
        runs.map((r, runIdx) => {
          const detail = parsePromptCacheDetail(r.detail_json)
          const cardBadge = formatPromptCacheCardBadge(r.status, detail)
          const expanded = isExpanded(r.id, runIdx)
          const techExpanded = Boolean(techExpandedIDs[r.id])
          const isV2 = isPromptCacheV2(detail)
          const reasonCode = getPromptCacheReasonCode(detail)
          const m = detail?.metrics
          const hitRateReady = isPromptCacheHitRateAvailable(r.status, detail)
          const controlReasonLabel = detail?.control_triggered_reason
            ? (PROMPT_CACHE_CONTROL_REASON_LABELS[detail.control_triggered_reason] ??
              detail.control_triggered_reason)
            : ""
          const hasTTFTCompare = Boolean(
            m && m.cold_ttft_ms > 0 && m.warm_ttft_median_ms > 0,
          )
          const rounds = detail?.rounds ?? []
          const reportedWarm = m?.warm_rounds_cache_read_reported
          const partialFieldCoverage = Boolean(
            isV2 &&
              m &&
              m.warm_rounds_completed > 0 &&
              reportedWarm !== undefined &&
              reportedWarm < m.warm_rounds_completed,
          )
          let warmCounter = 0

          return (
            <div
              key={r.id}
              className="overflow-hidden rounded-lg border border-border bg-card text-xs"
            >
              <button
                type="button"
                onClick={() => toggleCard(r.id, runIdx)}
                className="flex w-full items-start justify-between gap-2 px-3 py-2.5 text-left transition-colors hover:bg-muted/25"
              >
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {expanded ? (
                      <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
                    ) : (
                      <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
                    )}
                    <Badge variant="outline" className={cardBadge.className}>
                      {cardBadge.label}
                    </Badge>
                    {detail?.trigger ? (
                      <Badge variant="outline" className="text-[10px] text-muted-foreground">
                        {detail.trigger === "manual" ? "手动" : "定时"}
                      </Badge>
                    ) : null}
                    <span className="min-w-0 break-words font-medium text-foreground">
                      {r.summary}
                    </span>
                  </div>
                  <p className="pl-5 font-mono text-[11px] text-muted-foreground tabular-nums">
                    模型：{r.model_name}
                    {detail?.protocol
                      ? ` · ${PROTOCOL_LABELS[detail.protocol as ProbeProtocol] ?? detail.protocol}`
                      : ""}
                  </p>
                </div>
                <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                  {formatDurationMS(r.latency_ms)} · {fullDateTime(r.observed_at)}
                </span>
              </button>

              {expanded ? (
                <div className="space-y-2.5 border-t border-border/70 px-3 py-2.5">
                  {m ? (
                    <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                      <MetricTile
                        label={
                          reasonCode === "healthy_with_single_miss" &&
                          m.hit_round_token_hit_rate != null
                            ? `命中轮缓存率（综合 ${formatPromptCachePercent(m.warm_token_hit_rate, 0)}）`
                            : partialFieldCoverage
                              ? `缓存率（${reportedWarm}/${m.warm_rounds_completed} 轮返回字段）`
                              : m.hit_round_token_hit_rate != null &&
                                  m.warm_rounds_hit > 0 &&
                                  m.warm_rounds_hit < m.warm_rounds_completed
                                ? `综合缓存率（命中轮 ${formatPromptCachePercent(m.hit_round_token_hit_rate, 0)}）`
                                : "缓存率"
                        }
                        value={
                          reasonCode === "healthy_with_single_miss" &&
                          m.hit_round_token_hit_rate != null
                            ? formatPromptCachePercent(m.hit_round_token_hit_rate, 1)
                            : hitRateReady
                              ? formatPromptCachePercent(m.warm_token_hit_rate, 1)
                              : "—"
                        }
                        valueClass={
                          !(
                            hitRateReady ||
                            (reasonCode === "healthy_with_single_miss" &&
                              m.hit_round_token_hit_rate != null)
                          )
                            ? "text-muted-foreground"
                            : r.status === "normal"
                              ? "text-emerald-600 dark:text-emerald-400"
                              : r.status === "suspected"
                                ? "text-amber-600 dark:text-amber-400"
                                : "text-muted-foreground"
                        }
                      />
                      <MetricTile
                        label={
                          m.sticky_flaps > 0
                            ? `连续命中（波动 ${m.sticky_flaps} 次）`
                            : m.cold_write_confirmed && m.warm_rounds_hit === 0
                              ? "连续命中（已确认写入）"
                              : "连续命中"
                        }
                        value={
                          m.warm_rounds_completed > 0
                            ? `${m.warm_rounds_hit}/${m.warm_rounds_completed} 轮`
                            : "—"
                        }
                      />
                      <MetricTile
                        label="首次响应耗时"
                        value={
                          hasTTFTCompare
                            ? `${formatDurationMS(m.cold_ttft_ms)} → ${formatDurationMS(m.warm_ttft_median_ms)}${m.ttft_speedup_ratio > 0 ? ` (${m.ttft_speedup_ratio.toFixed(1)}×)` : ""}`
                            : m.cold_ttft_ms > 0
                              ? `首次 ${formatDurationMS(m.cold_ttft_ms)}`
                              : "—"
                        }
                      />
                      <MetricTile
                        label={`预估费用（${formatTokens(m.total_input_tokens)} 入 / ${formatTokens(m.total_output_tokens)} 出）`}
                        value={
                          m.estimated_cost_usd != null
                            ? money(m.estimated_cost_usd, { precise: true })
                            : "—"
                        }
                      />
                    </div>
                  ) : null}

                  {detail && (detail.root_cause_hint || !isV2 || r.error_message) ? (
                    <div className="space-y-1 rounded-md border border-border/70 bg-muted/25 px-2.5 py-2 text-[11px] leading-5">
                      {detail.root_cause_hint ? (
                        <p className="text-foreground">
                          <span className="font-medium text-muted-foreground">说明：</span>
                          {detail.root_cause_hint}
                        </p>
                      ) : null}
                      {!isV2 ? (
                        <p className="text-muted-foreground">
                          注：该记录为旧版格式，未区分「字段未返回」与「明确返回 0」，无法确认的零值显示为 —。
                        </p>
                      ) : null}
                      {r.error_message ? (
                        <p className="break-all font-mono text-rose-600 dark:text-rose-400">
                          {r.error_message}
                        </p>
                      ) : null}
                    </div>
                  ) : null}

                  {rounds.length > 0 ? (
                    <div className="overflow-x-auto rounded-md border border-border">
                      <table className="w-full text-left text-[11px]">
                        <thead className="border-b border-border bg-muted/40 text-muted-foreground">
                          <tr>
                            <th className="px-2.5 py-1.5 font-medium">请求</th>
                            <th className="px-2.5 py-1.5 font-medium">缓存结果</th>
                            <th className="px-2.5 py-1.5 text-right font-medium">输入复用量</th>
                            <th className="px-2.5 py-1.5 text-right font-medium">首次响应耗时</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-border tabular-nums">
                          {rounds.map((rd) => {
                            if (rd.kind === "warm") warmCounter += 1
                            const rdName = formatPromptCacheRoundName(rd, warmCounter)
                            const disp = formatPromptCacheRoundDisplay(rd, isV2)
                            const failed = rd.error_class !== "" && rd.error_class !== "ok"
                            return (
                              <tr
                                key={`${r.id}-${rd.index}`}
                                className={cn(
                                  failed
                                    ? "bg-rose-500/5"
                                    : rd.kind === "warm" && rd.hit
                                      ? "bg-emerald-500/[0.04]"
                                      : "hover:bg-muted/20",
                                )}
                              >
                                <td className="px-2.5 py-1.5 font-medium text-foreground">
                                  {rdName}
                                </td>
                                <td className="px-2.5 py-1.5">
                                  <span
                                    className={cn(
                                      "font-medium",
                                      roundToneClass(disp.resultTone),
                                    )}
                                  >
                                    {disp.resultLabel}
                                  </span>
                                  {rd.error_message ? (
                                    <p className="mt-0.5 max-w-[16rem] break-all font-mono text-[10px] text-rose-600 dark:text-rose-400">
                                      {rd.error_message}
                                    </p>
                                  ) : null}
                                </td>
                                <td className="px-2.5 py-1.5 text-right font-mono text-foreground">
                                  {disp.reuseText}
                                </td>
                                <td
                                  className="px-2.5 py-1.5 text-right font-mono text-muted-foreground"
                                  title={
                                    rd.stream_buffered
                                      ? `上游整包返回，无法测得首次响应耗时；总耗时 ${formatDurationMS(rd.latency_ms)}`
                                      : `总耗时 ${formatDurationMS(rd.latency_ms)}`
                                  }
                                >
                                  {rd.stream_buffered
                                    ? "—"
                                    : rd.first_token_ms > 0
                                      ? formatDurationMS(rd.first_token_ms)
                                      : "—"}
                                </td>
                              </tr>
                            )
                          })}
                        </tbody>
                      </table>
                    </div>
                  ) : null}

                  {detail ? (
                    <div className="rounded-md border border-border/70 bg-muted/15">
                      <button
                        type="button"
                        onClick={() => toggleTech(r.id)}
                        className="flex w-full items-center justify-between px-2.5 py-1.5 text-left text-[11px] font-medium text-muted-foreground transition-colors hover:text-foreground"
                      >
                        <span className="inline-flex items-center gap-1">
                          {techExpanded ? (
                            <ChevronDown className="size-3.5" />
                          ) : (
                            <ChevronRight className="size-3.5" />
                          )}
                          {techExpanded ? "收起技术详情" : "展开技术详情"}
                        </span>
                        <span className="font-mono text-[10px] opacity-80">
                          {detail.anomalies.length > 0
                            ? `${detail.anomalies.length} 条异常证据`
                            : detail.compat_notes.length > 0
                              ? `${detail.compat_notes.length} 条兼容调整`
                              : "原始用量与协议参数"}
                        </span>
                      </button>

                      {techExpanded ? (
                        <div className="space-y-2.5 border-t border-border/70 px-2.5 py-2.5 text-[11px]">
                          <div className="grid gap-x-4 gap-y-1 text-muted-foreground sm:grid-cols-2">
                            <p>
                              判定原因：
                              <span className="text-foreground">
                                {PROMPT_CACHE_REASON_LABELS[reasonCode] ?? (reasonCode || "—")}
                              </span>
                              {reasonCode ? (
                                <span className="ml-1 font-mono text-[10px] opacity-75">
                                  ({reasonCode})
                                </span>
                              ) : null}
                            </p>
                            <p>
                              计费口径：
                              <span className="text-foreground">
                                {PROMPT_CACHE_USAGE_SEMANTIC_LABELS[detail.usage_semantic] ??
                                  detail.usage_semantic}
                              </span>
                            </p>
                            <p>
                              会话标识：
                              <span className="text-foreground">
                                {PROMPT_CACHE_SESSION_MODE_LABELS[detail.session_mode] ??
                                  detail.session_mode}
                              </span>
                            </p>
                            <p>
                              对照策略：
                              <span className="text-foreground">
                                {PROMPT_CACHE_CONTROL_MODE_LABELS[detail.control_mode] ??
                                  detail.control_mode}
                              </span>
                              {controlReasonLabel ? `（${controlReasonLabel}）` : ""}
                            </p>
                            <p>
                              测试内容档位：
                              <span className="font-mono text-foreground">
                                {detail.prefix_tokens_mode}
                              </span>
                              {detail.expected_min_threshold > 0
                                ? `（模型缓存门槛 ${detail.expected_min_threshold} tokens）`
                                : ""}
                            </p>
                            <p>
                              字段返回覆盖：
                              <span className="font-mono text-foreground">
                                {isV2 && m
                                  ? `${m.warm_rounds_cache_read_reported ?? 0}/${m.warm_rounds_completed} 轮`
                                  : "旧记录未记录"}
                              </span>
                              {m && m.cold_baseline_read_tokens > 0
                                ? ` · 基准扣除 ${m.cold_baseline_read_tokens.toLocaleString()}`
                                : ""}
                            </p>
                            {isV2 ? (
                              <p>
                                默认探测 UA：
                                <span className="text-foreground">
                                  {detail.default_user_agent_used ? "是" : "否（目标自定义）"}
                                </span>
                              </p>
                            ) : null}
                            {isV2 ? (
                              <p>
                                历史参考：
                                <span className="text-foreground">
                                  {detail.prior_cache_hit_seen
                                    ? "此前曾命中"
                                    : detail.prior_cache_field_seen
                                      ? "此前返回过字段"
                                      : "暂无历史记录"}
                                </span>
                              </p>
                            ) : null}
                          </div>

                          {detail.anomalies.length > 0 ? (
                            <div className="space-y-1">
                              <p className="font-medium text-muted-foreground">异常证据：</p>
                              <div className="flex flex-wrap gap-1">
                                {detail.anomalies.map((item) => (
                                  <Badge
                                    key={item}
                                    variant="outline"
                                    title={item}
                                    className="border-amber-500/35 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300"
                                  >
                                    {PROMPT_CACHE_ANOMALY_LABELS[item] ?? item}
                                  </Badge>
                                ))}
                              </div>
                            </div>
                          ) : null}

                          {detail.compat_notes.length > 0 ? (
                            <div className="space-y-1">
                              <p className="font-medium text-muted-foreground">协议兼容处理：</p>
                              <div className="flex flex-wrap gap-1">
                                {detail.compat_notes.map((note) => (
                                  <Badge
                                    key={note}
                                    variant="secondary"
                                    title={note}
                                    className="text-[10px] font-normal"
                                  >
                                    {formatPromptCacheCompatNote(note)}
                                  </Badge>
                                ))}
                              </div>
                            </div>
                          ) : null}

                          {rounds.length > 0 ? (
                            <div className="overflow-x-auto rounded border border-border/80 bg-card">
                              <table className="w-full min-w-[36rem] text-left text-[10px]">
                                <thead className="border-b border-border bg-muted/40 text-muted-foreground">
                                  <tr>
                                    <th className="px-2 py-1 font-medium">轮次</th>
                                    <th className="px-2 py-1 font-medium">HTTP / 核验</th>
                                    <th className="px-2 py-1 text-right font-medium">总输入</th>
                                    <th className="px-2 py-1 text-right font-medium">原始读 / 净读</th>
                                    <th className="px-2 py-1 text-right font-medium">缓存写入</th>
                                    <th className="px-2 py-1 text-center font-medium">字段返回</th>
                                    <th className="px-2 py-1 text-right font-medium">首响 / 总耗时</th>
                                  </tr>
                                </thead>
                                <tbody className="divide-y divide-border font-mono tabular-nums">
                                  {rounds.map((rd, idx) => {
                                    const warmIdx =
                                      rd.kind === "warm"
                                        ? rounds
                                            .slice(0, idx + 1)
                                            .filter((x) => x.kind === "warm").length
                                        : 0
                                    const label = formatPromptCacheRoundName(rd, warmIdx)
                                    const hasBuckets =
                                      rd.cache_creation_5m_tokens > 0 ||
                                      rd.cache_creation_1h_tokens > 0
                                    return (
                                      <tr key={`tech-${r.id}-${rd.index}`}>
                                        <td className="px-2 py-1 font-sans">{label}</td>
                                        <td className="px-2 py-1">
                                          <span>{rd.http_status || "—"}</span>
                                          <span
                                            className={cn(
                                              "ml-1",
                                              rd.echo_ok
                                                ? "text-muted-foreground"
                                                : "text-amber-600 dark:text-amber-400",
                                            )}
                                          >
                                            {rd.echo_ok ? "核验✓" : "核验✗"}
                                          </span>
                                          {rd.stream_buffered ? (
                                            <span className="ml-1 text-muted-foreground">整包</span>
                                          ) : null}
                                        </td>
                                        <td className="px-2 py-1 text-right">
                                          {rd.usage_reported
                                            ? rd.normalized_total_input.toLocaleString()
                                            : "—"}
                                        </td>
                                        <td className="px-2 py-1 text-right">
                                          {rd.usage_reported
                                            ? rd.kind === "warm"
                                              ? `${rd.cache_read_tokens.toLocaleString()} / ${rd.net_cache_read_tokens.toLocaleString()}`
                                              : rd.cache_read_tokens.toLocaleString()
                                            : "—"}
                                        </td>
                                        <td className="px-2 py-1 text-right">
                                          {rd.usage_reported ? (
                                            <>
                                              <span>{rd.cache_creation_tokens.toLocaleString()}</span>
                                              {hasBuckets ? (
                                                <span className="ml-1 text-muted-foreground">
                                                  {rd.cache_creation_1h_tokens > 0 ? "1h" : "5m"}
                                                </span>
                                              ) : null}
                                            </>
                                          ) : (
                                            "—"
                                          )}
                                        </td>
                                        <td className="px-2 py-1 text-center text-muted-foreground">
                                          {isV2
                                            ? `读${rd.cache_read_field_present ? "✓" : "✗"} 写${rd.cache_write_field_present ? "✓" : "✗"}`
                                            : "旧记录"}
                                        </td>
                                        <td className="px-2 py-1 text-right text-muted-foreground">
                                          {rd.first_token_ms > 0
                                            ? formatDurationMS(rd.first_token_ms)
                                            : "—"}{" "}
                                          / {formatDurationMS(rd.latency_ms)}
                                        </td>
                                      </tr>
                                    )
                                  })}
                                </tbody>
                              </table>
                            </div>
                          ) : null}
                        </div>
                      ) : null}
                    </div>
                  ) : null}
                </div>
              ) : null}
            </div>
          )
        })
      )}
    </div>
  )
}
