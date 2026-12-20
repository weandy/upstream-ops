import type {
  IntelligenceStatus,
  ProbeIntelligenceRun,
  PromptCacheRoundDetail,
  PromptCacheRunDetail,
} from "./api-types"

export const PROMPT_CACHE_REASON_LABELS: Record<string, string> = {
  healthy: "缓存正常",
  healthy_with_single_miss: "缓存正常（单轮偶发未命中）",
  zero_hit: "未检测到缓存命中",
  degraded_sticky: "缓存不稳定",
  no_read_after_write: "已写入但未命中",
  no_cache_field: "无缓存字段",
  incomplete_cache_field: "缓存数据不全",
  no_usage: "未返回输入用量",
  threshold_unmet: "未达缓存门槛",
  usage_conflict: "用量数据矛盾",
  control_invalidated: "对照请求异常命中",
  echo_replay: "疑似重复回放响应",
  cache_count_mismatch: "缓存计数异常",
  echo_mismatch: "回复核验不一致",
  unsupported_protocol: "不支持缓存",
  local_limit: "探测端读取超限",
  upstream_error: "检测出错",
  // V1 旧历史记录兼容
  no_cache_hit: "未检测到缓存命中",
  zero_unverified_baseline: "未检测到命中（旧记录）",
  fake_hit_suspected: "缓存数据可疑",
}

export const PROMPT_CACHE_CONTROL_REASON_LABELS: Record<string, string> = {
  always: "每次都做对照",
  manual: "手动检测自动追加",
  cold_read_high: "首次请求缓存读偏高，自动追加对照",
  usage_conflict: "用量计数矛盾，自动追加对照",
}

export const PROMPT_CACHE_USAGE_SEMANTIC_LABELS: Record<string, string> = {
  inclusive: "输入总量已含缓存（OpenAI 口径）",
  exclusive: "输入与缓存分开计数（Anthropic 口径）",
  inclusive_detected: "自动识别为总量含缓存口径",
}

export const PROMPT_CACHE_SESSION_MODE_LABELS: Record<string, string> = {
  sticky: "发送同一会话标识",
  bare: "不发送会话标识",
}

export const PROMPT_CACHE_CONTROL_MODE_LABELS: Record<string, string> = {
  auto: "按需追加",
  always: "每次都做对照",
  off: "关闭对照",
}

export const PROMPT_CACHE_ANOMALY_LABELS: Record<string, string> = {
  echo_mismatch: "回复内容与约定文本不一致",
  usage_conflict: "输入与缓存 Token 计数矛盾",
  cache_read_only_with_new_input: "新增输入未计入未缓存输入",
  cold_read_high: "首次请求报告了较高缓存读取",
  anthropic_inclusive_detected: "Anthropic 协议按含缓存口径归一化",
  control_read_high: "独立对照请求仍报告较高缓存读取",
  echo_replay: "收到前序轮次的重复回复",
  fully_cached_fresh_suffix: "追加新内容后输入总量未增加且 100% 命中",
}

export function formatPromptCacheCompatNote(note: string): string {
  if (note.startsWith("removed_header:")) {
    return `已清理冲突会话请求头（${note.slice("removed_header:".length)}）`
  }
  switch (note) {
    case "chat_drop_prompt_cache_key":
      return "上游不支持 prompt_cache_key，已自动省略重试"
    case "chat_disable_stream_options":
      return "上游不支持 stream_options，已自动关闭重试"
    case "chat_use_max_completion_tokens":
      return "上游要求使用 max_completion_tokens，已自动切换"
    default:
      return note
  }
}

export function parsePromptCacheDetail(raw?: string): PromptCacheRunDetail | null {
  if (!raw || !raw.trim()) return null
  try {
    const parsed = JSON.parse(raw) as Partial<PromptCacheRunDetail> | null
    if (!parsed || typeof parsed !== "object" || !parsed.metrics) return null
    return {
      ...parsed,
      compat_notes: Array.isArray(parsed.compat_notes) ? parsed.compat_notes : [],
      anomalies: Array.isArray(parsed.anomalies) ? parsed.anomalies : [],
      rounds: Array.isArray(parsed.rounds) ? parsed.rounds : [],
    } as PromptCacheRunDetail
  } catch {
    return null
  }
}

export function isPromptCacheV2(detail: PromptCacheRunDetail | null): boolean {
  return Boolean(detail && (detail.schema_version ?? 0) >= 2)
}

export function getPromptCacheReasonCode(detail: PromptCacheRunDetail | null): string {
  if (!detail) return ""
  return detail.reason_code || detail.verdict || ""
}

export function isPromptCacheHitRateAvailable(
  status: IntelligenceStatus | string | undefined,
  detail: PromptCacheRunDetail | null,
): boolean {
  if (!detail) return false
  if (isPromptCacheV2(detail)) {
    return Boolean(detail.metrics.warm_token_hit_rate_available)
  }
  return (
    detail.metrics.warm_rounds_completed > 0 &&
    (status === "normal" || status === "suspected") &&
    getPromptCacheReasonCode(detail) !== "fake_hit_suspected"
  )
}

export function formatPromptCachePercent(ratio: number, digits = 0): string {
  if (!Number.isFinite(ratio)) return "—"
  const clamped = Math.max(0, Math.min(100, ratio * 100))
  return `${clamped.toFixed(digits)}%`
}

/**
 * 目标列表行的紧凑徽章文案：直接展示缓存率或一眼可读的状态词。
 */
export function formatPromptCacheListBadge(
  status?: IntelligenceStatus | string,
  detailJSON?: string,
): string {
  if (!status) return "缓存 待测"
  const detail = parsePromptCacheDetail(detailJSON)
  const reason = getPromptCacheReasonCode(detail)
  const hitRateReady = isPromptCacheHitRateAvailable(status, detail)

  if (status === "normal") {
    if (
      detail &&
      reason === "healthy_with_single_miss" &&
      detail.metrics.hit_round_token_hit_rate != null
    ) {
      const hitPct = formatPromptCachePercent(detail.metrics.hit_round_token_hit_rate, 0)
      const hit = detail.metrics.warm_rounds_hit
      const done = detail.metrics.warm_rounds_completed
      return done > 0 ? `缓存率 ${hitPct} · ${hit}/${done}` : `缓存率 ${hitPct}`
    }
    if (detail && hitRateReady) {
      return `缓存率 ${formatPromptCachePercent(detail.metrics.warm_token_hit_rate, 0)}`
    }
    return "缓存正常"
  }

  if (status === "suspected") {
    if (detail) {
      const hit = detail.metrics.warm_rounds_hit
      const done = detail.metrics.warm_rounds_completed
      if (reason === "degraded_sticky") {
        if (hitRateReady) {
          const pct = formatPromptCachePercent(detail.metrics.warm_token_hit_rate, 0)
          return done > 0 && hit < done ? `缓存率 ${pct} · ${hit}/${done}` : `缓存率 ${pct}`
        }
        return done > 0 ? `缓存不稳定 · ${hit}/${done}` : "缓存不稳定"
      }
      if (reason === "zero_hit" || reason === "no_cache_hit") {
        return "缓存率 0%"
      }
      if (reason === "no_read_after_write") {
        return "已写入未命中"
      }
      if (reason === "fake_hit_suspected") {
        return "缓存数据可疑"
      }
    }
    return "缓存需关注"
  }

  if (status === "abnormal") {
    return "缓存数据可疑"
  }

  if (status === "unobservable") {
    switch (reason) {
      case "no_cache_field":
        return "无缓存字段"
      case "incomplete_cache_field":
        return "缓存数据不全"
      case "no_usage":
        return "未返回用量"
      case "threshold_unmet":
        return "未达缓存门槛"
      case "zero_unverified_baseline":
        return "未检测到命中"
      default:
        return "无缓存字段"
    }
  }

  if (status === "unsupported") {
    return "不支持缓存"
  }

  if (status === "error") {
    return "缓存检测出错"
  }

  return "缓存 待测"
}

export function formatPromptCacheListTooltip(run?: ProbeIntelligenceRun): string {
  if (!run) return "点击查看提示词缓存检测记录"
  const detail = parsePromptCacheDetail(run.detail_json)
  if (!detail) return run.summary || "点击查看提示词缓存检测记录"
  const reason = getPromptCacheReasonCode(detail)
  const m = detail.metrics
  const parts: string[] = []
  if (
    reason === "healthy_with_single_miss" &&
    m.hit_round_token_hit_rate != null
  ) {
    const hitPct = formatPromptCachePercent(m.hit_round_token_hit_rate, 1)
    const overallPct = formatPromptCachePercent(m.warm_token_hit_rate, 1)
    parts.push(
      `命中轮缓存率 ${hitPct}（${m.warm_rounds_hit}/${m.warm_rounds_completed} 轮命中，全部重复轮综合 ${overallPct}）`,
    )
  } else if (isPromptCacheHitRateAvailable(run.status, detail)) {
    const pct = formatPromptCachePercent(m.warm_token_hit_rate, 1)
    parts.push(`本次重复请求净缓存率 ${pct}（${m.warm_rounds_hit}/${m.warm_rounds_completed} 轮命中）`)
  } else if (PROMPT_CACHE_REASON_LABELS[reason]) {
    parts.push(PROMPT_CACHE_REASON_LABELS[reason])
  } else if (run.summary) {
    parts.push(run.summary)
  }
  if (
    isPromptCacheV2(detail) &&
    m.warm_rounds_completed > 0 &&
    m.warm_rounds_cache_read_reported !== undefined &&
    m.warm_rounds_cache_read_reported < m.warm_rounds_completed
  ) {
    parts.push(`字段返回 ${m.warm_rounds_cache_read_reported}/${m.warm_rounds_completed} 轮`)
  }
  if (detail.root_cause_hint) {
    parts.push(detail.root_cause_hint)
  }
  parts.push("点击查看详情")
  return parts.join(" · ")
}

export function formatPromptCacheCardBadge(
  status?: IntelligenceStatus | string,
  detail?: PromptCacheRunDetail | null,
): { label: string; className: string } {
  const reason = getPromptCacheReasonCode(detail ?? null)
  switch (status) {
    case "normal":
      return {
        label: "缓存正常",
        className:
          "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
      }
    case "suspected": {
      let label = "需关注"
      if (reason === "zero_hit" || reason === "no_cache_hit") label = "未检测到命中"
      else if (reason === "degraded_sticky") {
        const hit = detail?.metrics.warm_rounds_hit ?? 0
        const done = detail?.metrics.warm_rounds_completed ?? 0
        label = done > 0 && hit === done ? "缓存率偏低" : "缓存不稳定"
      } else if (reason === "no_read_after_write") label = "已写入未命中"
      else if (reason === "fake_hit_suspected") label = "缓存数据可疑"
      return {
        label,
        className:
          "border-amber-500/30 bg-amber-500/15 text-amber-700 dark:text-amber-300",
      }
    }
    case "abnormal":
      return {
        label: "缓存数据可疑",
        className:
          "border-rose-500/30 bg-rose-500/15 text-rose-700 dark:text-rose-300",
      }
    case "unobservable": {
      const label = PROMPT_CACHE_REASON_LABELS[reason] ?? "无缓存字段"
      return {
        label,
        className:
          "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-300",
      }
    }
    case "unsupported":
      return {
        label: "不支持缓存",
        className: "border-border bg-muted/70 text-muted-foreground",
      }
    case "error":
      return {
        label: "检测出错",
        className:
          "border-rose-500/30 bg-rose-500/15 text-rose-700 dark:text-rose-300",
      }
    default:
      return {
        label: "待测",
        className: "border-border bg-muted/60 text-muted-foreground",
      }
  }
}

export function formatPromptCacheRoundName(
  round: PromptCacheRoundDetail,
  warmSeq: number,
): string {
  switch (round.kind) {
    case "cold":
      return "首次请求"
    case "warm":
      return `重复请求 ${warmSeq}`
    case "control":
      return "对照请求"
    default:
      return `请求 #${round.index + 1}`
  }
}

export interface PromptCacheRoundDisplay {
  resultLabel: string
  resultTone: "emerald" | "amber" | "rose" | "muted"
  reuseText: string
}

export function formatPromptCacheRoundDisplay(
  round: PromptCacheRoundDetail,
  isV2: boolean,
): PromptCacheRoundDisplay {
  const failed = round.error_class !== "" && round.error_class !== "ok"
  if (failed) {
    return {
      resultLabel: round.http_status >= 400 ? `请求失败 (${round.http_status})` : "请求失败",
      resultTone: "rose",
      reuseText: "—",
    }
  }
  if (!round.usage_reported) {
    return {
      resultLabel: "未返回用量",
      resultTone: "muted",
      reuseText: "—",
    }
  }

  if (round.kind === "cold") {
    if (round.cache_creation_tokens > 0) {
      return {
        resultLabel: "已写入缓存",
        resultTone: "emerald",
        reuseText: `写入 ${round.cache_creation_tokens.toLocaleString()} tokens`,
      }
    }
    if (round.cache_read_tokens > 0 && round.normalized_total_input > 0) {
      const pct = formatPromptCachePercent(
        round.cache_read_tokens / round.normalized_total_input,
        1,
      )
      return {
        resultLabel: "基准请求",
        resultTone: "muted",
        reuseText: `读取 ${round.cache_read_tokens.toLocaleString()} tokens（${pct}）`,
      }
    }
    if (isV2 && !round.cache_read_field_present && !round.cache_write_field_present) {
      return {
        resultLabel: "基准请求",
        resultTone: "muted",
        reuseText: "—",
      }
    }
    if (!isV2 && round.cache_read_tokens === 0 && round.cache_creation_tokens === 0) {
      return {
        resultLabel: "基准请求",
        resultTone: "muted",
        reuseText: "—",
      }
    }
    return {
      resultLabel: "基准请求",
      resultTone: "muted",
      reuseText: "0（0%）",
    }
  }

  if (round.kind === "control") {
    if (isV2 && !round.cache_read_field_present) {
      return {
        resultLabel: "未返回字段",
        resultTone: "muted",
        reuseText: "—",
      }
    }
    if (!isV2 && round.cache_read_tokens === 0) {
      return {
        resultLabel: "对照正常",
        resultTone: "emerald",
        reuseText: "—",
      }
    }
    const ratio =
      round.normalized_total_input > 0
        ? round.cache_read_tokens / round.normalized_total_input
        : 0
    const highRead = ratio >= 0.3
    const reuseText =
      round.cache_read_tokens > 0
        ? `${round.cache_read_tokens.toLocaleString()} tokens（${formatPromptCachePercent(ratio, 1)}）`
        : "0（0%）"
    return {
      resultLabel: highRead ? "异常高命中" : "对照正常",
      resultTone: highRead ? "rose" : "emerald",
      reuseText,
    }
  }

  // warm 重复请求
  if (isV2 && !round.cache_read_field_present) {
    return {
      resultLabel: "未返回字段",
      resultTone: "muted",
      reuseText: "—",
    }
  }
  if (!isV2 && round.cache_read_tokens === 0 && round.net_cache_read_tokens === 0) {
    return {
      resultLabel: "未命中（旧记录）",
      resultTone: "muted",
      reuseText: "—",
    }
  }
  const reuseText =
    round.net_cache_read_tokens > 0
      ? `${round.net_cache_read_tokens.toLocaleString()} tokens（${formatPromptCachePercent(round.hit_ratio, 1)}）`
      : "0（0%）"

  if (round.hit) {
    return {
      resultLabel: "命中缓存",
      resultTone: "emerald",
      reuseText,
    }
  }
  if (round.net_cache_read_tokens > 0) {
    return {
      resultLabel: "命中偏低",
      resultTone: "amber",
      reuseText,
    }
  }
  return {
    resultLabel: "未命中",
    resultTone: "amber",
    reuseText,
  }
}
