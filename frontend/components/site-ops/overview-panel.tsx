import type { ReactNode } from "react"
import {
  Activity,
  Clock3,
  Cpu,
  Database,
  Gauge,
  HardDrive,
  HeartPulse,
  Layers,
  ShieldCheck,
  Workflow,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { decimal, formatDurationMS, fullDateTime } from "@/lib/format"
import type { SiteOpsFieldQualityState, SiteOpsOverviewResponse } from "@/lib/site-ops-types"
import { FieldQualityBadge, MetricNote, MetricValue } from "./quality-badge"

function KpiCard({
  label,
  note,
  icon,
  tone = "default",
  value,
  sub,
  extra,
}: {
  label: string
  note?: string
  icon: ReactNode
  tone?: "default" | "good" | "warn" | "danger"
  value: ReactNode
  sub?: ReactNode
  extra?: ReactNode
}) {
  const iconTone =
    tone === "good"
      ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
      : tone === "warn"
        ? "bg-amber-500/10 text-amber-600 dark:text-amber-400"
        : tone === "danger"
          ? "bg-destructive/10 text-destructive"
          : "bg-primary/10 text-primary"

  return (
    <div className="flex flex-col justify-between gap-2 rounded-xl border bg-card p-4 shadow-xs transition-colors hover:border-border/80">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1 text-xs font-medium text-muted-foreground">
          <span>{label}</span>
          {note && <MetricNote label={label}>{note}</MetricNote>}
        </div>
        <span className={`flex size-7 shrink-0 items-center justify-center rounded-lg ${iconTone}`}>
          {icon}
        </span>
      </div>
      <div className="space-y-1.5">
        <div className="text-xl font-semibold tracking-tight tabular-nums">{value}</div>
        {extra}
        {sub && <div className="text-[11px] leading-relaxed text-muted-foreground tabular-nums">{sub}</div>}
      </div>
    </div>
  )
}

function formatUptime(seconds: number) {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor(seconds / 3600) % 24
  const minutes = Math.floor(seconds / 60) % 60
  return days > 0
    ? `${days}天 ${hours}小时`
    : hours > 0
      ? `${hours}小时 ${minutes}分`
      : minutes > 0
        ? `${minutes}分钟`
        : `${seconds}秒`
}

export function OverviewPanel({
  overview,
  onOpenOpsErrors,
}: {
  overview: SiteOpsOverviewResponse
  onOpenOpsErrors?: () => void
}) {
  const snapshot = overview.latest
  if (!snapshot) {
    return (
      <div className="rounded-xl border border-dashed bg-muted/15 px-4 py-8 text-center text-xs text-muted-foreground">
        暂无实时采样数据。
      </div>
    )
  }

  const ops: SiteOpsFieldQualityState = snapshot.field_quality?.ops_overview ?? "unavailable"
  const infra: SiteOpsFieldQualityState = snapshot.field_quality?.infra_metrics ?? "unavailable"
  const availability: SiteOpsFieldQualityState =
    snapshot.field_quality?.account_availability ?? "unavailable"
  const conc: SiteOpsFieldQualityState =
    snapshot.conc_trust_state || snapshot.field_quality?.concurrency || "unavailable"

  const redisActive =
    snapshot.redis_conn_total != null &&
    snapshot.redis_conn_idle != null &&
    snapshot.redis_conn_total >= snapshot.redis_conn_idle
      ? snapshot.redis_conn_total - snapshot.redis_conn_idle
      : null
  const heartbeats = snapshot.job_heartbeats ?? []
  const okJobs = heartbeats.filter((j) => !j.has_error && j.status === "ok").length
  const abnormalAccounts =
    (snapshot.accounts_error ?? 0) +
    (snapshot.accounts_rate_limited ?? 0) +
    (snapshot.accounts_overloaded ?? 0)

  const healthTone =
    ops !== "trusted" || snapshot.health_score == null
      ? "default"
      : snapshot.health_score >= 90
        ? "good"
        : snapshot.health_score >= 70
          ? "warn"
          : "danger"

  const slaTone =
    ops !== "trusted" || snapshot.sla_percent_1h == null
      ? "default"
      : snapshot.sla_percent_1h >= 99
        ? "good"
        : snapshot.sla_percent_1h >= 95
          ? "warn"
          : "danger"

  const concLoadPct =
    conc === "trusted" && snapshot.conc_load_percent != null && Number.isFinite(snapshot.conc_load_percent)
      ? Math.min(100, Math.max(0, snapshot.conc_load_percent))
      : null
  const concTone =
    concLoadPct == null
      ? "default"
      : concLoadPct >= 90
        ? "danger"
        : concLoadPct >= 75
          ? "warn"
          : "good"

  return (
    <div className="space-y-3">
      {/* 4 个核心运行指标 */}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <KpiCard
          label="综合健康分"
          icon={<HeartPulse className="size-4" />}
          tone={healthTone}
          value={
            <span
              className={
                healthTone === "good"
                  ? "text-emerald-600 dark:text-emerald-400"
                  : healthTone === "warn"
                    ? "text-amber-600 dark:text-amber-400"
                    : healthTone === "danger"
                      ? "text-destructive"
                      : undefined
              }
            >
              <MetricValue value={snapshot.health_score} quality={ops} />
            </span>
          }
          sub={
            availability === "trusted" ? (
              <span>
                可用账号{" "}
                <MetricValue value={snapshot.accounts_ops_available} quality={availability} /> /{" "}
                <MetricValue value={snapshot.accounts_total} quality={availability} />
                {abnormalAccounts > 0 ? (
                  <span className="font-medium text-amber-700 dark:text-amber-300">
                    {" "}· 异常 {abnormalAccounts}
                  </span>
                ) : null}
                {snapshot.uptime_seconds != null
                  ? ` · 运行 ${formatUptime(snapshot.uptime_seconds)}`
                  : ""}
              </span>
            ) : (
              <span>
                可用账号 —
                {snapshot.uptime_seconds != null
                  ? ` · 运行 ${formatUptime(snapshot.uptime_seconds)}`
                  : " · 等待可信账号采样"}
              </span>
            )
          }
        />

        <KpiCard
          label="近 1 小时可用率"
          note={overview.sla_denominator_note}
          icon={<ShieldCheck className="size-4" />}
          tone={slaTone}
          value={
            <span
              className={
                slaTone === "good"
                  ? "text-emerald-600 dark:text-emerald-400"
                  : slaTone === "warn"
                    ? "text-amber-600 dark:text-amber-400"
                    : slaTone === "danger"
                      ? "text-destructive"
                      : undefined
              }
            >
              <MetricValue value={snapshot.sla_percent_1h} quality={ops} unit="%" />
            </span>
          }
          sub={
            ops === "trusted" ? (
              <div className="space-y-1">
                <div>
                  请求 <MetricValue value={snapshot.req_total_1h} quality={ops} /> · 错误{" "}
                  <MetricValue value={snapshot.err_total_1h} quality={ops} />
                  {(snapshot.upstream_429_1h ?? 0) > 0 ? ` · 429 ${snapshot.upstream_429_1h}` : ""}
                  {(snapshot.upstream_529_1h ?? 0) > 0 ? ` · 529 ${snapshot.upstream_529_1h}` : ""}
                </div>
                <div className="flex flex-wrap items-center justify-between gap-1.5">
                  <span>
                    上游错误率{" "}
                    <span
                      className={
                        (snapshot.upstream_error_rate_percent_1h ?? 0) >= 5
                          ? "font-semibold text-destructive"
                          : (snapshot.upstream_error_rate_percent_1h ?? 0) > 0
                            ? "font-semibold text-amber-600 dark:text-amber-400"
                            : "font-medium text-foreground"
                      }
                    >
                      {snapshot.upstream_error_rate_percent_1h != null
                        ? `${snapshot.upstream_error_rate_percent_1h.toFixed(2)}%`
                        : "—"}
                    </span>
                    {snapshot.upstream_err_excl_429_529_1h != null
                      ? `（非限流 ${snapshot.upstream_err_excl_429_529_1h}）`
                      : ""}
                  </span>
                  {onOpenOpsErrors && (
                    <button
                      type="button"
                      onClick={onOpenOpsErrors}
                      className="font-medium text-primary hover:underline"
                    >
                      明细
                    </button>
                  )}
                </div>
              </div>
            ) : (
              <span>等待可信请求统计</span>
            )
          }
        />

        <KpiCard
          label="P95 响应耗时"
          icon={<Gauge className="size-4" />}
          value={
            <MetricValue
              value={snapshot.duration_p95_ms}
              quality={ops}
              format={formatDurationMS}
            />
          }
          sub={
            ops === "trusted" || infra === "trusted" ? (
              <span>
                首字{" "}
                {ops === "trusted" ? (
                  <MetricValue value={snapshot.ttft_p95_ms} quality={ops} format={formatDurationMS} />
                ) : (
                  "—"
                )}{" "}
                · 近1分切号{" "}
                {infra === "trusted" ? (
                  <MetricValue value={snapshot.account_switch_count_1m} quality={infra} />
                ) : (
                  "—"
                )}
              </span>
            ) : (
              <span>等待可信延迟采样</span>
            )
          }
        />

        <KpiCard
          label="全站实时并发"
          note="全站按实例与账号去重统计"
          icon={<Activity className="size-4" />}
          tone={concTone}
          value={
            conc === "trusted" ? (
              <span>
                <MetricValue value={snapshot.conc_used} />{" "}
                <span className="text-sm font-normal text-muted-foreground">
                  / <MetricValue value={snapshot.conc_max} />
                </span>
              </span>
            ) : (
              <FieldQualityBadge quality={conc} reason={snapshot.conc_trust_reason} />
            )
          }
          extra={
            concLoadPct != null ? (
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                <div
                  className={`h-full rounded-full transition-all ${
                    concTone === "danger"
                      ? "bg-destructive"
                      : concTone === "warn"
                        ? "bg-amber-500"
                        : "bg-primary"
                  }`}
                  style={{ width: `${Math.max(concLoadPct > 0 ? 3 : 0, concLoadPct)}%` }}
                />
              </div>
            ) : null
          }
          sub={
            conc === "trusted" ? (
              <span>
                负载{" "}
                {snapshot.conc_load_percent != null
                  ? `${decimal(snapshot.conc_load_percent, 1)}%`
                  : "—"}
                {" · "}排队 <MetricValue value={snapshot.conc_waiting} />
                {snapshot.qps_current != null ? ` · QPS ${decimal(snapshot.qps_current, 1)}` : ""}
              </span>
            ) : (
              <span>等待可信并发采样</span>
            )
          }
        />
      </div>

      {/* 服务器与中间件资源条 */}
      <div className="flex flex-wrap items-center gap-2 rounded-xl border bg-card p-3 text-xs shadow-xs tabular-nums">
        <div className="inline-flex items-center gap-1.5 rounded-lg border bg-muted/30 px-2.5 py-1.5">
          <Cpu className="size-3.5 text-muted-foreground" />
          <span className="text-muted-foreground">CPU</span>
          <strong className="font-semibold text-foreground">
            <MetricValue value={snapshot.cpu_percent} quality={infra} unit="%" />
          </strong>
        </div>

        <div className="inline-flex items-center gap-1.5 rounded-lg border bg-muted/30 px-2.5 py-1.5">
          <HardDrive className="size-3.5 text-muted-foreground" />
          <span className="text-muted-foreground">内存</span>
          <strong className="font-semibold text-foreground">
            <MetricValue value={snapshot.mem_percent} quality={infra} unit="%" />
          </strong>
          {snapshot.mem_used_mb != null && infra === "trusted" ? (
            <span className="text-muted-foreground">· {snapshot.mem_used_mb} MB</span>
          ) : null}
        </div>

        <div className="inline-flex items-center gap-1.5 rounded-lg border bg-muted/30 px-2.5 py-1.5">
          <span
            className={`size-2 rounded-full ${
              infra === "trusted" && snapshot.db_ok === true
                ? "bg-emerald-500"
                : infra === "trusted" && snapshot.db_ok === false
                  ? "bg-destructive"
                  : "bg-muted-foreground"
            }`}
          />
          <Database className="size-3.5 text-muted-foreground" />
          <span className="text-muted-foreground">数据库</span>
          {infra === "trusted" ? (
            <span className="font-medium text-foreground">
              <MetricValue value={snapshot.db_conn_active} quality={infra} /> /{" "}
              <MetricValue value={snapshot.db_max_open_conns} quality={infra} />
            </span>
          ) : (
            <FieldQualityBadge quality={infra} />
          )}
        </div>

        <div className="inline-flex items-center gap-1.5 rounded-lg border bg-muted/30 px-2.5 py-1.5">
          <span
            className={`size-2 rounded-full ${
              infra === "trusted" && snapshot.redis_ok === true
                ? "bg-emerald-500"
                : infra === "trusted" && snapshot.redis_ok === false
                  ? "bg-destructive"
                  : "bg-muted-foreground"
            }`}
          />
          <Layers className="size-3.5 text-muted-foreground" />
          <span className="text-muted-foreground">Redis</span>
          {infra === "trusted" ? (
            <span className="font-medium text-foreground">
              <MetricValue value={redisActive} quality={infra} /> /{" "}
              <MetricValue value={snapshot.redis_pool_size} quality={infra} />
            </span>
          ) : (
            <FieldQualityBadge quality={infra} />
          )}
        </div>

        {heartbeats.length > 0 && ops === "trusted" && (
          <div className="inline-flex flex-wrap items-center gap-1.5 rounded-lg border bg-muted/30 px-2.5 py-1.5">
            <span
              className={`size-2 rounded-full ${
                okJobs === heartbeats.length ? "bg-emerald-500" : "bg-amber-500"
              }`}
            />
            <Workflow className="size-3.5 text-muted-foreground" />
            <span className="text-muted-foreground">后台任务</span>
            <span className="inline-flex flex-wrap items-center gap-1 font-medium text-foreground">
              {okJobs} / {heartbeats.length} 正常
              {okJobs < heartbeats.length &&
                heartbeats
                  .filter((j) => j.has_error || j.status !== "ok")
                  .map((j) => (
                    <Badge
                      key={j.job_name}
                      variant="destructive"
                      className="h-4 px-1.5 text-[10px]"
                      title={j.error_summary || `最近运行 ${fullDateTime(j.last_run_at)}`}
                    >
                      {j.job_name}
                    </Badge>
                  ))}
            </span>
          </div>
        )}

        <span className="ml-auto inline-flex items-center gap-1 text-[11px] text-muted-foreground">
          <Clock3 className="size-3" />
          采样于 {fullDateTime(snapshot.system_metrics_at || snapshot.observed_at)}
        </span>
      </div>
    </div>
  )
}
