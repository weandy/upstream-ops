import { useCallback, useEffect, useState } from "react"
import { AlertTriangle, Ban, CheckCircle2, Loader2, Plus, Trash2 } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { useConfirm } from "@/components/ui/confirm-dialog"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Textarea } from "@/components/ui/textarea"
import { useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import { confirmMailDiscard, leaveMailDraft } from "@/lib/site-ops-mail-state"
import type { MailSuppressionReason } from "@/lib/site-ops-mail-types"
import { selectClass } from "./analytics-subscriptions-table"
import { CursorControls } from "./mail-batches"

const reasons: Record<MailSuppressionReason, string> = {
  admin_added: "管理员添加",
  user_unsubscribed: "用户退订",
  hard_bounce: "硬退信",
}

const reasonCls: Record<MailSuppressionReason, string> = {
  admin_added: "text-muted-foreground",
  user_unsubscribed: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  hard_bounce: "border-destructive/40 bg-destructive/10 text-destructive",
}

export function MailSuppressionDialog({
  api,
  scope,
  onClose,
  onChanged,
  onDirty,
}: MailContext & {
  onClose: () => void
  onChanged: () => void
  onDirty: (dirty: boolean) => void
}) {
  const { confirm, dialog: confirmDialog } = useConfirm()
  const [history, setHistory] = useState([""])
  const cursor = history[history.length - 1]
  const list = useMailRead(useCallback((s: AbortSignal) => api.suppressions(cursor, s), [api, cursor]))
  const [raw, setRaw] = useState("")
  const [reason, setReason] = useState<MailSuppressionReason>("admin_added")
  const [notice, setNotice] = useState("")
  const action = useMailAction()
  const dirty = !!raw.trim()

  useEffect(() => {
    onDirty(dirty)
    return () => onDirty(false)
  }, [onDirty, dirty])

  const emails = [...new Set(raw.trim().split(/[\s,，;；]+/).filter(Boolean))]

  function refresh() {
    setHistory([""])
    list.reload()
    onChanged()
  }

  async function addBatch() {
    if (!emails.length || emails.length > 50) return
    const ok = await confirm({
      title: `添加 ${emails.length} 个退订地址？`,
      description: `将以「${reasons[reason]}」为原因加入本站退订名单，后续群发自动跳过这些地址。`,
      confirmLabel: "确认添加",
    })
    if (!ok) return
    void action.run(
      (s) => api.addSuppressions({ ...scope, emails, reason }, s),
      (result) => {
        setRaw("")
        setNotice(`已新增 ${result.added} 个地址，已存在 ${result.existing} 个。`)
        refresh()
      },
    )
  }

  async function removeOne(id: number, emailMasked: string) {
    const ok = await confirm({
      title: `移除退订记录？`,
      description: `移除 ${emailMasked} 后，该地址将在后续群发中重新进入可选受众范围。`,
      confirmLabel: "移除",
      destructive: true,
    })
    if (!ok) return
    void action.run(
      (s) => api.removeSuppression(id, scope, s),
      () => {
        setNotice(`已移除 ${emailMasked} 的退订记录。`)
        refresh()
      },
    )
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !action.busy && leaveMailDraft(dirty, confirmMailDiscard)) onClose()
      }}
    >
      <DialogContent className="flex max-h-[88vh] flex-col gap-0 overflow-hidden p-0 sm:max-w-xl">
        <DialogHeader className="border-b bg-muted/25 px-6 py-4">
          <div className="flex items-center gap-2.5">
            <div className="flex size-8 items-center justify-center rounded-lg bg-muted text-foreground">
              <Ban className="size-4" />
            </div>
            <div>
              <DialogTitle className="text-base">本站退订与硬退信名单</DialogTitle>
              <DialogDescription className="text-xs">
                名单内的地址会在群发时自动排除，保护 Resend / SMTP 发信域名信誉。每次最多批量添加 50 个地址。
              </DialogDescription>
            </div>
          </div>
        </DialogHeader>

        <div className="flex-1 overflow-y-auto px-6 py-5">
          <fieldset disabled={action.busy} className="space-y-4 text-sm">
            <div className="space-y-2.5 rounded-xl border bg-muted/20 p-3.5">
              <label className="grid gap-1.5">
                <span className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                  <span>批量新增退订邮箱（换行、空格或逗号分隔）</span>
                  <span className={`font-mono text-[11px] tabular-nums ${emails.length > 50 ? "text-destructive font-semibold" : ""}`}>
                    已识别 {emails.length} / 50
                  </span>
                </span>
                <Textarea
                  value={raw}
                  autoComplete="off"
                  className="min-h-20 bg-background font-mono text-xs"
                  placeholder="user1@example.com&#10;user2@example.com"
                  onChange={(e) => setRaw(e.target.value)}
                />
              </label>

              <div className="flex flex-wrap items-center gap-2">
                <select
                  aria-label="退订原因"
                  className={selectClass}
                  value={reason}
                  onChange={(e) => setReason(e.target.value as MailSuppressionReason)}
                >
                  {Object.entries(reasons).map(([v, name]) => (
                    <option key={v} value={v}>
                      {name}
                    </option>
                  ))}
                </select>
                <Button
                  size="sm"
                  className="h-8 text-xs"
                  disabled={!emails.length || emails.length > 50}
                  onClick={() => {
                    void addBatch()
                  }}
                >
                  <Plus className="size-3.5" />
                  添加 {emails.length} 个地址
                </Button>
              </div>
            </div>

            {action.error && (
              <div role="alert" className="flex items-center gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive">
                <AlertTriangle className="size-4 shrink-0" />
                <span>{action.error}</span>
              </div>
            )}
            {notice && (
              <div role="status" className="flex items-center gap-2 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-800 dark:text-emerald-200">
                <CheckCircle2 className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
                <span>{notice}</span>
              </div>
            )}

            {list.error && (
              <Button size="sm" variant="outline" onClick={list.reload}>
                {list.error} · 重试
              </Button>
            )}
            {list.loading && !list.data && (
              <p className="flex items-center justify-center gap-2 py-6 text-xs text-muted-foreground">
                <Loader2 className="size-4 animate-spin" />
                正在读取退订名单…
              </p>
            )}
            {list.data && !list.data.items?.length && (
              <p className="rounded-xl border border-dashed py-8 text-center text-xs text-muted-foreground">
                本页暂无退订记录。
              </p>
            )}

            {!!list.data?.items?.length && (
              <ul className="divide-y rounded-xl border bg-card">
                {list.data.items.map((item) => (
                  <li className="flex items-center gap-2.5 px-3.5 py-2.5" key={item.id}>
                    <span className="min-w-0 flex-1 truncate font-mono text-xs">{item.email_masked}</span>
                    <Badge variant="outline" className={`text-[10px] ${reasonCls[item.reason]}`}>
                      {reasons[item.reason]}
                    </Badge>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 px-2 text-xs text-muted-foreground hover:text-destructive"
                      onClick={() => {
                        void removeOne(item.id, item.email_masked)
                      }}
                    >
                      <Trash2 className="size-3.5" />
                      移除
                    </Button>
                  </li>
                ))}
              </ul>
            )}

            <CursorControls history={history} next={list.data?.next_cursor} onChange={setHistory} />
          </fieldset>
        </div>
        {confirmDialog}
      </DialogContent>
    </Dialog>
  )
}
