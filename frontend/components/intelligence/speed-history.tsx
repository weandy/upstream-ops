import { useEffect, useMemo, useState } from "react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { apiFetch } from "@/lib/api"
import type { ProbeLivenessSample, ProbeSamplePage } from "@/lib/api-types"
import { formatBeijingTime, formatDurationMS } from "@/lib/format"
import { referenceTPS, speedPeriods, speedTimeRange } from "@/lib/speed"
import { tpsReason } from "./shared"

const selectClass = "h-8 rounded-md border border-input bg-background px-2 text-xs"

function duration(ms?: number) {
  return ms && ms > 0 ? formatDurationMS(ms) : "—"
}

function Verdict({ sample }: { sample: ProbeLivenessSample }) {
  if (!sample.success) return <Badge variant="destructive">失败</Badge>
  if (sample.stream_verdict === "buffered") return <Badge variant="destructive">单包缓冲</Badge>
  if (sample.stream_verdict === "suspect_buffered" || sample.tps_invalid_reason === "suspect_buffered") {
    return <Badge variant="destructive">疑似缓冲</Badge>
  }
  if (sample.tps_invalid_reason === "insufficient_steady_window") return <Badge variant="secondary">稳态不足</Badge>
  if (sample.stream_verdict === "genuine_sse") {
    return <Badge className="bg-emerald-600 text-white">真流式</Badge>
  }
  return <Badge variant="outline">{tpsReason(sample.tps_invalid_reason)}</Badge>
}

function SpeedSummaryCards({ summary: s }: { summary: ProbeSamplePage["summary"] }) {
  const cards = [
    ["成功 / 测速数", `${s.speed_success} / ${s.speed_total}`],
    ["真流式率", s.speed_success ? `${s.speed_genuine_rate}%` : "—"],
    ["假流式率", s.speed_success ? `${s.speed_buffered_rate}%` : "—"],
    ["稳态 TPS P50", s.speed_steady_tps_p50 > 0 ? s.speed_steady_tps_p50.toFixed(1) : "—"],
    ["端到端 TPS P50", s.speed_e2e_tps_p50 > 0 ? s.speed_e2e_tps_p50.toFixed(1) : "—"],
    ["测速首字 P50", duration(s.speed_ttft_p50_ms)],
  ]
  const tags = (label: string, counts: Record<string, number>) => {
    const entries = Object.entries(counts)
    return entries.length > 1 && entries.map(([name, count]) => (
      <Badge key={label + name} variant="outline">{label} {name} · {count}</Badge>
    ))
  }
  return (
    <div className="space-y-2">
      <div className="grid grid-cols-3 gap-1.5 sm:grid-cols-6">
        {cards.map(([label, value]) => (
          <div key={label} className="rounded-md border bg-muted/30 px-2 py-2">
            <p className="text-[11px] text-muted-foreground">{label}</p>
            <p className="font-mono text-sm font-semibold">{value}</p>
          </div>
        ))}
      </div>
      <div className="flex flex-wrap gap-1 empty:hidden">
        {tags("服务层", s.service_tier_counts)}
        {tags("网关", s.request_id_shape_counts)}
      </div>
    </div>
  )
}

function SpeedRows({ items }: { items: ProbeLivenessSample[] }) {
  if (!items.length) return <p className="py-6 text-center text-muted-foreground">暂无匹配的测速记录</p>
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full whitespace-nowrap text-left tabular-nums [&_td]:px-2 [&_td]:py-2 [&_th]:p-2 [&_th]:font-medium">
        <thead className="bg-muted/40 text-muted-foreground">
          <tr>
            <th>北京时间</th><th>流式判定</th><th>稳态 TPS</th><th>端到端 TPS</th>
            <th>Peak200 / 交付组</th><th>首字 / 响应头 / 正文首字</th><th>服务层 / 网关形态</th>
          </tr>
        </thead>
        <tbody className="divide-y">
          {items.map((s) => {
            const steady = s.success && s.stream_verdict === "genuine_sse" && s.tps_quality === "high" && s.tps > 0
            return (
              <tr key={s.id} className="hover:bg-muted/30">
                <td>
                  <div>{formatBeijingTime(s.observed_at).slice(5)}</div>
                  {s.trigger && <Badge variant="outline" className="text-[10px]">{s.trigger === "auto" ? "自动" : "手动"}</Badge>}
                </td>
                <td><Verdict sample={s} /></td>
                <td>{steady ? s.tps.toFixed(1) : "—"}</td>
                <td>{referenceTPS(s) || "—"}</td>
                <td>{s.delivery_group_count && s.peak200_ratio != null
                  ? `${(s.peak200_ratio * 100).toFixed(1)}% / ${s.delivery_group_count} 组` : "—"}</td>
                <td>{duration(s.first_token_ms)} / {duration(s.headers_ms)} / {duration(s.first_visible_text_ms)}</td>
                <td>{s.service_tier || "—"} / {s.request_id_shape || "—"}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function SpeedResults({ url }: { url: string }) {
  const [page, setPage] = useState<ProbeSamplePage | null>(null)
  const [before, setBefore] = useState(0)
  const [error, setError] = useState("")
  const [retry, setRetry] = useState(0)
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    setLoading(true)
    setError("")
    const controller = new AbortController()
    const { signal } = controller
    apiFetch<ProbeSamplePage>(url + (before ? `&before_id=${before}` : ""), { signal })
      .then((data) => {
        if (signal.aborted) return
        setPage((prev) => before && prev ? { ...data, items: [...prev.items, ...data.items] } : data)
      })
      .catch((err) => {
        if (!signal.aborted) setError(err instanceof Error ? err.message : "测速记录加载失败")
      })
      .finally(() => {
        if (!signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [url, before, retry])

  return (
    <>
      {page && <SpeedSummaryCards summary={page.summary} />}
      {page && <SpeedRows items={page.items} />}
      <div className="flex items-center justify-center gap-2 text-muted-foreground">
        {error && <>{error}<Button size="sm" variant="outline" onClick={() => setRetry(retry + 1)}>重试</Button></>}
        {loading && "加载中..."}
        {!loading && !error && page?.has_more && (
          <Button size="sm" variant="outline" onClick={() => setBefore(page.next_before_id)}>加载更多</Button>
        )}
      </div>
    </>
  )
}

export function SpeedHistory({ targetID, refreshKey }: { targetID: number; refreshKey: number }) {
  const [period, setPeriod] = useState<string>(speedPeriods[0])
  const [trigger, setTrigger] = useState("all")
  const [verdict, setVerdict] = useState("all")
  const range = useMemo(() => speedTimeRange(period), [period, refreshKey])
  const params = new URLSearchParams({ ...range, kind: "speed", trigger, verdict })
  const url = `/intelligence/targets/${targetID}/samples?${params}`
  return (
    <div className="space-y-3 text-xs">
      <div className="flex flex-wrap items-center gap-1.5">
        {speedPeriods.map((name) => (
          <Button type="button" key={name} size="sm" className="h-7 px-2 text-xs"
            variant={period === name ? "default" : "outline"} onClick={() => setPeriod(name)}>{name}</Button>
        ))}
        <input type="date" aria-label="北京时间日期" className={selectClass}
          value={period.includes("-") ? period : ""} onChange={(e) => setPeriod(e.target.value || speedPeriods[0])} />
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-muted-foreground">北京时间 · 白天 09:00–18:00 · 晚高峰 20:00–23:00</span>
        <select aria-label="触发方式" className={selectClass} value={trigger} onChange={(e) => setTrigger(e.target.value)}>
          <option value="all">全部触发</option><option value="auto">仅自动</option>
        </select>
        <select aria-label="流式状态" className={selectClass} value={verdict} onChange={(e) => setVerdict(e.target.value)}>
          <option value="all">全部状态</option><option value="genuine_sse">真流式</option>
          <option value="buffered">假流式</option><option value="insufficient_steady_window">稳态不足</option>
          <option value="failed">失败</option>
        </select>
      </div>
      <SpeedResults key={url + refreshKey} url={url} />
    </div>
  )
}
