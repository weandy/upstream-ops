import assert from "node:assert/strict"
import test from "node:test"
import type { PromptCacheRoundDetail, PromptCacheRunDetail } from "./api-types"

const {
  formatPromptCacheCardBadge,
  formatPromptCacheCompatNote,
  formatPromptCacheListBadge,
  formatPromptCacheListTooltip,
  formatPromptCacheRoundDisplay,
  formatPromptCacheRoundName,
}: typeof import("./prompt-cache-format") = await import(
  new URL("./prompt-cache-format.ts", import.meta.url).href
)

function makeDetail(overrides: Partial<PromptCacheRunDetail> = {}): PromptCacheRunDetail {
  return {
    schema_version: 2,
    trigger: "manual",
    reason_code: "healthy",
    verdict: "healthy",
    root_cause_hint: "",
    session_mode: "sticky",
    control_mode: "auto",
    control_triggered_reason: "",
    protocol: "openai_responses",
    usage_semantic: "inclusive",
    prefix_tokens_mode: "auto",
    expected_min_threshold: 1024,
    prior_cache_hit_seen: false,
    prior_cache_field_seen: false,
    default_user_agent_used: false,
    compat_notes: [],
    anomalies: [],
    metrics: {
      cache_available: true,
      cold_write_confirmed: false,
      warm_rounds_planned: 3,
      warm_rounds_completed: 3,
      warm_rounds_hit: 3,
      warm_rounds_cache_read_reported: 3,
      sticky_hit_rate: 1,
      sticky_flaps: 0,
      warm_token_hit_rate: 0.974,
      warm_token_hit_rate_available: true,
      cold_baseline_read_tokens: 0,
      cold_ttft_ms: 1200,
      warm_ttft_median_ms: 400,
      ttft_speedup_ratio: 3,
      total_input_tokens: 5800,
      total_cache_read_tokens: 4224,
      total_cache_creation_tokens: 0,
      total_output_tokens: 24,
      estimated_cost_usd: 0.012,
    },
    rounds: [],
    ...overrides,
  }
}

function makeRound(overrides: Partial<PromptCacheRoundDetail> = {}): PromptCacheRoundDetail {
  return {
    index: 1,
    kind: "warm",
    http_status: 200,
    stream_buffered: false,
    first_token_ms: 520,
    latency_ms: 680,
    finish_reason: "completed",
    echo_ok: true,
    usage_reported: true,
    cache_read_field_present: true,
    cache_write_field_present: false,
    raw_input_tokens: 1446,
    normalized_total_input: 1446,
    cache_read_tokens: 1408,
    net_cache_read_tokens: 1408,
    cache_creation_tokens: 0,
    cache_creation_5m_tokens: 0,
    cache_creation_1h_tokens: 0,
    output_tokens: 6,
    hit_ratio: 1408 / 1446,
    hit: true,
    error_class: "ok",
    error_message: "",
    ...overrides,
  }
}

test("列表徽章按 V2 契约正确展示缓存率与清晰中文状态", () => {
  assert.equal(formatPromptCacheListBadge(undefined, undefined), "缓存 待测")

  const healthy = makeDetail()
  assert.equal(formatPromptCacheListBadge("normal", JSON.stringify(healthy)), "缓存率 97%")

  const singleMiss = makeDetail({
    reason_code: "healthy_with_single_miss",
    verdict: "healthy_with_single_miss",
    metrics: {
      ...healthy.metrics,
      warm_rounds_hit: 2,
      warm_token_hit_rate: 0.651,
      warm_token_hit_rate_available: true,
      hit_round_token_hit_rate: 0.976,
    },
  })
  assert.equal(
    formatPromptCacheListBadge("normal", JSON.stringify(singleMiss)),
    "缓存率 98% · 2/3",
  )
  assert.match(
    formatPromptCacheListTooltip({
      id: 1,
      run_uuid: "u1",
      target_id: 1,
      detector_key: "prompt_cache",
      model_name: "gpt-6.2-sol",
      status: "normal",
      summary: "命中轮复用 98%（2/3 轮命中）",
      latency_ms: 9000,
      first_token_ms: 1200,
      output_tokens: 28,
      detail_json: JSON.stringify(singleMiss),
      observed_at: "2026-12-07T03:00:00Z",
    }),
    /命中轮缓存率 97\.6%（2\/3 轮命中，全部重复轮综合 65\.1%）/,
  )

  const partial = makeDetail({
    reason_code: "degraded_sticky",
    verdict: "degraded_sticky",
    metrics: {
      ...healthy.metrics,
      warm_rounds_hit: 1,
      warm_rounds_cache_read_reported: 1,
      warm_token_hit_rate: 1600 / (1820 * 3),
      warm_token_hit_rate_available: true,
    },
  })
  assert.equal(formatPromptCacheListBadge("suspected", JSON.stringify(partial)), "缓存率 29% · 1/3")

  const partialUnavailable = makeDetail({
    reason_code: "degraded_sticky",
    verdict: "degraded_sticky",
    metrics: {
      ...healthy.metrics,
      warm_rounds_hit: 1,
      warm_token_hit_rate_available: false,
    },
  })
  assert.equal(
    formatPromptCacheListBadge("suspected", JSON.stringify(partialUnavailable)),
    "缓存不稳定 · 1/3",
  )

  const zeroHit = makeDetail({
    reason_code: "zero_hit",
    verdict: "zero_hit",
    metrics: {
      ...healthy.metrics,
      cache_available: false,
      warm_rounds_hit: 0,
      warm_token_hit_rate: 0,
      warm_token_hit_rate_available: true,
    },
  })
  assert.equal(formatPromptCacheListBadge("suspected", JSON.stringify(zeroHit)), "缓存率 0%")

  const noField = makeDetail({
    reason_code: "no_cache_field",
    verdict: "no_cache_field",
    metrics: {
      ...healthy.metrics,
      cache_available: false,
      warm_rounds_hit: 0,
      warm_rounds_cache_read_reported: 0,
      warm_token_hit_rate_available: false,
    },
  })
  assert.equal(formatPromptCacheListBadge("unobservable", JSON.stringify(noField)), "无缓存字段")

  const incomplete = makeDetail({
    reason_code: "incomplete_cache_field",
    verdict: "incomplete_cache_field",
    metrics: { ...noField.metrics, warm_rounds_cache_read_reported: 1 },
  })
  assert.equal(
    formatPromptCacheListBadge("unobservable", JSON.stringify(incomplete)),
    "缓存数据不全",
  )

  const suspicious = makeDetail({
    reason_code: "control_invalidated",
    verdict: "control_invalidated",
    metrics: { ...healthy.metrics, cache_available: false, warm_token_hit_rate_available: false },
  })
  assert.equal(formatPromptCacheListBadge("abnormal", JSON.stringify(suspicious)), "缓存数据可疑")
  assert.equal(formatPromptCacheCardBadge("abnormal", suspicious).label, "缓存数据可疑")

  assert.equal(formatPromptCacheListBadge("unsupported", "{}"), "不支持缓存")
  assert.equal(formatPromptCacheListBadge("error", "{}"), "缓存检测出错")
})

test("旧版 V1 记录兼容展示不误把未知零当明确 0%", () => {
  const v1Baseline = makeDetail({
    schema_version: 1,
    reason_code: undefined,
    verdict: "zero_unverified_baseline",
    metrics: {
      ...makeDetail().metrics,
      cache_available: false,
      warm_rounds_hit: 0,
      warm_token_hit_rate: 0,
      warm_token_hit_rate_available: undefined,
    },
  })
  assert.equal(
    formatPromptCacheListBadge("unobservable", JSON.stringify(v1Baseline)),
    "未检测到命中",
  )

  const v1ZeroRound = makeRound({
    cache_read_field_present: undefined,
    cache_read_tokens: 0,
    net_cache_read_tokens: 0,
    hit_ratio: 0,
    hit: false,
  })
  const v1Disp = formatPromptCacheRoundDisplay(v1ZeroRound, false)
  assert.equal(v1Disp.resultLabel, "未命中（旧记录）")
  assert.equal(v1Disp.reuseText, "—")

  const v2ExplicitZero = makeRound({
    cache_read_field_present: true,
    cache_read_tokens: 0,
    net_cache_read_tokens: 0,
    hit_ratio: 0,
    hit: false,
  })
  const v2ZeroDisp = formatPromptCacheRoundDisplay(v2ExplicitZero, true)
  assert.equal(v2ZeroDisp.resultLabel, "未命中")
  assert.equal(v2ZeroDisp.reuseText, "0（0%）")

  const v2MissingField = makeRound({
    cache_read_field_present: false,
    cache_read_tokens: 0,
    net_cache_read_tokens: 0,
    hit_ratio: 0,
    hit: false,
  })
  const v2MissingDisp = formatPromptCacheRoundDisplay(v2MissingField, true)
  assert.equal(v2MissingDisp.resultLabel, "未返回字段")
  assert.equal(v2MissingDisp.reuseText, "—")
})

test("轮次名称、写入轮与协议兼容说明输出自然中文", () => {
  assert.equal(formatPromptCacheRoundName(makeRound({ kind: "cold", index: 0 }), 0), "首次请求")
  assert.equal(formatPromptCacheRoundName(makeRound({ kind: "warm", index: 1 }), 2), "重复请求 2")
  assert.equal(formatPromptCacheRoundName(makeRound({ kind: "control", index: 4 }), 3), "对照请求")

  const coldWrite = formatPromptCacheRoundDisplay(
    makeRound({
      kind: "cold",
      index: 0,
      cache_read_tokens: 0,
      net_cache_read_tokens: 0,
      cache_creation_tokens: 1520,
      cache_write_field_present: true,
      hit: false,
    }),
    true,
  )
  assert.equal(coldWrite.resultLabel, "已写入缓存")
  assert.equal(coldWrite.reuseText, "写入 1,520 tokens")

  assert.equal(
    formatPromptCacheCompatNote("removed_header:session_id"),
    "已清理冲突会话请求头（session_id）",
  )
})
