import { useCallback, useEffect, useRef, useState } from "react"
import {
  AlertTriangle,
  ArrowLeft,
  Ban,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Loader2,
  RefreshCw,
  RotateCcw,
  XCircle,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { useConfirm } from "@/components/ui/confirm-dialog"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { fullDateTime } from "@/lib/format"
import { mailErrorDetails, mailErrorMessage, useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import { activeMailBatch, isEmptyCompletedMailBatch, mailPollDelay, mailRequestId } from "@/lib/site-ops-mail-state"
import type {
  MailBatchStatus,
  MailBatchView,
  MailCursorPage,
  MailItemStatus,
  MailItemView,
  RetryMailBatchInput,
} from "@/lib/site-ops-mail-types"
import { selectClass } from "./analytics-subscriptions-table"

const batchStates: Record<MailBatchStatus, string> = {
  preparing: "准备中",
  queued: "排队中",
  running: "发送中",
  cancelling: "取消中",
  cancelled: "已取消",
  completed: "已完成",
  completed_with_errors: "完成但有异常",
  failed: "失败",
}

const batchBadgeCls: Record<MailBatchStatus, string> = {
  preparing: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  queued: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  running: "border-sky-500/40 bg-sky-500/15 text-sky-700 dark:text-sky-300",
  cancelling: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  cancelled: "text-muted-foreground",
  completed: "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  completed_with_errors: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  failed: "border-destructive/40 bg-destructive/10 text-destructive",
}

const emptyBatchBadgeCls = "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"

function batchStatusLabel(batch: Pick<MailBatchView, "status" | "recipient_count">) {
  return isEmptyCompletedMailBatch(batch) ? "无匹配收件人" : batchStates[batch.status]
}

function batchStatusClass(batch: Pick<MailBatchView, "status" | "recipient_count">) {
  return isEmptyCompletedMailBatch(batch) ? emptyBatchBadgeCls : batchBadgeCls[batch.status]
}

const itemStates: Record<MailItemStatus, string> = {
  pending: "待发送",
  sending: "发送中",
  sent: "已发送",
  failed: "确定失败",
  uncertain: "结果未知",
  cancelled: "已取消",
  suppressed: "已退订",
}

const itemBadgeCls: Record<MailItemStatus, string> = {
  pending: "text-muted-foreground",
  sending: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  sent: "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  failed: "border-destructive/40 bg-destructive/10 text-destructive",
  uncertain: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  cancelled: "text-muted-foreground",
  suppressed: "border-border bg-muted/60 text-muted-foreground",
}

export function CursorControls({
  history,
  next,
  onChange,
}: {
  history: string[]
  next?: string | null
  onChange: (value: string[]) => void
}) {
  if (history.length <= 1 && !next) return null
  return (
    <div className="flex items-center justify-end gap-2 text-xs text-muted-foreground">
      <Button
        size="sm"
        variant="outline"
        className="h-7 px-2 text-xs"
        disabled={history.length <= 1}
        onClick={() => onChange(history.slice(0, -1))}
      >
        <ChevronLeft className="size-3.5" />
        上一页
      </Button>
      <span className="tabular-nums">第 {history.length} 页</span>
      <Button
        size="sm"
        variant="outline"
        className="h-7 px-2 text-xs"
        disabled={!next}
        onClick={() => {
          if (next) onChange([...history, next])
        }}
      >
        下一页
        <ChevronRight className="size-3.5" />
      </Button>
    </div>
  )
}

type Props = MailContext & {
  batchId: number | null
  onSelect: (id: number | null) => void
  visible: boolean
  onChanged: () => void
}

export function MailBatches(props: Props) {
  const { api, batchId, onSelect } = props
  const [history, setHistory] = useState([""])
  const [status, setStatus] = useState<MailBatchStatus | "">("")
  const cursor = history[history.length - 1]
  const list = useMailRead(useCallback((s: AbortSignal) => api.batches(cursor, status, s), [api, cursor, status]), batchId === null)

  if (batchId !== null) return <BatchDetail key={batchId} {...props} id={batchId} />

  return (
    <Card>
      <CardContent className="space-y-4 p-4 text-sm">
        <div className="flex flex-wrap items-center gap-2 border-b pb-3">
          <h3 className="mr-auto text-sm font-semibold">发送批次记录</h3>
          <select
            className={selectClass}
            aria-label="筛选批次状态"
            value={status}
            onChange={(e) => {
              setStatus(e.target.value as typeof status)
              setHistory([""])
            }}
          >
            <option value="">全部批次状态</option>
            {Object.entries(batchStates).map(([v, name]) => (
              <option key={v} value={v}>
                {name}
              </option>
            ))}
          </select>
          <Button size="sm" variant="outline" className="h-8 text-xs" onClick={list.reload}>
            <RefreshCw className={`size-3.5 ${list.loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
        </div>

        {list.error && (
          <div role="alert" className="flex items-center gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
            <AlertTriangle className="size-4 shrink-0" />
            <span>{list.error}</span>
          </div>
        )}

        {list.loading && !list.data && (
          <p role="status" className="flex items-center justify-center gap-2 py-8 text-xs text-muted-foreground">
            <Loader2 className="size-4 animate-spin" />
            正在读取发送批次…
          </p>
        )}

        {list.data && !list.data.items?.length && (
          <p className="rounded-xl border border-dashed py-10 text-center text-xs text-muted-foreground">
            暂无匹配的发送批次。
          </p>
        )}

        <div className="space-y-2">
          {list.data?.items?.map((b) => {
            const pct = b.recipient_count > 0 ? Math.min(100, Math.round((b.sent_count / b.recipient_count) * 100)) : 0
            return (
              <button
                key={b.id}
                type="button"
                onClick={() => onSelect(b.id)}
                className="group flex w-full flex-col gap-2 rounded-xl border bg-card p-3.5 text-left transition-all hover:border-foreground/25 hover:bg-muted/30"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono text-xs font-semibold text-muted-foreground">#{b.id}</span>
                    <span className="text-sm font-semibold text-foreground">{b.template_name || "测试发信"}</span>
                    <Badge variant="outline" className={`text-[11px] ${batchStatusClass(b)}`}>
                      {batchStatusLabel(b)}
                    </Badge>
                    {b.mode === "test" && (
                      <Badge variant="secondary" className="text-[10px]">
                        测试信
                      </Badge>
                    )}
                    {b.mode === "retry_failed" && (
                      <Badge variant="secondary" className="text-[10px]">
                        失败补发
                      </Badge>
                    )}
                  </div>
                  <div className="flex items-center gap-2 text-xs text-muted-foreground tabular-nums">
                    <span>{fullDateTime(b.created_at)}</span>
                    <ChevronRight className="size-4 opacity-50 transition-transform group-hover:translate-x-0.5" />
                  </div>
                </div>

                <div className="flex flex-wrap items-center gap-3 text-xs tabular-nums">
                  <div className="h-1.5 min-w-28 flex-1 overflow-hidden rounded-full bg-muted">
                    <div
                      className={`h-full rounded-full transition-all ${
                        b.failed_count > 0 ? "bg-amber-500" : "bg-emerald-500"
                      }`}
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                  <span className="text-foreground">
                    已发 <strong>{b.sent_count}</strong> / {b.recipient_count}
                  </span>
                  {b.recipient_count === 0 && b.excluded_count > 0 && (
                    <span className="text-muted-foreground">条件排除 {b.excluded_count}</span>
                  )}
                  {b.recipient_count === 0 && b.suppressed_count > 0 && (
                    <span className="text-muted-foreground">退订 {b.suppressed_count}</span>
                  )}
                  {b.failed_count > 0 && <span className="text-destructive">失败 {b.failed_count}</span>}
                  {b.uncertain_count > 0 && (
                    <span className="text-amber-700 dark:text-amber-300">未知 {b.uncertain_count}</span>
                  )}
                </div>
              </button>
            )
          })}
        </div>

        <CursorControls history={history} next={list.data?.next_cursor} onChange={setHistory} />
      </CardContent>
    </Card>
  )
}

function BatchDetail({
  api,
  scope,
  id,
  visible,
  onSelect,
  onChanged,
}: Props & { id: number }) {
  const { confirm, dialog: confirmDialog } = useConfirm()
  const [history, setHistory] = useState([""])
  const cursor = history[history.length - 1]
  const [status, setStatus] = useState<MailItemStatus | "">("")
  const [iteration, setIteration] = useState(0)
  const [batch, setBatch] = useState<MailBatchView>()
  const [page, setPage] = useState<{ cursor: string; status: string; data: MailCursorPage<MailItemView> }>()
  const [error, setError] = useState("")
  const [notice, setNotice] = useState("")
  const last = useRef<MailBatchView | undefined>(undefined)
  const retryInput = useRef<RetryMailBatchInput | null>(null)
  const action = useMailAction()

  useEffect(() => {
    if (!visible || action.busy) return
    let timer: ReturnType<typeof setTimeout> | undefined
    let current: AbortController | undefined
    let failures = 0
    function stop() {
      clearTimeout(timer)
      current?.abort()
    }
    async function read() {
      if (document.hidden) return
      const controller = new AbortController()
      current = controller
      let delay: number | null = null
      try {
        const detail = await api.batch(id, controller.signal)
        if (controller.signal.aborted) return
        const previous = last.current
        last.current = detail
        setBatch(detail)
        if (previous && activeMailBatch(previous.status) && !activeMailBatch(detail.status)) onChanged()
        const items = await api.items(id, cursor, status, controller.signal)
        if (controller.signal.aborted) return
        setPage({ cursor, status, data: items })
        setError("")
        failures = 0
        if (activeMailBatch(detail.status)) delay = mailPollDelay(0)
      } catch (err) {
        if (controller.signal.aborted) return
        setError(mailErrorMessage(err))
        const details = mailErrorDetails(err)
        if (last.current && activeMailBatch(last.current.status)) {
          delay = mailPollDelay(++failures, details.status, details.retrySeconds)
        }
      }
      if (delay !== null && !document.hidden && !controller.signal.aborted) timer = setTimeout(read, delay)
    }
    function visibilityChanged() {
      stop()
      if (!document.hidden) void read()
    }
    void read()
    document.addEventListener("visibilitychange", visibilityChanged)
    return () => {
      stop()
      document.removeEventListener("visibilitychange", visibilityChanged)
    }
  }, [api, id, cursor, status, iteration, visible, action.busy, onChanged])

  async function retryFailed() {
    if (!batch?.can_retry_failed || activeMailBatch(batch.status)) return
    const ok = await confirm({
      title: `补发批次 #${id} 的失败项？`,
      description: "将新建子补发批次，仅补发「确定失败」的收件人，严格排除「结果未知（uncertain）」的记录以防重复投递。",
      confirmLabel: "创建补发批次",
    })
    if (!ok) return
    setNotice("")
    void action.run(
      async (s) => {
        if (!retryInput.current) {
          const smtp = await api.smtp(s)
          retryInput.current = { ...scope, request_id: mailRequestId(), smtp_revision: smtp.revision }
        }
        try {
          return await api.retryFailed(id, retryInput.current, s)
        } catch (err) {
          const { status: httpStatus } = mailErrorDetails(err)
          if (httpStatus && httpStatus >= 400 && httpStatus < 500 && httpStatus !== 429) retryInput.current = null
          throw err
        }
      },
      (child) => {
        retryInput.current = null
        onSelect(child.id)
        onChanged()
      },
    )
  }

  async function cancelCurrentBatch() {
    const ok = await confirm({
      title: `取消发送批次 #${id}？`,
      description: "将中止尚未开始投递的待发送邮件，已发送的邮件无法撤回。",
      confirmLabel: "确认取消批次",
      destructive: true,
    })
    if (!ok) return
    void action.run(
      (s) => api.cancelBatch(id, scope, s),
      (result) => {
        last.current = result
        setBatch(result)
        onChanged()
      },
    )
  }

  async function suppressItem(item: MailItemView) {
    const ok = await confirm({
      title: `加入本站退订名单？`,
      description: `将 ${item.email_masked} 加入退订名单（原因：${item.hard_bounce_hint ? "硬退信" : "管理员添加"}），后续群发将自动排除该地址。`,
      confirmLabel: "加入退订",
    })
    if (!ok) return
    setNotice("")
    void action.run(
      (s) =>
        api.addSuppressions(
          {
            ...scope,
            item_id: item.id,
            reason: item.hard_bounce_hint ? "hard_bounce" : "admin_added",
          },
          s,
        ),
      (result) => {
        setNotice(
          result.added > 0
            ? `已将 ${item.email_masked} 加入本站退订名单。`
            : `${item.email_masked} 已在本站退订名单中。`,
        )
        onChanged()
      },
    )
  }

  const items = page?.cursor === cursor && page.status === status ? page.data : undefined

  return (
    <Card>
      <CardContent className="space-y-4 p-4 text-sm">
        <div className="flex flex-wrap items-center gap-2 border-b pb-3">
          <Button size="sm" variant="outline" className="h-8 text-xs" onClick={() => onSelect(null)}>
            <ArrowLeft className="size-3.5" />
            返回列表
          </Button>
          <h3 className="text-sm font-semibold">发送批次 #{id}</h3>
          {batch && (
            <Badge variant="outline" className={batchStatusClass(batch)}>
              {batchStatusLabel(batch)}
            </Badge>
          )}
          {batch?.template_name && <span className="text-xs text-muted-foreground">· {batch.template_name}</span>}
          <Button size="sm" variant="ghost" className="ml-auto h-8 text-xs" onClick={() => setIteration((n) => n + 1)}>
            <RefreshCw className="size-3.5" />
            刷新
          </Button>
        </div>

        {(error || action.error) && (
          <div role="alert" className="flex items-center gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
            <AlertTriangle className="size-4 shrink-0" />
            <span>{action.error || error}</span>
          </div>
        )}
        {notice && (
          <div role="status" className="flex items-center gap-2 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-800 dark:text-emerald-200">
            <CheckCircle2 className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
            <span>{notice}</span>
          </div>
        )}

        {batch ? (
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-5">
              <div className="rounded-xl border bg-muted/20 px-3 py-2.5">
                <p className="text-[11px] text-muted-foreground">收件人总数</p>
                <p className="mt-0.5 text-lg font-bold tabular-nums">{batch.recipient_count}</p>
                <p className="text-[10px] text-muted-foreground tabular-nums">
                  扫描 {batch.pages} 页 / {batch.scanned} 人
                </p>
              </div>
              <div className="rounded-xl border bg-emerald-500/[0.05] px-3 py-2.5">
                <p className="text-[11px] text-muted-foreground">已发送</p>
                <p className="mt-0.5 text-lg font-bold tabular-nums text-emerald-700 dark:text-emerald-300">
                  {batch.sent_count}
                </p>
                <p className="text-[10px] text-muted-foreground">SMTP 已接收</p>
              </div>
              <div className="rounded-xl border bg-destructive/[0.04] px-3 py-2.5">
                <p className="text-[11px] text-muted-foreground">确定失败</p>
                <p className="mt-0.5 text-lg font-bold tabular-nums text-destructive">{batch.failed_count}</p>
                <p className="text-[10px] text-muted-foreground">可一键补发</p>
              </div>
              <div className="rounded-xl border bg-amber-500/[0.05] px-3 py-2.5">
                <p className="text-[11px] text-muted-foreground">结果未知</p>
                <p className="mt-0.5 text-lg font-bold tabular-nums text-amber-700 dark:text-amber-300">
                  {batch.uncertain_count}
                </p>
                <p className="text-[10px] text-muted-foreground">补发自动跳过</p>
              </div>
              <div className="rounded-xl border bg-muted/20 px-3 py-2.5">
                <p className="text-[11px] text-muted-foreground">排除 / 取消</p>
                <p className="mt-0.5 text-lg font-bold tabular-nums">
                  {batch.excluded_count + batch.suppressed_count + batch.cancelled_count}
                </p>
                <p className="text-[10px] text-muted-foreground tabular-nums">
                  条件排除 {batch.excluded_count} · 退订 {batch.suppressed_count} · 重复 {batch.duplicate_count}
                </p>
              </div>
            </div>

            {isEmptyCompletedMailBatch(batch) && (
              <div role="status" className="flex items-center gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">
                <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-400" />
                <span>
                  本次受众筛选未命中任何可发送客户（条件排除 {batch.excluded_count} · 退订 {batch.suppressed_count} · 重复 {batch.duplicate_count}），未向发信通道投递邮件。
                </span>
              </div>
            )}

            {batch.abort_reason && (
              <div role="status" className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">
                中止原因：<code className="font-mono">{batch.abort_reason}</code>
              </div>
            )}

            <div className="flex flex-wrap items-center gap-2">
              {batch.can_cancel && (
                <Button
                  size="sm"
                  variant="outline"
                  className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                  disabled={action.busy}
                  onClick={() => {
                    void cancelCurrentBatch()
                  }}
                >
                  <XCircle className="size-3.5" />
                  取消剩余投递
                </Button>
              )}
              {!activeMailBatch(batch.status) && batch.can_retry_failed && (
                <Button
                  size="sm"
                  disabled={action.busy}
                  onClick={() => {
                    void retryFailed()
                  }}
                >
                  <RotateCcw className="size-3.5" />
                  一键补发确定失败项
                </Button>
              )}
            </div>
          </div>
        ) : (
          <p className="flex items-center gap-2 py-4 text-xs text-muted-foreground">
            <Loader2 className="size-4 animate-spin" />
            正在读取批次详情…
          </p>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
          <h4 className="text-xs font-semibold">收件投递明细</h4>
          <select
            aria-label="按投递状态筛选"
            className={selectClass}
            value={status}
            onChange={(e) => {
              setStatus(e.target.value as typeof status)
              setHistory([""])
            }}
          >
            <option value="">全部投递状态</option>
            {Object.entries(itemStates).map(([v, name]) => (
              <option key={v} value={v}>
                {name}
              </option>
            ))}
          </select>
        </div>

        <div className="overflow-x-auto rounded-xl border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>客户</TableHead>
                <TableHead>邮箱</TableHead>
                <TableHead>状态</TableHead>
                <TableHead>阶段 / SMTP</TableHead>
                <TableHead>响应码</TableHead>
                <TableHead>错误码</TableHead>
                <TableHead>退信提示</TableHead>
                <TableHead className="text-right">操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items?.items?.map((item) => (
                <TableRow key={item.id}>
                  <TableCell className="font-mono text-xs text-muted-foreground">#{item.user_id}</TableCell>
                  <TableCell className="font-mono text-xs">{item.email_masked}</TableCell>
                  <TableCell>
                    <Badge variant="outline" className={`text-[11px] ${itemBadgeCls[item.status]}`}>
                      {itemStates[item.status]}
                    </Badge>
                  </TableCell>
                  <TableCell className="font-mono text-xs text-muted-foreground">
                    {item.phase || "—"} / {item.smtp_stage || "—"}
                  </TableCell>
                  <TableCell className="font-mono text-xs tabular-nums">{item.smtp_code || "—"}</TableCell>
                  <TableCell className="font-mono text-xs text-muted-foreground">{item.error_code || "—"}</TableCell>
                  <TableCell>
                    {item.hard_bounce_hint ? (
                      <Badge variant="outline" className="border-destructive/40 bg-destructive/10 text-[11px] text-destructive">
                        疑似硬退信
                      </Badge>
                    ) : (
                      <span className="text-xs text-muted-foreground">—</span>
                    )}
                  </TableCell>
                  <TableCell className="text-right">
                    {item.user_id > 0 && (item.hard_bounce_hint || item.status === "failed") ? (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-7 text-xs"
                        disabled={action.busy}
                        onClick={() => {
                          void suppressItem(item)
                        }}
                      >
                        <Ban className="size-3" />
                        加入退订
                      </Button>
                    ) : (
                      <span className="text-xs text-muted-foreground">—</span>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>

        {items && !items.items?.length && (
          <p className="rounded-xl border border-dashed py-8 text-center text-xs text-muted-foreground">
            当前状态下暂无收件明细。
          </p>
        )}

        <CursorControls history={history} next={items?.next_cursor} onChange={setHistory} />
        {confirmDialog}
      </CardContent>
    </Card>
  )
}
