/**
 * 自有 Sub2API 站点运维模块（/api/site-ops/*）API 封装（Wave 1 P0-A + P0-B）。
 */
import { apiFetch, type ApiError } from "@/lib/api"
import {
  mockUsageAuditAnomalyAnalyze,
  mockUsageAuditAnomalyConfig,
  mockUsageAuditAnomalyConfigUpdate,
  mockUsageAuditBreakdown,
  mockUsageAuditEnsure,
  mockUsageAuditFilterOptions,
  mockUsageAuditQuery,
  mockUsageAuditStatus,
  mockUsageAuditUsersSearch,
  usageAuditMockEnabled,
} from "@/lib/site-ops-usage-audit-mock"
import type {
  SiteOpsAccountCostView,
  SiteOpsAnalyticsLightsResponse,
  SiteOpsAnalyticsChannelResponse,
  SiteOpsAnalyticsUsersResponse,
  SiteOpsAnalyticsUserDetailResponse,
  SiteOpsAnalyticsSubscriptionsResponse,
  SiteOpsAnalyticsSubscriptionDetailResponse,
  SiteOpsAnalyticsMarketResponse,
  SiteOpsAnalyticsPricingResponse,
  SiteOpsAnalyticsConfig,
  SiteOpsAnalyticsReferencePriceView,
  SiteOpsAnalyticsPutReferencePriceInput,
  SiteOpsAnalyticsPriceScope,
  SiteOpsAnalyticsSubscriptionStatus,
  SiteOpsAnalyticsRange,
  SiteOpsAccountsEfficiencyResponse,
  SiteOpsAccountsStatusResponse,
  SiteOpsCreateInstanceInput,
  SiteOpsDailyReportPreview,
  SiteOpsDailyReportSendResult,
  SiteOpsErrorDetail,
  SiteOpsErrorScope,
  SiteOpsErrorsPage,
  SiteOpsErrorsQuery,
  SiteOpsEventsResponse,
  SiteOpsGroupsResponse,
  SiteOpsInstanceView,
  SiteOpsOverviewResponse,
  SiteOpsPoolForecastResponse,
  SiteOpsProbeReport,
  SiteOpsRefreshResult,
  SiteOpsRiskControlAPIKeyTestInput,
  SiteOpsRiskControlAPIKeyTestResult,
  SiteOpsRiskControlClearHashesResponse,
  SiteOpsRiskControlConfig,
  SiteOpsRiskControlDeleteHashResponse,
  SiteOpsRiskControlLogsParams,
  SiteOpsRiskControlLogsResponse,
  SiteOpsRiskControlStatus,
  SiteOpsRiskControlUnbanResponse,
  SiteOpsRiskControlUpdateConfigInput,
  SiteOpsSummaryResponse,
  SiteOpsTrendRange,
  SiteOpsTrendsResponse,
  SiteOpsUpdateAccountCostInput,
  SiteOpsUpdateInstanceInput,
  SiteOpsUsageAuditAnomalyAnalyzeRequest,
  SiteOpsUsageAuditAnomalyAnalyzeResult,
  SiteOpsUsageAuditAnomalyConfigResult,
  SiteOpsUsageAuditAnomalyConfigUpdate,
  SiteOpsUsageAuditAnomalyDetailRequest,
  SiteOpsUsageAuditAnomalyDetailResult,
  SiteOpsUsageAuditBreakdownRequest,
  SiteOpsUsageAuditEnsureRequest,
  SiteOpsUsageAuditFilterOptionsRequest,
  SiteOpsUsageAuditFilterOptionsResponse,
  SiteOpsUsageAuditPage,
  SiteOpsUsageAuditQueryRequest,
  SiteOpsUsageAuditQueryResponse,
  SiteOpsUsageAuditStatusRequest,
  SiteOpsUsageAuditStatusResponse,
  SiteOpsUsageAuditUsersSearchRequest,
  SiteOpsUsageAuditUsersSearchResponse,
} from "@/lib/site-ops-types"

export const SITE_OPS_AUTH_REQUIRED_CODE = "SITE_OPS_AUTH_REQUIRED"

/** 识别模块级 Fail-Closed 门禁拒绝（auth.enabled=false 且未开启本地只读逃生阀）。 */
export function isSiteOpsAuthRequiredError(err: unknown): boolean {
  if (!err || typeof err !== "object") return false
  const apiErr = err as ApiError
  if (apiErr.status !== 403) return false
  const body = apiErr.body as { code?: string; error?: string } | undefined
  if (body?.code === SITE_OPS_AUTH_REQUIRED_CODE) return true
  return typeof body?.error === "string" && body.error.includes(SITE_OPS_AUTH_REQUIRED_CODE)
}

export function fetchSiteOpsSummary(): Promise<SiteOpsSummaryResponse> {
  return apiFetch<SiteOpsSummaryResponse>("/site-ops/summary")
}

function usageAuditRequest<T>(
  id: number,
  path: string,
  method: "POST" | "PUT",
  input: object,
  signal?: AbortSignal,
): Promise<T> {
  return apiFetch<T>(`/site-ops/instances/${id}/analytics/usage-audit/${path}`, {
    method,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
    signal,
    cache: "no-store",
  })
}

function usageAuditPost<T>(id: number, path: string, input: object, signal?: AbortSignal): Promise<T> {
  return usageAuditRequest<T>(id, path, "POST", input, signal)
}

export function fetchSiteOpsUsageAuditStatus(
  id: number,
  input: SiteOpsUsageAuditStatusRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditStatusResponse> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditStatus(id, input))
  return usageAuditPost<SiteOpsUsageAuditStatusResponse>(id, "sync/status", input, signal)
}

export function ensureSiteOpsUsageAuditSync(
  id: number,
  input: SiteOpsUsageAuditEnsureRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditStatusResponse> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditEnsure(id, input))
  return usageAuditPost<SiteOpsUsageAuditStatusResponse>(id, "sync/ensure", input, signal)
}

export function searchSiteOpsUsageAuditUsers(
  id: number,
  input: SiteOpsUsageAuditUsersSearchRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditUsersSearchResponse> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditUsersSearch(id, input))
  return usageAuditPost<SiteOpsUsageAuditUsersSearchResponse>(id, "users/search", input, signal)
}

export function querySiteOpsUsageAudit(
  id: number,
  input: SiteOpsUsageAuditQueryRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditQueryResponse> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditQuery(id, input))
  return usageAuditPost<SiteOpsUsageAuditQueryResponse>(id, "query", input, signal)
}

export function fetchSiteOpsUsageAuditFilterOptions(
  id: number,
  input: SiteOpsUsageAuditFilterOptionsRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditFilterOptionsResponse> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditFilterOptions(input))
  return usageAuditPost<SiteOpsUsageAuditFilterOptionsResponse>(id, "filter-options", input, signal)
}

export function fetchSiteOpsUsageAuditBreakdown<T>(
  id: number,
  input: SiteOpsUsageAuditBreakdownRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditPage<T>> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditBreakdown<T>(id, input))
  return usageAuditPost<SiteOpsUsageAuditPage<T>>(id, "breakdown", input, signal)
}

export function fetchSiteOpsUsageAuditAnomalyConfig(
  id: number,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditAnomalyConfigResult> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditAnomalyConfig(id))
  return usageAuditPost<SiteOpsUsageAuditAnomalyConfigResult>(id, "anomalies/config/get", {}, signal)
}

export function updateSiteOpsUsageAuditAnomalyConfig(
  id: number,
  input: SiteOpsUsageAuditAnomalyConfigUpdate,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditAnomalyConfigResult> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditAnomalyConfigUpdate(id, input))
  return usageAuditRequest<SiteOpsUsageAuditAnomalyConfigResult>(id, "anomalies/config", "PUT", input, signal)
}

export function analyzeSiteOpsUsageAuditAnomalies(
  id: number,
  input: SiteOpsUsageAuditAnomalyAnalyzeRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditAnomalyAnalyzeResult> {
  if (usageAuditMockEnabled) return Promise.resolve(mockUsageAuditAnomalyAnalyze(id, input))
  return usageAuditPost<SiteOpsUsageAuditAnomalyAnalyzeResult>(id, "anomalies/analyze", input, signal)
}

export function fetchSiteOpsUsageAuditAnomalyUserDetail(
  id: number,
  input: SiteOpsUsageAuditAnomalyDetailRequest,
  signal?: AbortSignal,
): Promise<SiteOpsUsageAuditAnomalyDetailResult> {
  return usageAuditPost<SiteOpsUsageAuditAnomalyDetailResult>(id, "anomalies/user-detail", input, signal)
}

export function fetchSiteOpsInstances(): Promise<SiteOpsInstanceView[]> {
  return apiFetch<SiteOpsInstanceView[]>("/site-ops/instances")
}

export function createSiteOpsInstance(
  input: SiteOpsCreateInstanceInput,
): Promise<SiteOpsInstanceView> {
  return apiFetch<SiteOpsInstanceView>("/site-ops/instances", {
    method: "POST",
    body: JSON.stringify(input),
  })
}

export function updateSiteOpsInstance(
  id: number,
  input: SiteOpsUpdateInstanceInput,
): Promise<SiteOpsInstanceView> {
  return apiFetch<SiteOpsInstanceView>(`/site-ops/instances/${id}`, {
    method: "PUT",
    body: JSON.stringify(input),
  })
}

export function deleteSiteOpsInstance(id: number): Promise<{ deleted: boolean }> {
  return apiFetch<{ deleted: boolean }>(`/site-ops/instances/${id}`, {
    method: "DELETE",
  })
}

export function probeSiteOpsInstance(id: number): Promise<SiteOpsProbeReport> {
  return apiFetch<SiteOpsProbeReport>(`/site-ops/instances/${id}/probe`, {
    method: "POST",
  })
}

export function refreshSiteOpsInstance(id: number): Promise<SiteOpsRefreshResult> {
  return apiFetch<SiteOpsRefreshResult>(`/site-ops/instances/${id}/refresh`, {
    method: "POST",
  })
}

export function fetchSiteOpsOverview(id: number): Promise<SiteOpsOverviewResponse> {
  return apiFetch<SiteOpsOverviewResponse>(`/site-ops/instances/${id}/overview`)
}

export function fetchSiteOpsTrends(
  id: number,
  range: SiteOpsTrendRange = "6h",
): Promise<SiteOpsTrendsResponse> {
  const q = new URLSearchParams({ range })
  return apiFetch<SiteOpsTrendsResponse>(`/site-ops/instances/${id}/trends?${q.toString()}`)
}

export function fetchSiteOpsGroups(id: number): Promise<SiteOpsGroupsResponse> {
  return apiFetch<SiteOpsGroupsResponse>(`/site-ops/instances/${id}/groups`)
}

export function fetchSiteOpsEvents(
  id: number,
  params?: { state?: string; severity?: string; limit?: number },
): Promise<SiteOpsEventsResponse> {
  const q = new URLSearchParams()
  if (params?.state) q.set("state", params.state)
  if (params?.severity) q.set("severity", params.severity)
  if (params?.limit && params.limit > 0) q.set("limit", String(params.limit))
  const suffix = q.toString() ? `?${q.toString()}` : ""
  return apiFetch<SiteOpsEventsResponse>(`/site-ops/instances/${id}/events${suffix}`)
}

export function fetchSiteOpsErrors(
  id: number,
  params: SiteOpsErrorsQuery = {},
  signal?: AbortSignal,
): Promise<SiteOpsErrorsPage> {
  const q = new URLSearchParams()
  if (params.scope) q.set("scope", params.scope)
  if (params.time_range) q.set("time_range", params.time_range)
  if (params.view) q.set("view", params.view)
  if (params.platform?.trim()) q.set("platform", params.platform.trim())
  if (params.group_id && params.group_id > 0) q.set("group_id", String(params.group_id))
  if (params.account_id && params.account_id > 0) q.set("account_id", String(params.account_id))
  if (params.status_codes?.trim()) q.set("status_codes", params.status_codes.trim())
  if (params.resolved) q.set("resolved", params.resolved)
  if (params.q?.trim()) q.set("q", params.q.trim())
  if (params.page && params.page > 0) q.set("page", String(params.page))
  if (params.page_size && params.page_size > 0) q.set("page_size", String(params.page_size))
  const suffix = q.toString() ? `?${q.toString()}` : ""
  return apiFetch<SiteOpsErrorsPage>(`/site-ops/instances/${id}/ops-errors${suffix}`, { signal })
}

export function fetchSiteOpsErrorDetail(
  id: number,
  errorId: number,
  scope: SiteOpsErrorScope = "upstream",
  signal?: AbortSignal,
): Promise<SiteOpsErrorDetail> {
  const q = new URLSearchParams({ scope })
  return apiFetch<SiteOpsErrorDetail>(
    `/site-ops/instances/${id}/ops-errors/${errorId}?${q.toString()}`,
    { signal },
  )
}

export function fetchSiteOpsAccountsStatus(
  id: number,
  params?: { status?: string; platform?: string },
): Promise<SiteOpsAccountsStatusResponse> {
  const q = new URLSearchParams({ view: "status" })
  if (params?.status) q.set("status", params.status)
  if (params?.platform) q.set("platform", params.platform)
  return apiFetch<SiteOpsAccountsStatusResponse>(
    `/site-ops/instances/${id}/accounts?${q.toString()}`,
  )
}

export function previewSiteOpsDailyReport(id: number): Promise<SiteOpsDailyReportPreview> {
  return apiFetch<SiteOpsDailyReportPreview>(`/site-ops/instances/${id}/report/preview`, {
    method: "POST",
  })
}

export function sendSiteOpsDailyReport(id: number): Promise<SiteOpsDailyReportSendResult> {
  return apiFetch<SiteOpsDailyReportSendResult>(`/site-ops/instances/${id}/report/send`, {
    method: "POST",
  })
}

export function fetchSiteOpsPoolForecast(id: number): Promise<SiteOpsPoolForecastResponse> {
  return apiFetch<SiteOpsPoolForecastResponse>(`/site-ops/instances/${id}/pool-forecast`)
}

export function fetchSiteOpsAccountsEfficiency(
  id: number,
): Promise<SiteOpsAccountsEfficiencyResponse> {
  return apiFetch<SiteOpsAccountsEfficiencyResponse>(
    `/site-ops/instances/${id}/accounts?view=efficiency`,
  )
}

export function updateSiteOpsAccountCost(
  id: number,
  accountId: number,
  input: SiteOpsUpdateAccountCostInput,
): Promise<SiteOpsAccountCostView> {
  return apiFetch<SiteOpsAccountCostView>(
    `/site-ops/instances/${id}/accounts/${accountId}/cost`,
    {
      method: "PUT",
      body: JSON.stringify(input),
    },
  )
}

type AnalyticsOptions = { signal?: AbortSignal }
type AnalyticsRead = { force?: boolean; cache_only?: boolean }

function analyticsPath(id: number, route: string, params: Record<string, string | number | boolean | undefined> = {}) {
  const query = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined) query.set(key, typeof value === "boolean" ? String(Number(value)) : String(value))
  }
  const suffix = query.toString()
  return `/site-ops/instances/${id}/analytics/${route}${suffix ? "?" + suffix : ""}`
}

export function fetchSiteOpsAnalyticsLights(
  id: number,
  params: AnalyticsRead = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsLightsResponse>(analyticsPath(id, "lights", params), options)
}

export function fetchSiteOpsAnalyticsChannel(
  id: number,
  params: { force?: boolean } = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsChannelResponse>(analyticsPath(id, "channel-status", params), options)
}

export function fetchSiteOpsAnalyticsUsers(
  id: number,
  params: AnalyticsRead & { page?: number; top_n?: number } = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsUsersResponse>(analyticsPath(id, "users", params), options)
}

export function fetchSiteOpsAnalyticsUserDetail(
  id: number,
  userId: number,
  params: { user_page?: number; key_page?: number; force?: boolean } = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsUserDetailResponse>(analyticsPath(id, `users/${userId}`, params), options)
}

export function fetchSiteOpsAnalyticsSubscriptions(
  id: number,
  params: AnalyticsRead & { page?: number; status?: SiteOpsAnalyticsSubscriptionStatus; group_id?: number } = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsSubscriptionsResponse>(analyticsPath(id, "subscriptions", params), options)
}

export function fetchSiteOpsAnalyticsSubscriptionDetail(
  id: number,
  subscriptionId: number,
  params: AnalyticsRead & { subscription_page?: number } = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsSubscriptionDetailResponse>(analyticsPath(id, `subscriptions/${subscriptionId}`, params), options)
}

export function fetchSiteOpsAnalyticsMarket(
  id: number,
  params: AnalyticsRead & { range?: SiteOpsAnalyticsRange } = {},
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsMarketResponse>(analyticsPath(id, "market", params), options)
}

export function fetchSiteOpsAnalyticsPricing(
  id: number,
  options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsPricingResponse>(analyticsPath(id, "pricing"), options)
}

export function updateSiteOpsAnalyticsConfig(id: number, input: SiteOpsAnalyticsConfig, options: AnalyticsOptions = {}) {
  return apiFetch<SiteOpsAnalyticsConfig>(analyticsPath(id, "pricing/config"), {
    ...options, method: "PUT", body: JSON.stringify(input),
  })
}

export function putSiteOpsReferencePrice(
  id: number, scope: SiteOpsAnalyticsPriceScope, scopeId: number,
  input: SiteOpsAnalyticsPutReferencePriceInput, options: AnalyticsOptions = {},
) {
  return apiFetch<SiteOpsAnalyticsReferencePriceView>(analyticsPath(id, `reference-prices/${scope}/${scopeId}`), {
    ...options, method: "PUT", body: JSON.stringify(input),
  })
}

export function clearSiteOpsReferencePrice(
  id: number, scope: SiteOpsAnalyticsPriceScope, scopeId: number, generation: number, options: AnalyticsOptions = {},
) {
  return apiFetch<{ deleted: boolean }>(analyticsPath(id, `reference-prices/${scope}/${scopeId}`, { generation }), {
    ...options, method: "DELETE",
  })
}

export function fetchSiteOpsRiskControlStatus(
  id: number,
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlStatus> {
  return apiFetch<SiteOpsRiskControlStatus>(`/site-ops/instances/${id}/risk-control/status`, options)
}

export function fetchSiteOpsRiskControlConfig(
  id: number,
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlConfig> {
  return apiFetch<SiteOpsRiskControlConfig>(`/site-ops/instances/${id}/risk-control/config`, options)
}

export function updateSiteOpsRiskControlConfig(
  id: number,
  input: SiteOpsRiskControlUpdateConfigInput,
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlConfig> {
  return apiFetch<SiteOpsRiskControlConfig>(`/site-ops/instances/${id}/risk-control/config`, {
    ...options,
    method: "PUT",
    body: JSON.stringify(input),
  })
}

export function testSiteOpsRiskControlAPIKeys(
  id: number,
  input: SiteOpsRiskControlAPIKeyTestInput = {},
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlAPIKeyTestResult> {
  return apiFetch<SiteOpsRiskControlAPIKeyTestResult>(`/site-ops/instances/${id}/risk-control/api-keys/test`, {
    ...options,
    method: "POST",
    body: JSON.stringify(input),
  })
}

export function fetchSiteOpsRiskControlLogs(
  id: number,
  params: SiteOpsRiskControlLogsParams = {},
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlLogsResponse> {
  const q = new URLSearchParams()
  if (params.page && params.page > 0) q.set("page", String(params.page))
  if (params.page_size && params.page_size > 0) q.set("page_size", String(params.page_size))
  if (params.result) q.set("result", params.result)
  if (params.group_id && params.group_id > 0) q.set("group_id", String(params.group_id))
  if (params.endpoint) q.set("endpoint", params.endpoint)
  if (params.search) q.set("search", params.search)
  if (params.from) q.set("from", params.from)
  if (params.to) q.set("to", params.to)
  const suffix = q.toString() ? `?${q.toString()}` : ""
  return apiFetch<SiteOpsRiskControlLogsResponse>(`/site-ops/instances/${id}/risk-control/logs${suffix}`, options)
}

export function unbanSiteOpsRiskControlUser(
  id: number,
  userId: number,
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlUnbanResponse> {
  return apiFetch<SiteOpsRiskControlUnbanResponse>(`/site-ops/instances/${id}/risk-control/users/${userId}/unban`, {
    ...options,
    method: "POST",
  })
}

export function deleteSiteOpsRiskControlHash(
  id: number,
  inputHash: string,
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlDeleteHashResponse> {
  return apiFetch<SiteOpsRiskControlDeleteHashResponse>(`/site-ops/instances/${id}/risk-control/hashes`, {
    ...options,
    method: "DELETE",
    body: JSON.stringify({ input_hash: inputHash }),
  })
}

export function clearSiteOpsRiskControlHashes(
  id: number,
  options: AnalyticsOptions = {},
): Promise<SiteOpsRiskControlClearHashesResponse> {
  return apiFetch<SiteOpsRiskControlClearHashesResponse>(`/site-ops/instances/${id}/risk-control/hashes/all`, {
    ...options,
    method: "DELETE",
  })
}
