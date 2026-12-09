import { CircleCheck, CircleHelp, CircleX, TriangleAlert } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { decimal, formatBeijingTime } from "@/lib/format"
import type {
  SiteOpsAnalyticsChannelResponse,
  SiteOpsAnalyticsConfig,
  SiteOpsAnalyticsLightsResponse,
  SiteOpsAnalyticsRiskControlLampView,
  SiteOpsAnalyticsSafetyLightLevel,
  SiteOpsCapabilityState,
  SiteOpsFieldQualityState,
} from "@/lib/site-ops-types"

/** 统一北京时间格式化（保留 analyticsTime 导出以兼容其它面板复用）。 */
export function analyticsTime(iso?: string | null) {
  return formatBeijingTime(iso)
}

const levels = {
  green: [CircleCheck, "正常", "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"],
  amber: [TriangleAlert, "预警", "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"],
  red: [CircleX, "异常", "border-destructive/40 bg-destructive/10 text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300"],
  unknown: [CircleHelp, "待确认", "border-border bg-muted/40 text-muted-foreground"],
} as const

function riskLevel(risk?: SiteOpsAnalyticsRiskControlLampView): SiteOpsAnalyticsSafetyLightLevel {
  if (!risk || !risk.enabled || !risk.risk_control_enabled) return "unknown"
  if (risk.level !== "green") return risk.level
  const required = [
    risk.dropped,
    risk.errors,
    risk.processed,
    risk.queue_usage_percent,
    risk.pre_block_avg_latency_ms,
    risk.pre_block_checked,
    risk.pre_block_errors,
  ]
  if (risk.pre_block_checked) required.push(risk.pre_block_api_key_available_count)
  return required.every((v) => v !== null && Number.isFinite(v)) ? "green" : "unknown"
}

function channelCapsuleMeta(state?: SiteOpsCapabilityState): {
  level: SiteOpsAnalyticsSafetyLightLevel
  quality: SiteOpsFieldQualityState
  detail: string
  hint: string
} {
  switch (state) {
    case "supported":
      return {
        level: "green",
        quality: "trusted",
        detail: "正常",
        hint: "通道监控接口支持正常",
      }
    case "ops_disabled":
      return {
        level: "amber",
        quality: "disabled",
        detail: "未开启",
        hint: "站点未启用通道监控 Ops 数据域",
      }
    case "forbidden":
      return {
        level: "red",
        quality: "unauthorized",
        detail: "未授权",
        hint: "当前凭据无通道监控权限",
      }
    case "error":
      return {
        level: "red",
        quality: "trusted",
        detail: "异常",
        hint: "通道监控探测异常",
      }
    case "unsupported":
      return {
        level: "unknown",
        quality: "unavailable",
        detail: "不支持",
        hint: "目标站点版本不支持通道监控",
      }
    default:
      return {
        level: "unknown",
        quality: "unavailable",
        detail: "待检测",
        hint: "尚未探测通道监控能力",
      }
  }
}

function StatusPill({
  title,
  level,
  quality,
  detail,
  tooltip,
  disabled,
  onClick,
}: {
  title: string
  level: SiteOpsAnalyticsSafetyLightLevel
  quality?: SiteOpsFieldQualityState
  detail?: string
  tooltip: string
  disabled?: boolean
  onClick?: () => void
}) {
  const effective: SiteOpsAnalyticsSafetyLightLevel =
    quality === "trusted" ? level : quality === "unauthorized" ? "red" : quality === "disabled" ? "amber" : "unknown"
  const [Icon, stateLabel, cls] = levels[effective]
  const suffix =
    detail ||
    (quality === "disabled"
      ? "已关闭"
      : quality === "unauthorized"
        ? "未授权"
        : quality === "trusted"
          ? stateLabel
          : "待确认")

  const badge = (
    <Badge
      tabIndex={onClick ? undefined : 0}
      variant="outline"
      className={`h-7 gap-1.5 rounded-full px-2.5 text-xs font-medium ${cls}${
        onClick ? " cursor-pointer transition-opacity hover:opacity-85" : ""
      }`}
    >
      <Icon className="size-3.5 shrink-0" />
      <span>{title}</span>
      <span className="opacity-85">· {suffix}</span>
    </Badge>
  )

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        {onClick ? (
          <button
            type="button"
            disabled={disabled}
            onClick={onClick}
            className="inline-flex rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
          >
            {badge}
          </button>
        ) : (
          badge
        )}
      </TooltipTrigger>
      <TooltipContent className="max-w-xs text-xs">{tooltip}</TooltipContent>
    </Tooltip>
  )
}

export function AnalyticsLightsBar({
  data,
  channel,
  config,
  busy,
  disabled,
  compact = false,
  onCheck,
  onOpenRiskControl,
  onOpenDiagnose,
}: {
  data?: SiteOpsAnalyticsLightsResponse
  channel?: SiteOpsAnalyticsChannelResponse
  config?: SiteOpsAnalyticsConfig
  busy: boolean
  disabled: boolean
  compact?: boolean
  onCheck?: () => void
  onOpenRiskControl?: () => void
  onOpenDiagnose?: () => void
}) {
  const risk = data?.risk_control
  const backup = data?.backup
  const capability = channel?.capability ?? data?.channel_monitor

  const riskDetail =
    risk?.quality === "trusted" && risk.queue_usage_percent != null
      ? `队列 ${decimal(risk.queue_usage_percent, 0)}%`
      : undefined
  const riskBaseTooltip = risk?.reasons?.length
    ? risk.reasons.join(" · ")
    : `队列 ${decimal(risk?.queue_usage_percent)}% · 拦截均值 ${decimal(risk?.pre_block_avg_latency_ms)} ms · 观测于 ${formatBeijingTime(risk?.observed_at)}`
  const riskTooltip = onOpenRiskControl ? `${riskBaseTooltip} · 点击进入风控中心` : riskBaseTooltip

  const backupAge =
    backup?.age_hours != null && Number.isFinite(backup.age_hours)
      ? backup.age_hours < 1
        ? "1小时内"
        : `${Math.round(backup.age_hours)}小时前`
      : undefined
  const backupDetail =
    backup?.quality === "trusted" && backup.level === "green"
      ? backupAge || "正常"
      : undefined
  const backupStatus = backup?.reasons?.length
    ? backup.reasons.join(" · ")
    : `最近完成 ${formatBeijingTime(backup?.last_completed_at)} · ${backup?.backup_type || "默认备份"} · ${decimal(backup?.size_bytes == null ? null : backup.size_bytes / 1048576)} MiB`
  const backupTooltip = [backupStatus, backup?.file_name].filter(Boolean).join(" · ")

  const channelMeta = channelCapsuleMeta(capability?.state)
  const channelAction = onOpenDiagnose ?? onCheck
  const channelTooltipParts = [
    capability?.reason || channelMeta.hint,
    capability?.checked_at ? `探测于 ${formatBeijingTime(capability.checked_at)}` : "",
    onOpenDiagnose ? "点击打开能力诊断抽屉" : onCheck ? "点击检测通道监控" : "",
  ].filter(Boolean)

  const nearPct = config?.near_full_pct ?? 85
  const lowPct = config?.under_use_pct ?? 35

  const pills = (
    <div className="flex flex-wrap items-center gap-1.5">
      <StatusPill
        title="风控"
        level={riskLevel(risk)}
        quality={risk?.quality}
        detail={riskDetail}
        tooltip={riskTooltip}
        onClick={onOpenRiskControl}
      />
      <StatusPill
        title="备份"
        level={backup?.level ?? "unknown"}
        quality={backup?.quality}
        detail={backupDetail}
        tooltip={backupTooltip}
      />
      <StatusPill
        title="通道"
        level={channelMeta.level}
        quality={channelMeta.quality}
        detail={busy ? "检测中…" : channelMeta.detail}
        tooltip={channelTooltipParts.join(" · ")}
        disabled={!onOpenDiagnose && (busy || disabled)}
        onClick={channelAction}
      />
    </div>
  )

  if (compact) {
    return pills
  }

  return (
    <section
      aria-label="站点运行状态与预测规则"
      className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border bg-card px-3.5 py-2.5 text-xs shadow-xs"
    >
      {pills}
      <span className="rounded-md bg-muted/45 px-2.5 py-1 text-xs text-muted-foreground tabular-nums">
        接近用满 ≥{nearPct}% · 偏低 &lt;{lowPct}% · 峰值并发每分钟采样
      </span>
    </section>
  )
}
