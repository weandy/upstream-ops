import assert from "node:assert/strict"
import test from "node:test"
import type { DetectorParamField } from "./api-types"

const { serializeDetectorFields }: typeof import("./detector-params") = await import(
  new URL("./detector-params.ts", import.meta.url).href
)

test("提示词缓存修改其他参数时保留每轮输出上限，兼容旧元数据", () => {
  const warm: DetectorParamField = { key: "warm_rounds", type: "number", label: "重复测试次数" }
  const budget: DetectorParamField = { key: "max_tokens", type: "number", label: "每轮最大输出", min: 16, max: 1024 }
  for (const schema of [[warm], [warm, budget]]) {
    const meta = { key: "prompt_cache", params_schema: schema }
    for (const value of [16, "48", 1024]) {
      const { out } = serializeDetectorFields(meta, { warm_rounds: 2, max_tokens: value })
      assert.deepEqual(out, { warm_rounds: 2, max_tokens: Number(value) })
    }
    for (const value of [0, "", undefined]) {
      const { out } = serializeDetectorFields(meta, { warm_rounds: 2, max_tokens: value })
      assert.deepEqual(out, { warm_rounds: 2 })
    }
  }
})

test("标准测速间隔区分留空、显式关闭与自定义秒数", () => {
  const interval: DetectorParamField = { key: "speed_interval_seconds", type: "number", label: "测速间隔" }
  const meta = { key: "liveness", params_schema: [interval] }
  for (const value of [0, "0", 900]) {
    const { out } = serializeDetectorFields(meta, { speed_interval_seconds: value })
    assert.deepEqual(out, { speed_interval_seconds: Number(value) })
  }
  assert.deepEqual(serializeDetectorFields(meta, { speed_interval_seconds: "" }).out, {})
})
