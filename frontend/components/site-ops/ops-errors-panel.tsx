import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import {
  AlertTriangle,
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  FileWarning,
  Loader2,
  RefreshCw,
  Search,
  Server,
  X,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { copyText } from "@/lib/clipboard"
import { formatBeijingTime, formatDurationMS } from "@/lib/format"
import {
  fetchSiteOpsErrorDetail,
  fetchSiteOpsErrors,
  isSiteOpsAuthRequiredError,
} from "@/lib/site-ops-api"
import type {
  SiteOpsErrorDetail,
  SiteOpsErrorItem,
  SiteOpsErrorScope,
  SiteOpsErrorTimeRange,
  SiteOpsErrorView,
  SiteOpsErrorsPage,
} from "@/lib/site-ops-types"

const TIME_RANGES: ReadonlyArray<{ key: SiteOpsErrorTimeRange; label: string }> = [
  { key: "1h", label: "近 1 小时" },
  { key: "today", label: "今日" },
  { key: "6h", label: "近 6 小时" },
  { key: "24h", label: "近 24 小时" },
  { key: "7d", label: "近 7 天" },
]

const QUICK_STATUS_CODES = ["503", "502", "529", "429", "500", "524"] as const
const PAGE_SIZE = 20

function statusBadgeCls(code: number): string {
  if (code >= 500 || code === 0) {
    return "border-destructive/40 bg-destructive/10 text-destructive"
  }
  if (code === 429) {
    return "border-amber-500/45 bg-amber-500/12 text-amber-800 dark:text-amber-300"
  }
  if (code >= 400) {
    return "border-orange-500/40 bg-orange-500/10 text-orange-800 dark:text-orange-300"
  }
  return "border-border bg-muted/40 text-muted-foreground"
}

function prettyPayload(raw?: string | null): string {
  const s = (raw ?? "").trim()
  if (!s) return ""
  if ((s.startsWith("{") && s.endsWith("}")) || (s.startsWith("[") && s.endsWith("]"))) {
    try {
      return JSON.stringify(JSON.parse(s), null, 2)
    } catch {
      return s
    }
  }
  return s
}

function summarizePage(items: SiteOpsErrorItem[]) {
  const statuses = new Map<string, number>()
  const accounts = new Map<string, number>()
  for (const item of items) {
    const code = item.status_code > 0 ? String(item.status_code) : "网络/超时"
    statuses.set(code, (statuses.get(code) ?? 0) + 1)
    if (item.account_id && item.account_id > 0) {
      const label = item.account_name
        ? `${item.account_name} (#${item.account_id})`
        : `账号 #${item.account_id}`
      accounts.set(label, (accounts.get(label) ?? 0) + 1)
    }
  }
  const sortDesc = (m: Map<string, number>, limit: number) =>
    [...m.entries()]
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, limit)
  return {
    topStatuses: sortDesc(statuses, 4),
    topAccounts: sortDesc(accounts, 3),
  }
}

export function OpsErrorsPanel({
  instanceId,
  onAuthRequired,
}: {
  instanceId: number
  onAuthRequired?: () => void
}) {
  const [scope, setScope] = useState<SiteOpsErrorScope>("upstream")
  const [timeRange, setTimeRange] = useState<SiteOpsErrorTimeRange>("1h")
  const [view, setView] = useState<SiteOpsErrorView>("errors")
  const [statusCodes, setStatusCodes] = useState("")
  const [searchInput, setSearchInput] = useState("")
  const [queryText, setQueryText] = useState("")
  const [page, setPage] = useState(1)
  const [reloadTick, setReloadTick] = useState(0)

  const [data, setData] = useState<SiteOpsErrorsPage | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState("")

  const [detailOpen, setDetailOpen] = useState(false)
  const [detailTarget, setDetailTarget] = useState<SiteOpsErrorItem | null>(null)
  const [detailData, setDetailData] = useState<SiteOpsErrorDetail | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState("")
  const [copiedKey, setCopiedKey] = useState<string | null>(null)

  const authRef = useRef(onAuthRequired)
  useEffect(() => {
    authRef.current = onAuthRequired
  }, [onAuthRequired])

  // 切换站点时重置页码与弹窗
  useEffect(() => {
    setPage(1)
    setDetailOpen(false)
    setDetailTarget(null)
    setDetailData(null)
  }, [instanceId])

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError("")
    void fetchSiteOpsErrors(
      instanceId,
      {
        scope,
        time_range: timeRange,
        view,
        status_codes: statusCodes || undefined,
        q: queryText || undefined,
        page,
        page_size: PAGE_SIZE,
      },
      controller.signal,
    )
      .then((res) => {
        if (controller.signal.aborted) return
        setData(res)
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return
        if (isSiteOpsAuthRequiredError(err)) {
          authRef.current?.()
        }
        const msg = err instanceof Error ? err.message : "拉取上游错误明细失败"
        setError(msg)
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [instanceId, scope, timeRange, view, statusCodes, queryText, page, reloadTick])

  const openDetail = useCallback(
    (item: SiteOpsErrorItem) => {
      setDetailTarget(item)
      setDetailData(null)
      setDetailError("")
      setDetailOpen(true)
      setDetailLoading(true)
      void fetchSiteOpsErrorDetail(instanceId, item.id, scope)
        .then((res) => {
          setDetailData(res)
        })
        .catch((err: unknown) => {
          if (isSiteOpsAuthRequiredError(err)) {
            authRef.current?.()
          }
          setDetailError(err instanceof Error ? err.message : "加载错误详情失败")
        })
        .finally(() => {
          setDetailLoading(false)
        })
    },
    [instanceId, scope],
  )

  const handleCopy = useCallback(async (key: string, text: string) => {
    try {
      await copyText(text)
      setCopiedKey(key)
      window.setTimeout(() => {
        setCopiedKey((cur) => (cur === key ? null : cur))
      }, 1500)
    } catch {
      // ignore clipboard errors
    }
  }, [])

  const toggleQuickCode = (code: string) => {
    setPage(1)
    setStatusCodes((cur) => (cur.trim() === code ? "" : code))
  }

  const pageSummary = useMemo(() => summarizePage(data?.items ?? []), [data?.items])
  const totalPages = Math.max(1, data?.pages ?? Math.ceil((data?.total ?? 0) / PAGE_SIZE))

  return (
    <div className="space-y-4">
      {/* 筛选控制条 */}
      <div className="space-y-3 rounded-xl border bg-card p-4 shadow-xs">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <div
              className="inline-flex items-center rounded-lg bg-muted/70 p-0.5"
              role="group"
              aria-label="错误视角"
            >
              <button
                type="button"
                onClick={() => {
                  setScope("upstream")
                  setPage(1)
                }}
                className={`rounded-md px-3 py-1 text-xs font-medium transition-all ${
                  scope === "upstream"
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                上游错误
              </button>
              <button
                type="button"
                onClick={() => {
                  setScope("request")
                  setPage(1)
                }}
                className={`rounded-md px-3 py-1 text-xs font-medium transition-all ${
                  scope === "request"
                    ? "bg-background text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                请求错误
              </button>
            </div>

            <div
              className="inline-flex flex-wrap items-center gap-0.5 rounded-lg bg-muted/70 p-0.5"
              role="group"
              aria-label="时间范围"
            >
              {TIME_RANGES.map((r) => (
                <button
                  key={r.key}
                  type="button"
                  onClick={() => {
                    setTimeRange(r.key)
                    setPage(1)
                  }}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-all ${
                    timeRange === r.key
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  {r.label}
                </button>
              ))}
            </div>

            <div
              className="inline-flex items-center rounded-lg bg-muted/70 p-0.5"
              role="group"
              aria-label="排除口径"
            >
              {(
                [
                  { key: "errors", label: "仅异常" },
                  { key: "excluded", label: "已排除" },
                  { key: "all", label: "全部" },
                ] as const
              ).map((v) => (
                <button
                  key={v.key}
                  type="button"
                  onClick={() => {
                    setView(v.key)
                    setPage(1)
                  }}
                  className={`rounded-md px-2 py-1 text-xs font-medium transition-all ${
                    view === v.key
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  {v.label}
                </button>
              ))}
            </div>
          </div>

          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-8 gap-1.5 text-xs"
            disabled={loading}
            onClick={() => setReloadTick((n) => n + 1)}
          >
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-xs text-muted-foreground">状态码：</span>
            {QUICK_STATUS_CODES.map((code) => {
              const active = statusCodes.trim() === code
              return (
                <button
                  key={code}
                  type="button"
                  onClick={() => toggleQuickCode(code)}
                  className={`rounded-md border px-2 py-0.5 font-mono text-xs transition-colors ${
                    active
                      ? "border-primary bg-primary/10 font-semibold text-primary"
                      : "border-border bg-background text-muted-foreground hover:text-foreground"
                  }`}
                >
                  {code}
                </button>
              )
            })}
            <Input
              value={statusCodes}
              onChange={(e) => {
                setStatusCodes(e.target.value)
                setPage(1)
              }}
              placeholder="自定义如 503,502"
              className="h-7 w-32 font-mono text-xs"
            />
          </div>

          <form
            onSubmit={(e) => {
              e.preventDefault()
              setPage(1)
              setQueryText(searchInput.trim())
            }}
            className="flex items-center gap-1.5"
          >
            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder="搜账号 / 模型 / 报错 / Request ID"
                className="h-8 w-64 pl-8 text-xs"
              />
              {searchInput && (
                <button
                  type="button"
                  onClick={() => {
                    setSearchInput("")
                    setQueryText("")
                    setPage(1)
                  }}
                  className="absolute top-1/2 right-2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                >
                  <X className="size-3.5" />
                </button>
              )}
            </div>
            <Button type="submit" size="sm" variant="secondary" className="h-8 text-xs">
              查询
            </Button>
          </form>
        </div>

        {/* 当前筛选归因摘要 */}
        {data && (
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t pt-2.5 text-xs text-muted-foreground">
            <span className="tabular-nums">
              共命中 <strong className="text-foreground">{data.total.toLocaleString()}</strong> 条
              {scope === "upstream" ? "上游错误" : "请求错误"}
            </span>
            {pageSummary.topStatuses.length > 0 && (
              <span className="flex flex-wrap items-center gap-1">
                <span>本页状态码：</span>
                {pageSummary.topStatuses.map(([code, cnt]) => (
                  <Badge key={code} variant="outline" className="px-1.5 py-0 font-mono text-[11px] tabular-nums">
                    {code}×{cnt}
                  </Badge>
                ))}
              </span>
            )}
            {pageSummary.topAccounts.length > 0 && (
              <span className="flex flex-wrap items-center gap-1">
                <span>本页高频账号：</span>
                {pageSummary.topAccounts.map(([acc, cnt]) => (
                  <Badge key={acc} variant="secondary" className="px-1.5 py-0 font-mono text-[11px] tabular-nums">
                    {acc}×{cnt}
                  </Badge>
                ))}
              </span>
            )}
          </div>
        )}
      </div>

      {/* 错误提示 */}
      {error && (
        <div
          role="alert"
          className="flex items-center gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs text-destructive"
        >
          <AlertTriangle className="size-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {/* 列表表格 */}
      <div className="overflow-hidden rounded-xl border bg-card shadow-xs">
        <div className="overflow-x-auto">
          <Table>
            <TableHeader>
              <TableRow className="bg-muted/35 text-xs">
                <TableHead className="w-36">时间（北京时间）</TableHead>
                <TableHead className="w-24">状态码</TableHead>
                <TableHead className="w-40">上游账号</TableHead>
                <TableHead className="w-44">分组 / 模型</TableHead>
                <TableHead>报错摘要</TableHead>
                <TableHead className="w-36">用户 / 来源</TableHead>
                <TableHead className="w-16 text-right">详情</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {loading && (!data || data.items.length === 0) ? (
                <TableRow>
                  <TableCell colSpan={7} className="py-10 text-center text-xs text-muted-foreground">
                    <span className="inline-flex items-center gap-2">
                      <Loader2 className="size-4 animate-spin text-primary" />
                      正在从目标站点拉取错误明细…
                    </span>
                  </TableCell>
                </TableRow>
              ) : !data || data.items.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={7} className="py-10 text-center text-xs text-muted-foreground">
                    当前筛选条件下暂无{scope === "upstream" ? "上游错误" : "请求错误"}记录。
                  </TableCell>
                </TableRow>
              ) : (
                data.items.map((item) => (
                  <TableRow
                    key={item.id}
                    onClick={() => openDetail(item)}
                    className="cursor-pointer text-xs transition-colors hover:bg-muted/30"
                  >
                    <TableCell className="font-mono text-[11px] text-muted-foreground tabular-nums">
                      {formatBeijingTime(item.created_at)}
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-col gap-1">
                        <Badge
                          variant="outline"
                          className={`w-fit font-mono text-xs tabular-nums ${statusBadgeCls(item.status_code)}`}
                        >
                          {item.status_code > 0 ? item.status_code : "ERR"}
                        </Badge>
                        {item.phase && (
                          <span className="font-mono text-[10px] text-muted-foreground">{item.phase}</span>
                        )}
                      </div>
                    </TableCell>
                    <TableCell>
                      {item.account_id ? (
                        <div className="space-y-0.5">
                          <div className="flex items-center gap-1 font-medium text-foreground">
                            <Server className="size-3 shrink-0 text-muted-foreground" />
                            <span className="max-w-32 truncate" title={item.account_name || `#${item.account_id}`}>
                              {item.account_name || `账号 #${item.account_id}`}
                            </span>
                          </div>
                          <div className="font-mono text-[10px] text-muted-foreground">
                            #{item.account_id}
                            {item.platform ? ` · ${item.platform}` : ""}
                          </div>
                        </div>
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="space-y-0.5">
                        <div
                          className="max-w-44 truncate font-mono text-[11px] font-medium text-foreground"
                          title={item.upstream_model || item.model || item.requested_model}
                        >
                          {item.upstream_model || item.model || item.requested_model || "—"}
                        </div>
                        <div className="max-w-44 truncate text-[11px] text-muted-foreground">
                          {item.group_name
                            ? `${item.group_name}${item.group_id ? ` (#${item.group_id})` : ""}`
                            : item.group_id
                              ? `分组 #${item.group_id}`
                              : "—"}
                        </div>
                      </div>
                    </TableCell>
                    <TableCell>
                      <div
                        className="line-clamp-2 max-w-md break-all font-mono text-[11px] leading-relaxed text-foreground/90"
                        title={item.message}
                      >
                        {item.message || item.type || "—"}
                      </div>
                    </TableCell>
                    <TableCell>
                      <div className="space-y-0.5">
                        <div
                          className="max-w-32 truncate text-[11px] text-foreground"
                          title={item.user_email || (item.user_id ? `U#${item.user_id}` : "")}
                        >
                          {item.user_email || (item.user_id ? `U#${item.user_id}` : "系统/后台")}
                        </div>
                        {item.api_key_name && (
                          <div className="max-w-32 truncate font-mono text-[10px] text-muted-foreground">
                            Key: {item.api_key_name}
                          </div>
                        )}
                      </div>
                    </TableCell>
                    <TableCell className="text-right">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 px-2 text-xs"
                        onClick={(e) => {
                          e.stopPropagation()
                          openDetail(item)
                        }}
                      >
                        查看
                      </Button>
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </div>

        {/* 分页条 */}
        {data && data.total > PAGE_SIZE && (
          <div className="flex items-center justify-between border-t px-4 py-2.5 text-xs text-muted-foreground">
            <span className="tabular-nums">
              第 {page} / {totalPages} 页（共 {data.total.toLocaleString()} 条）
            </span>
            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 px-2 text-xs"
                disabled={page <= 1 || loading}
                onClick={() => setPage((p) => Math.max(1, p - 1))}
              >
                <ChevronLeft className="size-3.5" />
                上一页
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 px-2 text-xs"
                disabled={page >= totalPages || loading}
                onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
              >
                下一页
                <ChevronRight className="size-3.5" />
              </Button>
            </div>
          </div>
        )}
      </div>

      {/* 单条错误详情弹窗 */}
      <Dialog open={detailOpen} onOpenChange={setDetailOpen}>
        <DialogContent className="max-h-[85vh] max-w-3xl overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex flex-wrap items-center gap-2 text-base">
              <FileWarning className="size-4 text-destructive" />
              <span>
                {scope === "upstream" ? "上游错误详情" : "请求错误详情"} #{detailTarget?.id ?? ""}
              </span>
              {detailTarget && (
                <Badge
                  variant="outline"
                  className={`font-mono text-xs ${statusBadgeCls(detailTarget.status_code)}`}
                >
                  HTTP {detailTarget.status_code || "ERR"}
                </Badge>
              )}
            </DialogTitle>
            <DialogDescription className="font-mono text-xs">
              {detailTarget ? formatBeijingTime(detailTarget.created_at) : ""}
              {detailTarget?.request_id ? ` · Request ID: ${detailTarget.request_id}` : ""}
            </DialogDescription>
          </DialogHeader>

          {detailLoading ? (
            <div className="flex items-center justify-center gap-2 py-10 text-xs text-muted-foreground">
              <Loader2 className="size-4 animate-spin text-primary" />
              <span>正在拉取完整错误正文与耗时分段…</span>
            </div>
          ) : detailError ? (
            <div className="rounded-lg border border-destructive/35 bg-destructive/10 p-3 text-xs text-destructive">
              {detailError}
            </div>
          ) : detailData ? (
            <div className="space-y-4 text-xs">
              {/* 核心属性网格 */}
              <div className="grid gap-2.5 rounded-lg border bg-muted/20 p-3 sm:grid-cols-2">
                <div>
                  <span className="text-muted-foreground">上游账号：</span>
                  <span className="font-mono font-medium">
                    {detailData.account_id
                      ? `${detailData.account_name || "账号"} (#${detailData.account_id})`
                      : "—"}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground">所属分组：</span>
                  <span className="font-mono font-medium">
                    {detailData.group_id
                      ? `${detailData.group_name || "分组"} (#${detailData.group_id})`
                      : "—"}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground">模型映射：</span>
                  <span className="font-mono font-medium">
                    {detailData.requested_model || detailData.model || "—"}
                    {detailData.upstream_model && detailData.upstream_model !== detailData.requested_model
                      ? ` -> ${detailData.upstream_model}`
                      : ""}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground">状态码：</span>
                  <span className="font-mono font-medium">
                    HTTP {detailData.status_code}
                    {detailData.upstream_status_code != null
                      ? `（上游 ${detailData.upstream_status_code}）`
                      : ""}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground">关联用户：</span>
                  <span className="font-mono">
                    {detailData.user_email || (detailData.user_id ? `U#${detailData.user_id}` : "—")}
                    {detailData.api_key_name ? ` · Key: ${detailData.api_key_name}` : ""}
                  </span>
                </div>
                <div>
                  <span className="text-muted-foreground">端点 / 平台：</span>
                  <span className="font-mono">
                    {detailData.platform || "—"}
                    {detailData.upstream_endpoint || detailData.request_path
                      ? ` · ${detailData.upstream_endpoint || detailData.request_path}`
                      : ""}
                  </span>
                </div>
              </div>

              {/* 耗时分段 */}
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
                {[
                  { label: "鉴权", val: detailData.auth_latency_ms },
                  { label: "路由", val: detailData.routing_latency_ms },
                  { label: "上游耗时", val: detailData.upstream_latency_ms },
                  { label: "首字 TTFT", val: detailData.time_to_first_token_ms },
                  { label: "总响应", val: detailData.response_latency_ms },
                ].map((m) => (
                  <div key={m.label} className="rounded-lg border bg-card px-2.5 py-2">
                    <div className="text-[11px] text-muted-foreground">{m.label}</div>
                    <div className="mt-0.5 font-mono text-xs font-semibold tabular-nums">
                      {m.val != null && m.val > 0 ? formatDurationMS(m.val) : "—"}
                    </div>
                  </div>
                ))}
              </div>

              {/* 错误正文片段 */}
              {[
                { key: "message", label: "错误摘要", value: detailData.message },
                { key: "up_msg", label: "上游错误消息", value: detailData.upstream_error_message },
                { key: "up_detail", label: "上游错误详情", value: prettyPayload(detailData.upstream_error_detail) },
                { key: "body", label: "原始 Error Body", value: prettyPayload(detailData.error_body) },
                { key: "events", label: "上游重试错误链 (upstream_errors)", value: prettyPayload(detailData.upstream_errors) },
              ]
                .filter((sec) => Boolean(sec.value && sec.value.trim() && sec.value.trim() !== "[]"))
                .map((sec) => (
                  <div key={sec.key} className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="font-medium text-foreground">{sec.label}</span>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-6 gap-1 px-2 text-[11px]"
                        onClick={() => void handleCopy(sec.key, sec.value ?? "")}
                      >
                        {copiedKey === sec.key ? (
                          <>
                            <Check className="size-3 text-emerald-600" />
                            已复制
                          </>
                        ) : (
                          <>
                            <Copy className="size-3" />
                            复制
                          </>
                        )}
                      </Button>
                    </div>
                    <pre className="max-h-60 overflow-auto rounded-lg border bg-muted/30 p-3 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all">
                      {sec.value}
                    </pre>
                  </div>
                ))}
            </div>
          ) : null}
        </DialogContent>
      </Dialog>
    </div>
  )
}
