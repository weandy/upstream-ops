export interface CostAmounts {
  calls: number
  unpriced_calls: number
  reference_cost_usd: number
  charged_cost_usd: number
  cash_cost_cny: number
}

export interface CostTotals {
  last_24h: CostAmounts
  total: CostAmounts
}

export interface CostSummary extends CostTotals {
  days: number
  today: CostAmounts
  period: CostAmounts
  targets: (CostAmounts & { target_id: number })[]
  target_totals: (CostTotals & { target_id: number })[]
  unpriced_models: string[]
}

export interface CostEstimate extends CostAmounts {
  model_name: string
  detector_key: string
  from_history: boolean
  price_source: string
}

export interface BudgetSettings {
  mode: "off" | "observe" | "enforce"
  timezone: string
  daily_limit_usd: number
  run_limit_usd: number
  spent_usd: number
  reserved_usd: number
}
