import type { ProbeTarget } from "./api-types"

type Pricing = Pick<ProbeTarget, "price_multiplier" | "recharge_rate" | "recharge_rate_mode">

function validRate(rate?: number) {
  return rate && rate > 0 && Number.isFinite(rate) ? rate : 1
}

export function effectiveMultiplier(priceMultiplier?: number, rechargeRate?: number) {
  if (!priceMultiplier || priceMultiplier <= 0) return null
  const value = priceMultiplier * validRate(rechargeRate)
  return Number.isFinite(value) ? value : null
}

export function formatMultiplierBadge(value: number) {
  return `${Number(value.toFixed(3))}x`
}

export function formatPricingTooltip(target: Pricing) {
  const value = effectiveMultiplier(target.price_multiplier, target.recharge_rate)
  if (value === null) return ""
  const mode = target.recharge_rate_mode === "manual" ? "手动指定" : "自动同步"
  return `站内 ${target.price_multiplier} × 汇率 ${validRate(target.recharge_rate)}（${mode}）= ¥${Number(value.toFixed(4))} / $1 官方`
}

export function compareTargetPricing(a: Pricing, b: Pricing) {
  const left = effectiveMultiplier(a.price_multiplier, a.recharge_rate)
  const right = effectiveMultiplier(b.price_multiplier, b.recharge_rate)
  if (left === null) return right === null ? 0 : 1
  return right === null ? -1 : left - right
}
