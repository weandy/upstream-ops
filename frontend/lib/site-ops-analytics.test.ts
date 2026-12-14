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
  buildUsageAuditFilters,
  countUsageAuditAdvancedFilters,
  matchesUsageAuditDraft,
  newUsageAuditFilterState,
  resolveUsageAuditWindow,
  usageAuditUserDisplay,
}: typeof import("./site-ops-analytics") =
  await import(new URL("./site-ops-analytics.ts", import.meta.url).href)

test("调用排查按今日、滚动 24h/7d/30d 与上海自定义自然日生成完整时间窗", () => {
  const now = new Date("2026-12-05T15:30:00Z") // 上海 2026-12-05 23:30:00
  const wToday = resolveUsageAuditWindow("today", "", "", now)
  assert.ok("window" in wToday)
  assert.equal(wToday.window.from, "2026-12-04T16:00:00.000Z")
  assert.equal(wToday.window.to, "2026-12-05T15:30:00.000Z")

  // 上海零点整不产生 from === to 的无效区间
  const midnight = new Date("2026-12-04T16:00:00.000Z")
  const wMidnight = resolveUsageAuditWindow("today", "", "", midnight)
  assert.ok("window" in wMidnight)
  assert.ok(Date.parse(wMidnight.window.to) > Date.parse(wMidnight.window.from))

  const w24 = resolveUsageAuditWindow("24h", "", "", now)
  assert.ok("window" in w24)
  assert.equal(w24.window.from, "2026-12-04T15:30:00.000Z")
  assert.equal(w24.window.to, "2026-12-05T15:30:00.000Z")

  const w7 = resolveUsageAuditWindow("7d", "", "", now)
  assert.ok("window" in w7)
  assert.equal(Date.parse(w7.window.to) - Date.parse(w7.window.from), 7 * 86_400_000)

  const w30 = resolveUsageAuditWindow("30d", "", "", now)
  assert.ok("window" in w30)
  assert.equal(Date.parse(w30.window.to) - Date.parse(w30.window.from), 30 * 86_400_000)

  const custom = resolveUsageAuditWindow("custom", "2026-12-01", "2026-12-05", now)
  assert.ok("window" in custom)
  assert.equal(custom.window.from, "2026-11-30T16:00:00.000Z")
  assert.equal(custom.window.to, "2026-12-05T16:00:00.000Z")

  const badCustom = resolveUsageAuditWindow("custom", "2026-12-05", "2026-12-01", now)
  assert.ok("error" in badCustom)
})

test("统一筛选构建保留原始 UA/IP 与多用户邮箱 ID，不脱敏也不误截断", () => {
  const base = newUsageAuditFilterState(new Date("2026-12-05T08:00:00Z"))
  const uaExact = "  Codex_CLI/2.4 Raw UA " + "x".repeat(600) + "  "
  const built = buildUsageAuditFilters({
    ...base,
    users: [
      { user_id: "7", email: "Alice@Portal.Example.com", state: "active" },
      { user_id: "7", email: "Alice@Portal.Example.com", state: "active" },
      { user_id: "9007199254740999", email: "big@portal.example.com", state: "active" },
    ],
    apiKeyId: "53",
    groupId: "2",
    model: " claude-sonnet-4-5 ",
    billingType: "1",
    ip: "2001:db8::/32",
    ua: uaExact,
    uaMode: "exact",
    clientFamily: "codex_cli",
  })
  assert.ok("filters" in built)
  assert.deepEqual(built.filters.user_ids, ["7", "9007199254740999"])
  assert.equal(built.filters.api_key_id, "53")
  assert.equal(built.filters.group_id, "2")
  assert.equal(built.filters.model, "claude-sonnet-4-5")
  assert.equal(built.filters.billing_type, 1)
  assert.equal(built.filters.ip, "2001:db8::/32")
  assert.equal(built.filters.ua_exact, uaExact)
  assert.equal(built.filters.ua, undefined)
  assert.equal(built.filters.client_family, "codex_cli")

  const rawIp = buildUsageAuditFilters({ ...base, ip: "1.1.1.1", ipRawExact: "1.1.1.1, 2.2.2.2" })
  assert.ok("filters" in rawIp)
  assert.equal(rawIp.filters.ip_raw_exact, "1.1.1.1, 2.2.2.2")
  assert.equal(rawIp.filters.ip, undefined)

  const badKey = buildUsageAuditFilters({ ...base, apiKeyId: "0" })
  assert.ok("error" in badKey)
  assert.equal(countUsageAuditAdvancedFilters({ ...base, apiKeyId: "1", model: "gpt", billingType: "0" }), 3)
})

test("用户展示优先原始邮箱并将内部 ID 放辅助位，跳转草稿校验代际", () => {
  assert.deepEqual(usageAuditUserDisplay("10", { email: "Alice@Example.com", state: "active" }), {
    primary: "Alice@Example.com",
    secondary: "U#10",
    state: "active",
  })
  assert.deepEqual(usageAuditUserDisplay("10", { email: "", state: "pending" }), {
    primary: "邮箱待同步",
    secondary: "U#10",
    state: "pending",
  })
  assert.deepEqual(usageAuditUserDisplay("10"), { primary: "U#10", secondary: "" })

  const draft = { nonce: "n1", instanceId: 1, generation: 2, credGen: 3, userIds: ["10"] }
  assert.equal(matchesUsageAuditDraft(draft, { id: 1, generation: 2, cred_gen: 3 }), true)
  assert.equal(matchesUsageAuditDraft(draft, { id: 1, generation: 3, cred_gen: 3 }), false)
})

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

test("常规 2 分钟内实时尾差不误报缺失时段，历史缺口与同步停滞正常识别", async () => {
  const { hasMeaningfulUsageAuditGap } = await import(
    new URL("./site-ops-analytics.ts", import.meta.url).href
  )
  const win = { from: "2026-12-04T17:21:40Z", to: "2026-12-05T17:21:40Z" }

  // 7 秒实时尾差 + 7 秒前刚同步完成 -> 正常已同步
  assert.equal(
    hasMeaningfulUsageAuditGap(
      { complete: false, missing_ranges: [{ from: "2026-12-05T17:21:33Z", to: "2026-12-05T17:21:40Z" }] },
      win,
      "2026-12-05T17:21:33Z",
    ),
    false,
  )

  // 历史天数缺失（5 天前）-> 真正缺失
  assert.equal(
    hasMeaningfulUsageAuditGap(
      { complete: false, missing_ranges: [{ from: "2026-11-30T00:00:00Z", to: "2026-12-04T00:00:00Z" }] },
      { from: "2026-11-30T00:00:00Z", to: "2026-12-05T17:21:40Z" },
      "2026-12-05T17:21:33Z",
    ),
    true,
  )

  // 停滞超过 2 分钟（10 分钟未同步）-> 真正缺失
  assert.equal(
    hasMeaningfulUsageAuditGap(
      { complete: false, missing_ranges: [{ from: "2026-12-05T17:11:40Z", to: "2026-12-05T17:21:40Z" }] },
      win,
      "2026-12-05T17:11:40Z",
    ),
    true,
  )

  // 中间出现缺口（不紧贴窗口右端）-> 真正缺失
  assert.equal(
    hasMeaningfulUsageAuditGap(
      { complete: false, missing_ranges: [{ from: "2026-12-05T10:00:00Z", to: "2026-12-05T10:00:30Z" }] },
      win,
      "2026-12-05T17:21:33Z",
    ),
    true,
  )
})

test("API Key 名称格式化保留原值并兼容无名与未绑定场景", async () => {
  const { formatUsageAuditAPIKey } = await import(
    new URL("./site-ops-analytics.ts", import.meta.url).href
  )
  assert.deepEqual(formatUsageAuditAPIKey("18", "MacBook Pro "), {
    primary: "MacBook Pro ",
    idTag: "#18",
    full: "MacBook Pro  (#18)",
  })
  assert.deepEqual(formatUsageAuditAPIKey("18", ""), {
    primary: "Key #18",
    idTag: "",
    full: "Key #18",
  })
  assert.deepEqual(formatUsageAuditAPIKey("0", ""), {
    primary: "未绑定 Key",
    idTag: "#0",
    full: "未绑定 Key (#0)",
  })
})

