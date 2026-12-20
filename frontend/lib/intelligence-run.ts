import { apiFetch, type ApiError } from "@/lib/api"
import type { ManualRunJob } from "@/lib/api-types"

const DEFAULT_POLL_INTERVAL_MS = 2000
const MAX_CONSECUTIVE_POLL_ERRORS = 5

export interface RunIntelligenceJobOptions {
  targetId: number
  detectorKey?: string
  retestOf?: string
  onProgress?: (job: ManualRunJob) => void
  pollIntervalMs?: number
  signal?: AbortSignal
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException("Aborted", "AbortError"))
      return
    }
    const timer = window.setTimeout(() => {
      cleanup()
      resolve()
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      cleanup()
      reject(new DOMException("Aborted", "AbortError"))
    }
    const cleanup = () => {
      signal?.removeEventListener("abort", onAbort)
    }
    signal?.addEventListener("abort", onAbort, { once: true })
  })
}

export function formatRunElapsed(elapsedMs: number): string {
  const secs = Math.max(0, Math.floor(elapsedMs / 1000))
  if (secs < 60) return `${secs}s`
  const mins = Math.floor(secs / 60)
  const rem = secs % 60
  return `${mins}m${String(rem).padStart(2, "0")}s`
}

/**
 * 以异步任务 + 短轮询方式触发手动探测，彻底规避 Cloudflare / 反向代理对长耗时同步 HTTP 请求的读超时断连。
 * 后端任务与前端连接解耦，即便页面刷新或短时网络抖动也不会中断正在执行的上游探测。
 */
export async function runIntelligenceManualJob(
  opts: RunIntelligenceJobOptions,
): Promise<ManualRunJob> {
  const payload: Record<string, unknown> = { async: true }
  if (opts.detectorKey) {
    payload.detector_key = opts.detectorKey
  }

  const path = opts.retestOf
    ? `/intelligence/runs/${encodeURIComponent(opts.retestOf)}/retest`
    : `/intelligence/targets/${opts.targetId}/run`
  let job = await apiFetch<ManualRunJob>(path, {
    method: "POST",
    body: opts.retestOf ? undefined : JSON.stringify(payload),
  })
  opts.onProgress?.(job)

  const interval = Math.max(300, opts.pollIntervalMs ?? DEFAULT_POLL_INTERVAL_MS)
  let consecutiveErrors = 0

  while (job.status === "running") {
    await sleep(interval, opts.signal)
    try {
      job = await apiFetch<ManualRunJob>(
        `/intelligence/jobs/${encodeURIComponent(job.job_id)}`,
      )
      consecutiveErrors = 0
      opts.onProgress?.(job)
    } catch (err) {
      const status = (err as ApiError | undefined)?.status
      if (status === 401 || status === 403 || status === 404) {
        throw err
      }
      consecutiveErrors++
      if (consecutiveErrors >= MAX_CONSECUTIVE_POLL_ERRORS) {
        throw err
      }
    }
  }

  if (job.status === "budget_exceeded") {
    throw new Error(job.error || "已超出探测预算，本次检测已停止")
  }
  if (job.status === "failed") {
    throw new Error(job.error || "执行检测失败")
  }
  return job
}
