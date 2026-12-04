import { Activity, AlertTriangle, CheckCircle2, Globe, RefreshCw, ShieldAlert } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { fullDateTime } from "@/lib/format"
import type { SiteOpsInstanceView, SiteOpsProbeReport } from "@/lib/site-ops-types"
import { CapabilityStateBadge } from "./quality-badge"

export function CapabilityDrawer({
  instance, report, busy, probeDisabled, error, onClose, onProbe,
}: {
  instance: SiteOpsInstanceView
  report?: SiteOpsProbeReport
  busy: boolean
  probeDisabled: boolean
  error?: string
  onClose: () => void
  onProbe: () => void
}) {
  const endpoints = Object.entries(report?.capabilities ?? instance.capabilities ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
  const reachability = report?.reachability ?? instance.last_reachability
  const supportedCount = endpoints.filter(([, cap]) => cap.state === "supported").length
  const issueCount = endpoints.filter(([, cap]) => cap.state === "forbidden" || cap.state === "error").length

  return (
    <Sheet open onOpenChange={(open) => { if (!open) onClose() }}>
      <SheetContent className="w-full gap-0 sm:max-w-xl">
        <SheetHeader className="border-b bg-muted/20 pr-12">
          <div className="flex items-start gap-2.5">
            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg border bg-primary/10 text-primary">
              <Activity className="size-4" />
            </div>
            <div className="min-w-0">
              <SheetTitle className="text-base">能力诊断</SheetTitle>
              <SheetDescription className="mt-0.5 truncate font-mono text-xs">
                {instance.name} · {instance.base_url}
              </SheetDescription>
            </div>
          </div>
        </SheetHeader>
        <div className="min-h-0 flex-1 space-y-3.5 overflow-y-auto p-4">
          <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border bg-muted/25 p-3">
            <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-1.5 text-xs">
                <Badge
                  variant="outline"
                  className={
                    reachability === "reachable"
                      ? "gap-1 border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                      : reachability === "unreachable"
                        ? "gap-1 border-destructive/40 bg-destructive/10 text-destructive"
                        : "gap-1 text-muted-foreground"
                  }
                >
                  <Globe className="size-3" />
                  HTTP {reachability === "reachable" ? "可达" : reachability === "unreachable" ? "不可达" : "待验证"}
                </Badge>
                {endpoints.length > 0 && (
                  <>
                    <Badge variant="outline" className="gap-1 border-emerald-500/30 bg-emerald-500/10 text-[11px] text-emerald-700 tabular-nums dark:text-emerald-300">
                      <CheckCircle2 className="size-3" />
                      支持 {supportedCount}/{endpoints.length}
                    </Badge>
                    {issueCount > 0 && (
                      <Badge variant="outline" className="gap-1 border-destructive/40 bg-destructive/10 text-[11px] text-destructive tabular-nums">
                        <ShieldAlert className="size-3" />
                        受限/异常 {issueCount}
                      </Badge>
                    )}
                  </>
                )}
              </div>
              {report && (
                <div className="text-[11px] text-muted-foreground tabular-nums">
                  最近探测：{fullDateTime(report.probed_at)}
                </div>
              )}
            </div>
            <Button size="sm" variant="outline" className="h-8 gap-1.5 text-xs" disabled={probeDisabled || busy} onClick={onProbe}>
              <RefreshCw className={`size-3.5 ${busy ? "animate-spin" : ""}`} />
              {busy ? "探测中…" : endpoints.length ? "重新探测" : "能力探测"}
            </Button>
          </div>

          {error && (
            <div role="alert" className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/10 px-3 py-2.5 text-xs text-destructive">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {endpoints.length === 0 ? (
            <div className="rounded-xl border border-dashed bg-muted/15 px-4 py-8 text-center text-xs text-muted-foreground">
              暂无端点探测记录，点击上方「能力探测」立即检测站点接口支持情况。
            </div>
          ) : (
            <div className="space-y-2.5">
              {endpoints.map(([endpoint, capability]) => (
                <article key={endpoint} className="space-y-2.5 rounded-xl border bg-card p-3.5 shadow-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <code className="min-w-0 break-all rounded-md bg-muted/60 px-2 py-0.5 font-mono text-xs font-medium">
                      {endpoint}
                    </code>
                    <CapabilityStateBadge state={capability.state} />
                  </div>
                  <dl className="grid grid-cols-3 gap-2 text-[11px]">
                    <div className="rounded-lg bg-muted/30 px-2.5 py-1.5">
                      <dt className="text-muted-foreground">HTTP 状态</dt>
                      <dd className="mt-0.5 font-mono font-medium text-foreground tabular-nums">
                        {capability.http_status || "无数据"}
                      </dd>
                    </div>
                    <div className="rounded-lg bg-muted/30 px-2.5 py-1.5">
                      <dt className="text-muted-foreground">回退目标</dt>
                      <dd className="mt-0.5 truncate font-mono font-medium text-foreground" title={capability.fallback_target || "—"}>
                        {capability.fallback_target || "—"}
                      </dd>
                    </div>
                    <div className="rounded-lg bg-muted/30 px-2.5 py-1.5">
                      <dt className="text-muted-foreground">探测时间</dt>
                      <dd className="mt-0.5 font-medium text-foreground tabular-nums">
                        {fullDateTime(capability.checked_at)}
                      </dd>
                    </div>
                  </dl>
                  {capability.reason && (
                    <p className="rounded-lg border border-border/60 bg-muted/20 px-2.5 py-1.5 text-xs break-words text-muted-foreground">
                      {capability.reason}
                    </p>
                  )}
                </article>
              ))}
            </div>
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}
