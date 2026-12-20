import assert from "node:assert/strict"
import test from "node:test"
import {
  compareTargetPricing,
  effectiveMultiplier,
  formatMultiplierBadge,
  formatPricingTooltip,
} from "./target-pricing"

test("未设倍率时隐藏，汇率缺失或无效时按 1 计算", () => {
  assert.equal(effectiveMultiplier(), null)
  assert.equal(effectiveMultiplier(0, 7), null)
  assert.equal(effectiveMultiplier(-1, 7), null)
  assert.equal(formatPricingTooltip({}), "")
  for (const rate of [undefined, 0, -1, NaN, Infinity]) {
    assert.equal(effectiveMultiplier(0.17, rate), 0.17)
  }
})

test("有效倍率保留最多三位小数，详情显示汇率和模式", () => {
  assert.equal(formatMultiplierBadge(effectiveMultiplier(0.02, 6.7038)!), "0.134x")
  assert.equal(formatMultiplierBadge(effectiveMultiplier(0.03, 6.7038)!), "0.201x")
  assert.equal(formatMultiplierBadge(0.17), "0.17x")
  assert.equal(formatMultiplierBadge(1), "1x")
  assert.equal(
    formatPricingTooltip({ price_multiplier: 0.02, recharge_rate: 6.7038 }),
    "站内 0.02 × 汇率 6.7038（自动同步）= ¥0.1341 / $1 官方",
  )
  assert.equal(
    formatPricingTooltip({ price_multiplier: 0.17, recharge_rate_mode: "manual" }),
    "站内 0.17 × 汇率 1（手动指定）= ¥0.17 / $1 官方",
  )
})

test("按未舍入的换算值升序排列，未配置的目标保持原顺序排在末尾", () => {
  const targets = [
    {},
    { price_multiplier: 0.02, recharge_rate: 6.7038 },
    { price_multiplier: 0 },
    { price_multiplier: 0.134 },
  ]
  assert.deepEqual(
    targets.sort(compareTargetPricing).map((t) => t.price_multiplier),
    [0.134, 0.02, undefined, 0],
  )
})
