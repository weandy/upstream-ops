import assert from "node:assert/strict"
import test from "node:test"
import type {
  SiteOpsAccountStatusItem,
  SiteOpsAccountsStatusResponse,
  SiteOpsAnalyticsMeta,
  SiteOpsOverviewResponse,
} from "./site-ops-types"

const {
  analyticsElapsed,
  analyticsObservedAt,
  analyticsSyncIntervalLabel,
  defaultAnalyticsSyncSeconds,
  parseAnalyticsSyncInterval,
  countAbnormalAccounts,
  isAbnormalAccountStatus,
  subscriptionCacheOnly,
}: typeof import("./site-ops-analytics") =
  await import(new URL("./site-ops-analytics.ts", import.meta.url).href)

test("snapshot timestamps use the actual upstream observation", () => {
  const server = Date.UTC(2025, 0, 1)
  const meta = (at: number | null) => ({
    quality: "stale" as const, expires_at: new Date(server - 10_000).toISOString(),
    observed_at: at === null ? null : new Date(at).toISOString(), verified_at: new Date(server).toISOString(),
  })
  const base: SiteOpsAnalyticsMeta = {
    generation: 1, instance_id: 1, as_of: new Date(server).toISOString(),
    from_cache: true, backoff_until: null,
    domains: { users: meta(server - 32_000), backups: meta(server - 5_000), subscriptions: meta(null) },
  }
  assert.equal(analyticsObservedAt(base, ["users", "subscriptions"]), server - 32_000)
  assert.equal(analyticsObservedAt(base, ["users", "backups"]), server - 5_000)
  assert.equal(analyticsObservedAt(base, ["subscriptions"]), undefined)
  assert.equal(analyticsElapsed(server - 32_000, server), "32 秒前")
  assert.equal(analyticsElapsed(server - 120_000, server), "2 分钟前")
  assert.equal(analyticsElapsed(server + 1000, server), "0 秒前")
})

test("automatic sync interval preserves zero and validates custom units", () => {
  assert.equal(parseAnalyticsSyncInterval("0", "seconds"), 0)
  assert.equal(parseAnalyticsSyncInterval("1.5", "minutes"), 90)
  assert.equal(parseAnalyticsSyncInterval("1440", "minutes"), 86400)
  assert.equal(parseAnalyticsSyncInterval("60.3", "seconds"), undefined)
  assert.equal(parseAnalyticsSyncInterval("59", "seconds"), undefined)
  assert.equal(parseAnalyticsSyncInterval("1441", "minutes"), undefined)
  assert.equal(parseAnalyticsSyncInterval("", "seconds"), undefined)
  assert.equal(defaultAnalyticsSyncSeconds, 300)
  assert.equal(analyticsSyncIntervalLabel(0), "已关闭")
  assert.equal(analyticsSyncIntervalLabel(60), "每 1 分钟")
  assert.equal(analyticsSyncIntervalLabel(300), "每 5 分钟")
})

test("进入订阅首面可在 LRU 未命中时读取上游", () => {
  assert.equal(subscriptionCacheOnly("select", false), false)
  assert.equal(subscriptionCacheOnly("select", true), true)
  assert.equal(subscriptionCacheOnly("refresh", false), false)
  assert.equal(subscriptionCacheOnly("refresh", true), false)
  assert.equal(subscriptionCacheOnly("reprice", false), true)
  assert.equal(subscriptionCacheOnly("snapshot", false), true)
})

function makeAccount(partial: Partial<SiteOpsAccountStatusItem> = {}): SiteOpsAccountStatusItem {
  return {
    account_id: 1,
    name: "acc-1",
    platform: "deepseek",
    ops_available: true,
    rate_limited: false,
    overloaded: false,
    has_error: false,
    schedulable: true,
    ...partial,
  }
}

test("上游账号角标排除手动调度关闭，仅统计真实异常与开启调度但不可用", () => {
  assert.equal(isAbnormalAccountStatus(makeAccount()), false)
  // 手动关闭调度（无报错/限流/过载）不计入异常角标
  assert.equal(isAbnormalAccountStatus(makeAccount({ schedulable: false, ops_available: false })), false)
  // 未返回调度状态且无故障信号时不计入异常角标，与总览兜底口径一致
  assert.equal(isAbnormalAccountStatus(makeAccount({ schedulable: undefined, ops_available: false })), false)
  // 明确开启调度但不可用时计入异常
  assert.equal(isAbnormalAccountStatus(makeAccount({ schedulable: true, ops_available: false })), true)
  // 报错 / 限流 / 过载无论调度开关均计入异常
  assert.equal(isAbnormalAccountStatus(makeAccount({ schedulable: false, ops_available: false, has_error: true })), true)
  assert.equal(isAbnormalAccountStatus(makeAccount({ rate_limited: true })), true)
  assert.equal(isAbnormalAccountStatus(makeAccount({ overloaded: true })), true)

  const trustedAccounts: SiteOpsAccountsStatusResponse = {
    instance_id: 1,
    trust_state: "trusted",
    total_count: 4,
    available_count: 1,
    rate_limit_count: 1,
    overload_count: 0,
    error_count: 0,
    items: [
      makeAccount({ account_id: 1 }),
      makeAccount({ account_id: 2, schedulable: false, ops_available: false }),
      makeAccount({ account_id: 3, schedulable: true, ops_available: false }),
      makeAccount({ account_id: 4, rate_limited: true, ops_available: false }),
    ],
  }
  assert.equal(countAbnormalAccounts(trustedAccounts, undefined), 2)
  assert.equal(countAbnormalAccounts({ ...trustedAccounts, trust_state: "stale" }, undefined), 0)

  const overviewLatest: NonNullable<SiteOpsOverviewResponse["latest"]> = {
    observed_at: "2026-11-24T16:00:00Z",
    verified_at: "2026-11-24T16:00:00Z",
    reachable: true,
    probe_latency_ms: 120,
    field_quality: { account_availability: "trusted" },
    conc_trust_state: "trusted",
    accounts_total: 6,
    accounts_ops_available: 5,
    accounts_error: 0,
    accounts_rate_limited: 1,
    accounts_overloaded: 1,
  }
  assert.equal(countAbnormalAccounts(undefined, overviewLatest), 2)
  assert.equal(
    countAbnormalAccounts(undefined, { ...overviewLatest, field_quality: { account_availability: "stale" } }),
    0,
  )
})

