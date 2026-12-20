import type { TargetOverview } from "./api-types"
import type { BudgetSettings, CostAmounts, CostTotals } from "./intelligence-cost-types"

const zero: CostAmounts = {
  calls: 0,
  unpriced_calls: 0,
  charged_cost_usd: 0,
  cash_cost_cny: 0,
  reference_cost_usd: 0,
}

export const emptyCostTotals: CostTotals = { last_24h: zero, total: zero }

const regular = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 2, maximumFractionDigits: 4 })
const small = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 4, maximumFractionDigits: 6 })

export function formatCost(value?: number, currency: "$" | "¥" = "$") {
  if (value == null || !Number.isFinite(value)) return "—"
  if (value > 0 && value < 0.0001) return `<${currency}0.0001`
  const format = value > 0 && value < 0.01 ? small : regular
  return currency + format.format(value)
}

export function formatCostDetails(amounts: CostAmounts) {
  const items = [
    `站内计费 ${formatCost(amounts.charged_cost_usd)}`,
    `现金成本 ${formatCost(amounts.cash_cost_cny, "¥")}`,
    `官方参考 ${formatCost(amounts.reference_cost_usd)}`,
    `${amounts.calls} 次请求`,
  ]
  if (amounts.unpriced_calls) items.push(`其中 ${amounts.unpriced_calls} 次未定价`)
  return items.join(" · ")
}

interface TaskInput {
  enabled: boolean
  enabledCount: number
  hasBackoff: boolean
  job?: TargetOverview["manual_job"]
  budget?: BudgetSettings | null
}

export function targetTaskStatus({ enabled, enabledCount, hasBackoff, job, budget }: TaskInput) {
  if (job?.status === "running") return "执行中"
  if (!enabled) return "已停用"
  if (!enabledCount) return "未启插件"
  // 按后端的微美元精度比较，避免浮点加法导致触顶判断偏差。
  const exhausted = budget?.mode === "enforce" && budget.daily_limit_usd > 0 &&
    Math.round((budget.spent_usd + budget.reserved_usd) * 1e6) >= Math.round(budget.daily_limit_usd * 1e6)
  if (exhausted || job?.status === "budget_exceeded") return "预算暂停"
  if (hasBackoff) return "退避冷却中"
  return "监测中"
}
