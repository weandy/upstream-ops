import assert from "node:assert/strict"
import test from "node:test"
import { formatCost, formatCostDetails, targetTaskStatus } from "./intelligence-cost-format"
import type { BudgetSettings } from "./intelligence-cost-types"

test("美元金额按分界保留精度，未加载与零消耗分开显示", () => {
  assert.equal(formatCost(), "—")
  assert.equal(formatCost(NaN), "—")
  assert.equal(formatCost(0), "$0.00")
  assert.equal(formatCost(0.000001), "<$0.0001")
  assert.equal(formatCost(0.0001), "$0.0001")
  assert.equal(formatCost(0.0042), "$0.0042")
  assert.equal(formatCost(0.009999), "$0.009999")
  assert.equal(formatCost(0.01), "$0.01")
  assert.equal(formatCost(0.012345), "$0.0123")
  assert.equal(formatCost(0.18), "$0.18")
  assert.equal(formatCost(1.25), "$1.25")
})

test("消耗明细同时显示三种口径、请求数及未定价请求", () => {
  assert.equal(formatCostDetails({
    charged_cost_usd: 0.0042, cash_cost_cny: 0.0294, reference_cost_usd: 0.042,
    calls: 3, unpriced_calls: 1,
  }), "站内计费 $0.0042 · 现金成本 ¥0.0294 · 官方参考 $0.042 · 3 次请求 · 其中 1 次未定价")
})

const budget: BudgetSettings = {
  mode: "enforce", timezone: "Asia/Shanghai", daily_limit_usd: 0.3, run_limit_usd: 0,
  spent_usd: 0.1, reserved_usd: 0.2,
}
const active = { enabled: true, enabledCount: 2, hasBackoff: false }

test("手动任务优先，其余依次判断停用、插件、预算、退避与正常调度", () => {
  const paused = { ...active, hasBackoff: true, budget }
  const disabled = { ...paused, enabled: false, enabledCount: 0 }
  const job = { status: "running", completed: 1, total: 2 } as const
  assert.equal(targetTaskStatus({ ...disabled, job }), "执行中")
  assert.equal(targetTaskStatus(disabled), "已停用")
  assert.equal(targetTaskStatus({ ...paused, enabledCount: 0 }), "未启插件")
  assert.equal(targetTaskStatus(paused), "预算暂停")
  assert.equal(targetTaskStatus({ ...active, hasBackoff: true }), "退避冷却中")
  assert.equal(targetTaskStatus(active), "监测中")
  assert.equal(targetTaskStatus({ ...active, job: { ...job, status: "budget_exceeded" } }), "预算暂停")
  assert.equal(targetTaskStatus({ ...active, job: { ...job, status: "done" } }), "监测中")
})

test("仅严格模式且日限额大于零时按已用和预留之和判断触顶", () => {
  for (const change of [{ mode: "observe" }, { mode: "off" }, { daily_limit_usd: 0 }, { reserved_usd: 0.199999 }] as const) {
    assert.equal(targetTaskStatus({ ...active, budget: { ...budget, ...change } }), "监测中")
  }
  assert.equal(targetTaskStatus({ ...active, budget: { ...budget, spent_usd: 0.3, reserved_usd: 0 } }), "预算暂停")
})
