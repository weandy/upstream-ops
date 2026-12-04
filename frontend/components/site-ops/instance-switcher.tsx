import {
  Activity,
  ChevronRight,
  Clock3,
  Globe,
  HeartPulse,
  PauseCircle,
  PencilLine,
  Plus,
  RefreshCw,
  Server,
  ShieldCheck,
  Tag,
  Trash2,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { TabsList, TabsTrigger } from "@/components/ui/tabs"
import { decimal, fullDateTime } from "@/lib/format"
import type { SiteOpsInstanceSummaryItem, SiteOpsInstanceView } from "@/lib/site-ops-types"
import { InstanceStatusBadge, MetricValue } from "./quality-badge"

function displayHost(rawUrl: string): string {
  try {
    return new URL(rawUrl).host
  } catch {
    return rawUrl
  }
}

export function InstanceSwitcher({
  instances, summaries, selected, readOnly, busy, onAdd, onEdit, onDelete, onDiagnose, onRefresh,
}: {
  instances: SiteOpsInstanceView[]
  summaries: SiteOpsInstanceSummaryItem[]
  selected: SiteOpsInstanceView
  readOnly: boolean
  busy: boolean
  onAdd: () => void
  onEdit: () => void
  onDelete: () => void
  onDiagnose: () => void
  onRefresh: () => void
}) {
  const summary = summaries.find((item) => item.id === selected.id)
  const host = displayHost(selected.base_url)

  return (
    <section
      aria-label="站点实例"
      className="overflow-hidden rounded-xl border bg-card shadow-xs"
    >
      {instances.length > 1 && (
        <div className="border-b bg-muted/25 px-3.5 py-2.5">
          <TabsList
            aria-label="切换站点"
            className="h-auto w-full flex-wrap justify-start gap-1.5 bg-transparent p-0"
          >
            {instances.map((instance) => {
              const item = summaries.find((entry) => entry.id === instance.id)
              const active = instance.id === selected.id
              return (
                <TabsTrigger
                  key={instance.id}
                  value={String(instance.id)}
                  className={`h-auto flex-wrap gap-2 rounded-lg border px-3 py-1.5 text-xs transition-all ${
                    active
                      ? "border-primary/35 bg-background text-foreground shadow-xs"
                      : "border-transparent bg-transparent text-muted-foreground hover:border-border/70 hover:bg-background/60 hover:text-foreground"
                  }`}
                >
                  <span className="font-medium">{instance.name}</span>
                  <InstanceStatusBadge status={instance.last_status} />
                  <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                    QPS {item?.qps_current != null && Number.isFinite(item.qps_current) ? decimal(item.qps_current) : "—"}
                  </span>
                </TabsTrigger>
              )
            })}
          </TabsList>
        </div>
      )}

      {/* 当前选中实例身份与操作栏 */}
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
        <div className="flex min-w-0 items-center gap-3">
          <div className="flex size-9 shrink-0 items-center justify-center rounded-lg border bg-primary/10 text-primary">
            <Server className="size-4" />
          </div>
          <div className="min-w-0 space-y-0.5">
            <div className="flex flex-wrap items-center gap-2">
              <h2 id="site-ops-selected-name" className="truncate text-sm font-semibold tracking-tight sm:text-base">
                {selected.name}
              </h2>
              <InstanceStatusBadge status={selected.last_status} />
              {!selected.enabled && (
                <Badge variant="outline" className="gap-1 border-amber-500/40 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-300">
                  <PauseCircle className="size-3" />
                  轮询已关闭
                </Badge>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
              <span className="inline-flex items-center gap-1 font-mono" title={selected.base_url}>
                <Globe className="size-3 shrink-0 opacity-70" />
                {host}
              </span>
              {selected.slug && (
                <span className="font-mono text-[11px] opacity-80">· {selected.slug}</span>
              )}
            </div>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" disabled={readOnly || busy} onClick={onEdit}>
            <PencilLine className="size-3.5" />
            编辑
          </Button>
          <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" onClick={onDiagnose}>
            <Activity className="size-3.5" />
            能力诊断
          </Button>
          <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" disabled={readOnly || busy} onClick={onRefresh}>
            <RefreshCw className={`size-3.5 ${busy ? "animate-spin" : ""}`} />
            立即刷新
          </Button>
          <Button size="sm" className="h-8 gap-1.5 text-xs" disabled={readOnly} onClick={onAdd}>
            <Plus className="size-3.5" />
            添加站点
          </Button>
          <Button
            variant="ghost"
            size="sm"
            className="h-8 gap-1 px-2 text-xs text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
            disabled={readOnly || busy}
            onClick={onDelete}
          >
            <Trash2 className="size-3.5" />
            删除
          </Button>
        </div>
      </div>

      {/* 紧凑遥测元信息条 */}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t bg-muted/20 px-4 py-2 text-xs text-muted-foreground tabular-nums">
        <span className="inline-flex items-center gap-1.5">
          <HeartPulse className="size-3.5 text-muted-foreground/80" />
          <span>健康分</span>
          <strong className="font-semibold text-foreground">
            <MetricValue value={summary?.health_score} />
          </strong>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <Tag className="size-3.5 text-muted-foreground/80" />
          <span>版本</span>
          <span className="font-mono text-foreground">{selected.last_version || "无数据"}</span>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <Clock3 className="size-3.5 text-muted-foreground/80" />
          <span>观测</span>
          <span>{fullDateTime(selected.last_observed_at)}</span>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <ShieldCheck className="size-3.5 text-muted-foreground/80" />
          <span>验证</span>
          <span>{fullDateTime(selected.last_verified_at)}</span>
        </span>
      </div>

      {instances.length > 1 && (
        <details className="group border-t bg-muted/10 px-4 py-2.5">
          <summary className="flex cursor-pointer list-none items-center gap-1.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground">
            <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
            <span>全部实例对比（{instances.length}）</span>
          </summary>
          <div className="mt-3 grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
            {instances.map((instance) => {
              const item = summaries.find((entry) => entry.id === instance.id)
              const active = instance.id === selected.id
              return (
                <div
                  key={instance.id}
                  className={`space-y-2.5 rounded-lg border bg-card p-3 text-xs transition-colors ${
                    active ? "border-primary/40 ring-1 ring-primary/15" : ""
                  }`}
                >
                  <div className="flex flex-wrap items-center justify-between gap-1.5">
                    <strong className="truncate font-semibold">{instance.name}</strong>
                    <InstanceStatusBadge status={instance.last_status} />
                  </div>
                  <div className="grid grid-cols-2 gap-2 text-[11px] tabular-nums">
                    <div className="rounded-md bg-muted/35 px-2 py-1.5">
                      <div className="text-muted-foreground">健康分</div>
                      <div className="mt-0.5 font-semibold text-foreground">
                        <MetricValue value={item?.health_score} />
                      </div>
                    </div>
                    <div className="rounded-md bg-muted/35 px-2 py-1.5">
                      <div className="text-muted-foreground">近 1h SLA</div>
                      <div className="mt-0.5 font-semibold text-foreground">
                        <MetricValue value={item?.sla_percent_1h} unit="%" />
                      </div>
                    </div>
                    <div className="rounded-md bg-muted/35 px-2 py-1.5">
                      <div className="text-muted-foreground">QPS</div>
                      <div className="mt-0.5 font-semibold text-foreground">
                        <MetricValue value={item?.qps_current} />
                      </div>
                    </div>
                    <div className="rounded-md bg-muted/35 px-2 py-1.5">
                      <div className="text-muted-foreground">去重并发</div>
                      <div className="mt-0.5 font-semibold text-foreground">
                        <MetricValue value={item?.conc_used} quality={item?.conc_trust_state} />
                      </div>
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        </details>
      )}
    </section>
  )
}
