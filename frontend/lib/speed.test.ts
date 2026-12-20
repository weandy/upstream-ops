import assert from "node:assert/strict"
import test from "node:test"
import { referenceTPS, speedTimeRange } from "./speed"

test("北京时间跨年后仍按当地日期查询白天、晚高峰和整天", () => {
  const now = new Date("2026-12-31T16:30:00Z")
  assert.deepEqual(speedTimeRange("今日白天", now), {
    from: "2027-01-01T09:00:00+08:00", to: "2027-01-01T18:00:00+08:00",
  })
  assert.deepEqual(speedTimeRange("昨日晚高峰", now), {
    from: "2026-12-31T20:00:00+08:00", to: "2026-12-31T23:00:00+08:00",
  })
  assert.deepEqual(speedTimeRange("2027-01-01", now), {
    from: "2026-12-31T16:00:00.000Z", to: "2027-01-01T16:00:00.000Z",
  })
  assert.deepEqual(speedTimeRange("最近 24h", now), {
    from: "2026-12-30T16:30:00.000Z", to: now.toISOString(),
  })
})

test("端到端参考吞吐标明估算用量，缺失正文或耗时则留空", () => {
  const sample = { success: true, visible_tokens: 200, latency_ms: 4000 }
  assert.equal(referenceTPS(sample), "50.0")
  assert.equal(referenceTPS({ ...sample, usage_estimated: true }), "约 50.0")
  assert.equal(referenceTPS({ ...sample, tps_invalid_reason: "hidden_reasoning_unsplit" }), "")
  assert.equal(referenceTPS({ ...sample, success: false }), "")
  assert.equal(referenceTPS({ ...sample, latency_ms: 0 }), "")
  assert.equal(referenceTPS({ ...sample, visible_tokens: undefined }), "")
})
