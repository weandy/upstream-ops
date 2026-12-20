import type { DetectorMeta } from "./api-types"

export function serializeDetectorFields(
  meta: Pick<DetectorMeta, "key" | "params_schema">,
  params: Record<string, unknown>,
) {
  const schema = meta.params_schema ?? []
  const out: Record<string, unknown> = {}
  let legacyBudget: bigint | undefined
  for (const field of schema) {
    const val = params[field.key]
    if (val === undefined || val === null) continue
    if (typeof val === "string" && val.trim() === "" && !field.required) {
      continue
    }
    if (field.type === "number") {
      if (field.key === "max_tokens" && typeof val === "bigint") {
        legacyBudget = val
        continue
      }
      const n = Number(val)
      if (Number.isFinite(n) && (n !== 0 || field.key === "speed_interval_seconds")) {
        out[field.key] = n
      }
      continue
    }
    out[field.key] = val
  }
  // 滚动升级时旧版提示词缓存元数据可能缺少已有的输出上限。
  if (meta.key === "prompt_cache" && !schema.some((field) => field.key === "max_tokens")) {
    const saved = Number(params.max_tokens)
    if (Number.isSafeInteger(saved) && saved > 0) out.max_tokens = saved
  }
  return { out, legacyBudget }
}
