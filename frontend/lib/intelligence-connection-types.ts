import type { DetectorConfigInput, ProbeTarget, ProbeTargetInput } from "@/lib/api-types"

export type ProbeConnection = Pick<ProbeTarget,
  | "id" | "name" | "source_kind" | "channel_id" | "source_group_id" | "source_group_name"
  | "base_url" | "api_key_source" | "api_key_hint" | "api_key_name" | "user_agent" | "proxy_enabled"
> & { version: number }

export type ConnectionSummary = ProbeConnection & { target_count: number }

export type BatchCreateTargetsInput = Pick<ProbeTargetInput,
  "protocol" | "auth_style" | "family" | "price_multiplier" | "recharge_rate" | "recharge_rate_mode" | "tags"
> & {
  models: string[]
  detectors: Pick<DetectorConfigInput, "detector_key" | "enabled" | "alert_enabled" | "params_json">[]
  idempotency_key: string
}
