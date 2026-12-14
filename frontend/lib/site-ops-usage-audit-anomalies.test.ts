import assert from "node:assert/strict"
import test from "node:test"
import type { SiteOpsUsageAuditAnomalyDetailResult } from "./site-ops-types"

const {
  anomalyThresholdsEqual,
  buildAnomalyConfigInput,
  buildAnomalyEvidenceReport,
  fallbackAnomalyPresets,
  formatAnomalyBillingTypes,
  matchAnomalyPreset,
  validateAnomalyThresholds,
} = await import(new URL("./site-ops-usage-audit-anomalies.ts", import.meta.url).href)

test("内置三档默认关闭订阅套餐加权", () => {
  assert.equal(fallbackAnomalyPresets.relaxed.subscription_boost, 0)
  assert.equal(fallbackAnomalyPresets.standard.subscription_boost, 0)
  assert.equal(fallbackAnomalyPresets.strict.subscription_boost, 0)
})

test("异常分析阈值校验拦截越界和非整数并接受内置三档", () => {
  assert.equal(validateAnomalyThresholds(fallbackAnomalyPresets.relaxed), null)
  assert.equal(validateAnomalyThresholds(fallbackAnomalyPresets.standard), null)
  assert.equal(validateAnomalyThresholds(fallbackAnomalyPresets.strict), null)

  assert.match(
    validateAnomalyThresholds({ ...fallbackAnomalyPresets.standard, active_hours_24h: 25 }) ?? "",
    /24h 活跃小时数/,
  )
  assert.match(
    validateAnomalyThresholds({ ...fallbackAnomalyPresets.standard, concurrent_ip_subnets: 1 }) ?? "",
    /10 分钟并发网段数/,
  )
  assert.match(
    validateAnomalyThresholds({ ...fallbackAnomalyPresets.standard, script_or_ambiguous_pct: 101 }) ?? "",
    /脚本\/多跳占比/,
  )
  assert.match(
    validateAnomalyThresholds({ ...fallbackAnomalyPresets.standard, subscription_boost: 1.5 }) ?? "",
    /订阅套餐加权分/,
  )
})

test("预设匹配与配置保存载荷在内置档与自定义间准确切换", () => {
  assert.equal(matchAnomalyPreset(fallbackAnomalyPresets.standard, fallbackAnomalyPresets), "standard")
  assert.equal(matchAnomalyPreset(fallbackAnomalyPresets.strict, fallbackAnomalyPresets), "strict")

  const tweaked = { ...fallbackAnomalyPresets.standard, peak_10m_requests: 180 }
  assert.equal(anomalyThresholdsEqual(tweaked, fallbackAnomalyPresets.standard), false)
  assert.equal(matchAnomalyPreset(tweaked, fallbackAnomalyPresets), "custom")

  assert.deepEqual(buildAnomalyConfigInput("standard", fallbackAnomalyPresets.standard), {
    preset: "standard",
  })
  assert.deepEqual(buildAnomalyConfigInput("custom", tweaked), {
    preset: "custom",
    thresholds: tweaked,
  })
})

test("取证摘要原样保留原始邮箱、原始 IP 与原始 UA 不做脱敏", () => {
  const detail: SiteOpsUsageAuditAnomalyDetailResult = {
    instance_id: "1",
    generation: 2,
    cred_gen: 3,
    window: { from: "2026-12-05T00:00:00Z", to: "2026-12-06T00:00:00Z" },
    data_revision: "12",
    snapshot: "snap-1",
    coverage: { complete: true, covered_ranges: [], missing_ranges: [], expired_ranges: [] },
    effective_config: { preset: "standard", thresholds: fallbackAnomalyPresets.standard },
    user_id: "42",
    email: "alice.full@example.com",
    state: "active",
    requests: 320,
    actual_cost: 12.3456,
    total_tokens: 980000,
    severity: "high",
    risk_score: 85,
    billing_types: [1],
    unique_ips: 6,
    unique_subnets: 5,
    unique_uas: 4,
    unique_client_families: 3,
    unique_keys: 2,
    max_active_hours_24h: 23,
    max_consecutive_hours: 19,
    peak_10m_requests: 165,
    first_seen_at: "2026-12-05T00:10:00Z",
    last_seen_at: "2026-12-05T23:55:00Z",
    reasons: [
      {
        kind: "concurrent_ip_subnets",
        severity: "high",
        score: 40,
        title: "短时跨网段并发",
        summary: "Key #18 在 2 个 10 分钟窗口内同时跨 4 个网段并发调用",
        metrics: { api_key_ids: ["18"], qualifying_windows: 2, max_subnets: 4, window_minutes: 10 },
      },
    ],
    collision_windows: [
      {
        start_at: "2026-12-05T06:00:00Z",
        end_at: "2026-12-05T06:10:00Z",
        api_key_id: "18",
        api_key_name: "MacBook-Prod",
        subnet_count: 3,
        ip_count: 3,
        requests: 42,
        ips: [
          {
            ip: "203.0.113.10",
            ip_raw: "203.0.113.10",
            subnet: "203.0.113.0/24",
            requests: 20,
            client_families: ["claude_code"],
            ua_samples: ["claude-cli/1.0.42 (darwin arm64)"],
          },
        ],
      },
    ],
    shared_ips: [
      {
        ip: "198.51.100.7",
        ip_raw: "198.51.100.7",
        total_requests: 90,
        user_requests: 50,
        other_users: [
          {
            user_id: "77",
            email: "bob.partner@example.com",
            state: "active",
            requests: 40,
            first_seen_at: "2026-12-05T04:00:00Z",
            last_seen_at: "2026-12-05T08:00:00Z",
          },
        ],
      },
    ],
    hourly_activity: [],
    peak_10m_window: {
      start_at: "2026-12-05T06:00:00Z",
      end_at: "2026-12-05T06:10:00Z",
      requests: 165,
      actual_cost: 4.5,
    },
    key_breakdowns: [],
    top_ips: [],
    top_uas: [
      {
        ua_raw: "claude-cli/1.0.42 (darwin arm64)",
        client_family: "claude_code",
        client_version: "1.0.42",
        requests: 200,
        total_tokens: 600000,
        actual_cost: 8.1,
      },
    ],
    evidence_samples: [],
  }

  const report = buildAnomalyEvidenceReport(detail)
  assert.match(report, /alice\.full@example\.com/)
  assert.match(report, /bob\.partner@example\.com/)
  assert.match(report, /MacBook-Prod \(#18\)/)
  assert.match(report, /203\.0\.113\.10/)
  assert.match(report, /198\.51\.100\.7/)
  assert.match(report, /claude-cli\/1\.0\.42 \(darwin arm64\)/)
  assert.equal(formatAnomalyBillingTypes([1]), "订阅套餐")
  assert.equal(formatAnomalyBillingTypes([0, 1]), "订阅 + 按量")
})
