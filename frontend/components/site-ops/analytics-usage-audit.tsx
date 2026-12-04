import { useCallback, useLayoutEffect, useMemo, useRef, useState, type FormEvent } from "react"
import {
  AlertTriangle,
  ArrowRight,
  Check,
  ChevronDown,
  ChevronUp,
  Clock3,
  Copy,
  Fingerprint,
  Globe,
  Info,
  Layers,
  Loader2,
  MonitorSmartphone,
  Network,
  RotateCcw,
  Search,
  Sparkles,
  User,
  Users,
  X,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { ApiError } from "@/lib/api"
import { copyText } from "@/lib/clipboard"
import { decimal, formatTokens, money } from "@/lib/format"
import {
  buildUsageAuditRequest,
  filterUsageAuditRecords,
  newUsageAuditForm,
  nextUsageAuditRequest,
  usageAuditClientLabels,
  type UsageAuditForm,
  type UsageAuditLocalFilter,
  type UsageAuditLookup,
  type UsageAuditSeed,
} from "@/lib/site-ops-analytics"
import { fetchSiteOpsUsageAudit } from "@/lib/site-ops-api"
import type {
  SiteOpsInstanceView,
  SiteOpsUsageAuditClientFamily,
  SiteOpsUsageAuditClue,
  SiteOpsUsageAuditRequest,
  SiteOpsUsageAuditResponse,
  SiteOpsUsageAuditStopReason,
} from "@/lib/site-ops-types"
import { analyticsTime } from "./analytics-lights-bar"

type AuditResult = { data: SiteOpsUsageAuditResponse; request: SiteOpsUsageAuditRequest }

type Props = {
  instance: Pick<SiteOpsInstanceView, "id" | "generation" | "cred_gen" | "enabled">
  seed?: UsageAuditSeed
  autoRun?: boolean
  lockedUserId?: number
  queue?: number[]
  userLabel: (id: number) => string
  onSiteLookup?: (filter: UsageAuditLookup) => void
  onError?: (error: unknown) => void
}

const selectClass =
  "h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

const stopMeta: Record<SiteOpsUsageAuditStopReason, { label: string; cls: string }> = {
  exhausted: {
    label: "已扫完全部可读页",
    cls: "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  },
  scan_limit: {
    label: "已达本轮页数上限，可续扫",
    cls: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  },
  page_limit: {
    label: "已达第 50 页封顶",
    cls: "border-border bg-muted text-muted-foreground",
  },
  rate_limited: {
    label: "上游限流，已返回部分结果",
    cls: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  },
  timeout: {
    label: "读取超时，已返回部分结果",
    cls: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  },
}

const familyDotCls: Partial<Record<SiteOpsUsageAuditClientFamily, string>> = {
  claude_code: "bg-amber-500",
  codex_cli: "bg-emerald-500",
  cursor: "bg-sky-500",
  cherry_studio: "bg-rose-500",
  cline: "bg-violet-500",
  roo_code: "bg-indigo-500",
  opencode: "bg-teal-500",
  anthropic_sdk: "bg-orange-500",
  openai_sdk: "bg-green-500",
  curl: "bg-slate-500",
  python_http: "bg-blue-500",
  go_http: "bg-cyan-500",
  node_http: "bg-lime-500",
  browser: "bg-fuchsia-500",
  missing: "bg-muted-foreground/50",
}

function usageAuditError(error: unknown) {
  const { status, body } = (error ?? {}) as Partial<ApiError>
  const code = (body as { code?: string } | undefined)?.code
  if (code === "SITE_OPS_INSTANCE_DISABLED") return "站点已停用，请先启用该站点实例。"
  if (status === 409) return "站点配置已变更，请重新打开。"
  if (status === 401 || code === "SITE_OPS_AUTH_REQUIRED") return "调用排查需要管理员登录鉴权或本机直连访问。"
  if (status === 403) return "当前上游 Admin Key 无权读取调用明细（缺少 usage.read 权限）。"
  if (status === 400) return "筛选条件无效，请检查日期范围、ID 或 IP/CIDR 格式。"
  if (status === 404) return "找不到当前站点实例。"
  if (status === 501) return "上游站点版本不支持调用记录接口。"
  if (code === "SITE_OPS_USAGE_AUDIT_BUSY") return "该站点正在执行另一轮排查，请稍后重试。"
  if (status === 429) return "上游正在限流退避中，请稍后重试。"
  if (status === 503) return "上游请求队列繁忙，请稍后重试。"
  if (status === 504) return "读取上游调用记录超时，请缩小日期范围或稍后重试。"
  if (code === "SITE_OPS_UNAUTHORIZED") return "上游凭据已失效，请检查该站点授权。"
  return "读取调用记录失败，请稍后重试。"
}

function useTransientCopy() {
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const copy = useCallback(async (key: string, text: string) => {
    try {
      await copyText(text)
      setCopiedKey(key)
      window.setTimeout(() => setCopiedKey((cur) => (cur === key ? null : cur)), 1400)
    } catch {
      // ignore clipboard errors
    }
  }, [])
  return { copiedKey, copy }
}

export function AnalyticsUsageAudit({
  instance,
  seed,
  autoRun,
  lockedUserId,
  queue,
  userLabel,
  onSiteLookup,
  onError,
}: Props) {
  const { id, generation, cred_gen, enabled } = instance
  const [initialForm] = useState(() => newUsageAuditForm({ ...seed, userId: lockedUserId ?? seed?.userId }))
  const [form, setForm] = useState(initialForm)
  const [result, setResult] = useState<AuditResult>()
  const [local, setLocal] = useState<UsageAuditLocalFilter>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const { copiedKey, copy } = useTransientCopy()
  const inFlight = useRef<AbortController | null>(null)
  const reportError = useRef(onError)
  useLayoutEffect(() => {
    reportError.current = onError
  }, [onError])

  const run = useCallback(
    async (request: SiteOpsUsageAuditRequest) => {
      inFlight.current?.abort()
      const controller = new AbortController()
      inFlight.current = controller
      setBusy(true)
      setError("")
      setLocal(undefined)
      try {
        const data = await fetchSiteOpsUsageAudit(id, request, controller.signal)
        if (controller.signal.aborted) return
        if (data.instance_id !== id || data.generation !== request.generation || data.cred_gen !== request.cred_gen) {
          throw Object.assign(new Error("usage audit scope changed"), { status: 409 })
        }
        setResult({ data, request })
      } catch (err) {
        if (controller.signal.aborted) return
        const status = (err as ApiError | undefined)?.status
        if (status !== 429 && status !== 503 && status !== 504) setResult(undefined)
        setError(usageAuditError(err))
        reportError.current?.(err)
      } finally {
        if (inFlight.current === controller) {
          inFlight.current = null
          setBusy(false)
        }
      }
    },
    [id],
  )

  const start = useCallback(
    (values: UsageAuditForm) => {
      if (!enabled) return
      const parsed = buildUsageAuditRequest({ generation, cred_gen }, values, new Date())
      if ("error" in parsed) {
        setError(parsed.error)
        return
      }
      void run(parsed.request)
    },
    [enabled, generation, cred_gen, run],
  )

  useLayoutEffect(() => {
    let mounted = true
    if (autoRun) queueMicrotask(() => { if (mounted) start(initialForm) })
    return () => {
      mounted = false
      const controller = inFlight.current
      inFlight.current = null
      controller?.abort()
    }
  }, [autoRun, initialForm, start])

  function change<K extends keyof UsageAuditForm>(field: K, value: UsageAuditForm[K]) {
    setForm((current) => ({ ...current, [field]: value }))
  }

  function clearScope() {
    const controller = inFlight.current
    inFlight.current = null
    controller?.abort()
    setResult(undefined)
    setLocal(undefined)
    setError("")
    setBusy(false)
  }

  function selectUser(userId: number) {
    clearScope()
    const next = newUsageAuditForm({ userId })
    setForm(next)
    start(next)
  }

  function changeMode(mode: UsageAuditForm["mode"]) {
    if (mode === form.mode) return
    clearScope()
    setForm({
      ...newUsageAuditForm(mode === "user" && queue?.[0] ? { userId: queue[0] } : undefined),
      mode,
      preset: mode === "user" ? "7d" : "today",
    })
  }

  function resetForm() {
    clearScope()
    setForm(
      newUsageAuditForm(
        lockedUserId
          ? { userId: lockedUserId }
          : form.mode === "user" && form.userId
            ? { userId: Number(form.userId) || undefined }
            : undefined,
      ),
    )
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || !enabled) return
    setResult(undefined)
    setLocal(undefined)
    start(form)
  }

  const data = result?.data
  const next = result ? nextUsageAuditRequest(result.request, result.data) : undefined
  const filteredRecords = useMemo(
    () => (data ? filterUsageAuditRecords(data.records, local) : []),
    [data, local],
  )

  const presets: ReadonlyArray<{ key: UsageAuditForm["preset"]; label: string }> =
    form.mode === "user"
      ? [
          { key: "today", label: "今日" },
          { key: "7d", label: "近 7 天" },
          { key: "31d", label: "近 31 天" },
          { key: "custom", label: "自定义" },
        ]
      : [
          { key: "today", label: "今日" },
          { key: "7d", label: "近 7 天" },
          { key: "custom", label: "自定义" },
        ]

  return (
    <div className="min-w-0 space-y-3.5 text-sm">
      {/* 已筛客户队列切换条 */}
      {!!queue?.length && (
        <div className="space-y-2.5 rounded-xl border bg-card p-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Users className="size-4 text-primary" />
              <h3 className="text-xs font-semibold">待排查客户队列</h3>
              <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                {queue.length} 位
              </Badge>
            </div>
            <span className="text-[11px] text-muted-foreground">点击客户立即切换单户调用排查</span>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {queue.map((userId) => {
              const active = form.mode === "user" && Number(form.userId) === userId
              return (
                <button
                  key={userId}
                  type="button"
                  aria-pressed={active}
                  onClick={() => selectUser(userId)}
                  className={`inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-1 font-mono text-xs transition-all break-all ${
                    active
                      ? "border-primary/60 bg-primary text-primary-foreground font-medium shadow-xs"
                      : "border-border bg-background text-foreground hover:border-foreground/30 hover:bg-muted/50"
                  }`}
                >
                  <span className={`size-1.5 shrink-0 rounded-full ${active ? "bg-primary-foreground" : "bg-muted-foreground/50"}`} />
                  <span>{userLabel(userId)}</span>
                </button>
              )
            })}
          </div>
        </div>
      )}

      {/* 筛选工作栏 */}
      <form className="space-y-3.5 rounded-xl border bg-card p-4" onSubmit={submit} autoComplete="off">
        <div className="flex flex-wrap items-center justify-between gap-2.5 border-b pb-3">
          <div className="flex flex-wrap items-center gap-2">
            {!lockedUserId && (
              <div className="inline-flex rounded-lg bg-muted p-0.5" role="group" aria-label="排查范围">
                <button
                  type="button"
                  aria-pressed={form.mode === "user"}
                  onClick={() => changeMode("user")}
                  className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-all ${
                    form.mode === "user"
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  <User className="size-3.5" />
                  单用户排查
                </button>
                <button
                  type="button"
                  aria-pressed={form.mode === "site"}
                  onClick={() => changeMode("site")}
                  className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-all ${
                    form.mode === "site"
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  <Globe className="size-3.5" />
                  全站反查
                </button>
              </div>
            )}

            <div className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-muted/60 p-0.5" role="group" aria-label="日期范围快捷选项">
              {presets.map((p) => {
                const active = form.preset === p.key
                return (
                  <button
                    key={p.key}
                    type="button"
                    aria-pressed={active}
                    onClick={() => change("preset", p.key)}
                    className={`rounded-md px-2.5 py-1 text-xs font-medium transition-all ${
                      active
                        ? "bg-background text-foreground shadow-xs"
                        : "text-muted-foreground hover:text-foreground"
                    }`}
                  >
                    {p.label}
                  </button>
                )
              })}
            </div>
          </div>

          <span className="text-[11px] text-muted-foreground">
            北京时间自然日 · {form.mode === "user" ? "最长 31 天，每轮默认扫 3 页" : "最长 7 天，每轮默认扫 2 页"}
          </span>
        </div>

        {/* 筛选输入网格 */}
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {form.mode === "user" && (
            <>
              <label className="grid gap-1">
                <span className="text-xs font-medium text-muted-foreground">用户 ID</span>
                <Input
                  className="h-8 font-mono text-xs"
                  inputMode="numeric"
                  placeholder="输入客户 ID"
                  value={form.userId}
                  readOnly={!!lockedUserId}
                  onChange={(event) => {
                    clearScope()
                    setForm((current) => ({ ...current, userId: event.target.value, apiKeyId: "" }))
                  }}
                />
              </label>
              <label className="grid gap-1">
                <span className="text-xs font-medium text-muted-foreground">API Key ID（可选）</span>
                <Input
                  className="h-8 font-mono text-xs"
                  inputMode="numeric"
                  placeholder="留空查该用户全部 Key"
                  value={form.apiKeyId}
                  onChange={(event) => {
                    clearScope()
                    change("apiKeyId", event.target.value)
                  }}
                />
              </label>
            </>
          )}

          {form.preset === "custom" && (
            <>
              <label className="grid gap-1">
                <span className="text-xs font-medium text-muted-foreground">开始日期</span>
                <Input
                  type="date"
                  required
                  className="h-8 font-mono text-xs"
                  value={form.startDate}
                  onChange={(event) => change("startDate", event.target.value)}
                />
              </label>
              <label className="grid gap-1">
                <span className="text-xs font-medium text-muted-foreground">结束日期</span>
                <Input
                  type="date"
                  required
                  className="h-8 font-mono text-xs"
                  value={form.endDate}
                  onChange={(event) => change("endDate", event.target.value)}
                />
              </label>
            </>
          )}

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">IP 地址或 CIDR</span>
            <Input
              className="h-8 font-mono text-xs"
              placeholder="如 1.2.3.4 或 10.0.0.0/24"
              value={form.ip}
              onChange={(event) => change("ip", event.target.value)}
            />
          </label>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">客户端家族</span>
            <select
              className={selectClass}
              value={form.clientFamily}
              onChange={(event) => change("clientFamily", event.target.value as UsageAuditForm["clientFamily"])}
            >
              <option value="">全部客户端</option>
              {Object.entries(usageAuditClientLabels).map(([family, label]) => (
                <option value={family} key={family}>
                  {label}
                </option>
              ))}
            </select>
          </label>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">模型（上游精确筛选）</span>
            <Input
              className="h-8 font-mono text-xs"
              placeholder="例如 claude-sonnet-4-5"
              value={form.model}
              onChange={(event) => change("model", event.target.value)}
            />
          </label>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">计费类型</span>
            <select
              className={selectClass}
              value={form.billingType}
              onChange={(event) => change("billingType", event.target.value as UsageAuditForm["billingType"])}
            >
              <option value="">全部计费方式</option>
              <option value="0">按量余额</option>
              <option value="1">订阅套餐</option>
            </select>
          </label>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">分组 ID（可选）</span>
            <Input
              className="h-8 font-mono text-xs"
              inputMode="numeric"
              placeholder="正整数分组 ID"
              value={form.groupId}
              onChange={(event) => change("groupId", event.target.value)}
            />
          </label>

          <label className="grid gap-1">
            <span className="text-xs font-medium text-muted-foreground">UA 匹配方式</span>
            <select
              className={selectClass}
              value={form.uaMode}
              onChange={(event) => change("uaMode", event.target.value as UsageAuditForm["uaMode"])}
            >
              <option value="substring">包含关键词（不区分大小写）</option>
              <option value="exact">精确匹配完整 UA</option>
            </select>
          </label>

          <label className="grid gap-1 sm:col-span-2 lg:col-span-4">
            <span className="text-xs font-medium text-muted-foreground">User-Agent 过滤词</span>
            <textarea
              rows={1}
              value={form.ua}
              spellCheck={false}
              placeholder={form.uaMode === "exact" ? "粘贴完整原始 User-Agent 字符串" : "输入 UA 关键词，例如 claude-cli / Cursor / python-httpx"}
              className="min-h-8 w-full rounded-md border border-input bg-background px-2.5 py-1.5 font-mono text-xs shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
              onChange={(event) => change("ua", event.target.value)}
            />
          </label>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" size="sm" className="h-8 text-xs" disabled={busy || !enabled}>
              {busy ? <Loader2 className="size-3.5 animate-spin" /> : <Search className="size-3.5" />}
              {busy ? "正在扫描…" : "开始扫描"}
            </Button>
            <Button type="button" size="sm" variant="ghost" className="h-8 text-xs text-muted-foreground" onClick={resetForm}>
              <RotateCcw className="size-3.5" />
              重置条件
            </Button>
          </div>
          {!enabled && (
            <span className="text-xs text-amber-700 dark:text-amber-300">当前站点已停用，无法发起实时扫描。</span>
          )}
          {enabled && !busy && !data && (
            <span className="text-[11px] text-muted-foreground">
              实时按需直读上游明细，不落库不缓存，原样保留 UA 与 IP
            </span>
          )}
        </div>
      </form>

      {error && (
        <div role="alert" className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {data && (
        <>
          {/* 扫描覆盖横幅 */}
          <section
            aria-label="扫描覆盖范围"
            className="flex flex-wrap items-center justify-between gap-3 rounded-xl border bg-muted/25 px-4 py-3 text-xs"
          >
            <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <span className="inline-flex items-center gap-1.5 font-semibold text-foreground tabular-nums">
                  <Clock3 className="size-3.5 text-muted-foreground" />
                  {data.start_date} 至 {data.end_date}
                </span>
                <Badge variant="secondary" className="font-mono text-[11px] tabular-nums">
                  第 {data.page}
                  {data.scanned_pages > 1 ? `–${data.page + data.scanned_pages - 1}` : ""} 页
                </Badge>
                <Badge variant="outline" className={`text-[11px] ${stopMeta[data.stop_reason].cls}`}>
                  {stopMeta[data.stop_reason].label}
                </Badge>
              </div>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground tabular-nums">
                <span>
                  本轮读取 <strong className="text-foreground">{data.scanned_records}</strong> 条 · 命中{" "}
                  <strong className="text-foreground">{data.matched_records}</strong> 条
                  {data.upstream_total_exact && data.upstream_total !== null && (
                    <> · 上游条件总计 <strong className="text-foreground">{data.upstream_total}</strong> 条</>
                  )}
                </span>
                {data.covered_from && data.covered_to && (
                  <span>
                    样本时间 {analyticsTime(data.covered_from)} ~ {analyticsTime(data.covered_to)}
                  </span>
                )}
                {data.backoff_until && (
                  <span className="text-amber-700 dark:text-amber-300">
                    退避至 {analyticsTime(data.backoff_until)}
                  </span>
                )}
              </div>
              {!data.matched_records && (
                <p className="text-amber-700 dark:text-amber-300">
                  本轮未命中任何记录。{next ? "点击右侧「续扫」可继续向更早记录排查。" : "当前条件已无可继续扫描的页面。"}
                </p>
              )}
            </div>

            {next && (
              <Button
                size="sm"
                variant="outline"
                className="h-8 shrink-0 bg-background text-xs"
                disabled={busy || !enabled}
                onClick={() => void run(next)}
              >
                {busy ? <Loader2 className="size-3.5 animate-spin" /> : <ArrowRight className="size-3.5" />}
                续扫第 {next.page} 页起
              </Button>
            )}
          </section>

          {/* 4 格核心 KPI */}
          <div className="grid grid-cols-2 gap-2.5 lg:grid-cols-4">
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">命中调用 / 费用</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {data.summary.requests.toLocaleString()} <span className="text-xs font-normal text-muted-foreground">次</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                实际消耗 {money(data.summary.actual_cost, { precise: true })}
              </p>
            </div>
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">独立单一 IP</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {data.summary.unique_ips} <span className="text-xs font-normal text-muted-foreground">个</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                多跳/非单 IP {data.summary.ambiguous_ip_records} · 缺失 {data.summary.missing_ip_records}
              </p>
            </div>
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">独立 User-Agent</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {data.summary.unique_user_agents} <span className="text-xs font-normal text-muted-foreground">种</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                {data.summary.unique_client_families} 类客户端 · 缺失 {data.summary.missing_ua_records}
              </p>
            </div>
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">涉及客户 / Token</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {data.summary.unique_users} <span className="text-xs font-normal text-muted-foreground">位</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                总计 {formatTokens(data.summary.total_tokens)} ({data.summary.total_tokens.toLocaleString()})
              </p>
            </div>
          </div>

          {/* 排查线索与 2x2 可视化排行 */}
          <AuditFindings
            data={data}
            local={local}
            lockedUserId={lockedUserId}
            userLabel={userLabel}
            copiedKey={copiedKey}
            onCopy={copy}
            onFilter={setLocal}
            onSiteLookup={onSiteLookup}
            onPickUser={!lockedUserId ? selectUser : undefined}
          />

          {/* 已展示明细表 */}
          <section className="overflow-hidden rounded-xl border bg-card">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/25 px-4 py-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="text-sm font-semibold">调用明细</h3>
                <span className="text-xs text-muted-foreground tabular-nums">
                  显示 {filteredRecords.length} / {data.records.length} 条
                  {data.records_truncated ? `（命中 ${data.matched_records} 条，仅展示前 ${data.records.length} 条）` : ""}
                </span>
              </div>

              {local && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <Badge
                    variant="outline"
                    className="max-w-md gap-1.5 border-primary/40 bg-primary/10 py-1 font-mono text-[11px] text-primary"
                  >
                    <span className="shrink-0 font-sans text-muted-foreground">已展示明细筛选：</span>
                    <span className="truncate">
                      {local.kind === "client_family" ? usageAuditClientLabels[local.value] : local.value}
                    </span>
                  </Badge>
                  {local.kind !== "client_family" && !local.ambiguous && onSiteLookup && (
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 px-2 text-xs"
                      onClick={() => onSiteLookup({ kind: local.kind, value: local.value })}
                    >
                      <Globe className="size-3" />
                      全站反查此 {local.kind === "ip" ? "IP" : "UA"}
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-7 px-2 text-xs text-muted-foreground"
                    onClick={() => setLocal(undefined)}
                  >
                    <X className="size-3.5" />
                    清除
                  </Button>
                </div>
              )}
            </div>

            <div className="overflow-x-auto">
              <AuditRecords
                records={filteredRecords}
                userLabel={userLabel}
                copiedKey={copiedKey}
                onCopy={copy}
                onFilter={setLocal}
              />
            </div>
          </section>
        </>
      )}
    </div>
  )
}

function clueMeta(clue: SiteOpsUsageAuditClue, userLabel: Props["userLabel"]) {
  switch (clue.kind) {
    case "shared_ip_users":
      return {
        tag: "多用户同 IP",
        tone: "border-destructive/40 bg-destructive/10 text-destructive",
        text: `${clue.ip_addresses?.[0] ?? ""} 出现在多个客户记录中（${clue.user_ids?.map(userLabel).join("、") ?? ""}）`,
        filter: clue.ip_addresses?.[0] ? ({ kind: "ip", value: clue.ip_addresses[0] } as UsageAuditLocalFilter) : undefined,
      }
    case "multi_ip_key":
      return {
        tag: "单 Key 多 IP",
        tone: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
        text: `API Key #${clue.api_key_id} 在本轮样本中出现 ${clue.ip_addresses?.length ?? 0} 个独立 IP（${clue.ip_addresses?.join("、") ?? ""}）`,
        filter: undefined,
      }
    case "multi_client_family_key":
      return {
        tag: "单 Key 多客户端",
        tone: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
        text: `API Key #${clue.api_key_id} 出现多种客户端家族（${clue.client_families?.map((f) => usageAuditClientLabels[f]).join("、") ?? ""}）`,
        filter: undefined,
      }
    case "missing_telemetry":
      return {
        tag: "字段缺失偏高",
        tone: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
        text: "本轮样本中超过半数记录缺失 IP 或 User-Agent，建议核对反代透传头或上游采集配置。",
        filter: undefined,
      }
  }
}

function AuditFindings({
  data,
  local,
  lockedUserId,
  userLabel,
  copiedKey,
  onCopy,
  onFilter,
  onSiteLookup,
  onPickUser,
}: {
  data: SiteOpsUsageAuditResponse
  local?: UsageAuditLocalFilter
  lockedUserId?: number
  userLabel: Props["userLabel"]
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
  onFilter: (filter: UsageAuditLocalFilter | undefined) => void
  onSiteLookup?: (filter: UsageAuditLookup) => void
  onPickUser?: (userId: number) => void
}) {
  const totalReqs = Math.max(data.summary.requests, 1)

  return (
    <div className="space-y-3">
      {/* 排查线索提示条 */}
      {data.clues.length > 0 && (
        <section
          aria-label="排查线索"
          className="space-y-2 rounded-xl border border-amber-500/30 bg-amber-500/[0.04] p-3.5"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Sparkles className="size-4 text-amber-600 dark:text-amber-400" />
              <h3 className="text-xs font-semibold">排查线索</h3>
              <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
                {data.clues.length}
              </Badge>
            </div>
            <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
              <Info className="size-3" />
              IP 可能为共享出口、UA 由客户端自报，请结合时间与消耗综合判断
            </span>
          </div>
          <ul className="space-y-1.5">
            {data.clues.map((clue) => {
              const meta = clueMeta(clue, userLabel)
              return (
                <li
                  key={[clue.kind, clue.api_key_id, clue.ip_addresses?.[0]].join("/")}
                  className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/85 px-3 py-2 text-xs"
                >
                  <Badge variant="outline" className={`shrink-0 text-[10px] ${meta.tone}`}>
                    {meta.tag}
                  </Badge>
                  <span className="min-w-0 flex-1 break-all text-foreground">{meta.text}</span>
                  <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                    {clue.requests} 次
                  </span>
                  {meta.filter && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-6 px-2 text-[11px]"
                      onClick={() => onFilter(meta.filter)}
                    >
                      筛明细
                    </Button>
                  )}
                </li>
              )
            })}
          </ul>
        </section>
      )}

      {/* 4 大分布排行卡片 */}
      <div className="grid gap-3 lg:grid-cols-2">
        <RankCard
          title="IP 地址分布"
          icon={Network}
          emptyText="本轮样本中无单一合法 IP 记录"
          totalRequests={totalReqs}
          rows={data.ip_buckets.map((b) => {
            const active = local?.kind === "ip" && local.value === b.ip_address
            return {
              id: b.ip_address,
              label: b.ip_address,
              mono: true,
              requests: b.requests,
              cost: b.actual_cost,
              active,
              copyText: b.ip_address,
              onSelect: () => onFilter(active ? undefined : { kind: "ip", value: b.ip_address }),
              onSiteLookup: onSiteLookup ? () => onSiteLookup({ kind: "ip", value: b.ip_address }) : undefined,
            }
          })}
          copiedKey={copiedKey}
          onCopy={onCopy}
        />

        <RankCard
          title="客户端家族分布"
          icon={MonitorSmartphone}
          emptyText="本轮样本中暂无客户端数据"
          totalRequests={totalReqs}
          rows={data.client_buckets.map((b) => {
            const active = local?.kind === "client_family" && local.value === b.client_family
            return {
              id: b.client_family,
              label: usageAuditClientLabels[b.client_family],
              dotClass: familyDotCls[b.client_family] ?? "bg-primary",
              requests: b.requests,
              cost: b.actual_cost,
              active,
              onSelect: () => onFilter(active ? undefined : { kind: "client_family", value: b.client_family }),
            }
          })}
          copiedKey={copiedKey}
          onCopy={onCopy}
        />

        <RankCard
          title="User-Agent 原值分布"
          icon={Fingerprint}
          emptyText="本轮样本中无上报 User-Agent"
          totalRequests={totalReqs}
          rows={data.ua_buckets.map((b) => {
            const active = local?.kind === "ua" && local.value === b.user_agent
            return {
              id: b.user_agent,
              label: b.user_agent,
              subLabel: `${usageAuditClientLabels[b.client_family]}${b.client_version ? " " + b.client_version : ""}`,
              mono: true,
              requests: b.requests,
              cost: b.actual_cost,
              active,
              copyText: b.user_agent,
              onSelect: () => onFilter(active ? undefined : { kind: "ua", value: b.user_agent }),
              onSiteLookup: onSiteLookup ? () => onSiteLookup({ kind: "ua", value: b.user_agent }) : undefined,
            }
          })}
          copiedKey={copiedKey}
          onCopy={onCopy}
        />

        <RankCard
          title="命中客户分布"
          icon={Layers}
          emptyText="本轮样本中无命中客户"
          totalRequests={totalReqs}
          rows={data.user_buckets.map((b) => ({
            id: String(b.user_id),
            label: userLabel(b.user_id),
            subLabel: `U#${b.user_id}`,
            mono: true,
            requests: b.requests,
            cost: b.actual_cost,
            active: false,
            onSelect: !lockedUserId && onPickUser ? () => onPickUser(b.user_id) : undefined,
          }))}
          copiedKey={copiedKey}
          onCopy={onCopy}
        />
      </div>
    </div>
  )
}

interface RankRow {
  id: string
  label: string
  subLabel?: string
  mono?: boolean
  dotClass?: string
  requests: number
  cost: number
  active: boolean
  copyText?: string
  onSelect?: () => void
  onSiteLookup?: () => void
}

function RankCard({
  title,
  icon: Icon,
  emptyText,
  totalRequests,
  rows,
  copiedKey,
  onCopy,
}: {
  title: string
  icon: typeof Network
  emptyText: string
  totalRequests: number
  rows: RankRow[]
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const visible = expanded ? rows : rows.slice(0, 6)
  const maxReqs = Math.max(...rows.map((r) => r.requests), 1)

  return (
    <section className="flex min-w-0 flex-col gap-2.5 rounded-xl border bg-card p-3.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Icon className="size-4 text-muted-foreground" />
          <h3 className="text-xs font-semibold">{title}</h3>
        </div>
        <Badge variant="secondary" className="h-5 px-1.5 text-[11px] tabular-nums">
          {rows.length} 项
        </Badge>
      </div>

      {rows.length === 0 ? (
        <p className="rounded-lg border border-dashed py-6 text-center text-xs text-muted-foreground">{emptyText}</p>
      ) : (
        <div className="space-y-1.5">
          {visible.map((row) => {
            const width = Math.max(4, Math.round((row.requests / maxReqs) * 100))
            const sharePct = (row.requests / totalRequests) * 100
            const copyId = `${title}:${row.id}`
            return (
              <div
                key={row.id}
                className={`group rounded-lg border px-2.5 py-2 transition-colors ${
                  row.active
                    ? "border-primary/50 bg-primary/[0.06]"
                    : "border-transparent bg-muted/25 hover:border-border hover:bg-muted/45"
                }`}
              >
                <div className="flex items-start justify-between gap-2 text-xs">
                  <div className="min-w-0 flex-1">
                    {row.onSelect ? (
                      <button
                        type="button"
                        onClick={row.onSelect}
                        className={`inline-flex max-w-full items-start gap-1.5 text-left transition-colors hover:text-primary ${
                          row.mono ? "font-mono" : "font-medium"
                        }`}
                      >
                        {row.dotClass && <span className={`mt-1.5 size-2 shrink-0 rounded-full ${row.dotClass}`} />}
                        <span className="whitespace-pre-wrap break-all leading-snug">{row.label}</span>
                      </button>
                    ) : (
                      <span className={`inline-flex items-start gap-1.5 ${row.mono ? "font-mono" : "font-medium"}`}>
                        {row.dotClass && <span className={`mt-1.5 size-2 shrink-0 rounded-full ${row.dotClass}`} />}
                        <span className="whitespace-pre-wrap break-all leading-snug">{row.label}</span>
                      </span>
                    )}
                    {row.subLabel && (
                      <p className="mt-0.5 text-[11px] text-muted-foreground">{row.subLabel}</p>
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-1">
                    {row.copyText && (
                      <button
                        type="button"
                        title="复制"
                        aria-label={`复制 ${row.label}`}
                        onClick={() => onCopy(copyId, row.copyText!)}
                        className="rounded p-1 text-muted-foreground opacity-70 transition-all hover:bg-background hover:text-foreground hover:opacity-100"
                      >
                        {copiedKey === copyId ? <Check className="size-3 text-emerald-600" /> : <Copy className="size-3" />}
                      </button>
                    )}
                    {row.onSiteLookup && (
                      <button
                        type="button"
                        title="全站反查"
                        aria-label={`全站反查 ${row.label}`}
                        onClick={row.onSiteLookup}
                        className="rounded p-1 text-muted-foreground opacity-70 transition-all hover:bg-background hover:text-primary hover:opacity-100"
                      >
                        <Globe className="size-3" />
                      </button>
                    )}
                    <span className="ml-1 text-right text-[11px] tabular-nums">
                      <strong className="text-foreground">{row.requests}</strong>
                      <span className="text-muted-foreground"> 次 ({decimal(sharePct, 0)}%)</span>
                    </span>
                  </div>
                </div>

                <div className="mt-1.5 flex items-center gap-2">
                  <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
                    <div
                      className={`h-full rounded-full ${row.active ? "bg-primary" : "bg-primary/65"}`}
                      style={{ width: `${width}%` }}
                    />
                  </div>
                  <span className="shrink-0 font-mono text-[10px] text-muted-foreground tabular-nums">
                    {money(row.cost, { precise: true })}
                  </span>
                </div>
              </div>
            )
          })}
        </div>
      )}

      {rows.length > 6 && (
        <Button
          type="button"
          size="sm"
          variant="ghost"
          className="mt-auto h-7 w-full text-xs text-muted-foreground"
          onClick={() => setExpanded((v) => !v)}
        >
          {expanded ? (
            <>
              <ChevronUp className="size-3.5" />
              收起排行
            </>
          ) : (
            <>
              <ChevronDown className="size-3.5" />
              展开全部 {rows.length} 项
            </>
          )}
        </Button>
      )}
    </section>
  )
}

function AuditRecords({
  records,
  userLabel,
  copiedKey,
  onCopy,
  onFilter,
}: {
  records: SiteOpsUsageAuditResponse["records"]
  userLabel: Props["userLabel"]
  copiedKey: string | null
  onCopy: (key: string, text: string) => void
  onFilter: (filter: UsageAuditLocalFilter) => void
}) {
  if (!records.length) {
    return (
      <p className="py-10 text-center text-xs text-muted-foreground">
        当前已展示明细为空。
      </p>
    )
  }

  return (
    <Table className="min-w-[54rem] table-fixed">
      <TableHeader>
        <TableRow>
          <TableHead className="w-36">调用时间</TableHead>
          <TableHead className="w-36">客户 / Key</TableHead>
          <TableHead className="w-40">模型 / 入口</TableHead>
          <TableHead className="w-40">IP 地址</TableHead>
          <TableHead className="w-72">客户端 / User-Agent</TableHead>
          <TableHead className="w-32 text-right">Tokens / 费用</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {records.map((record) => {
          const ipCopyKey = `rec-ip:${record.id}`
          const uaCopyKey = `rec-ua:${record.id}`
          return (
            <TableRow key={record.id} className="group">
              <TableCell className="align-top font-mono text-[11px] text-muted-foreground tabular-nums">
                {analyticsTime(record.created_at)}
              </TableCell>
              <TableCell className="align-top">
                <p className="truncate font-mono text-xs font-medium" title={userLabel(record.user_id)}>
                  {userLabel(record.user_id)}
                </p>
                <p className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                  U#{record.user_id} · Key #{record.api_key_id}
                </p>
              </TableCell>
              <TableCell className="align-top whitespace-pre-wrap break-all">
                <p className="font-mono text-xs font-medium">{record.model || "—"}</p>
                {record.upstream_model && record.upstream_model !== record.model && (
                  <p className="mt-0.5 font-mono text-[11px] text-amber-700 dark:text-amber-300">
                    上游 {record.upstream_model}
                  </p>
                )}
                {record.inbound_endpoint && (
                  <p className="mt-0.5 font-mono text-[11px] text-muted-foreground">{record.inbound_endpoint}</p>
                )}
              </TableCell>
              <TableCell className="align-top whitespace-pre-wrap break-all">
                {record.ip_address ? (
                  <div className="flex items-start gap-1">
                    <button
                      type="button"
                      className="text-left font-mono text-xs text-foreground underline-offset-2 hover:text-primary hover:underline"
                      onClick={() =>
                        onFilter({ kind: "ip", value: record.ip_address, ambiguous: record.ip_ambiguous })
                      }
                    >
                      {record.ip_address}
                    </button>
                    <button
                      type="button"
                      title="复制 IP"
                      aria-label={`复制 IP ${record.ip_address}`}
                      onClick={() => onCopy(ipCopyKey, record.ip_address)}
                      className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 hover:text-foreground"
                    >
                      {copiedKey === ipCopyKey ? <Check className="size-3 text-emerald-600" /> : <Copy className="size-3" />}
                    </button>
                  </div>
                ) : (
                  <span className="text-xs text-muted-foreground">—</span>
                )}
                {record.ip_ambiguous && (
                  <Badge
                    variant="outline"
                    className="mt-1 h-4.5 border-amber-500/40 bg-amber-500/10 px-1.5 text-[10px] text-amber-700 dark:text-amber-300"
                  >
                    多跳 / 非单 IP
                  </Badge>
                )}
              </TableCell>
              <TableCell className="align-top whitespace-pre-wrap break-all">
                <div className="mb-1 flex flex-wrap items-center gap-1.5">
                  <Badge variant="outline" className="h-5 gap-1 px-1.5 text-[10px] font-medium">
                    <span className={`size-1.5 rounded-full ${familyDotCls[record.client_family] ?? "bg-primary"}`} />
                    {usageAuditClientLabels[record.client_family]}
                    {record.client_version ? ` ${record.client_version}` : ""}
                  </Badge>
                </div>
                {record.user_agent ? (
                  <div className="flex items-start gap-1">
                    <button
                      type="button"
                      className="text-left font-mono text-[11px] leading-relaxed text-muted-foreground underline-offset-2 hover:text-primary hover:underline"
                      onClick={() => onFilter({ kind: "ua", value: record.user_agent })}
                    >
                      {record.user_agent}
                    </button>
                    <button
                      type="button"
                      title="复制完整 UA"
                      aria-label="复制完整 UA"
                      onClick={() => onCopy(uaCopyKey, record.user_agent)}
                      className="mt-0.5 shrink-0 rounded p-0.5 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 hover:text-foreground"
                    >
                      {copiedKey === uaCopyKey ? <Check className="size-3 text-emerald-600" /> : <Copy className="size-3" />}
                    </button>
                  </div>
                ) : (
                  <span className="text-[11px] text-muted-foreground">未上报 UA</span>
                )}
              </TableCell>
              <TableCell className="align-top text-right tabular-nums">
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span className="cursor-help font-mono text-xs font-medium">
                      {formatTokens(record.total_tokens)}
                    </span>
                  </TooltipTrigger>
                  <TooltipContent className="font-mono text-[11px]">
                    <div className="space-y-0.5">
                      <div>输入：{record.input_tokens.toLocaleString()}</div>
                      <div>输出：{record.output_tokens.toLocaleString()}</div>
                      <div>缓存写：{record.cache_creation_tokens.toLocaleString()}</div>
                      <div>缓存读：{record.cache_read_tokens.toLocaleString()}</div>
                    </div>
                  </TooltipContent>
                </Tooltip>
                <p className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                  {money(record.actual_cost, { precise: true })}
                </p>
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}
