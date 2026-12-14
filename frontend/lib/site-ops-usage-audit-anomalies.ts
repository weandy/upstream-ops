import { formatIPGeoText, resolveIPMeta } from "@/components/site-ops/ip-geo-display"
import { effectiveAnomalySubscriptionBoost } from "./site-ops-usage-audit-activity"
import type {
  SiteOpsUsageAuditAnomalyBillingType,
  SiteOpsUsageAuditAnomalyConfigInput,
  SiteOpsUsageAuditAnomalyDetailResult,
  SiteOpsUsageAuditAnomalyPreset,
  SiteOpsUsageAuditAnomalyPresetOrCustom,
  SiteOpsUsageAuditAnomalyRuleKind,
  SiteOpsUsageAuditAnomalySeverity,
  SiteOpsUsageAuditAnomalyThresholds,
} from "./site-ops-types"

export interface AnomalyRuleMeta {
  kind: SiteOpsUsageAuditAnomalyRuleKind
  label: string
  shortLabel: string
  category: "拼车共享" | "多号关联" | "全天候/刷量"
  description: string
}

export const usageAuditAnomalyRules: ReadonlyArray<AnomalyRuleMeta> = [
  {
    kind: "concurrent_ip_subnets",
    label: "短时跨网段并发",
    shortLabel: "跨网段并发",
    category: "拼车共享",
    description: "同一 Key 在 10 分钟内跨多个 /24（IPv6 /48）网段同时活跃，重点识别拼车共享与泄露。",
  },
  {
    kind: "wide_ip_dispersion",
    label: "广域网段发散",
    shortLabel: "网段发散",
    category: "拼车共享",
    description: "窗口内独立 /24（IPv6 /48）网段总数达到阈值。",
  },
  {
    kind: "multi_client_key",
    label: "单 Key 多客户端混用",
    shortLabel: "单Key多端",
    category: "拼车共享",
    description: "同一 API Key 出现多种非空客户端家族（如同时跑 Claude Code、Cursor 与脚本）。",
  },
  {
    kind: "multi_ua_key",
    label: "单 Key 原始 UA 过多",
    shortLabel: "单Key多UA",
    category: "拼车共享",
    description: "同一 API Key 出现大量不同原始 User-Agent 字符串。",
  },
  {
    kind: "shared_ip_users",
    label: "多账号同 IP 关联",
    shortLabel: "多号同IP",
    category: "多号关联",
    description: "同一单一出口 IP 下出现多位不同邮箱账号活跃。",
  },
  {
    kind: "always_on_activity",
    label: "24h 全天候无休活跃",
    shortLabel: "全天候活跃",
    category: "全天候/刷量",
    description: "任意连续 24 小时切片内活跃小时数偏高，疑似拼车团或二次转发池。",
  },
  {
    kind: "high_frequency_burst",
    label: "短时高频突发",
    shortLabel: "高频突发",
    category: "全天候/刷量",
    description: "滚动 10 分钟窗口内请求量达到突发峰值阈值。",
  },
  {
    kind: "script_or_ambiguous_traffic",
    label: "脚本 / 多跳流量占比高",
    shortLabel: "脚本/多跳",
    category: "全天候/刷量",
    description: "HTTP 脚本客户端、空 UA 或多跳非单 IP 请求占比过高。",
  },
]

export const usageAuditAnomalyRuleMap: Record<SiteOpsUsageAuditAnomalyRuleKind, AnomalyRuleMeta> =
  Object.fromEntries(usageAuditAnomalyRules.map((item) => [item.kind, item])) as Record<
    SiteOpsUsageAuditAnomalyRuleKind,
    AnomalyRuleMeta
  >

export const usageAuditAnomalyPresetLabels: Record<SiteOpsUsageAuditAnomalyPresetOrCustom, string> = {
  relaxed: "宽松",
  standard: "标准",
  strict: "严格",
  custom: "自定义",
}

export const usageAuditAnomalyPresetHints: Record<SiteOpsUsageAuditAnomalyPreset, string> = {
  relaxed: "低误报，仅抓明显拼车/挂机大户",
  standard: "平衡灵敏度与误报（推荐）",
  strict: "高灵敏度，适合排查早期异常共享",
}

export const usageAuditAnomalySeverityMeta: Record<
  SiteOpsUsageAuditAnomalySeverity,
  { label: string; badgeCls: string; rowBorderCls: string }
> = {
  high: {
    label: "高危",
    badgeCls: "border-destructive/45 bg-destructive/12 text-destructive",
    rowBorderCls: "border-l-destructive",
  },
  medium: {
    label: "疑似",
    badgeCls: "border-amber-500/45 bg-amber-500/12 text-amber-700 dark:text-amber-300",
    rowBorderCls: "border-l-amber-500",
  },
  low: {
    label: "关注",
    badgeCls: "border-sky-500/40 bg-sky-500/12 text-sky-700 dark:text-sky-300",
    rowBorderCls: "border-l-sky-500",
  },
}

export interface AnomalyThresholdFieldSpec {
  key: keyof SiteOpsUsageAuditAnomalyThresholds
  label: string
  unit: string
  group: "基础与加权" | "拼车与共享" | "多号与全天候刷量"
  min: number
  max: number
  hint: string
}

export const usageAuditAnomalyThresholdFields: ReadonlyArray<AnomalyThresholdFieldSpec> = [
  {
    key: "min_user_requests",
    label: "最低判定请求数",
    unit: "次",
    group: "基础与加权",
    min: 1,
    max: 1_000_000,
    hint: "低于该请求数的用户不标记，减少偶发测试噪音",
  },
  {
    key: "subscription_boost",
    label: "订阅套餐加权分",
    unit: "分",
    group: "基础与加权",
    min: 0,
    max: 30,
    hint: "订阅用户命中非共享 IP 规则时额外加分",
  },
  {
    key: "concurrent_ip_subnets",
    label: "10 分钟并发网段数",
    unit: "个",
    group: "拼车与共享",
    min: 2,
    max: 256,
    hint: "单 Key 在 10 分钟桶内独立 /24（IPv6 /48）下限",
  },
  {
    key: "concurrent_windows",
    label: "并发命中时段数",
    unit: "个",
    group: "拼车与共享",
    min: 1,
    max: 144,
    hint: "至少命中几个 10 分钟并发桶才触发告警",
  },
  {
    key: "wide_ip_subnets",
    label: "窗口累计独立网段",
    unit: "个",
    group: "拼车与共享",
    min: 2,
    max: 100_000,
    hint: "单用户在整个时间窗内独立网段下限",
  },
  {
    key: "multi_client_families",
    label: "单 Key 客户端家族数",
    unit: "类",
    group: "拼车与共享",
    min: 2,
    max: 19,
    hint: "同一 Key 下非空客户端家族数量下限",
  },
  {
    key: "multi_ua_count",
    label: "单 Key 独立 UA 数",
    unit: "种",
    group: "拼车与共享",
    min: 2,
    max: 100_000,
    hint: "同一 Key 下独立原始 UA 数量下限",
  },
  {
    key: "shared_ip_users",
    label: "同 IP 关联用户数",
    unit: "位",
    group: "多号与全天候刷量",
    min: 2,
    max: 100_000,
    hint: "同一单一 IP 下至少出现几位不同用户",
  },
  {
    key: "active_hours_24h",
    label: "24h 活跃小时数",
    unit: "小时",
    group: "多号与全天候刷量",
    min: 1,
    max: 24,
    hint: "任意连续 24 小时切片内活跃小时下限",
  },
  {
    key: "peak_10m_requests",
    label: "10 分钟峰值请求数",
    unit: "次",
    group: "多号与全天候刷量",
    min: 2,
    max: 1_000_000,
    hint: "滚动 10 分钟内请求量触发突发告警的下限",
  },
  {
    key: "script_or_ambiguous_pct",
    label: "脚本/多跳占比",
    unit: "%",
    group: "多号与全天候刷量",
    min: 1,
    max: 100,
    hint: "脚本客户端、空 UA 或多跳 IP 合计占比下限",
  },
  {
    key: "script_min_requests",
    label: "脚本/多跳最低请求",
    unit: "次",
    group: "多号与全天候刷量",
    min: 1,
    max: 1_000_000,
    hint: "脚本/多跳命中请求数下限（避免小样本误报）",
  },
]

export const fallbackAnomalyPresets: Record<
  SiteOpsUsageAuditAnomalyPreset,
  SiteOpsUsageAuditAnomalyThresholds
> = {
  relaxed: {
    min_user_requests: 30,
    concurrent_ip_subnets: 4,
    concurrent_windows: 3,
    wide_ip_subnets: 12,
    multi_client_families: 5,
    multi_ua_count: 15,
    shared_ip_users: 6,
    active_hours_24h: 24,
    peak_10m_requests: 240,
    script_or_ambiguous_pct: 90,
    script_min_requests: 80,
    subscription_boost: 0,
  },
  standard: {
    min_user_requests: 20,
    concurrent_ip_subnets: 3,
    concurrent_windows: 2,
    wide_ip_subnets: 8,
    multi_client_families: 4,
    multi_ua_count: 10,
    shared_ip_users: 4,
    active_hours_24h: 22,
    peak_10m_requests: 150,
    script_or_ambiguous_pct: 75,
    script_min_requests: 40,
    subscription_boost: 0,
  },
  strict: {
    min_user_requests: 10,
    concurrent_ip_subnets: 2,
    concurrent_windows: 2,
    wide_ip_subnets: 5,
    multi_client_families: 3,
    multi_ua_count: 6,
    shared_ip_users: 3,
    active_hours_24h: 20,
    peak_10m_requests: 90,
    script_or_ambiguous_pct: 60,
    script_min_requests: 20,
    subscription_boost: 0,
  },
}

export function anomalyThresholdsEqual(
  a: SiteOpsUsageAuditAnomalyThresholds,
  b: SiteOpsUsageAuditAnomalyThresholds,
): boolean {
  for (const field of usageAuditAnomalyThresholdFields) {
    if (a[field.key] !== b[field.key]) return false
  }
  return true
}

export function matchAnomalyPreset(
  thresholds: SiteOpsUsageAuditAnomalyThresholds,
  presets: Record<SiteOpsUsageAuditAnomalyPreset, SiteOpsUsageAuditAnomalyThresholds>,
): SiteOpsUsageAuditAnomalyPresetOrCustom {
  for (const name of ["relaxed", "standard", "strict"] as const) {
    if (anomalyThresholdsEqual(thresholds, presets[name])) return name
  }
  return "custom"
}

export function validateAnomalyThresholds(
  thresholds: SiteOpsUsageAuditAnomalyThresholds,
): string | null {
  for (const field of usageAuditAnomalyThresholdFields) {
    const value = thresholds[field.key]
    if (!Number.isInteger(value) || value < field.min || value > field.max) {
      return `「${field.label}」必须为 ${field.min.toLocaleString()}–${field.max.toLocaleString()} 之间的整数。`
    }
  }
  return null
}

export function buildAnomalyConfigInput(
  preset: SiteOpsUsageAuditAnomalyPresetOrCustom,
  thresholds: SiteOpsUsageAuditAnomalyThresholds,
): SiteOpsUsageAuditAnomalyConfigInput {
  if (preset === "custom") {
    return { preset: "custom", thresholds: { ...thresholds } }
  }
  return { preset }
}

export function formatAnomalyBillingTypes(types: SiteOpsUsageAuditAnomalyBillingType[]): string {
  const hasBalance = types.includes(0)
  const hasSub = types.includes(1)
  if (hasSub && hasBalance) return "订阅 + 按量"
  if (hasSub) return "订阅套餐"
  if (hasBalance) return "按量余额"
  return "未知计费"
}

const shanghaiTimeFmt = new Intl.DateTimeFormat("zh-CN", {
  timeZone: "Asia/Shanghai",
  dateStyle: "short",
  timeStyle: "medium",
  hourCycle: "h23",
})

function fmtTime(iso?: string | null): string {
  const ms = Date.parse(iso ?? "")
  return Number.isFinite(ms) ? shanghaiTimeFmt.format(ms) : "—"
}

/** 生成纯文本取证摘要，严格原样保留邮箱、原始 IP 与原始 User-Agent（不脱敏）。 */
export function buildAnomalyEvidenceReport(detail: SiteOpsUsageAuditAnomalyDetailResult): string {
  const sev = usageAuditAnomalySeverityMeta[detail.severity]?.label ?? detail.severity
  const emailLabel = detail.email || `U#${detail.user_id}`
  const lines: string[] = [
    `【异常用户取证摘要】`,
    `用户邮箱：${emailLabel}（U#${detail.user_id}）`,
    `风险等级：${sev}（${detail.risk_score} / 100 分）`,
    `计费类型：${formatAnomalyBillingTypes(detail.billing_types)}`,
    `分析时间窗：${fmtTime(detail.window.from)} ~ ${fmtTime(detail.window.to)}`,
    `生效规则档位：${usageAuditAnomalyPresetLabels[detail.effective_config.preset] ?? detail.effective_config.preset}`,
    `统计概览：请求 ${detail.requests.toLocaleString()} 次 | 实耗 $${detail.actual_cost.toFixed(4)} | 独立 IP ${detail.unique_ips} 个（${detail.unique_subnets} 个网段）| 客户端 ${detail.unique_client_families} 类 / 原始 UA ${detail.unique_uas} 种 | API Key ${detail.unique_keys} 把`,
    `活跃特征：24h 最大活跃 ${detail.max_active_hours_24h} 小时 | 最长连续 ${detail.max_consecutive_hours} 小时 | 10 分钟峰值 ${detail.peak_10m_requests} 次`,
  ]

  if (detail.peak_10m_window) {
    lines.push(
      `10 分钟峰值时段：${fmtTime(detail.peak_10m_window.start_at)} ~ ${fmtTime(detail.peak_10m_window.end_at)}（${detail.peak_10m_window.requests} 次，$${detail.peak_10m_window.actual_cost.toFixed(4)}）`,
    )
  }

  if (detail.reasons.length > 0) {
    lines.push("", "【命中异常原因】")
    for (const r of detail.reasons) {
      const ruleLabel = usageAuditAnomalyRuleMap[r.kind]?.label ?? r.title
      lines.push(`- [${ruleLabel} +${r.score}分] ${r.summary}`)
    }
    const subBoost = effectiveAnomalySubscriptionBoost(detail)
    if (subBoost > 0) {
      lines.push(`- [订阅套餐加权 +${subBoost}分] 订阅套餐用户命中异常规则触发自定义加权`)
    }
  }

  const ipWithGeo = (ip?: string, ipRaw?: string): string => {
    const base = ipRaw || ip || "—"
    const geo = formatIPGeoText(resolveIPMeta(detail.ip_meta, ip, ipRaw))
    return geo ? `${base}（${geo}）` : base
  }

  if (detail.collision_windows.length > 0) {
    lines.push("", `【短时跨网段并发时段（展示前 ${Math.min(detail.collision_windows.length, 5)} 条）】`)
    for (const cw of detail.collision_windows.slice(0, 5)) {
      const keyTag =
        cw.api_key_id === "0"
          ? "无 Key"
          : cw.api_key_name
            ? `${cw.api_key_name} (#${cw.api_key_id})`
            : `Key #${cw.api_key_id}`
      const ipList = cw.ips
        .map((entry) => `${ipWithGeo(entry.ip, entry.ip_raw)}[${entry.subnet}](${entry.requests}次)`)
        .join("、")
      lines.push(
        `- ${fmtTime(cw.start_at)} ~ ${fmtTime(cw.end_at)} | ${keyTag} | ${cw.subnet_count} 网段 / ${cw.ip_count} IP / ${cw.requests} 次：${ipList}`,
      )
    }
  }

  if (detail.shared_ips.length > 0) {
    lines.push("", `【同 IP 多账号关联（共 ${detail.shared_ips.length} 个共享 IP）】`)
    for (const sip of detail.shared_ips.slice(0, 10)) {
      const peers = sip.other_users
        .map((u) => `${u.email || `U#${u.user_id}`}(U#${u.user_id}, ${u.requests}次)`)
        .join("、")
      lines.push(
        `- IP ${ipWithGeo(sip.ip, sip.ip_raw)}（本人 ${sip.user_requests} / 总计 ${sip.total_requests} 次）关联账号：${peers}`,
      )
    }
  }

  if (detail.top_uas.length > 0) {
    lines.push("", `【主要 User-Agent 原值（前 ${Math.min(detail.top_uas.length, 5)} 种）】`)
    for (const ua of detail.top_uas.slice(0, 5)) {
      lines.push(`- (${ua.requests} 次) ${ua.ua_raw}`)
    }
  }

  return lines.join("\n")
}

export function anomalyErrorMessage(error: unknown): string {
  const { status, body } = (error ?? {}) as {
    status?: number
    body?: { code?: string; error?: string }
  }
  const code = body?.code
  if (status === 401) return "请先登录管理员账号后再使用异常用户分析。"
  if (code === "must_change_credentials") return "请先修改初始管理员密码后再保存配置。"
  if (code === "SITE_OPS_AUTH_REQUIRED") return "当前处于受限或只读访问模式，无法执行此操作。"
  if (code === "SITE_OPS_GENERATION_MISMATCH") return "站点实例配置已变更，请刷新站点列表后重试。"
  if (code === "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED") return "分析快照已过期或底层数据已更新，正在重新分析。"
  if (code === "SITE_OPS_USAGE_AUDIT_USER_NOT_FOUND") return "该用户在当前时间窗内无本地缓存调用记录。"
  if (code === "SITE_OPS_INSTANCE_NOT_FOUND" || status === 404) return "找不到当前站点实例。"
  if (code === "SITE_OPS_UNSUPPORTED_ROUTE" || status === 501) return "当前实例未启用本地调用审计存储。"
  if (code === "SITE_OPS_INVALID_INPUT" || status === 400) return "分析参数或阈值配置无效，请检查输入范围。"
  return "异常用户分析请求失败，请稍后重试。"
}
