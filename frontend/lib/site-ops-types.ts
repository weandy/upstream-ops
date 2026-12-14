/**
 * 自有 Sub2API 站点运维模块（siteops · Wave 1 P0-A + P0-B）前端类型契约。
 * 与 backend/siteops/types.go 一一对应；所有缺失/未授权/未证实字段均可能为 null/undefined，绝不伪造为 0。
 */

import type { IPLocation, IPLocationKind } from "@/lib/api-types"
export type { IPLocation, IPLocationKind }

export type SiteOpsReachabilityState = "reachable" | "unreachable" | "unknown"

export type SiteOpsInstanceStatus =
  | "online"
  | "degraded"
  | "offline"
  | "auth_error"
  | "paused_no_auth"
  | "pending"

export type SiteOpsCapabilityState =
  | "supported"
  | "forbidden"
  | "ops_disabled"
  | "unsupported"
  | "error"
  | "unknown"

export type SiteOpsFieldQualityState =
  | "trusted"
  | "unverified_zero"
  | "stale"
  | "disabled"
  | "unauthorized"
  | "unavailable"

export type SiteOpsTrendRange = "1h" | "6h" | "24h" | "7d" | "14d"

export interface SiteOpsEndpointCapability {
  state: SiteOpsCapabilityState
  http_status?: number
  fallback_target?: string
  reason?: string
  checked_at: string
}

export type SiteOpsCapabilitiesMap = Record<string, SiteOpsEndpointCapability>
export type SiteOpsFieldQualityMap = Record<string, SiteOpsFieldQualityState>

export interface SiteOpsJobHeartbeat {
  job_name: string
  status: string
  last_success_at?: string | null
  last_run_at?: string | null
  has_error: boolean
  error_summary?: string
}

export interface SiteOpsPlatformPoolSummary {
  platform: string
  accounts_total: number
  accounts_ops_available: number
  accounts_rate_limited: number
  accounts_overloaded: number
  accounts_error: number
  conc_used?: number | null
  conc_max?: number | null
  conc_waiting?: number | null
  load_percent?: number | null
}

export interface SiteOpsInstanceView {
  id: number
  name: string
  slug: string
  base_url: string
  api_key_set: boolean
  api_key_hint: string
  key_kind: "scoped" | "full" | string
  cred_gen: number
  generation: number
  proxy_enabled: boolean
  enabled: boolean
  sort_order: number
  poll_interval_seconds: number
  capabilities: SiteOpsCapabilitiesMap
  last_reachability: SiteOpsReachabilityState
  last_status: SiteOpsInstanceStatus
  last_health_score?: number | null
  last_version: string
  last_observed_at?: string | null
  last_verified_at?: string | null
  backoff_until?: string | null
  last_error_code?: string
  last_error_summary?: string
  created_at: string
  updated_at: string
}

export interface SiteOpsCreateInstanceInput {
  name: string
  slug?: string
  base_url: string
  api_key: string
  key_kind?: "scoped" | "full"
  proxy_enabled?: boolean
  enabled?: boolean
  sort_order?: number
  poll_interval_seconds?: number
}

export interface SiteOpsUpdateInstanceInput {
  name?: string
  slug?: string
  base_url?: string
  api_key?: string
  key_kind?: "scoped" | "full"
  proxy_enabled?: boolean
  enabled?: boolean
  sort_order?: number
  poll_interval_seconds?: number
}

export interface SiteOpsHealthProbeResult {
  reachable: boolean
  http_status: number
  latency_ms: number
  checked_at: string
  error_code?: string
  sanitized_error?: string
}

export interface SiteOpsProbeReport {
  instance_id: number
  reachability: SiteOpsReachabilityState
  health: SiteOpsHealthProbeResult
  version?: string
  capabilities: SiteOpsCapabilitiesMap
  probed_at: string
}

export interface SiteOpsInstanceSummaryItem {
  id: number
  name: string
  slug: string
  sort_order?: number
  enabled: boolean
  last_reachability: SiteOpsReachabilityState
  last_status: SiteOpsInstanceStatus
  health_score?: number | null
  sla_percent_1h?: number | null
  qps_current?: number | null
  conc_used?: number | null
  conc_max?: number | null
  conc_trust_state: SiteOpsFieldQualityState
  accounts_total?: number | null
  accounts_ops_available?: number | null
  accounts_error?: number | null
  active_alert_count?: number
  backoff_until?: string | null
  last_version: string
  last_observed_at?: string | null
  last_verified_at?: string | null
  last_error_code?: string
  last_error_summary?: string
}

export interface SiteOpsSummaryResponse {
  polling_active: boolean
  auth_enabled: boolean
  total_count: number
  online_count: number
  degraded_count: number
  offline_count: number
  disabled_count?: number
  pending_count?: number
  instances: SiteOpsInstanceSummaryItem[]
}

export interface SiteOpsSnapshotView {
  observed_at: string
  verified_at: string
  reachable: boolean
  probe_latency_ms: number
  field_quality: SiteOpsFieldQualityMap
  health_score?: number | null
  uptime_seconds?: number | null
  cpu_percent?: number | null
  mem_percent?: number | null
  mem_used_mb?: number | null
  db_ok?: boolean | null
  db_conn_active?: number | null
  db_conn_waiting?: number | null
  db_max_open_conns?: number | null
  redis_ok?: boolean | null
  redis_conn_total?: number | null
  redis_conn_idle?: number | null
  redis_pool_size?: number | null
  goroutine_count?: number | null
  queue_depth?: number | null
  account_switch_count_1m?: number | null
  estimated_switch_pct_1m?: number | null
  sla_percent_1h?: number | null
  error_rate_percent_1h?: number | null
  upstream_error_rate_percent_1h?: number | null
  req_total_1h?: number | null
  err_total_1h?: number | null
  upstream_429_1h?: number | null
  upstream_529_1h?: number | null
  upstream_err_excl_429_529_1h?: number | null
  qps_current?: number | null
  qps_peak?: number | null
  tps_current?: number | null
  rpm_5m?: number | null
  tpm_5m?: number | null
  ttft_p50_ms?: number | null
  ttft_p95_ms?: number | null
  duration_p95_ms?: number | null
  output_tps_p50?: number | null
  conc_used?: number | null
  conc_max?: number | null
  conc_waiting?: number | null
  conc_load_percent?: number | null
  conc_trust_state: SiteOpsFieldQualityState
  conc_trust_reason?: string
  accounts_total?: number | null
  accounts_ops_available?: number | null
  accounts_rate_limited?: number | null
  accounts_overloaded?: number | null
  accounts_error?: number | null
  system_metrics_at?: string | null
  job_heartbeats?: SiteOpsJobHeartbeat[]
  platform_breakdown?: SiteOpsPlatformPoolSummary[]
}

export interface SiteOpsOverviewResponse {
  instance: SiteOpsInstanceView
  latest?: SiteOpsSnapshotView | null
  system_metrics_resolution: string
  sla_denominator_note: string
  ops_availability_label: string
  configured_capacity_label: string
}

export interface SiteOpsTrendPoint {
  observed_at: string
  verified_at: string
  reachable: boolean
  probe_latency_ms: number
  health_score?: number | null
  sla_percent_1h?: number | null
  error_rate_percent_1h?: number | null
  upstream_error_rate_percent_1h?: number | null
  account_switch_count_1m?: number | null
  qps_current?: number | null
  ttft_p95_ms?: number | null
  duration_p95_ms?: number | null
  cpu_percent?: number | null
  mem_percent?: number | null
  conc_used?: number | null
  conc_max?: number | null
  conc_trust_state: SiteOpsFieldQualityState
  accounts_total?: number | null
  accounts_ops_available?: number | null
}

export interface SiteOpsTrendsResponse {
  instance_id: number
  range: SiteOpsTrendRange | string
  points: SiteOpsTrendPoint[]
}

export interface SiteOpsGroupCapacityItem {
  group_id: number
  group_name: string
  platform: string
  observed_at: string
  trust_state: SiteOpsFieldQualityState
  trust_reason?: string
  accounts_total: number
  accounts_ops_available: number
  accounts_rate_limited: number
  accounts_overloaded: number
  accounts_error: number
  single_point_risk: boolean
  conc_used?: number | null
  conc_max?: number | null
  conc_waiting?: number | null
  load_percent?: number | null
  sessions_used?: number | null
  sessions_max?: number | null
  rpm_used?: number | null
  rpm_max?: number | null
  pool_exhaust_risk_count?: number
}

export interface SiteOpsGroupsResponse {
  instance_id: number
  observed_at?: string | null
  trust_state: SiteOpsFieldQualityState
  trust_reason?: string
  ops_availability_label: string
  configured_capacity_label: string
  platform_breakdown: SiteOpsPlatformPoolSummary[]
  groups: SiteOpsGroupCapacityItem[]
}

export type SiteOpsRefreshOutcome =
  | "updated"
  | "verified_unchanged"
  | "partial"
  | "backoff"
  | "failed"

export interface SiteOpsRefreshResult {
  instance_id: number
  snapshot?: SiteOpsSnapshotView | null
  status: SiteOpsInstanceStatus
  message?: string
  outcome?: SiteOpsRefreshOutcome
  retry_at?: string | null
}

// ---------- Wave 2 (P1-A: M6 零广播告警 + 运维日报 + 异常号面板) ----------

export type SiteOpsEventSeverity = "critical" | "warning" | "info" | string
export type SiteOpsEventState = "firing" | "resolved" | string
export type SiteOpsDeliveryStatus = "pending" | "sent" | "failed" | "skipped_cooldown" | string

export interface SiteOpsSubscriptionConfig {
  enabled: boolean
  instance_ids: string[]
  events: string[]
}

export interface SiteOpsEventDelivery {
  id: number
  event_id: number
  notify_channel_id: number
  channel_name?: string
  channel_type?: string
  delivery_kind: "alert" | "recovery" | "daily_report" | string
  status: SiteOpsDeliveryStatus
  attempts: number
  next_retry_at?: string | null
  last_error?: string
  sent_at?: string | null
  created_at: string
}

export interface SiteOpsEventItem {
  id: number
  instance_id: number
  severity: SiteOpsEventSeverity
  rule_key: string
  resource_key: string
  required_domains: string[]
  state: SiteOpsEventState
  consecutive_hits: number
  title: string
  summary: string
  detail?: Record<string, unknown>
  fired_at: string
  resolved_at?: string | null
  deliveries: SiteOpsEventDelivery[]
  created_at: string
  updated_at: string
}

export interface SiteOpsEventsResponse {
  instance_id: number
  firing_count: number
  items: SiteOpsEventItem[]
}

export interface SiteOpsAccountStatusItem {
  account_id: number
  name: string
  platform: string
  type?: string
  status?: string
  schedulable?: boolean | null
  ops_available: boolean
  rate_limited: boolean
  overloaded: boolean
  has_error: boolean
  error_summary?: string
  conc_used?: number | null
  conc_max?: number | null
  conc_waiting?: number | null
  group_ids?: number[]
  expires_at?: string | null
  rate_limit_reset_at?: string | null
  overload_until?: string | null
  temp_unschedulable_until?: string | null
}

export interface SiteOpsAccountsStatusResponse {
  instance_id: number
  observed_at?: string | null
  trust_state: SiteOpsFieldQualityState
  total_count: number
  available_count: number
  rate_limit_count: number
  overload_count: number
  error_count: number
  items: SiteOpsAccountStatusItem[]
}

export interface SiteOpsDailyReportMetrics {
  window_start_utc8: string
  window_end_utc8: string
  sample_count: number
  reachable_sample_count: number
  sla_percent_24h?: number | null
  sla_note: string
  req_total_24h?: number | null
  err_total_24h?: number | null
  ttft_p95_ms_24h?: number | null
  duration_p95_ms_24h?: number | null
  latency_24h_note: string
  peak_conc_used?: number | null
  peak_conc_max?: number | null
  total_switches_1m: number
  peak_switches_1m: number
  current_accounts_total?: number | null
  current_accounts_error?: number | null
  active_firing_alerts: number
}

export interface SiteOpsDailyReportPreview {
  instance_id: number
  instance_name: string
  date_utc8: string
  generated_at: string
  subject: string
  body: string
  metrics: SiteOpsDailyReportMetrics
}

export interface SiteOpsDailyReportSendResult {
  preview: SiteOpsDailyReportPreview
  matched_targets: number
  deliveries: SiteOpsEventDelivery[]
}

// ---------- Wave 3 (P1-B: M4 被动号池周期预测 + M5 单号成本效率) ----------

export type SiteOpsForecastStatus =
  | "safe"
  | "tight"
  | "will_exhaust"
  | "will_exhaust_high"
  | "exhausted"
  | "idle"
  | "insufficient_data"
  | string

export type SiteOpsForecastConfidence = "high" | "medium" | "low" | string

export type SiteOpsPassiveSupport =
  | "passive_proven"
  | "passive_unverified"
  | "excluded_payg"
  | string

export interface SiteOpsWindowForecastView {
  window_key: string
  source: string
  window_duration_sec: number
  utilization: number
  resets_at?: string | null
  remaining_seconds: number
  upstream_observed_at: string
  burn_rate_per_hour?: number | null
  eta_seconds?: number | null
  predicted_end_util?: number | null
  margin_hours?: number | null
  forecast_status: SiteOpsForecastStatus
  confidence: SiteOpsForecastConfidence
  note?: string
}

export interface SiteOpsAccountForecastView {
  account_id: number
  name: string
  platform: string
  account_type: string
  group_ids?: number[]
  passive_support: SiteOpsPassiveSupport
  passive_support_reason?: string
  expires_at?: string | null
  earliest_blocking_window?: string
  overall_status: SiteOpsForecastStatus
  overall_confidence: SiteOpsForecastConfidence
  earliest_eta_seconds?: number | null
  earliest_margin_hours?: number | null
  windows: SiteOpsWindowForecastView[]
}

export interface SiteOpsGroupForecastRiskView {
  group_id: number
  group_name: string
  platform: string
  proven_accounts: number
  unverified_accounts: number
  excluded_payg_accounts: number
  exhausted_count: number
  will_exhaust_high_count: number
  will_exhaust_count: number
  tight_count: number
  safe_or_idle_count: number
  insufficient_data_count: number
  high_risk_ratio_pct?: number | null
  cannot_sustain_risk: boolean
  risk_note?: string
}

export interface SiteOpsPoolForecastResponse {
  instance_id: number
  observed_at?: string | null
  trust_state: SiteOpsFieldQualityState
  reset_constraint_note: string
  passive_matrix_note: string
  proven_count: number
  unverified_count: number
  excluded_payg_count: number
  exhausted_count: number
  will_exhaust_high_count: number
  will_exhaust_count: number
  tight_count: number
  safe_or_idle_count: number
  insufficient_count: number
  groups: SiteOpsGroupForecastRiskView[]
  accounts: SiteOpsAccountForecastView[]
}

export interface SiteOpsAccountEfficiencyItem {
  account_id: number
  name: string
  platform: string
  account_type: string
  status?: string
  current_concurrency: number
  stats_source: string
  days_window: number
  total_requests: number
  total_tokens: number
  standard_cost_30d: number
  account_cost_30d: number
  user_cost_30d: number
  today_requests: number
  today_standard_cost: number
  today_account_cost: number
  today_user_cost: number
  monetization_ratio?: number | null
  output_per_concurrency_usd?: number | null
  req_per_concurrency?: number | null
  window_full_leverage_usd?: number | null
  window_leverage_key?: string
  monthly_cost_usd?: number | null
  monthly_cost_note?: string
  standard_cost_leverage?: number | null
  user_cost_per_monthly_ref?: number | null
  cost_updated_at?: string | null
}

export interface SiteOpsAccountsEfficiencyResponse {
  instance_id: number
  observed_at?: string | null
  trust_state: SiteOpsFieldQualityState
  today_stats_batch_gated: boolean
  today_stats_batch_gate_note: string
  metric_semantics_note: string
  items: SiteOpsAccountEfficiencyItem[]
}

export interface SiteOpsUpdateAccountCostInput {
  monthly_cost_usd: number
  note: string
}

export interface SiteOpsAccountCostView {
  instance_id: number
  account_id: number
  monthly_cost_usd: number
  note: string
  updated_at: string
}

// 运营分析视图与 backend/siteops/types_analytics.go 的 JSON 字段对应。
export type SiteOpsAnalyticsSafetyLightLevel = "green" | "amber" | "red" | "unknown"
export type SiteOpsAnalyticsPriceScope = "group" | "subscription"
export type SiteOpsAnalyticsCurrency = "CNY" | "USD"
export type SiteOpsAnalyticsRange = "30d" | "7d"
export type SiteOpsAnalyticsSubscriptionStatus = "active" | "expired" | "all"

export interface SiteOpsAnalyticsConfig {
  sync_interval_seconds?: number
  cny_per_usd: number
  leverage_warn_threshold: number
  leverage_danger_threshold: number
  near_full_pct?: number
  under_use_pct?: number
  high_concurrency_pct?: number
  unlimited_target_usd?: number
}

export interface SiteOpsAnalyticsDateRange {
  start_date: string
  end_date: string
  timezone: string
}

export interface SiteOpsAnalyticsPage<T> {
  items: T[] | null
  page: number
  page_size: number
  total: number | null
  has_more: boolean | null
  truncated: boolean
}

export interface SiteOpsAnalyticsDomainMeta {
  quality: SiteOpsFieldQualityState
  observed_at: string | null
  verified_at: string | null
  expires_at: string | null
  reason?: string
}

export interface SiteOpsAnalyticsMeta {
  instance_id: number
  generation: number
  as_of: string
  from_cache: boolean
  backoff_until: string | null
  domains: Record<string, SiteOpsAnalyticsDomainMeta>
}

export interface SiteOpsAnalyticsRiskControlLampView {
  level: SiteOpsAnalyticsSafetyLightLevel
  quality: SiteOpsFieldQualityState
  reasons: string[] | null
  observed_at: string | null
  engine?: string
  enabled: boolean | null
  risk_control_enabled: boolean | null
  mode?: string
  queue_size: number | null
  queue_length: number | null
  queue_usage_percent: number | null
  enqueued: number | null
  dropped: number | null
  processed: number | null
  errors: number | null
  pre_block_checked: number | null
  pre_block_allowed: number | null
  pre_block_blocked: number | null
  pre_block_errors: number | null
  pre_block_avg_latency_ms: number | null
  pre_block_api_key_available_count: number | null
  flagged_hash_count: number | null
}

export interface SiteOpsAnalyticsBackupLampView {
  file_name?: string
  level: SiteOpsAnalyticsSafetyLightLevel
  quality: SiteOpsFieldQualityState
  reasons: string[] | null
  observed_at: string | null
  total_count: number
  latest_status?: string
  backup_type?: string
  size_bytes: number | null
  started_at: string | null
  finished_at: string | null
  expires_at: string | null
  last_completed_at: string | null
  age_hours: number | null
}

export interface SiteOpsAnalyticsLightsResponse extends SiteOpsAnalyticsMeta {
  risk_control: SiteOpsAnalyticsRiskControlLampView
  backup: SiteOpsAnalyticsBackupLampView
  channel_monitor: SiteOpsEndpointCapability
}

export interface SiteOpsAnalyticsChannelResponse extends SiteOpsAnalyticsMeta {
  capability: SiteOpsEndpointCapability
  note: string
}

export interface SiteOpsAnalyticsCacheMetricsView {
  input_tokens: number | null
  output_tokens: number | null
  cache_creation_tokens: number | null
  cache_read_tokens: number | null
  total_tokens: number | null
  effective_input_tokens: number | null
  input_mode: string
  token_quality: SiteOpsFieldQualityState
  cache_read_hit_pct: number | null
  cache_write_pct: number | null
  cache_rw_ratio: number | null
}

export interface SiteOpsAnalyticsUsageWindowView {
  start_date: string
  end_date: string
  timezone: string
  observed_at: string | null
  quality: SiteOpsFieldQualityState
  requests: number | null
  standard_usd: number | null
  actual_usd: number | null
  account_usd: number | null
  has_cost_spread: boolean
  average_duration_ms: number | null
  cache: SiteOpsAnalyticsCacheMetricsView
}

export interface SiteOpsAnalyticsOperationalTagView {
  key: string
  sub_kind?: string
  label: string
  severity: string
  reason: string
}

export type SiteOpsUserActivityState = "active" | "drop" | "idle_balance" | "low"

export interface SiteOpsAnalyticsUserRow {
  user_id: number
  email?: string | null
  email_masked: string | null
  role: string
  status: string
  created_at: string | null
  balance_usd: number | null
  concurrency_limit: number | null
  today_actual_usd: number | null
  recent_aggregate_actual_usd: number | null
  by_platform: SiteOpsAnalyticsPlatformCostBrief[] | null
  live_concurrency: SiteOpsAnalyticsUserConcurrencyView | null
  active_sub_count: number
  nearest_sub_expires_days: number | null
  active_subscriptions?: SiteOpsAnalyticsSubscriptionRow[] | null
  activity_state?: SiteOpsUserActivityState | string
  enrichment_state: string
  all_time: SiteOpsAnalyticsUsageWindowView | null
  last_7d: SiteOpsAnalyticsUsageWindowView | null
  tags: SiteOpsAnalyticsOperationalTagView[] | null
}

export interface SiteOpsAnalyticsUsersSummary {
  users_seen: number
  users_coverage: string
  subs_coverage: string
  active_today_users: number
  today_actual_usd: number | null
  evaluated_users: number
  active_subs_seen: number
  expiring_soon_subs_seen: number
  queueing_users_seen: number
  tag_counts: Record<string, number>
}

export interface SiteOpsAnalyticsUsersResponse extends SiteOpsAnalyticsMeta {
  analytics_config?: SiteOpsAnalyticsConfig
  top_n: number
  summary: SiteOpsAnalyticsUsersSummary
  users: SiteOpsAnalyticsPage<SiteOpsAnalyticsUserRow>
}

export interface SiteOpsAnalyticsUserAPIKeyCostView {
  name?: string
  api_key_id: number
  group_id: number | null
  group_name?: string
  status: string
  created_at: string | null
  last_used_at: string | null
  today_actual_usd: number | null
  upstream_total_actual_usd: number | null
  quality: SiteOpsFieldQualityState
}

export interface SiteOpsAnalyticsUserDetailResponse extends SiteOpsAnalyticsMeta {
  user: SiteOpsAnalyticsUserRow
  last_30d: SiteOpsAnalyticsUsageWindowView | null
  subscriptions: SiteOpsAnalyticsUserSubscriptionBrief[] | null
  api_keys: SiteOpsAnalyticsPage<SiteOpsAnalyticsUserAPIKeyCostView>
}

export interface SiteOpsAnalyticsRollingWindowView {
  limit_usd: number | null
  used_usd: number | null
  remaining_usd: number | null
  percentage: number | null
  window_start: string | null
  resets_at: string | null
  resets_in_seconds: number | null
  source: string
  quality: SiteOpsFieldQualityState
}

export interface SiteOpsAnalyticsSubscriptionTermLayerView {
  start_at: string
  end_at: string
  observed_until: string | null
  cycle_index: number
  total_cycles: number
  duration_days: number
  elapsed_hours: number
  remaining_hours: number
  forecast_status: string
  usage: SiteOpsAnalyticsUsageWindowView | null
  group_usage: SiteOpsAnalyticsUsageWindowView | null
  boundary_approx: boolean
  day_boundary_note?: string
  burn_slow_usd_day: number | null
  burn_fast_usd_day: number | null
  burn_fast_source?: string
  burn_effective_usd_day: number | null
  uncapped_estimate_usd: number | null
  projected_end_usd: number | null
  theoretical_max_usd: number | null
  cap_state: string
  capped_by_limit: boolean
  cap_binding_window?: string
  confidence: string
  reason?: string
}

export interface SiteOpsAnalyticsReferencePriceView {
  instance_id: number
  scope: SiteOpsAnalyticsPriceScope
  scope_id: number
  currency: SiteOpsAnalyticsCurrency
  monthly_minor: number
  cny_per_usd_micros: number | null
  updated_at: string
}

export interface SiteOpsAnalyticsSubscriptionPricingCompare {
  price_source: string
  reference_price: SiteOpsAnalyticsReferencePriceView | null
  effective_fx: number
  proration: number | null
  cycle_ref_native: number | null
  cycle_ref_usd: number | null
  term_ref_usd: number | null
  actual_leverage_x: number | null
  projected_leverage_x: number | null
  margin_risk: string
}

export type SiteOpsSubscriptionForecastVerdict =
  | "observing"
  | "exhausted"
  | "will_hit"
  | "near_full"
  | "on_track"
  | "under_use"
  | "expired"
  | string

export interface SiteOpsSubscriptionForecastSummary {
  cycle_days: number
  elapsed_days: number
  remaining_days: number
  time_progress_pct: number
  used_usd: number | null
  quota_cap_usd: number | null
  is_unlimited: boolean
  used_pct: number | null
  burn_usd_day: number | null
  projected_end_usd: number | null
  projected_pct: number | null
  days_to_exhaust: number | null
  verdict: SiteOpsSubscriptionForecastVerdict
}

export interface SiteOpsAnalyticsSubscriptionRow {
  subscription_id: number
  user_id: number
  user_email?: string | null
  user_email_masked: string | null
  group_id: number
  group_name: string
  platform: string
  status: string
  cycle_state: string
  starts_at: string | null
  expires_at: string | null
  expires_in_days: number | null
  cycle_index: number
  total_cycles: number
  sub_cycle_start: string | null
  sub_cycle_end: string | null
  same_as_term: boolean
  attribution: string
  attribution_reason?: string
  daily_window: SiteOpsAnalyticsRollingWindowView
  weekly_window: SiteOpsAnalyticsRollingWindowView
  monthly_window: SiteOpsAnalyticsRollingWindowView
  forecast?: SiteOpsSubscriptionForecastSummary | null
  pricing_compare: SiteOpsAnalyticsSubscriptionPricingCompare
}

export interface SiteOpsAnalyticsSubscriptionsResponse extends SiteOpsAnalyticsMeta {
  analytics_config: SiteOpsAnalyticsConfig
  groups: SiteOpsAnalyticsGroupOption[] | null
  subscriptions: SiteOpsAnalyticsPage<SiteOpsAnalyticsSubscriptionRow>
}

export interface SiteOpsAnalyticsSubscriptionDetailResponse extends SiteOpsAnalyticsMeta {
  analytics_config: SiteOpsAnalyticsConfig
  subscription: SiteOpsAnalyticsSubscriptionRow
  current_sub_cycle: SiteOpsAnalyticsSubscriptionTermLayerView | null
  continuous_term: SiteOpsAnalyticsSubscriptionTermLayerView | null
}

export interface SiteOpsAnalyticsModelRowView {
  model: string
  requests: number | null
  standard_usd: number | null
  actual_usd: number | null
  account_usd: number | null
  has_cost_spread: boolean
  cache: SiteOpsAnalyticsCacheMetricsView
  mismatch_requests: number | null
  has_mismatch: boolean
  quality: SiteOpsFieldQualityState
}

export interface SiteOpsAnalyticsModelMismatchRowView {
  requested_model: string
  upstream_model?: string
  requests: number | null
  actual_usd: number | null
}

export interface SiteOpsAnalyticsModelMismatchSummaryView {
  quality: SiteOpsFieldQualityState
  total_requests: number | null
  model_rows: number
  rows: SiteOpsAnalyticsModelMismatchRowView[] | null
}

export interface SiteOpsAnalyticsGroupMarketRowView {
  group_id: number
  group_name: string
  platform: string
  subscription_type?: string
  rate_multiplier: number | null
  active_sub_count: number | null
  requests: number | null
  standard_usd: number | null
  actual_usd: number | null
  account_usd: number | null
  has_cost_spread: boolean
  reference_price: SiteOpsAnalyticsReferencePriceView | null
  ref_monthly_usd: number | null
  quality: SiteOpsFieldQualityState
}

export interface SiteOpsAnalyticsMarketResponse extends SiteOpsAnalyticsMeta {
  range: SiteOpsAnalyticsRange
  date_range: SiteOpsAnalyticsDateRange
  analytics_config: SiteOpsAnalyticsConfig
  total_requests: number | null
  total_actual_usd: number | null
  total_account_usd: number | null
  has_cost_spread: boolean
  models: SiteOpsAnalyticsModelRowView[] | null
  mismatches: SiteOpsAnalyticsModelMismatchSummaryView
  groups: SiteOpsAnalyticsGroupMarketRowView[] | null
}

export interface SiteOpsAnalyticsPricingResponse {
  instance_id: number
  generation: number
  config: SiteOpsAnalyticsConfig
  prices: SiteOpsAnalyticsReferencePriceView[] | null
}

export interface SiteOpsAnalyticsPutReferencePriceInput {
  generation: number
  currency: SiteOpsAnalyticsCurrency
  monthly_minor: number
  cny_per_usd_micros?: number | null
}

export interface SiteOpsAnalyticsPlatformCostBrief {
  platform: string
  today_actual_usd: number | null
  recent_actual_usd: number | null
}

export interface SiteOpsAnalyticsUserConcurrencyView {
  current_in_use: number | null
  max_capacity: number | null
  load_percentage: number | null
  waiting_in_queue: number | null
  peak_in_use?: number | null
  peak_waiting?: number | null
  full_load_hits?: number | null
  peak_at?: string | null
  peak_window_days?: number
}

export interface SiteOpsAnalyticsUserSubscriptionBrief {
  subscription_id: number
  group_id: number
  group_name: string
  platform: string
  status: string
  starts_at: string | null
  expires_at: string | null
  expires_in_days: number | null
}

export interface SiteOpsAnalyticsGroupOption {
  group_id: number
  group_name: string
  platform: string
  reference_price: SiteOpsAnalyticsReferencePriceView | null
}

export type SiteOpsUsageAuditID = string
export type SiteOpsUsageAuditIDInput = string | number

export type SiteOpsUsageAuditClientFamily =
  | "claude_code" | "codex_cli" | "cursor" | "cherry_studio" | "cline" | "roo_code"
  | "opencode" | "aider" | "lobechat" | "chatbox" | "nextchat" | "anthropic_sdk"
  | "openai_sdk" | "curl" | "python_http" | "go_http" | "node_http" | "browser"
  | "other" | "missing"

export interface SiteOpsUsageAuditEpoch {
  generation: number
  cred_gen: number
}

export interface SiteOpsUsageAuditWindow {
  from: string
  to: string
}

export interface SiteOpsUsageAuditPagination {
  page?: number
  page_size?: number
}

export interface SiteOpsUsageAuditPage<T> {
  items: T[]
  page: number
  page_size: number
  total: number
  total_pages: number
  ip_meta?: Record<string, IPLocation>
}

export type SiteOpsUsageAuditDimension = "ip" | "ua" | "client" | "user" | "clues"
export type SiteOpsUsageAuditQueryScope = "full" | "detail"

export interface SiteOpsUsageAuditFilters {
  user_ids?: SiteOpsUsageAuditIDInput[]
  api_key_id?: SiteOpsUsageAuditIDInput | null
  group_id?: SiteOpsUsageAuditIDInput | null
  model?: string
  upstream_model?: string
  inbound_endpoint?: string
  billing_type?: 0 | 1 | null
  ip?: string
  ip_raw_exact?: string | null
  ip_ambiguous?: boolean | null
  ua?: string | null
  ua_exact?: string | null
  ua_exclude?: boolean
  client_family?: SiteOpsUsageAuditClientFamily
}

export interface SiteOpsUsageAuditCoverage {
  complete: boolean
  covered_ranges: SiteOpsUsageAuditWindow[]
  missing_ranges: SiteOpsUsageAuditWindow[]
  expired_ranges: SiteOpsUsageAuditWindow[]
}

export interface SiteOpsUsageAuditDirectoryStatus {
  state: "pending" | "syncing" | "ready" | "retry_wait" | "paused"
  pending_users: number
  last_success_at: string | null
  reason_code: string
}

export type SiteOpsUsageAuditSyncState =
  | "queued"
  | "running"
  | "backoff"
  | "retry_wait"
  | "idle"
  | "blocked"
  | "paused"

export interface SiteOpsUsageAuditStatusRequest extends SiteOpsUsageAuditEpoch {
  window: SiteOpsUsageAuditWindow
}

export interface SiteOpsUsageAuditEnsureRequest extends SiteOpsUsageAuditStatusRequest {
  recheck?: boolean
}

export type SiteOpsUsageAuditFilterField = "model" | "upstream_model" | "inbound_endpoint" | "ip" | "ua"

export interface SiteOpsUsageAuditFilterOptionsRequest extends SiteOpsUsageAuditStatusRequest {
  field: SiteOpsUsageAuditFilterField
  q: string
  limit?: number
}

export interface SiteOpsUsageAuditFilterOptionsResponse {
  items: string[]
  total: number
  truncated: boolean
}

export interface SiteOpsUsageAuditStatusResponse extends SiteOpsUsageAuditEpoch, SiteOpsUsageAuditCoverage {
  instance_id: SiteOpsUsageAuditID
  window: SiteOpsUsageAuditWindow
  status: SiteOpsUsageAuditSyncState
  data_revision: string
  last_success_at: string | null
  backoff_until: string | null
  reason_code: string
  progress: {
    verified_days: number
    committed_pages: number
    current_date?: string
    total_pages?: number
  }
  directory: SiteOpsUsageAuditDirectoryStatus
}

export interface SiteOpsUsageAuditUser {
  user_id: SiteOpsUsageAuditID
  email: string
  state: "active" | "deleted" | "missing" | "pending"
}

export interface SiteOpsUsageAuditUsersSearchRequest extends SiteOpsUsageAuditEpoch, SiteOpsUsageAuditPagination {
  q?: string
  user_ids?: SiteOpsUsageAuditIDInput[]
}

export interface SiteOpsUsageAuditUsersSearchResponse extends SiteOpsUsageAuditPage<SiteOpsUsageAuditUser> {
  directory: SiteOpsUsageAuditDirectoryStatus
}

export interface SiteOpsUsageAuditQueryRequest extends SiteOpsUsageAuditEpoch, SiteOpsUsageAuditPagination {
  window: SiteOpsUsageAuditWindow
  filters?: SiteOpsUsageAuditFilters
  snapshot?: string
  scope?: SiteOpsUsageAuditQueryScope
}

export interface SiteOpsUsageAuditBreakdownRequest extends SiteOpsUsageAuditEpoch, SiteOpsUsageAuditPagination {
  snapshot: string
  dimension: SiteOpsUsageAuditDimension
}

export interface SiteOpsUsageAuditCounts {
  requests: number
  total_tokens: number
  actual_cost: number
}

export interface SiteOpsUsageAuditItem {
  id: SiteOpsUsageAuditID
  user_id: SiteOpsUsageAuditID
  api_key_id: SiteOpsUsageAuditID
  api_key_name: string
  account_id: SiteOpsUsageAuditID
  group_id: SiteOpsUsageAuditID | null
  created_at: string
  model: string
  upstream_model: string
  inbound_endpoint: string
  billing_type: number
  ip?: string
  ip_raw: string
  ip_ambiguous: boolean
  ip_family: 0 | 4 | 6
  ua_raw: string
  client_family: SiteOpsUsageAuditClientFamily
  client_version: string
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  actual_cost: number
}

export interface SiteOpsUsageAuditSummary extends SiteOpsUsageAuditCounts {
  unique_ips: number
  unique_user_agents: number
  unique_client_families: number
  unique_users: number
  missing_ip_records: number
  missing_ua_records: number
  missing_telemetry_records: number
  ambiguous_ip_records: number
}

export interface SiteOpsUsageAuditIPBucket extends SiteOpsUsageAuditCounts {
  ip: string
  ip_raw: string
}

export interface SiteOpsUsageAuditUABucket extends SiteOpsUsageAuditCounts {
  ua_raw: string
  client_family: SiteOpsUsageAuditClientFamily
  client_version: string
}

export interface SiteOpsUsageAuditClientBucket extends SiteOpsUsageAuditCounts {
  client_family: SiteOpsUsageAuditClientFamily
}

export interface SiteOpsUsageAuditUserBucket extends SiteOpsUsageAuditCounts, SiteOpsUsageAuditUser {}

export type SiteOpsUsageAuditClue = { requests: number; api_key_name: string } & (
  | { kind: "multi_ip_key"; api_key_id: SiteOpsUsageAuditID; ip_addresses: string[]; users?: SiteOpsUsageAuditUser[] }
  | {
      kind: "multi_client_family_key"
      api_key_id: SiteOpsUsageAuditID
      client_families: SiteOpsUsageAuditClientFamily[]
      users?: SiteOpsUsageAuditUser[]
    }
  | { kind: "shared_ip_users"; ip_addresses: string[]; users: SiteOpsUsageAuditUser[] }
  | { kind: "missing_telemetry" }
)

export interface SiteOpsUsageAuditQueryResponse
  extends SiteOpsUsageAuditEpoch,
    SiteOpsUsageAuditPage<SiteOpsUsageAuditItem> {
  instance_id: SiteOpsUsageAuditID
  window: SiteOpsUsageAuditWindow
  data_revision: string
  snapshot: string
  coverage: SiteOpsUsageAuditCoverage
  summary: SiteOpsUsageAuditSummary
  ip_buckets: SiteOpsUsageAuditPage<SiteOpsUsageAuditIPBucket>
  ua_buckets: SiteOpsUsageAuditPage<SiteOpsUsageAuditUABucket>
  client_buckets: SiteOpsUsageAuditPage<SiteOpsUsageAuditClientBucket>
  user_buckets: SiteOpsUsageAuditPage<SiteOpsUsageAuditUserBucket>
  clues: SiteOpsUsageAuditPage<SiteOpsUsageAuditClue>
  ip_meta?: Record<string, IPLocation>
}

export type SiteOpsUsageAuditAnomalyPreset = "relaxed" | "standard" | "strict"
export type SiteOpsUsageAuditAnomalyPresetOrCustom = SiteOpsUsageAuditAnomalyPreset | "custom"
export type SiteOpsUsageAuditAnomalySeverity = "high" | "medium" | "low"
export type SiteOpsUsageAuditAnomalyBillingType = 0 | 1

export type SiteOpsUsageAuditAnomalyRuleKind =
  | "concurrent_ip_subnets"
  | "wide_ip_dispersion"
  | "multi_client_key"
  | "multi_ua_key"
  | "shared_ip_users"
  | "always_on_activity"
  | "high_frequency_burst"
  | "script_or_ambiguous_traffic"

export interface SiteOpsUsageAuditAnomalyThresholds {
  min_user_requests: number
  concurrent_ip_subnets: number
  concurrent_windows: number
  wide_ip_subnets: number
  multi_client_families: number
  multi_ua_count: number
  shared_ip_users: number
  active_hours_24h: number
  peak_10m_requests: number
  script_or_ambiguous_pct: number
  script_min_requests: number
  subscription_boost: number
}

export type SiteOpsUsageAuditAnomalyConfigInput =
  | { preset: SiteOpsUsageAuditAnomalyPreset; thresholds?: SiteOpsUsageAuditAnomalyThresholds }
  | { preset: "custom"; thresholds: SiteOpsUsageAuditAnomalyThresholds }

export type SiteOpsUsageAuditAnomalyConfigUpdate = {
  generation: number
} & SiteOpsUsageAuditAnomalyConfigInput

export interface SiteOpsUsageAuditAnomalyEffectiveConfig {
  preset: SiteOpsUsageAuditAnomalyPresetOrCustom
  thresholds: SiteOpsUsageAuditAnomalyThresholds
}

export interface SiteOpsUsageAuditAnomalyConfigResult
  extends SiteOpsUsageAuditEpoch,
    SiteOpsUsageAuditAnomalyEffectiveConfig {
  instance_id: SiteOpsUsageAuditID
  updated_at: string | null
  presets: Record<SiteOpsUsageAuditAnomalyPreset, SiteOpsUsageAuditAnomalyThresholds>
}

export interface SiteOpsUsageAuditAnomalyRequest extends SiteOpsUsageAuditEpoch {
  window: SiteOpsUsageAuditWindow
  config_override?: SiteOpsUsageAuditAnomalyConfigInput
  snapshot?: string
}

export interface SiteOpsUsageAuditAnomalyFilters {
  billing_type?: SiteOpsUsageAuditAnomalyBillingType
  severities?: SiteOpsUsageAuditAnomalySeverity[]
  rule_kinds?: SiteOpsUsageAuditAnomalyRuleKind[]
  q?: string
}

export interface SiteOpsUsageAuditAnomalyAnalyzeRequest
  extends SiteOpsUsageAuditAnomalyRequest,
    SiteOpsUsageAuditPagination {
  filters?: SiteOpsUsageAuditAnomalyFilters
}

export interface SiteOpsUsageAuditAnomalyDetailRequest extends SiteOpsUsageAuditAnomalyRequest {
  user_id: SiteOpsUsageAuditIDInput
}

export interface SiteOpsUsageAuditAnomalyResultMeta extends SiteOpsUsageAuditEpoch {
  instance_id: SiteOpsUsageAuditID
  window: SiteOpsUsageAuditWindow
  data_revision: string
  snapshot: string
  coverage: SiteOpsUsageAuditCoverage
  effective_config: SiteOpsUsageAuditAnomalyEffectiveConfig
}

export interface SiteOpsUsageAuditAnomalyReason {
  kind: SiteOpsUsageAuditAnomalyRuleKind
  severity: SiteOpsUsageAuditAnomalySeverity
  score: number
  title: string
  summary: string
  metrics: Record<string, unknown>
}

export interface SiteOpsUsageAuditAnomalyUser
  extends SiteOpsUsageAuditUser,
    SiteOpsUsageAuditCounts {
  severity: SiteOpsUsageAuditAnomalySeverity
  risk_score: number
  billing_types: SiteOpsUsageAuditAnomalyBillingType[]
  unique_ips: number
  unique_subnets: number
  unique_uas: number
  unique_client_families: number
  unique_keys: number
  max_active_hours_24h: number
  max_consecutive_hours: number
  peak_10m_requests: number
  first_seen_at: string
  last_seen_at: string
  reasons: SiteOpsUsageAuditAnomalyReason[]
}

export interface SiteOpsUsageAuditAnomalySummary {
  analyzed_users: number
  flagged_users: number
  high_count: number
  medium_count: number
  low_count: number
  total_requests: number
  total_actual_cost: number
  rule_counts: Record<SiteOpsUsageAuditAnomalyRuleKind, number>
}

export interface SiteOpsUsageAuditAnomalyAnalyzeResult
  extends SiteOpsUsageAuditAnomalyResultMeta,
    SiteOpsUsageAuditPage<SiteOpsUsageAuditAnomalyUser> {
  summary: SiteOpsUsageAuditAnomalySummary
}

export interface SiteOpsUsageAuditAnomalyCollisionIP {
  ip: string
  ip_raw: string
  subnet: string
  requests: number
  client_families: SiteOpsUsageAuditClientFamily[]
  ua_samples: string[]
}

export interface SiteOpsUsageAuditAnomalyCollisionWindow {
  start_at: string
  end_at: string
  api_key_id: SiteOpsUsageAuditID
  api_key_name: string
  subnet_count: number
  ip_count: number
  requests: number
  ips: SiteOpsUsageAuditAnomalyCollisionIP[]
}

export interface SiteOpsUsageAuditAnomalySharedUser extends SiteOpsUsageAuditUser {
  requests: number
  first_seen_at: string
  last_seen_at: string
}

export interface SiteOpsUsageAuditAnomalySharedIP {
  ip: string
  ip_raw: string
  total_requests: number
  user_requests: number
  other_users: SiteOpsUsageAuditAnomalySharedUser[]
}

export interface SiteOpsUsageAuditAnomalyHour {
  hour: number
  requests: number
  actual_cost: number
  active_days: number
}

export interface SiteOpsUsageAuditAnomalyDayHour {
  hour: number
  requests: number
  actual_cost: number
}

export interface SiteOpsUsageAuditAnomalyDay {
  date: string
  requests: number
  actual_cost: number
  active_hours: number
  hours: SiteOpsUsageAuditAnomalyDayHour[]
}

export interface SiteOpsUsageAuditAnomalyPeakWindow {
  start_at: string
  end_at: string
  requests: number
  actual_cost: number
}

export interface SiteOpsUsageAuditAnomalyKeyBreakdown {
  api_key_id: SiteOpsUsageAuditID
  api_key_name: string
  requests: number
  actual_cost: number
  unique_ips: number
  unique_subnets: number
  unique_uas: number
  client_families: SiteOpsUsageAuditClientFamily[]
  top_ips: SiteOpsUsageAuditIPBucket[]
  top_uas: SiteOpsUsageAuditUABucket[]
  triggered_rules: SiteOpsUsageAuditAnomalyRuleKind[]
}

export interface SiteOpsUsageAuditAnomalyDetailResult
  extends SiteOpsUsageAuditAnomalyResultMeta,
    SiteOpsUsageAuditAnomalyUser {
  collision_windows: SiteOpsUsageAuditAnomalyCollisionWindow[]
  shared_ips: SiteOpsUsageAuditAnomalySharedIP[]
  hourly_activity: SiteOpsUsageAuditAnomalyHour[]
  daily_activity?: SiteOpsUsageAuditAnomalyDay[]
  peak_10m_window: SiteOpsUsageAuditAnomalyPeakWindow | null
  key_breakdowns: SiteOpsUsageAuditAnomalyKeyBreakdown[]
  top_ips: SiteOpsUsageAuditIPBucket[]
  top_uas: SiteOpsUsageAuditUABucket[]
  evidence_samples: SiteOpsUsageAuditItem[]
  ip_meta?: Record<string, IPLocation>
}

// ---------- 风控中心（/api/v1/admin/risk-control/*） ----------

export type SiteOpsRiskControlMode = "off" | "observe" | "pre_block" | string
export type SiteOpsRiskControlEngine = "openai" | "typesafe" | string
export type SiteOpsRiskControlKeywordMode = "keyword_only" | "keyword_and_api" | "api_only" | string
export type SiteOpsRiskControlModelFilterType = "all" | "include" | "exclude" | string
export type SiteOpsRiskControlAPIKeyStatusValue = "unknown" | "ok" | "error" | "frozen" | string

export interface SiteOpsRiskControlEngineMeta {
  engine: SiteOpsRiskControlEngine
  model: string
  rules_version: string
  skipped_images: number
}

export interface SiteOpsRiskControlAPIKeyStatus {
  index: number
  key_hash: string
  masked: string
  status: SiteOpsRiskControlAPIKeyStatusValue
  failure_count: number
  success_count: number
  last_error: string
  last_checked_at?: string
  frozen_until?: string
  last_latency_ms: number
  last_http_status: number
  last_tested: boolean
  configured: boolean
}

export interface SiteOpsRiskControlAPIKeyLoad {
  index: number
  key_hash: string
  masked: string
  status: SiteOpsRiskControlAPIKeyStatusValue
  active: number
  total: number
  success: number
  errors: number
  avg_latency_ms: number
  last_latency_ms: number
  last_http_status: number
}

export interface SiteOpsRiskControlStatus {
  engine?: SiteOpsRiskControlEngine
  enabled: boolean
  risk_control_enabled: boolean
  mode: SiteOpsRiskControlMode
  worker_count: number
  max_workers: number
  active_workers: number
  idle_workers: number
  queue_size: number
  queue_length: number
  queue_usage_percent: number
  enqueued: number
  dropped: number
  processed: number
  errors: number
  pre_block_active: number
  pre_block_checked: number
  pre_block_allowed: number
  pre_block_blocked: number
  pre_block_errors: number
  pre_block_avg_latency_ms: number
  pre_block_api_key_active: number
  pre_block_api_key_available_count: number
  pre_block_api_key_total_calls: number
  pre_block_api_key_loads: SiteOpsRiskControlAPIKeyLoad[]
  api_key_statuses: SiteOpsRiskControlAPIKeyStatus[]
  flagged_hash_count: number
  last_cleanup_at?: string
  last_cleanup_deleted_hit: number
  last_cleanup_deleted_non_hit: number
  observed_at?: string
}

export interface SiteOpsRiskControlModelFilter {
  type: SiteOpsRiskControlModelFilterType
  models: string[]
}

export interface SiteOpsRiskControlConfig {
  engine?: SiteOpsRiskControlEngine
  engine_configs?: Record<string, SiteOpsRiskControlConfig>
  enabled: boolean
  mode: SiteOpsRiskControlMode
  base_url: string
  model: string
  proxy_id: number | null
  api_key_configured: boolean
  api_key_masked: string
  api_key_count: number
  api_key_masks: string[]
  api_key_statuses: SiteOpsRiskControlAPIKeyStatus[]
  timeout_ms: number
  sample_rate: number
  all_groups: boolean
  group_ids: number[]
  record_non_hits: boolean
  thresholds: Record<string, number>
  worker_count: number
  queue_size: number
  block_status: number
  block_message: string
  email_on_hit: boolean
  auto_ban_enabled: boolean
  ban_threshold: number
  violation_window_hours: number
  retry_count: number
  hit_retention_days: number
  non_hit_retention_days: number
  pre_hash_check_enabled: boolean
  blocked_keywords: string[]
  keyword_blocking_mode: SiteOpsRiskControlKeywordMode
  model_filter: SiteOpsRiskControlModelFilter
  cyber_policy_exclude_from_ban_count: boolean
}

export interface SiteOpsRiskControlUpdateEngineConfigInput {
  base_url?: string
  model?: string
  proxy_id?: number
  api_keys?: string[]
  api_keys_mode?: "append" | "replace"
  delete_api_key_hashes?: string[]
  clear_api_key?: boolean
  timeout_ms?: number
  retry_count?: number
  thresholds?: Record<string, number>
}

export interface SiteOpsRiskControlUpdateConfigInput {
  engine?: SiteOpsRiskControlEngine
  engine_configs?: Record<string, SiteOpsRiskControlUpdateEngineConfigInput>
  enabled?: boolean
  mode?: SiteOpsRiskControlMode
  base_url?: string
  model?: string
  proxy_id?: number
  api_key?: string
  api_keys?: string[]
  api_keys_mode?: "append" | "replace"
  delete_api_key_hashes?: string[]
  clear_api_key?: boolean
  timeout_ms?: number
  sample_rate?: number
  all_groups?: boolean
  group_ids?: number[]
  record_non_hits?: boolean
  thresholds?: Record<string, number>
  worker_count?: number
  queue_size?: number
  block_status?: number
  block_message?: string
  email_on_hit?: boolean
  auto_ban_enabled?: boolean
  ban_threshold?: number
  violation_window_hours?: number
  retry_count?: number
  hit_retention_days?: number
  non_hit_retention_days?: number
  pre_hash_check_enabled?: boolean
  blocked_keywords?: string[]
  keyword_blocking_mode?: SiteOpsRiskControlKeywordMode
  model_filter?: SiteOpsRiskControlModelFilter
  cyber_policy_exclude_from_ban_count?: boolean
}

export interface SiteOpsRiskControlAPIKeyTestInput {
  engine?: SiteOpsRiskControlEngine
  thresholds?: Record<string, number>
  api_keys?: string[]
  base_url?: string
  model?: string
  timeout_ms?: number
  proxy_id?: number
  prompt?: string
  images?: string[]
}

export interface SiteOpsRiskControlTestAuditResult {
  engine_meta?: SiteOpsRiskControlEngineMeta
  flagged: boolean
  highest_category: string
  highest_score: number
  composite_score: number
  category_scores: Record<string, number>
  thresholds: Record<string, number>
}

export interface SiteOpsRiskControlAPIKeyTestResult {
  items: SiteOpsRiskControlAPIKeyStatus[]
  audit_result?: SiteOpsRiskControlTestAuditResult
  image_count: number
}

export interface SiteOpsRiskControlLog {
  engine_meta?: SiteOpsRiskControlEngineMeta | null
  id: number
  request_id: string
  user_id: number | null
  user_email: string
  api_key_id: number | null
  api_key_name: string
  group_id: number | null
  group_name: string
  endpoint: string
  provider: string
  model: string
  mode: string
  action: string
  flagged: boolean
  highest_category: string
  highest_score: number
  matched_keyword: string
  category_scores: Record<string, number>
  threshold_snapshot: Record<string, number>
  input_excerpt: string
  input_hash?: string
  upstream_latency_ms: number | null
  error: string
  violation_count: number
  auto_banned: boolean
  email_sent: boolean
  user_status: string
  queue_delay_ms: number | null
  created_at: string
}

export interface SiteOpsRiskControlLogsParams {
  page?: number
  page_size?: number
  result?: string
  group_id?: number
  endpoint?: string
  search?: string
  from?: string
  to?: string
}

export interface SiteOpsRiskControlLogsResponse {
  items: SiteOpsRiskControlLog[]
  total: number
  page: number
  page_size: number
  pages: number
}

// ---------- 上游错误 / 请求错误明细（/api/site-ops/instances/:id/ops-errors） ----------

export type SiteOpsErrorScope = "upstream" | "request"
export type SiteOpsErrorTimeRange = "5m" | "30m" | "1h" | "today" | "6h" | "24h" | "7d" | "30d"
export type SiteOpsErrorView = "errors" | "excluded" | "all"

export interface SiteOpsErrorsQuery {
  scope?: SiteOpsErrorScope
  time_range?: SiteOpsErrorTimeRange
  view?: SiteOpsErrorView
  platform?: string
  group_id?: number
  account_id?: number
  status_codes?: string
  resolved?: "" | "true" | "false"
  q?: string
  page?: number
  page_size?: number
}

export interface SiteOpsErrorItem {
  id: number
  created_at: string
  phase: string
  type: string
  error_owner: string
  error_source: string
  severity: string
  status_code: number
  platform: string
  model: string
  requested_model?: string
  upstream_model?: string
  resolved: boolean
  resolved_at?: string | null
  resolved_by_user_name?: string
  client_request_id?: string
  request_id?: string
  message: string
  user_id?: number | null
  user_email?: string
  api_key_id?: number | null
  api_key_name?: string
  api_key_deleted?: boolean
  account_id?: number | null
  account_name?: string
  group_id?: number | null
  group_name?: string
  client_ip?: string | null
  request_path?: string
  inbound_endpoint?: string
  upstream_endpoint?: string
  stream: boolean
  user_agent?: string
}

export interface SiteOpsErrorsPage {
  scope: SiteOpsErrorScope
  items: SiteOpsErrorItem[]
  total: number
  page: number
  page_size: number
  pages: number
  observed_at?: string
}

export interface SiteOpsErrorDetail extends SiteOpsErrorItem {
  error_body?: string
  upstream_status_code?: number | null
  upstream_error_message?: string
  upstream_error_detail?: string
  upstream_errors?: string
  auth_latency_ms?: number | null
  routing_latency_ms?: number | null
  upstream_latency_ms?: number | null
  response_latency_ms?: number | null
  time_to_first_token_ms?: number | null
  is_business_limited?: boolean
  api_key_prefix?: string
}

export interface SiteOpsRiskControlUnbanResponse {
  user_id: number
  status: string
}

export interface SiteOpsRiskControlDeleteHashResponse {
  input_hash: string
  deleted: boolean
}

export interface SiteOpsRiskControlClearHashesResponse {
  deleted: number
}
