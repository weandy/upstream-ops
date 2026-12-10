/**
 * 本地开发用的调用明细 mock 数据。
 *
 * 只在 `pnpm dev` 且页面 URL 带 `mockUsageAudit=1` 时启用；
 * 生产构建里 import.meta.env.DEV 为 false，这个模块会被 tree-shake。
 */
import type {
  IPLocation,
  SiteOpsUsageAuditAnomalyAnalyzeRequest,
  SiteOpsUsageAuditAnomalyAnalyzeResult,
  SiteOpsUsageAuditAnomalyConfigResult,
  SiteOpsUsageAuditAnomalyConfigUpdate,
  SiteOpsUsageAuditAnomalyPreset,
  SiteOpsUsageAuditAnomalyThresholds,
  SiteOpsUsageAuditBreakdownRequest,
  SiteOpsUsageAuditClientBucket,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditClue,
  SiteOpsUsageAuditEnsureRequest,
  SiteOpsUsageAuditFilterOptionsRequest,
  SiteOpsUsageAuditFilterOptionsResponse,
  SiteOpsUsageAuditIPBucket,
  SiteOpsUsageAuditItem,
  SiteOpsUsageAuditPage,
  SiteOpsUsageAuditQueryRequest,
  SiteOpsUsageAuditQueryResponse,
  SiteOpsUsageAuditStatusRequest,
  SiteOpsUsageAuditStatusResponse,
  SiteOpsUsageAuditUABucket,
  SiteOpsUsageAuditUser,
  SiteOpsUsageAuditUserBucket,
  SiteOpsUsageAuditUsersSearchRequest,
  SiteOpsUsageAuditUsersSearchResponse,
} from "./site-ops-types"

export const usageAuditMockEnabled =
  import.meta.env.DEV &&
  typeof window !== "undefined" &&
  new URLSearchParams(window.location.search).get("mockUsageAudit") === "1"

const MOCK_REVISION = "mock-rev-1"
const MOCK_SNAPSHOT = "mock-snapshot-1"
const MOCK_NOW = Date.now()

const MOCK_USERS: SiteOpsUsageAuditUser[] = [
  { user_id: "101", email: "alice@portal.example.com", state: "active" },
  { user_id: "102", email: "bob@portal.example.com", state: "active" },
  { user_id: "103", email: "carol@portal.example.com", state: "active" },
  { user_id: "104", email: "dave@portal.example.com", state: "active" },
  { user_id: "105", email: "", state: "pending" },
]

const MOCK_KEYS = [
  { id: "9001", name: "claude-prod" },
  { id: "9002", name: "codex-team" },
  { id: "9003", name: "batch-job" },
  { id: "9004", name: "macbook-air" },
]

type MockUA = {
  ua: string
  family: SiteOpsUsageAuditClientFamily
  version: string
}

const MOCK_UAS: MockUA[] = [
  {
    ua: "Codex CLI 0.171.0 Codex Desktop/0.171.0-alpha.13.2 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1120.50957)",
    family: "codex_cli",
    version: "0.171.0",
  },
  {
    ua: "codex_cli_rs/0.171.0 (Ubuntu 22.04; x86_64) reqwest/0.12",
    family: "codex_cli",
    version: "0.171.0",
  },
  {
    ua: "Codex Desktop/0.175.0-alpha.2.1 (Macintosh; Intel Mac OS X 14_5; arm64)",
    family: "codex_cli",
    version: "0.175.0-alpha.2.1",
  },
  {
    ua: "claude-cli/2.0.14 (external, cli)",
    family: "claude_code",
    version: "2.0.14",
  },
  {
    ua: "claude-cli/2.0.11 (external, cli; darwin arm64)",
    family: "claude_code",
    version: "2.0.11",
  },
  {
    ua: "Cursor/0.48.7 (darwin arm64)",
    family: "cursor",
    version: "0.48.7",
  },
  {
    ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
    family: "browser",
    version: "131.0.0.0",
  },
  {
    ua: "curl/8.7.1",
    family: "curl",
    version: "8.7.1",
  },
  {
    ua: "python-httpx/0.27.2",
    family: "python_http",
    version: "0.27.2",
  },
  { ua: "", family: "missing", version: "" },
]

type MockIP = {
  ip: string
  raw: string
  family: 4 | 6
  ambiguous: boolean
  location: IPLocation
}

const MOCK_IPS: MockIP[] = [
  {
    ip: "114.114.114.114",
    raw: "114.114.114.114",
    family: 4,
    ambiguous: false,
    location: { country: "中国", province: "江苏", city: "南京", isp: "电信", label: "中国·江苏·南京", kind: "public" },
  },
  {
    ip: "223.5.5.5",
    raw: "223.5.5.5",
    family: 4,
    ambiguous: false,
    location: { country: "中国", province: "浙江", city: "杭州", isp: "阿里云", label: "中国·浙江·杭州", kind: "public" },
  },
  {
    ip: "8.8.8.8",
    raw: "8.8.8.8",
    family: 4,
    ambiguous: false,
    location: { country: "美国", province: "加利福尼亚", city: "山景城", isp: "Google", label: "美国", kind: "public" },
  },
  {
    ip: "2001:4860:4860::8888",
    raw: "2001:4860:4860::8888",
    family: 6,
    ambiguous: false,
    location: { country: "美国", province: "", city: "", isp: "Google", label: "美国", kind: "public" },
  },
  {
    ip: "2606:4700:4700::1111",
    raw: "2606:4700:4700::1111",
    family: 6,
    ambiguous: false,
    location: { country: "美国", province: "", city: "", isp: "Cloudflare", label: "美国", kind: "public" },
  },
  {
    ip: "192.168.1.10",
    raw: "192.168.1.10",
    family: 4,
    ambiguous: false,
    location: { label: "内网", kind: "private" },
  },
  {
    ip: "10.0.0.8",
    raw: "10.0.0.8",
    family: 4,
    ambiguous: false,
    location: { label: "内网", kind: "private" },
  },
  {
    ip: "::1",
    raw: "::1",
    family: 6,
    ambiguous: false,
    location: { label: "本地回环", kind: "loopback" },
  },
  {
    ip: "114.114.114.114",
    raw: "114.114.114.114, 10.0.0.8",
    family: 4,
    ambiguous: true,
    location: { country: "中国", province: "江苏", city: "南京", isp: "电信", label: "中国·江苏·南京", kind: "public" },
  },
]

const MOCK_MODELS = [
  { model: "claude-sonnet-5-5", upstream: "claude-sonnet-5-5", endpoint: "/v1/messages" },
  { model: "claude-opus-5-5", upstream: "claude-opus-5-5-20260101", endpoint: "/v1/messages" },
  { model: "gpt-6.2-sol", upstream: "gpt-6.2-sol", endpoint: "/v1/responses" },
  { model: "gpt-6.2-astra", upstream: "gpt-6.2-astra", endpoint: "/v1/chat/completions" },
  { model: "deepseek-v4-pro", upstream: "deepseek-v4-pro", endpoint: "/v1/chat/completions" },
]

function makeItem(index: number): SiteOpsUsageAuditItem {
  const user = MOCK_USERS[index % MOCK_USERS.length]
  const key = MOCK_KEYS[index % MOCK_KEYS.length]
  const ua = MOCK_UAS[index % MOCK_UAS.length]
  const ip = MOCK_IPS[index % MOCK_IPS.length]
  const model = MOCK_MODELS[index % MOCK_MODELS.length]
  const inputTokens = 1800 + ((index * 977) % 12000)
  const outputTokens = 350 + ((index * 431) % 4200)
  const cacheWrite = index % 4 === 0 ? 900 + ((index * 61) % 1600) : 0
  const cacheRead = 1200 + ((index * 733) % 24000)
  const totalTokens = inputTokens + outputTokens + cacheWrite + cacheRead
  const createdAt = new Date(MOCK_NOW - (index * 29 + 7) * 60_000).toISOString()
  const pricePerToken = 0.000002 + (index % 5) * 0.0000006
  return {
    id: `mock-${index + 1}`,
    user_id: user.user_id,
    api_key_id: key.id,
    api_key_name: key.name,
    account_id: "1",
    group_id: index % 3 === 0 ? "12" : null,
    created_at: createdAt,
    model: model.model,
    upstream_model: model.upstream,
    inbound_endpoint: model.endpoint,
    billing_type: index % 5 === 0 ? 1 : 0,
    ip: ip.ip,
    ip_raw: ip.raw,
    ip_ambiguous: ip.ambiguous,
    ip_family: ip.family,
    ua_raw: ua.ua,
    client_family: ua.family,
    client_version: ua.version,
    input_tokens: inputTokens,
    output_tokens: outputTokens,
    cache_creation_tokens: cacheWrite,
    cache_read_tokens: cacheRead,
    total_tokens: totalTokens,
    actual_cost: Math.round(totalTokens * pricePerToken * 1e6) / 1e6,
  }
}

const MOCK_ITEMS: SiteOpsUsageAuditItem[] = Array.from({ length: 48 }, (_, index) => makeItem(index))

export function mockUsageAuditFilterOptions(input: SiteOpsUsageAuditFilterOptionsRequest): SiteOpsUsageAuditFilterOptionsResponse {
  const { field, window, limit = 50 } = input
  const q = input.q.trim()
  const column = field === "ip" ? "ip_raw" : field === "ua" ? "ua_raw" : field
  const from = Date.parse(window.from)
  const to = Date.parse(window.to)
  const values = MOCK_ITEMS.flatMap((item) => {
    const created = Date.parse(item.created_at)
    const value = item[column]
    return created >= from && created < to && value !== "" && value.includes(q) ? [value] : []
  })
  const distinct = [...new Set(values)].sort()
  return { items: distinct.slice(0, limit), total: distinct.length, truncated: distinct.length > limit }
}

const MOCK_IP_META: Record<string, IPLocation> = (() => {
  const meta: Record<string, IPLocation> = {}
  for (const ip of MOCK_IPS) {
    meta[ip.ip] = ip.location
    meta[ip.raw] = ip.location
    if (ip.raw.startsWith("::ffff:")) meta[ip.raw.slice(7)] = ip.location
  }
  return meta
})()

function countOf(items: SiteOpsUsageAuditItem[]) {
  let totalTokens = 0
  let actualCost = 0
  for (const item of items) {
    totalTokens += item.total_tokens
    actualCost += item.actual_cost
  }
  return { requests: items.length, total_tokens: totalTokens, actual_cost: Math.round(actualCost * 1e6) / 1e6 }
}

function matchesFilters(item: SiteOpsUsageAuditItem, filters: SiteOpsUsageAuditQueryRequest["filters"]): boolean {
  if (!filters) return true
  if (filters.user_ids?.length && !filters.user_ids.some((id) => String(id) === item.user_id)) return false
  if (filters.api_key_id && String(filters.api_key_id) !== item.api_key_id) return false
  if (filters.group_id && String(filters.group_id) !== (item.group_id ?? "")) return false
  if (filters.model && filters.model.trim() && filters.model.trim() !== item.model) return false
  if (filters.upstream_model && filters.upstream_model.trim() && filters.upstream_model.trim() !== item.upstream_model) return false
  if (filters.inbound_endpoint && filters.inbound_endpoint.trim() && filters.inbound_endpoint.trim() !== item.inbound_endpoint) return false
  if (filters.billing_type !== undefined && filters.billing_type !== null && filters.billing_type !== item.billing_type) return false
  if (filters.ip && filters.ip.trim()) {
    const value = filters.ip.trim()
    if (value.includes("/")) {
      const prefix = value.split("/")[0]
      if (!item.ip?.startsWith(prefix.slice(0, prefix.lastIndexOf(".") + 1))) return false
    } else if (item.ip !== value && item.ip_raw !== value) {
      return false
    }
  }
  if (filters.ip_raw_exact && filters.ip_raw_exact !== item.ip_raw) return false
  if (filters.ip_ambiguous !== undefined && filters.ip_ambiguous !== null && Boolean(filters.ip_ambiguous) !== item.ip_ambiguous) return false
  if (filters.ua && item.ua_raw.includes(filters.ua) === Boolean(filters.ua_exclude)) return false
  if (filters.ua_exact && filters.ua_exact !== item.ua_raw) return false
  if (filters.client_family && filters.client_family !== item.client_family) return false
  return true
}

function paginate<T>(items: T[], page: number, pageSize: number): SiteOpsUsageAuditPage<T> {
  const total = items.length
  const totalPages = pageSize > 0 ? Math.ceil(total / pageSize) : 0
  const start = (page - 1) * pageSize
  return {
    items: items.slice(start, start + pageSize),
    page,
    page_size: pageSize,
    total,
    total_pages: totalPages,
  }
}

function aggregate(items: SiteOpsUsageAuditItem[]) {
  const ipBuckets = new Map<string, SiteOpsUsageAuditIPBucket>()
  const uaBuckets = new Map<string, SiteOpsUsageAuditUABucket>()
  const clientBuckets = new Map<string, SiteOpsUsageAuditClientBucket>()
  const userBuckets = new Map<string, SiteOpsUsageAuditUserBucket>()
  const ips = new Set<string>()
  const uas = new Set<string>()
  const families = new Set<string>()
  const users = new Set<string>()
  let missingIP = 0
  let missingUA = 0
  let missingTelemetry = 0
  let ambiguous = 0

  for (const item of items) {
    if (item.ip) {
      ips.add(item.ip)
      const bucket = ipBuckets.get(item.ip) ?? {
        ip: item.ip,
        ip_raw: item.ip_raw,
        requests: 0,
        total_tokens: 0,
        actual_cost: 0,
      }
      bucket.requests += 1
      bucket.total_tokens += item.total_tokens
      bucket.actual_cost += item.actual_cost
      ipBuckets.set(item.ip, bucket)
    }
    if (item.ua_raw) {
      uas.add(item.ua_raw)
      const bucket = uaBuckets.get(item.ua_raw) ?? {
        ua_raw: item.ua_raw,
        client_family: item.client_family,
        client_version: item.client_version,
        requests: 0,
        total_tokens: 0,
        actual_cost: 0,
      }
      bucket.requests += 1
      bucket.total_tokens += item.total_tokens
      bucket.actual_cost += item.actual_cost
      uaBuckets.set(item.ua_raw, bucket)
    }
    families.add(item.client_family)
    users.add(item.user_id)
    const client = clientBuckets.get(item.client_family) ?? {
      client_family: item.client_family,
      requests: 0,
      total_tokens: 0,
      actual_cost: 0,
    }
    client.requests += 1
    client.total_tokens += item.total_tokens
    client.actual_cost += item.actual_cost
    clientBuckets.set(item.client_family, client)

    const user = MOCK_USERS.find((candidate) => candidate.user_id === item.user_id)
    const userBucket = userBuckets.get(item.user_id) ?? {
      user_id: item.user_id,
      email: user?.email ?? "",
      state: user?.state ?? "missing",
      requests: 0,
      total_tokens: 0,
      actual_cost: 0,
    }
    userBucket.requests += 1
    userBucket.total_tokens += item.total_tokens
    userBucket.actual_cost += item.actual_cost
    userBuckets.set(item.user_id, userBucket)

    if (!item.ip) missingIP += 1
    if (!item.ua_raw) missingUA += 1
    if (!item.ip || !item.ua_raw) missingTelemetry += 1
    if (item.ip_ambiguous) ambiguous += 1
  }

  const byRequests = <T extends { requests: number }>(left: T, right: T) => right.requests - left.requests
  const ipList = [...ipBuckets.values()].sort(byRequests)
  const uaList = [...uaBuckets.values()].sort(byRequests)
  const clientList = [...clientBuckets.values()].sort(byRequests)
  const userList = [...userBuckets.values()].sort(byRequests)

  return {
    summary: {
      ...countOf(items),
      unique_ips: ips.size,
      unique_user_agents: uas.size,
      unique_client_families: families.size,
      unique_users: users.size,
      missing_ip_records: missingIP,
      missing_ua_records: missingUA,
      missing_telemetry_records: missingTelemetry,
      ambiguous_ip_records: ambiguous,
    },
    ipList,
    uaList,
    clientList,
    userList,
  }
}

const MOCK_CLUES: SiteOpsUsageAuditClue[] = [
  {
    kind: "multi_client_family_key",
    api_key_id: "9002",
    api_key_name: "codex-team",
    client_families: ["codex_cli", "claude_code"],
    requests: 14,
    users: [MOCK_USERS[0], MOCK_USERS[1]],
  },
  {
    kind: "shared_ip_users",
    api_key_name: "claude-prod",
    ip_addresses: ["114.114.114.114"],
    requests: 9,
    users: [MOCK_USERS[0], MOCK_USERS[2], MOCK_USERS[3]],
  },
  {
    kind: "multi_ip_key",
    api_key_id: "9003",
    api_key_name: "batch-job",
    ip_addresses: ["8.8.8.8", "2001:4860:4860::8888", "192.168.1.10"],
    requests: 11,
    users: [MOCK_USERS[2]],
  },
]

let lastAggregate: ReturnType<typeof aggregate> | null = null

export function mockUsageAuditStatus(id: number, input: SiteOpsUsageAuditStatusRequest): SiteOpsUsageAuditStatusResponse {
  const now = new Date().toISOString()
  return {
    instance_id: String(id),
    generation: input.generation,
    cred_gen: input.cred_gen,
    window: input.window,
    complete: true,
    covered_ranges: [input.window],
    missing_ranges: [],
    expired_ranges: [],
    status: "idle",
    data_revision: MOCK_REVISION,
    last_success_at: now,
    backoff_until: null,
    reason_code: "",
    progress: { verified_days: 1, committed_pages: 1 },
    directory: { state: "ready", pending_users: 0, last_success_at: now, reason_code: "" },
  }
}

export function mockUsageAuditEnsure(id: number, input: SiteOpsUsageAuditEnsureRequest): SiteOpsUsageAuditStatusResponse {
  return mockUsageAuditStatus(id, input)
}

export function mockUsageAuditUsersSearch(
  id: number,
  input: SiteOpsUsageAuditUsersSearchRequest,
): SiteOpsUsageAuditUsersSearchResponse {
  const q = (input.q ?? "").trim().toLowerCase()
  const matched = MOCK_USERS.filter((user) => {
    if (input.user_ids?.length) return input.user_ids.some((value) => String(value) === user.user_id)
    if (!q) return true
    return user.email.toLowerCase().includes(q) || user.user_id.includes(q)
  })
  const page = input.page ?? 1
  const pageSize = input.page_size ?? 50
  return {
    ...paginate(matched, page, pageSize),
    directory: { state: "ready", pending_users: 0, last_success_at: new Date().toISOString(), reason_code: "" },
  }
}

export function mockUsageAuditQuery(id: number, input: SiteOpsUsageAuditQueryRequest): SiteOpsUsageAuditQueryResponse {
  const filtered = MOCK_ITEMS.filter((item) => matchesFilters(item, input.filters))
  const aggregateResult = aggregate(filtered)
  lastAggregate = aggregateResult
  const page = input.page ?? 1
  const pageSize = input.page_size ?? 50
  return {
    ...paginate(filtered, page, pageSize),
    instance_id: String(id),
    generation: input.generation,
    cred_gen: input.cred_gen,
    window: input.window,
    data_revision: MOCK_REVISION,
    snapshot: MOCK_SNAPSHOT,
    coverage: {
      complete: true,
      covered_ranges: [input.window],
      missing_ranges: [],
      expired_ranges: [],
    },
    summary: aggregateResult.summary,
    ip_buckets: paginate(aggregateResult.ipList, 1, 20),
    ua_buckets: paginate(aggregateResult.uaList, 1, 20),
    client_buckets: paginate(aggregateResult.clientList, 1, 20),
    user_buckets: paginate(aggregateResult.userList, 1, 20),
    clues: paginate(MOCK_CLUES, 1, 20),
    ip_meta: MOCK_IP_META,
  }
}

export function mockUsageAuditBreakdown<T>(
  _id: number,
  input: SiteOpsUsageAuditBreakdownRequest,
): SiteOpsUsageAuditPage<T> {
  const aggregateResult = lastAggregate ?? aggregate(MOCK_ITEMS)
  const page = input.page ?? 1
  const pageSize = input.page_size ?? 50
  const source =
    input.dimension === "ip"
      ? aggregateResult.ipList
      : input.dimension === "ua"
        ? aggregateResult.uaList
        : input.dimension === "client"
          ? aggregateResult.clientList
          : input.dimension === "user"
            ? aggregateResult.userList
            : MOCK_CLUES
  return paginate(source as T[], page, pageSize)
}

const MOCK_THRESHOLDS: SiteOpsUsageAuditAnomalyThresholds = {
  min_user_requests: 5,
  concurrent_ip_subnets: 3,
  concurrent_windows: 4,
  wide_ip_subnets: 6,
  multi_client_families: 2,
  multi_ua_count: 3,
  shared_ip_users: 3,
  active_hours_24h: 18,
  peak_10m_requests: 120,
  script_or_ambiguous_pct: 0.5,
  script_min_requests: 20,
  subscription_boost: 1.2,
}

function mockPresets(): Record<SiteOpsUsageAuditAnomalyPreset, SiteOpsUsageAuditAnomalyThresholds> {
  return {
    relaxed: { ...MOCK_THRESHOLDS, min_user_requests: 10, wide_ip_subnets: 8, multi_ua_count: 5 },
    standard: { ...MOCK_THRESHOLDS },
    strict: { ...MOCK_THRESHOLDS, min_user_requests: 3, wide_ip_subnets: 4, multi_ua_count: 2 },
  }
}

export function mockUsageAuditAnomalyConfig(id: number): SiteOpsUsageAuditAnomalyConfigResult {
  return {
    instance_id: String(id),
    generation: 1,
    cred_gen: 1,
    preset: "standard",
    thresholds: MOCK_THRESHOLDS,
    updated_at: null,
    presets: mockPresets(),
  }
}

export function mockUsageAuditAnomalyConfigUpdate(
  id: number,
  input: SiteOpsUsageAuditAnomalyConfigUpdate,
): SiteOpsUsageAuditAnomalyConfigResult {
  return {
    instance_id: String(id),
    generation: input.generation,
    cred_gen: 1,
    preset: input.preset,
    thresholds: "thresholds" in input && input.thresholds ? input.thresholds : MOCK_THRESHOLDS,
    updated_at: new Date().toISOString(),
    presets: mockPresets(),
  }
}

export function mockUsageAuditAnomalyAnalyze(
  id: number,
  input: SiteOpsUsageAuditAnomalyAnalyzeRequest,
): SiteOpsUsageAuditAnomalyAnalyzeResult {
  return {
    instance_id: String(id),
    generation: input.generation,
    cred_gen: input.cred_gen,
    window: input.window,
    data_revision: MOCK_REVISION,
    snapshot: MOCK_SNAPSHOT,
    coverage: { complete: true, covered_ranges: [input.window], missing_ranges: [], expired_ranges: [] },
    effective_config: {
      preset: input.config_override?.preset ?? "standard",
      thresholds:
        input.config_override && "thresholds" in input.config_override && input.config_override.thresholds
          ? input.config_override.thresholds
          : MOCK_THRESHOLDS,
    },
    items: [],
    page: input.page ?? 1,
    page_size: input.page_size ?? 50,
    total: 0,
    total_pages: 0,
    summary: {
      analyzed_users: 0,
      flagged_users: 0,
      high_count: 0,
      medium_count: 0,
      low_count: 0,
      total_requests: 0,
      total_actual_cost: 0,
      rule_counts: {
        concurrent_ip_subnets: 0,
        wide_ip_dispersion: 0,
        multi_client_key: 0,
        multi_ua_key: 0,
        shared_ip_users: 0,
        always_on_activity: 0,
        high_frequency_burst: 0,
        script_or_ambiguous_traffic: 0,
      },
    },
  }
}
