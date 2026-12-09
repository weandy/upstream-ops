import { useCallback, useEffect, useState } from "react"
import {
  AlertTriangle,
  Calculator,
  Check,
  ChevronLeft,
  ChevronRight,
  Eye,
  FileText,
  Globe,
  Layers,
  Loader2,
  Send,
  Settings2,
  Tags,
  UserCheck,
  Users,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import { audienceError, audienceEstimate, mailRequestId, positiveIds, toggleValue } from "@/lib/site-ops-mail-state"
import type {
  CreateMailBatchInput,
  MailActivityState,
  MailAudienceMode,
  MailAudiencePreview,
  MailAudienceSpec,
  MailSegmentTag,
  MailTemplatePreview,
  SiteOpsMailDraft,
} from "@/lib/site-ops-mail-types"
import { MailPreview } from "./mail-templates"

const modeOptions: ReadonlyArray<{
  key: MailAudienceMode
  label: string
  desc: string
  icon: typeof UserCheck
}> = [
  { key: "selected", label: "指定客户", desc: "按客户 ID 精准勾选或沿用筛选结果", icon: UserCheck },
  { key: "groups", label: "订阅分组", desc: "向所选分组内当前订阅有效客户发送", icon: Layers },
  { key: "segment", label: "标签与活跃度", desc: "按流失风险、临期与活跃态组合圈选", icon: Tags },
  { key: "all", label: "全部活跃客户", desc: "普通活跃用户全量触达，自动排除退订", icon: Globe },
]

const modeLabels: Record<MailAudienceMode, string> = {
  selected: "指定客户",
  groups: "订阅分组",
  segment: "标签与活跃度",
  all: "全部活跃客户",
}

const tags: Record<MailSegmentTag, string> = {
  high_value_at_risk: "高价值流失风险",
  expiring_soon: "即将到期",
  expired_unrenewed: "到期未续",
  cache_anomaly: "缓存异常",
  concurrency_queued: "并发排队",
  dormant_high_balance: "高余额沉睡",
}

const states: Record<MailActivityState, string> = {
  drop: "消费骤降",
  idle_balance: "余额闲置",
  active: "持续活跃",
  low: "低频",
}

const controlSelectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

export function MailCompose({
  api,
  scope,
  seed,
  smtpReady,
  onDirty,
  onCreated,
  onOpenSMTP,
}: MailContext & {
  seed: SiteOpsMailDraft | null
  smtpReady: boolean
  onDirty: (dirty: boolean) => void
  onCreated: (id: number) => void
  onOpenSMTP?: () => void
}) {
  const [audience, setAudience] = useState<MailAudienceSpec>(() => ({
    mode: "selected",
    user_ids: positiveIds(seed?.userIds ?? []),
  }))
  const [source, setSource] = useState(seed?.sourceLabel ?? "")
  const [candidatePage, setCandidatePage] = useState(1)
  const [picker, setPicker] = useState(false)
  const [templateId, setTemplateId] = useState(0)
  const [estimate, setEstimate] = useState<MailAudiencePreview>()
  const [preview, setPreview] = useState<MailTemplatePreview>()
  const [confirmation, setConfirmation] = useState<CreateMailBatchInput | null>(null)
  const templates = useMailRead(api.templates)
  const groups = useMailRead(api.groups, audience.mode === "groups")
  const candidates = useMailRead(
    useCallback((s: AbortSignal) => api.candidates(candidatePage, s), [api, candidatePage]),
    picker && audience.mode === "selected",
  )
  const action = useMailAction()
  const selected = templates.data?.items?.find((t) => t.id === templateId)
  const invalid = audienceError(audience)

  useEffect(() => {
    if (seed) onDirty(true)
    return () => onDirty(false)
  }, [seed, onDirty])

  function change(next: MailAudienceSpec) {
    setAudience(next)
    setEstimate(undefined)
    setSource("")
    onDirty(true)
  }

  function showPreview() {
    if (!selected) return
    void action.run(async (s) => {
      const detail = await api.template(selected.id, s)
      return api.previewTemplate(
        { ...scope, subject: detail.subject, html_body: detail.html_body, text_body: detail.text_body },
        s,
      )
    }, setPreview)
  }

  function prepareConfirmation() {
    if (invalid || !selected) return
    void action.run(
      async (s) => {
        const smtp = await api.smtp(s)
        if (!smtp.revision) {
          throw Object.assign(new Error("MAIL_SMTP_NOT_READY"), { status: 409, body: { code: "MAIL_SMTP_NOT_READY" } })
        }
        return smtp
      },
      (smtp) =>
        setConfirmation({
          ...scope,
          request_id: mailRequestId(),
          smtp_revision: smtp.revision,
          template_id: selected.id,
          template_revision: selected.revision,
          audience,
        }),
    )
  }

  return (
    <div className="space-y-4 text-sm">
      {!smtpReady && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-amber-500/[0.06] px-4 py-3 text-xs text-amber-900 dark:text-amber-200">
          <div className="flex items-center gap-2">
            <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <span>尚未配置本站发信通道（Resend / SMTP），可先编排受众与预览模板，保存配置后即可创建发送批次。</span>
          </div>
          {onOpenSMTP && (
            <Button size="sm" variant="outline" className="h-7 text-xs" onClick={onOpenSMTP}>
              <Settings2 className="size-3.5" />
              去配置发信通道
            </Button>
          )}
        </div>
      )}

      <fieldset disabled={action.busy || !!confirmation} className="space-y-4">
        <legend className="sr-only">受众与模板</legend>

        {/* 步骤 1：选择目标受众 */}
        <Card>
          <CardContent className="space-y-4 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
              <div className="flex items-center gap-2">
                <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] font-semibold text-primary-foreground">
                  1
                </span>
                <h3 className="text-sm font-semibold">选择目标受众</h3>
              </div>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 text-xs"
                disabled={!!invalid}
                onClick={() => action.run((s) => api.previewAudience({ ...scope, audience }, s), setEstimate)}
              >
                <Calculator className="size-3.5" />
                估算受众人数
              </Button>
            </div>

            {/* 4 种受众模式卡片 */}
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
              {modeOptions.map(({ key, label, desc, icon: Icon }) => {
                const active = audience.mode === key
                return (
                  <button
                    key={key}
                    type="button"
                    aria-pressed={active}
                    onClick={() => change({ mode: key })}
                    className={`flex flex-col gap-1.5 rounded-xl border p-3 text-left transition-all ${
                      active
                        ? "border-primary/60 bg-primary/[0.04] ring-1 ring-primary/20 shadow-xs"
                        : "border-border bg-card hover:border-foreground/25 hover:bg-muted/35"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <Icon className={`size-4 ${active ? "text-primary" : "text-muted-foreground"}`} />
                      {active && <Check className="size-3.5 text-primary" />}
                    </div>
                    <span className="text-xs font-semibold text-foreground">{label}</span>
                    <span className="text-[11px] leading-snug text-muted-foreground">{desc}</span>
                  </button>
                )
              })}
            </div>

            {/* 受众详细条件 */}
            {audience.mode === "selected" && (
              <div className="space-y-3 rounded-xl border bg-muted/20 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <Users className="size-4 text-muted-foreground" />
                    <span className="text-xs font-medium">{source || "已选择客户"}</span>
                    <Badge variant="secondary" className="tabular-nums">
                      {audience.user_ids?.length ?? 0} 人
                    </Badge>
                  </div>
                  <div className="flex items-center gap-2">
                    {!!audience.user_ids?.length && (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 px-2 text-xs text-muted-foreground"
                        onClick={() => change({ mode: "selected", user_ids: [] })}
                      >
                        清空已选
                      </Button>
                    )}
                    <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={() => setPicker(!picker)}>
                      {picker ? "收起客户目录" : "从客户目录勾选"}
                    </Button>
                  </div>
                </div>

                {!!audience.user_ids?.length && (
                  <div className="flex max-h-20 flex-wrap gap-1 overflow-y-auto rounded-lg border bg-background p-2 font-mono text-[11px] text-muted-foreground">
                    {audience.user_ids.map((uid) => (
                      <span key={uid} className="rounded bg-muted px-1.5 py-0.5 text-foreground">
                        #{uid}
                      </span>
                    ))}
                  </div>
                )}

                {picker && (
                  <div className="space-y-3 rounded-lg border bg-background p-3">
                    {candidates.loading && (
                      <p className="flex items-center gap-2 text-xs text-muted-foreground">
                        <Loader2 className="size-3.5 animate-spin" />
                        正在读取客户目录…
                      </p>
                    )}
                    {candidates.error && (
                      <div className="flex items-center justify-between gap-2 text-xs text-destructive">
                        <span>{candidates.error}</span>
                        <Button type="button" variant="outline" size="sm" className="h-7 text-xs" onClick={candidates.reload}>
                          重试
                        </Button>
                      </div>
                    )}
                    <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                      {candidates.data?.items?.map((c) => {
                        const checked = audience.user_ids?.includes(c.user_id) ?? false
                        return (
                          <label
                            key={c.user_id}
                            className={`flex cursor-pointer items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs transition-colors ${
                              checked ? "border-primary/50 bg-primary/5" : "border-border hover:bg-muted/40"
                            }`}
                          >
                            <input
                              type="checkbox"
                              className="accent-primary"
                              checked={checked}
                              onChange={() =>
                                change({ mode: "selected", user_ids: toggleValue(audience.user_ids ?? [], c.user_id) })
                              }
                            />
                            <span className="font-mono text-muted-foreground">#{c.user_id}</span>
                            <span className="truncate font-mono">{c.email_masked}</span>
                          </label>
                        )
                      })}
                    </div>
                    <div className="flex items-center justify-end gap-2 border-t pt-2.5 text-xs text-muted-foreground">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="h-7 px-2 text-xs"
                        disabled={candidatePage <= 1}
                        onClick={() => setCandidatePage((n) => n - 1)}
                      >
                        <ChevronLeft className="size-3.5" />
                        上一页
                      </Button>
                      <span className="tabular-nums">第 {candidatePage} 页</span>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="h-7 px-2 text-xs"
                        disabled={
                          !candidates.data ||
                          candidatePage >= 100 ||
                          !(candidates.data.has_more ?? candidates.data.items?.length >= candidates.data.page_size)
                        }
                        onClick={() => setCandidatePage((n) => n + 1)}
                      >
                        下一页
                        <ChevronRight className="size-3.5" />
                      </Button>
                    </div>
                  </div>
                )}
              </div>
            )}

            {audience.mode === "groups" && (
              <div className="space-y-2.5 rounded-xl border bg-muted/20 p-3.5">
                <p className="text-xs text-muted-foreground">勾选目标订阅分组（将匹配所选分组中当前订阅有效的客户）：</p>
                {groups.loading && (
                  <p className="flex items-center gap-2 text-xs text-muted-foreground">
                    <Loader2 className="size-3.5 animate-spin" />
                    正在读取分组…
                  </p>
                )}
                {groups.error && (
                  <Button type="button" size="sm" variant="outline" onClick={groups.reload}>
                    {groups.error} · 重试
                  </Button>
                )}
                <div className="flex flex-wrap gap-2">
                  {groups.data?.map((g) => {
                    const active = audience.group_ids?.includes(g.id) ?? false
                    return (
                      <button
                        key={g.id}
                        type="button"
                        aria-pressed={active}
                        onClick={() => change({ mode: "groups", group_ids: toggleValue(audience.group_ids ?? [], g.id) })}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                          active
                            ? "border-primary/60 bg-primary text-primary-foreground"
                            : "border-border bg-background text-foreground hover:bg-muted/60"
                        }`}
                      >
                        {active && <Check className="size-3" />}
                        {g.name}
                      </button>
                    )
                  })}
                </div>
              </div>
            )}

            {audience.mode === "segment" && (
              <div className="space-y-3 rounded-xl border bg-muted/20 p-3.5">
                <p className="text-xs text-muted-foreground">同类条件命中任一项即可；同时勾选运营标签与活跃度时须同时满足。</p>
                <div className="space-y-1.5">
                  <span className="text-[11px] font-medium text-muted-foreground">运营风险标签</span>
                  <div className="flex flex-wrap gap-1.5">
                    {(Object.keys(tags) as MailSegmentTag[]).map((t) => {
                      const active = audience.tags?.includes(t) ?? false
                      return (
                        <button
                          key={t}
                          type="button"
                          aria-pressed={active}
                          onClick={() => change({ ...audience, tags: toggleValue(audience.tags ?? [], t) })}
                          className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-xs transition-colors ${
                            active
                              ? "border-primary/60 bg-primary text-primary-foreground font-medium"
                              : "border-border bg-background text-foreground hover:bg-muted/60"
                          }`}
                        >
                          {active && <Check className="size-3" />}
                          {tags[t]}
                        </button>
                      )
                    })}
                  </div>
                </div>
                <div className="space-y-1.5">
                  <span className="text-[11px] font-medium text-muted-foreground">客户活跃度</span>
                  <div className="flex flex-wrap gap-1.5">
                    {(Object.keys(states) as MailActivityState[]).map((t) => {
                      const active = audience.activity_states?.includes(t) ?? false
                      return (
                        <button
                          key={t}
                          type="button"
                          aria-pressed={active}
                          onClick={() =>
                            change({ ...audience, activity_states: toggleValue(audience.activity_states ?? [], t) })
                          }
                          className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-xs transition-colors ${
                            active
                              ? "border-primary/60 bg-primary text-primary-foreground font-medium"
                              : "border-border bg-background text-foreground hover:bg-muted/60"
                          }`}
                        >
                          {active && <Check className="size-3" />}
                          {states[t]}
                        </button>
                      )
                    })}
                  </div>
                </div>
              </div>
            )}

            {audience.mode === "all" && (
              <div className="rounded-xl border bg-muted/20 px-3.5 py-2.5 text-xs text-muted-foreground">
                将选取本站所有角色为普通用户或成员的活跃客户，自动排除退订名单与格式无效地址。
              </div>
            )}

            {invalid && <p className="text-xs text-amber-700 dark:text-amber-300">{invalid}</p>}

            {/* 受众估算卡片 */}
            {estimate && (
              <div role="status" className="space-y-2.5 rounded-xl border border-emerald-500/30 bg-emerald-500/[0.05] p-3.5">
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  <div className="rounded-lg border bg-background px-3 py-2">
                    <p className="text-[11px] text-muted-foreground">{estimate.is_estimate ? "预计收件人" : "干跑匹配"}</p>
                    <p className="text-base font-bold tabular-nums text-emerald-700 dark:text-emerald-300">
                      {estimate.recipient_count}
                    </p>
                  </div>
                  <div className="rounded-lg border bg-background px-3 py-2">
                    <p className="text-[11px] text-muted-foreground">条件排除</p>
                    <p className="text-base font-semibold tabular-nums">{estimate.excluded_count}</p>
                  </div>
                  <div className="rounded-lg border bg-background px-3 py-2">
                    <p className="text-[11px] text-muted-foreground">邮箱去重</p>
                    <p className="text-base font-semibold tabular-nums">{estimate.duplicate_count}</p>
                  </div>
                  <div className="rounded-lg border bg-background px-3 py-2">
                    <p className="text-[11px] text-muted-foreground">退订排除</p>
                    <p className="text-base font-semibold tabular-nums">{estimate.suppressed_count}</p>
                  </div>
                </div>
                {!!estimate.samples?.length && (
                  <div className="space-y-1">
                    <p className="text-[11px] text-muted-foreground">抽样预览（{estimate.samples.length} 条）：</p>
                    <div className="flex flex-wrap gap-1.5">
                      {estimate.samples.map((x) => (
                        <Badge key={`${x.user_id}-${x.email_masked}`} variant="outline" className="bg-background font-mono text-[11px]">
                          {x.email_masked}
                        </Badge>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            )}
          </CardContent>
        </Card>

        {/* 步骤 2：选择邮件模板与发信 */}
        <Card>
          <CardContent className="space-y-4 p-4">
            <div className="flex items-center gap-2 border-b pb-3">
              <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] font-semibold text-primary-foreground">
                2
              </span>
              <h3 className="text-sm font-semibold">选择邮件模板并核对</h3>
            </div>

            <div className="flex flex-wrap items-end gap-3">
              <label className="grid min-w-60 flex-1 max-w-md gap-1.5">
                <span className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                  <FileText className="size-3.5" />
                  邮件模板
                </span>
                <select
                  className={controlSelectClass}
                  value={templateId}
                  onChange={(e) => {
                    setTemplateId(Number(e.target.value))
                    setPreview(undefined)
                    onDirty(true)
                  }}
                >
                  <option value={0}>请选择模板…</option>
                  {templates.data?.items?.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.name}
                      {t.is_built_in ? "（内置）" : ""}
                    </option>
                  ))}
                </select>
              </label>

              <div className="flex flex-wrap items-center gap-2">
                <Button type="button" size="sm" variant="outline" disabled={!selected} onClick={showPreview}>
                  <Eye className="size-3.5" />
                  安全预览
                </Button>
                <Button type="button" size="sm" disabled={!!invalid || !selected || !smtpReady} onClick={prepareConfirmation}>
                  <Send className="size-3.5" />
                  核对并群发
                </Button>
              </div>
            </div>

            {templates.error && (
              <div className="flex items-center gap-2 text-xs text-destructive">
                <span>{templates.error}</span>
                <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={templates.reload}>
                  重试读取模板
                </Button>
              </div>
            )}

            {preview && <MailPreview preview={preview} />}
          </CardContent>
        </Card>
      </fieldset>

      {action.error && !confirmation && (
        <div role="alert" className="flex items-center gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive">
          <AlertTriangle className="size-4 shrink-0" />
          <span>{action.error}</span>
        </div>
      )}

      {confirmation && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open && !action.busy) {
              action.clearError()
              setConfirmation(null)
            }
          }}
        >
          <DialogContent className="sm:max-w-md">
            <DialogHeader>
              <DialogTitle>确认创建发送批次？</DialogTitle>
              <DialogDescription>
                提交后将进入后台队列按流控速率依次投递，期间可随时取消尚未发送的邮件。
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-2 rounded-xl border bg-muted/25 p-3.5 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">使用模板</span>
                <span className="font-medium text-foreground">{selected?.name}</span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">受众范围</span>
                <Badge variant="secondary">{modeLabels[audience.mode]}</Badge>
              </div>
              <div className="border-t pt-2 text-muted-foreground">
                {estimate ? audienceEstimate(estimate) : "最终人数由服务端准备批次时精确核定。"}
              </div>
            </div>
            {action.error && (
              <p role="alert" className="text-xs text-destructive">
                {action.error}
              </p>
            )}
            <DialogFooter>
              <Button
                variant="outline"
                size="sm"
                disabled={action.busy}
                onClick={() => {
                  action.clearError()
                  setConfirmation(null)
                }}
              >
                返回编辑
              </Button>
              <Button
                size="sm"
                disabled={action.busy}
                onClick={() => action.run((s) => api.createBatch(confirmation, s), (batch) => onCreated(batch.id))}
              >
                {action.busy && <Loader2 className="size-3.5 animate-spin" />}
                {action.busy ? "正在提交…" : "确认创建批次"}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  )
}
