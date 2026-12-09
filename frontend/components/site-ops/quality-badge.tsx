import { Info } from "lucide-react"
import type { ReactNode } from "react"
import { Badge } from "@/components/ui/badge"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { decimal } from "@/lib/format"
import type {
  SiteOpsCapabilityState,
  SiteOpsFieldQualityState,
  SiteOpsInstanceStatus,
} from "@/lib/site-ops-types"

const qualityLabels: Record<SiteOpsFieldQualityState, [string, string]> = {
  trusted: ["已证实", "采集端已验证该数据域"],
  unverified_zero: ["未证实零值", "实时计数未证实，无法判断当前负载"],
  stale: ["已过期", "最近一次可信采样已超过有效时限"],
  disabled: ["Ops 已关闭", "站点未启用此 Ops 数据域"],
  unauthorized: ["未授权", "当前凭据无法访问此数据域"],
  unavailable: ["无数据", "暂无可用样本"],
}

const statusLabels: Record<SiteOpsInstanceStatus, [string, string, string]> = {
  online: [
    "在线",
    "bg-emerald-500",
    "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  ],
  degraded: [
    "降级",
    "bg-amber-500",
    "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  ],
  offline: [
    "离线",
    "bg-destructive dark:bg-red-400",
    "border-destructive/40 bg-destructive/10 text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300",
  ],
  auth_error: [
    "鉴权异常",
    "bg-destructive dark:bg-red-400",
    "border-destructive/40 bg-destructive/10 text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300",
  ],
  paused_no_auth: [
    "已暂停",
    "bg-muted-foreground",
    "border-border bg-muted/60 text-muted-foreground",
  ],
  pending: [
    "待观测",
    "bg-muted-foreground",
    "border-border bg-muted/50 text-muted-foreground",
  ],
}

const capabilityMeta: Record<SiteOpsCapabilityState, [string, string]> = {
  supported: [
    "支持",
    "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  ],
  forbidden: [
    "未授权",
    "border-destructive/40 bg-destructive/10 text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300",
  ],
  ops_disabled: [
    "Ops 已关闭",
    "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  ],
  unsupported: [
    "不支持",
    "border-border bg-muted/60 text-muted-foreground",
  ],
  error: [
    "探测异常",
    "border-destructive/40 bg-destructive/10 text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300",
  ],
  unknown: [
    "待探测",
    "border-border bg-muted/50 text-muted-foreground",
  ],
}

export function MetricNote({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          aria-label={label}
          className="inline-flex items-center justify-center rounded-full text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Info className="size-3.5" />
        </button>
      </TooltipTrigger>
      <TooltipContent className="max-w-xs">{children}</TooltipContent>
    </Tooltip>
  )
}

export function FieldQualityBadge({
  quality = "unavailable",
  reason,
  showTrusted = false,
}: {
  quality?: SiteOpsFieldQualityState
  reason?: string
  showTrusted?: boolean
}) {
  if (quality === "trusted" && !showTrusted) return null
  const [label, description] = qualityLabels[quality] ?? qualityLabels.unavailable
  const toneClass =
    quality === "trusted"
      ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
      : quality === "unverified_zero" || quality === "stale"
        ? "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
        : quality === "unauthorized"
          ? "border-destructive/40 bg-destructive/10 text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300"
          : "border-border bg-muted/50 text-muted-foreground"
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge tabIndex={0} variant="outline" className={`text-xs font-medium ${toneClass}`}>
          {label}
        </Badge>
      </TooltipTrigger>
      <TooltipContent className="max-w-xs text-xs">{reason || description}</TooltipContent>
    </Tooltip>
  )
}

export function instanceStatusDotClass(status: SiteOpsInstanceStatus): string {
  return (statusLabels[status] ?? statusLabels.pending)[1]
}

export function InstanceStatusBadge({ status }: { status: SiteOpsInstanceStatus }) {
  const [label, dotColor, badgeClass] = statusLabels[status] ?? statusLabels.pending
  return (
    <Badge variant="outline" className={`gap-1.5 text-xs font-medium ${badgeClass}`}>
      <span aria-hidden="true" className={`size-1.5 rounded-full ${dotColor}`} />
      {label}
    </Badge>
  )
}

export function CapabilityStateBadge({ state }: { state: SiteOpsCapabilityState }) {
  const [label, badgeClass] = capabilityMeta[state] ?? capabilityMeta.unknown
  return (
    <Badge variant="outline" className={`text-xs font-medium ${badgeClass}`}>
      {label}
    </Badge>
  )
}

export function MetricValue({
  value,
  quality = "trusted",
  reason,
  format = decimal,
  unit,
}: {
  value?: number | null
  quality?: SiteOpsFieldQualityState
  reason?: string
  format?: (value: number) => string
  unit?: string
}) {
  if (quality !== "trusted") return <FieldQualityBadge quality={quality} reason={reason} />
  if (value == null || !Number.isFinite(value)) return <FieldQualityBadge reason={reason} />
  return <span className="tabular-nums">{format(value)}{unit}</span>
}
