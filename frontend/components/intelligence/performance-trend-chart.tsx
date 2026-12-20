import { useEffect, useMemo, useState } from "react"
import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts"
import { Loader2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import { apiFetch } from "@/lib/api"
import { formatBeijingTime, formatDurationMS } from "@/lib/format"
import type {
  PerformanceTrendPoint,
  PerformanceTrendSeries,
  PerformanceTrendWindow,
} from "@/lib/api-types"

const WINDOW_OPTIONS: Array<{ value: PerformanceTrendWindow; label: string }> = [
  { value: "6h", label: "近 6 小时" },
  { value: "24h", label: "近 24 小时" },
  { value: "7d", label: "近 7 天" },
]

const rateLines = [
  { key: "avgTTFT", label: "测活平均首字", color: "#0ea5e9", axis: "ms" },
  { key: "p95TTFT", label: "测活 P95 首字", color: "#d97706", axis: "ms" },
  { key: "speedTTFT", label: "测速 P50 首字", color: "#6366f1", axis: "ms" },
  { key: "steady", label: "稳态 TPS P50", color: "#059669", axis: "tps" },
  { key: "e2e", label: "端到端 TPS P50", color: "#c026d3", axis: "tps" },
] as const
const qualityLines = [
  { key: "genuine", label: "真流式率", color: "#059669", axis: "percent" },
  { key: "buffered", label: "假流式率", color: "#e11d48", axis: "percent" },
] as const

function chartRow(pt: PerformanceTrendPoint, window: PerformanceTrendWindow) {
  const time = formatBeijingTime(pt.timestamp, { withSeconds: false })
  return {
    label: time.slice(window === "7d" ? 5 : 11),
    raw: pt,
    avgTTFT: pt.avg_first_token_ms || null,
    p95TTFT: pt.p95_first_token_ms || null,
    speedTTFT: pt.speed_ttft_p50_ms || null,
    steady: pt.speed_steady_tps_p50 || null,
    e2e: pt.speed_e2e_tps_p50 || null,
    genuine: pt.speed_success > 0 ? pt.speed_genuine_rate : null,
    buffered: pt.speed_success > 0 ? pt.speed_buffered_rate : null,
  }
}

type ChartRow = ReturnType<typeof chartRow>

function TrendTooltip({
  active,
  payload,
}: {
  active?: boolean
  payload?: Array<{ payload?: ChartRow }>
}) {
  if (!active || !payload?.length || !payload[0]?.payload) return null
  const row = payload[0].payload
  const p = row.raw
  const buffered = p.speed_suspect_buffered_count + p.speed_buffered_count
  return (
    <div className="space-y-1 rounded-lg border border-border bg-popover px-3 py-2 text-xs tabular-nums shadow-md">
      <p className="font-medium">{formatBeijingTime(p.timestamp, { withSeconds: false })} 北京时间</p>
      <p>标准测速 {p.speed_total} 次 · 成功 {p.speed_success} 次</p>
      <p>真流式 {p.speed_genuine_count} 次 {row.genuine != null && `(${row.genuine}%)`}</p>
      <p>假流式 {buffered} 次 {row.buffered != null && `(${row.buffered}%)`} · 稳态不足 {p.speed_insufficient_steady_count} 次</p>
      <p>稳态 TPS P50 {row.steady?.toFixed(1) ?? "—"} · 端到端 TPS P50 {row.e2e?.toFixed(1) ?? "—"}</p>
      <p>测速首字 P50 / P95 {row.speedTTFT ? formatDurationMS(row.speedTTFT) : "—"} / {p.speed_ttft_p95_ms ? formatDurationMS(p.speed_ttft_p95_ms) : "—"}</p>
      {p.sample_count > 0 && (
        <div className="border-t pt-1 text-muted-foreground">
          <p>测活可用率 {p.success_rate}% ({p.success_count}/{p.sample_count})</p>
          <p>测活首字均值 / P95 {row.avgTTFT ? formatDurationMS(row.avgTTFT) : "—"} / {row.p95TTFT ? formatDurationMS(row.p95TTFT) : "—"}</p>
        </div>
      )}
    </div>
  )
}

export function PerformanceTrendChart({
  targetID,
  refreshKey = 0,
}: {
  targetID: number
  refreshKey?: number
}) {
  const [windowVal, setWindowVal] = useState<PerformanceTrendWindow>("24h")
  const [quality, setQuality] = useState(false)
  const [series, setSeries] = useState<PerformanceTrendSeries | null>(null)
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    apiFetch<PerformanceTrendSeries>(
      `/intelligence/targets/${targetID}/trend?window=${windowVal}`,
    )
      .then((res) => {
        if (!cancelled) setSeries(res)
      })
      .catch(() => {
        if (!cancelled) setSeries(null)
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [targetID, windowVal, refreshKey])

  const rows = useMemo(() => {
    if (series?.target_id !== targetID || series.window !== windowVal) return []
    return series.points.map((pt) => chartRow(pt, windowVal))
  }, [series, targetID, windowVal])
  const lines = quality ? qualityLines : rateLines
  const hasAnyPoint = rows.some((row) => lines.some((line) => row[line.key] !== null))

  return (
    <div className="rounded-lg border border-border bg-card p-3.5">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex gap-1">
          {(["延迟与速率", "流式质量"]).map((name, index) => (
            <Button key={name} size="sm" className="h-7 px-2 text-xs" type="button"
              variant={quality === (index === 1) ? "default" : "outline"} onClick={() => setQuality(index === 1)}>
              {name}
            </Button>
          ))}
        </div>
        <div className="inline-flex items-center gap-1">
          {WINDOW_OPTIONS.map((opt) => (
            <Button
              key={opt.value}
              type="button"
              size="sm"
              variant={windowVal === opt.value ? "default" : "outline"}
              className="h-7 px-2 text-[11px]"
              onClick={() => setWindowVal(opt.value)}
            >
              {opt.label}
            </Button>
          ))}
        </div>
      </div>

      <div className="mb-2 flex flex-wrap gap-3 text-[11px] text-muted-foreground">
        {lines.map((line) => (
          <span key={line.key} className="inline-flex items-center gap-1">
            <span className="size-2 rounded-full" style={{ background: line.color }} />{line.label}
          </span>
        ))}
      </div>
      <div className="h-52 w-full">
        {loading && !rows.length ? (
          <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
            <Loader2 className="mr-1.5 size-3.5 animate-spin" />
            加载性能趋势...
          </div>
        ) : !hasAnyPoint ? (
          <div className="flex h-full items-center justify-center rounded-md border border-dashed border-border text-xs text-muted-foreground">
            {quality ? "当前时间窗口内暂无成功的标准测速" : "当前时间窗口内暂无有效性能样本"}
          </div>
        ) : (
          <ResponsiveContainer width="100%" height="100%">
            <LineChart
              data={rows}
              margin={{ top: 6, right: 8, left: 0, bottom: 0 }}
            >
              <CartesianGrid
                strokeDasharray="3 3"
                stroke="var(--border)"
                vertical={false}
              />
              <XAxis
                dataKey="label"
                tickLine={false}
                axisLine={false}
                minTickGap={24}
                tick={{ fill: "var(--muted-foreground)", fontSize: 10 }}
              />
              {quality ? (
                <YAxis yAxisId="percent" width={48} domain={[0, 100]} tickFormatter={(v) => `${v}%`}
                  tickLine={false} axisLine={false} tick={{ fill: "var(--muted-foreground)", fontSize: 10 }} />
              ) : (
                <>
                  <YAxis yAxisId="ms" width={48} tickLine={false} axisLine={false}
                    tick={{ fill: "var(--muted-foreground)", fontSize: 10 }}
                    tickFormatter={(v: number) => v >= 1000 ? `${(v / 1000).toFixed(1)}s` : `${v}ms`} />
                  <YAxis yAxisId="tps" orientation="right" width={40} tickLine={false} axisLine={false}
                    tick={{ fill: "var(--muted-foreground)", fontSize: 10 }} />
                </>
              )}
              <Tooltip content={<TrendTooltip />} cursor={{ stroke: "var(--border)", strokeDasharray: "4 4" }} />
              {lines.map((line) => (
                <Line key={line.key} yAxisId={line.axis} dataKey={line.key} stroke={line.color}
                  strokeWidth={2} strokeDasharray={line.key === "p95TTFT" ? "4 3" : undefined}
                  dot={{ r: 2 }} activeDot={{ r: 4 }} connectNulls={false} />
              ))}
            </LineChart>
          </ResponsiveContainer>
        )}
      </div>
    </div>
  )
}
