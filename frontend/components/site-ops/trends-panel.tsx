import { AlertTriangle, Loader2, TrendingUp } from "lucide-react"
import { CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts"
import { dateTime, decimal, fullDateTime, shortTime } from "@/lib/format"
import type { SiteOpsTrendPoint, SiteOpsTrendRange } from "@/lib/site-ops-types"
import { FieldQualityBadge } from "./quality-badge"

const ranges: { value: SiteOpsTrendRange; label: string }[] = [
  { value: "1h", label: "1 小时" },
  { value: "6h", label: "6 小时" },
  { value: "24h", label: "24 小时" },
  { value: "7d", label: "7 天" },
  { value: "14d", label: "14 天" },
]

type MetricKey = "sla_percent_1h" | "error_rate_percent_1h" | "upstream_error_rate_percent_1h" |
  "qps_current" | "account_switch_count_1m" | "ttft_p95_ms" | "duration_p95_ms" | "conc_used" | "conc_max"

interface Series {
  key: MetricKey
  label: string
  unit: string
  color: string
  axis?: "right"
}

const charts: { title: string; series: Series[] }[] = [
  {
    title: "可用率与错误率",
    series: [
      { key: "sla_percent_1h", label: "近 1 小时可用率", unit: "%", color: "#0ea5e9" },
      { key: "error_rate_percent_1h", label: "整体错误率", unit: "%", color: "#d97706", axis: "right" },
      { key: "upstream_error_rate_percent_1h", label: "上游错误率", unit: "%", color: "#a855f7", axis: "right" },
    ],
  },
  {
    title: "请求速率与切号",
    series: [
      { key: "qps_current", label: "QPS", unit: " 次/秒", color: "#0ea5e9" },
      { key: "account_switch_count_1m", label: "近 1 分钟切号", unit: " 次", color: "#d97706", axis: "right" },
    ],
  },
  {
    title: "P95 响应耗时",
    series: [
      { key: "ttft_p95_ms", label: "首字耗时", unit: " ms", color: "#0ea5e9" },
      { key: "duration_p95_ms", label: "总耗时", unit: " ms", color: "#a855f7" },
    ],
  },
  {
    title: "全站实时并发",
    series: [
      { key: "conc_used", label: "当前占用", unit: "", color: "#0ea5e9" },
      { key: "conc_max", label: "可用上限", unit: "", color: "#a855f7" },
    ],
  },
]

function chartValue(point: SiteOpsTrendPoint, key: MetricKey) {
  if (!point.reachable) return null
  if ((key === "conc_used" || key === "conc_max") && point.conc_trust_state !== "trusted") return null
  const value = point[key]
  return value != null && Number.isFinite(value) ? value : null
}

type ChartRow = Record<MetricKey, number | null> & { time: number; point: SiteOpsTrendPoint }

function latestSeriesValue(rows: ChartRow[], key: MetricKey): number | null {
  for (let i = rows.length - 1; i >= 0; i--) {
    const val = rows[i][key]
    if (val != null) return val
  }
  return null
}

function ChartTooltip({ active, payload, series }: {
  active?: boolean
  payload?: Array<{ payload?: ChartRow }>
  series: Series[]
}) {
  const row = payload?.[0]?.payload
  if (!active || !row) return null
  const showQuality = series.some(({ key }) => key === "conc_used") && row.point.conc_trust_state !== "trusted"
  return (
    <div className="min-w-44 space-y-1.5 rounded-xl border bg-popover/95 px-3 py-2.5 text-xs shadow-md backdrop-blur-xs">
      <p className="border-b pb-1 font-mono text-[11px] font-medium text-foreground tabular-nums">
        {fullDateTime(row.point.observed_at)}
      </p>
      {showQuality ? (
        <FieldQualityBadge quality={row.point.conc_trust_state} />
      ) : (
        <div className="space-y-1">
          {series.map(({ key, label, unit, color }) => (
            <div key={key} className="flex items-center justify-between gap-4 tabular-nums">
              <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                <span aria-hidden="true" className="size-2 shrink-0 rounded-full" style={{ backgroundColor: color }} />
                {label}
              </span>
              <span className="font-semibold text-foreground">
                {row[key] == null ? "无数据" : `${decimal(row[key])}${unit}`}
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

export function TrendsPanel({ points, range, onRangeChange, loading, error }: {
  points?: SiteOpsTrendPoint[]
  range: SiteOpsTrendRange
  onRangeChange: (range: SiteOpsTrendRange) => void
  loading: boolean
  error?: string
}) {
  const rows: ChartRow[] = (points ?? []).map((point) => ({
    point,
    time: Date.parse(point.observed_at),
    sla_percent_1h: chartValue(point, "sla_percent_1h"),
    error_rate_percent_1h: chartValue(point, "error_rate_percent_1h"),
    upstream_error_rate_percent_1h: chartValue(point, "upstream_error_rate_percent_1h"),
    qps_current: chartValue(point, "qps_current"),
    account_switch_count_1m: chartValue(point, "account_switch_count_1m"),
    ttft_p95_ms: chartValue(point, "ttft_p95_ms"),
    duration_p95_ms: chartValue(point, "duration_p95_ms"),
    conc_used: chartValue(point, "conc_used"),
    conc_max: chartValue(point, "conc_max"),
  })).filter(({ time }) => Number.isFinite(time)).sort((a, b) => a.time - b.time)
  const unverified = rows.filter(({ point }) => point.conc_trust_state === "unverified_zero").length

  return (
    <section aria-busy={loading} className="min-w-0 space-y-3">
      <header className="flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex items-center gap-2">
          <div className="flex size-7 items-center justify-center rounded-lg bg-primary/10 text-primary">
            <TrendingUp className="size-3.5" />
          </div>
          <h2 className="text-sm font-semibold tracking-tight">运行走势</h2>
          {loading && points && (
            <Loader2 className="size-3.5 animate-spin text-muted-foreground" aria-hidden />
          )}
        </div>
        <div
          role="group"
          aria-label="走势时间范围"
          className="inline-flex flex-wrap items-center gap-0.5 rounded-lg border bg-muted/50 p-0.5"
        >
          {ranges.map(({ value, label }) => {
            const active = range === value
            return (
              <button
                key={value}
                type="button"
                aria-pressed={active}
                onClick={() => onRangeChange(value)}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                  active
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                {label}
              </button>
            )
          })}
        </div>
      </header>
      {error ? (
        <div role="alert" className="flex items-center gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs text-destructive">
          <AlertTriangle className="size-4 shrink-0" />
          <span>{error}</span>
        </div>
      ) : loading && !points ? (
        <div role="status" className="flex items-center gap-2 rounded-xl border bg-card px-4 py-6 text-xs text-muted-foreground shadow-xs">
          <Loader2 className="size-4 animate-spin text-primary" />
          <span>正在加载趋势…</span>
        </div>
      ) : (
        <div className="grid gap-3 xl:grid-cols-2">
          {charts.map(({ title, series }) => {
            const hasValues = rows.some((row) => series.some(({ key }) => row[key] != null))
            const rightAxis = series.find(({ axis }) => axis === "right")
            const singleSample = rows.length === 1
            return (
              <article key={title} className="min-w-0 space-y-2.5 rounded-xl border bg-card p-4 shadow-xs">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <h3 className="text-xs font-semibold tracking-tight text-foreground">{title}</h3>
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground tabular-nums">
                    {series.map(({ key, label, unit, color }) => {
                      const latest = latestSeriesValue(rows, key)
                      return (
                        <span key={key} className="inline-flex items-center gap-1.5">
                          <span aria-hidden="true" className="size-2 rounded-full" style={{ backgroundColor: color }} />
                          <span>{label}</span>
                          {latest != null && (
                            <strong className="font-semibold text-foreground">
                              {decimal(latest)}{unit}
                            </strong>
                          )}
                        </span>
                      )
                    })}
                  </div>
                </div>
                {title === "全站实时并发" && unverified > 0 && (
                  <p className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                    <FieldQualityBadge quality="unverified_zero" /> {unverified} 个样本已留空
                  </p>
                )}
                {hasValues ? (
                  <div className="h-52">
                    <ResponsiveContainer width="100%" height="100%">
                      <LineChart data={rows} margin={{ top: 6, right: 6, left: -6, bottom: 0 }}>
                        <CartesianGrid stroke="var(--border)" strokeDasharray="3 3" vertical={false} />
                        <XAxis
                          dataKey="time"
                          type="number"
                          scale="time"
                          axisLine={false}
                          tickLine={false}
                          domain={singleSample ? [rows[0].time - 60_000, rows[0].time + 60_000] : ["dataMin", "dataMax"]}
                          ticks={singleSample ? [rows[0].time] : undefined}
                          tickFormatter={(value: number) => (range === "7d" || range === "14d" ? dateTime : shortTime)(new Date(value).toISOString())}
                          tick={{ fill: "var(--muted-foreground)", fontSize: 10 }}
                          minTickGap={24}
                        />
                        <YAxis
                          yAxisId="left"
                          width={52}
                          axisLine={false}
                          tickLine={false}
                          unit={series[0].unit === "%" ? "%" : undefined}
                          tick={{ fill: "var(--muted-foreground)", fontSize: 10 }}
                        />
                        {rightAxis && (
                          <YAxis
                            yAxisId="right"
                            orientation="right"
                            width={38}
                            axisLine={false}
                            tickLine={false}
                            unit={rightAxis.unit === "%" ? "%" : undefined}
                            tick={{ fill: "var(--muted-foreground)", fontSize: 10 }}
                          />
                        )}
                        <Tooltip content={<ChartTooltip series={series} />} filterNull={false} />
                        {series.map(({ key, color, axis }) => {
                          const sampleCount = rows.filter((row) => row[key] != null).length
                          return (
                            <Line
                              key={key}
                              dataKey={key}
                              yAxisId={axis ?? "left"}
                              stroke={color}
                              strokeWidth={2}
                              dot={sampleCount <= 30 ? { r: 2, strokeWidth: 0, fill: color } : false}
                              activeDot={{ r: 4, strokeWidth: 2, stroke: "var(--background)" }}
                              connectNulls={false}
                              isAnimationActive={false}
                            />
                          )
                        })}
                      </LineChart>
                    </ResponsiveContainer>
                  </div>
                ) : (
                  <div className="grid h-52 place-items-center rounded-lg border border-dashed bg-muted/15 text-xs text-muted-foreground">
                    当前范围内暂无可信样本
                  </div>
                )}
              </article>
            )
          })}
        </div>
      )}
    </section>
  )
}
