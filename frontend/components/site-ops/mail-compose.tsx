import { useCallback, useEffect, useMemo, useState } from "react"
import {
  AlertTriangle,
  BookmarkPlus,
  Calculator,
  Check,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Eye,
  FileText,
  Globe,
  Layers,
  Loader2,
  PenLine,
  RotateCcw,
  Search,
  Send,
  Settings2,
  ShieldCheck,
  Tags,
  UserCheck,
  UserMinus,
  Users,
  X,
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
import { Input } from "@/components/ui/input"
import { useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import {
  audienceError,
  audienceEstimate,
  buildCustomMailCardHTML,
  byteLength,
  canSubmitMailEstimate,
  defaultMailCardDraft,
  excludeAudienceUser,
  mailGroupBadgeLabel,
  mailRequestId,
  parseManualUserIds,
  positiveIds,
  restoreAudienceUser,
  toggleValue,
} from "@/lib/site-ops-mail-state"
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
import {
  MailCustomEditor,
  type CustomEditorMode,
  type CustomMailFormState,
} from "./mail-custom-editor"
import { MailPreview } from "./mail-templates"

const modeOptions: ReadonlyArray<{
  key: MailAudienceMode
  label: string
  desc: string
  icon: typeof UserCheck
}> = [
  { key: "selected", label: "指定客户", desc: "按客户 ID 精准勾选或沿用筛选结果", icon: UserCheck },
  { key: "groups", label: "按分组", desc: "订阅组匹配有效订阅；按量组匹配已授权或公开组客户", icon: Layers },
  { key: "segment", label: "标签与活跃度", desc: "按流失风险、临期与活跃态组合圈选", icon: Tags },
  { key: "all", label: "全部活跃客户", desc: "普通活跃用户全量触达，自动排除退订", icon: Globe },
]

const modeLabels: Record<MailAudienceMode, string> = {
  selected: "指定客户",
  groups: "按分组",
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

function createInitialCustomForm(): CustomMailFormState {
  const card = defaultMailCardDraft("announcement")
  return {
    name: "",
    category: "announcement",
    subject: "{{.SiteName}} 重要服务通知",
    editorMode: "visual",
    card,
    htmlBody: buildCustomMailCardHTML(card),
    textBody: "",
  }
}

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
  const [sampleQuery, setSampleQuery] = useState("")
  const [manualExcludeText, setManualExcludeText] = useState("")
  const [excludedHints, setExcludedHints] = useState<Record<number, string>>({})
  const [estimate, setEstimate] = useState<MailAudiencePreview>()
  const [estimateStale, setEstimateStale] = useState(false)

  const [contentSource, setContentSource] = useState<"template" | "custom">("template")
  const [templateId, setTemplateId] = useState(0)
  const [customForm, setCustomForm] = useState<CustomMailFormState>(createInitialCustomForm)
  const [savedNotice, setSavedNotice] = useState("")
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

  const effectiveCustomHtml = useMemo(
    () => (customForm.editorMode === "visual" ? buildCustomMailCardHTML(customForm.card) : customForm.htmlBody),
    [customForm.editorMode, customForm.card, customForm.htmlBody],
  )
  const customHtmlBytes = byteLength(effectiveCustomHtml)
  const customTextBytes = byteLength(customForm.textBody)
  const customTooLong = customHtmlBytes > 24 * 1024 || customTextBytes > 12 * 1024
  const customReady = Boolean(customForm.subject.trim() && effectiveCustomHtml.trim() && !customTooLong)
  const contentReady = contentSource === "template" ? Boolean(selected) : customReady

  const excludedIds = useMemo(() => audience.exclude_user_ids ?? [], [audience.exclude_user_ids])
  const excludedSet = useMemo(() => new Set(excludedIds), [excludedIds])
  const selectedSet = useMemo(() => new Set(audience.user_ids ?? []), [audience.user_ids])

  const visibleSamples = useMemo(() => {
    const raw = estimate?.samples ?? []
    const keyword = sampleQuery.trim().toLowerCase()
    return raw.filter((item) => {
      if (audience.mode === "selected" && !selectedSet.has(item.user_id)) return false
      if (audience.mode !== "selected" && excludedSet.has(item.user_id)) return false
      if (!keyword) return true
      const idMatch = `#${item.user_id}`.includes(keyword) || String(item.user_id).includes(keyword)
      const emailMatch = item.email_masked.toLowerCase().includes(keyword)
      const planMatch = (item.plan_name ?? "").toLowerCase().includes(keyword)
      return idMatch || emailMatch || planMatch
    })
  }, [estimate?.samples, sampleQuery, audience.mode, selectedSet, excludedSet])

  const activeSampleCount = useMemo(() => {
    const raw = estimate?.samples ?? []
    return raw.filter((item) =>
      audience.mode === "selected" ? selectedSet.has(item.user_id) : !excludedSet.has(item.user_id),
    ).length
  }, [estimate?.samples, audience.mode, selectedSet, excludedSet])

  useEffect(() => {
    if (seed) onDirty(true)
    return () => onDirty(false)
  }, [seed, onDirty])

  function change(next: MailAudienceSpec) {
    setAudience(next)
    setEstimate(undefined)
    setEstimateStale(false)
    setSampleQuery("")
    if (next.mode !== audience.mode) {
      setExcludedHints({})
      setManualExcludeText("")
    }
    setSource("")
    onDirty(true)
  }

  function handleExcludeSample(userId: number, emailMasked?: string) {
    if (emailMasked) {
      setExcludedHints((prev) => ({ ...prev, [userId]: emailMasked }))
    }
    setAudience((prev) => excludeAudienceUser(prev, userId))
    setEstimateStale(true)
    onDirty(true)
  }

  function handleRestoreExcluded(userId: number) {
    setAudience((prev) => restoreAudienceUser(prev, userId))
    setEstimateStale(true)
    onDirty(true)
  }

  function handleClearExclusions() {
    setAudience((prev) => {
      const next: MailAudienceSpec = { ...prev }
      delete next.exclude_user_ids
      return next
    })
    setExcludedHints({})
    setEstimateStale(true)
    onDirty(true)
  }

  function handleAddManualExclusions() {
    const parsed = parseManualUserIds(manualExcludeText)
    if (!parsed.length) return
    setAudience((prev) => {
      const merged = positiveIds([...(prev.exclude_user_ids ?? []), ...parsed]).slice(0, 500)
      return { ...prev, exclude_user_ids: merged.length ? merged : undefined }
    })
    setManualExcludeText("")
    setEstimateStale(true)
    onDirty(true)
  }

  function runAudiencePreview() {
    if (invalid) return
    void action.run(
      (s) => api.previewAudience({ ...scope, audience }, s),
      (result) => {
        setEstimate(result)
        setEstimateStale(false)
      },
    )
  }

  function handleSwitchCustomEditorMode(mode: CustomEditorMode) {
    if (mode === customForm.editorMode) return
    if (mode === "html") {
      setCustomForm((prev) => ({
        ...prev,
        editorMode: "html",
        htmlBody: buildCustomMailCardHTML(prev.card),
      }))
    } else {
      setCustomForm((prev) => ({ ...prev, editorMode: "visual" }))
    }
    setPreview(undefined)
    setSavedNotice("")
    onDirty(true)
  }

  function customizeFromSelectedTemplate() {
    if (!selected) return
    void action.run(
      async (s) => {
        const detail = await api.template(selected.id, s)
        const rendered = await api.previewTemplate(
          { ...scope, subject: detail.subject, html_body: detail.html_body, text_body: detail.text_body },
          s,
        )
        return { detail, rendered }
      },
      ({ detail, rendered }) => {
        setCustomForm((prev) => ({
          ...prev,
          name: `${detail.name}（本次自定义）`.slice(0, 80),
          category: detail.category,
          subject: detail.subject,
          editorMode: "html",
          htmlBody: detail.html_body,
          textBody: detail.text_body,
        }))
        setContentSource("custom")
        setPreview(rendered)
        setSavedNotice("")
        onDirty(true)
      },
    )
  }

  function showPreview() {
    if (contentSource === "template") {
      if (!selected) return
      void action.run(async (s) => {
        const detail = await api.template(selected.id, s)
        return api.previewTemplate(
          { ...scope, subject: detail.subject, html_body: detail.html_body, text_body: detail.text_body },
          s,
        )
      }, setPreview)
      return
    }
    if (!customReady) return
    void action.run(
      (s) =>
        api.previewTemplate(
          {
            ...scope,
            subject: customForm.subject.trim(),
            html_body: effectiveCustomHtml,
            text_body: customForm.textBody,
          },
          s,
        ),
      setPreview,
    )
  }

  function saveCustomAsTemplate() {
    if (!customReady) return
    const templateName = (customForm.name.trim() || customForm.subject.trim()).slice(0, 80)
    void action.run(
      (s) =>
        api.saveTemplate(
          0,
          {
            ...scope,
            expected_revision: 0,
            name: templateName,
            category: customForm.category,
            subject: customForm.subject.trim(),
            html_body: effectiveCustomHtml,
            text_body: customForm.textBody,
          },
          s,
        ),
      (created) => {
        setSavedNotice(`已另存为模板「${created.name}」，之后可在模板库中直接复用。`)
        templates.reload()
      },
    )
  }

  function prepareConfirmation() {
    if (invalid || !contentReady) return
    void action.run(
      async (s) => {
        const needRefresh = !estimate || estimateStale
        const [smtp, previewResult] = await Promise.all([
          api.smtp(s),
          needRefresh ? api.previewAudience({ ...scope, audience }, s) : Promise.resolve(estimate),
        ])
        if (!smtp.revision) {
          throw Object.assign(new Error("MAIL_SMTP_NOT_READY"), { status: 409, body: { code: "MAIL_SMTP_NOT_READY" } })
        }
        return { smtp, previewResult }
      },
      ({ smtp, previewResult }) => {
        setEstimate(previewResult)
        setEstimateStale(false)
        if (contentSource === "template" && selected) {
          setConfirmation({
            ...scope,
            request_id: mailRequestId(),
            smtp_revision: smtp.revision,
            template_id: selected.id,
            template_revision: selected.revision,
            audience,
          })
        } else {
          setConfirmation({
            ...scope,
            request_id: mailRequestId(),
            smtp_revision: smtp.revision,
            custom_content: {
              name: customForm.name.trim() || undefined,
              category: customForm.category,
              subject: customForm.subject.trim(),
              html_body: effectiveCustomHtml,
              text_body: customForm.textBody || undefined,
            },
            audience,
          })
        }
      },
    )
  }

  return (
    <div className="space-y-4 text-sm">
      {!smtpReady && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-amber-500/[0.06] px-4 py-3 text-xs text-amber-900 dark:text-amber-200">
          <div className="flex items-center gap-2">
            <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <span>尚未配置本站发信通道（Resend / SMTP），可先编排受众与预览通知，保存配置后即可创建发送批次。</span>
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
        <legend className="sr-only">受众与通知内容</legend>

        {/* 步骤 1：选择目标受众与二次剔除 */}
        <Card>
          <CardContent className="space-y-4 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
              <div className="flex items-center gap-2">
                <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] font-semibold text-primary-foreground">
                  1
                </span>
                <h3 className="text-sm font-semibold">筛选目标受众（支持在名单中二次剔除）</h3>
              </div>
              <Button
                type="button"
                size="sm"
                variant={estimateStale ? "default" : "outline"}
                className="h-8 text-xs"
                disabled={!!invalid}
                onClick={runAudiencePreview}
              >
                <Calculator className="size-3.5" />
                {estimateStale ? "重新核算人数" : estimate ? "刷新筛选名单" : "筛选并查看名单"}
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
                  <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto rounded-lg border bg-background p-2 font-mono text-[11px] text-muted-foreground">
                    {audience.user_ids.map((uid) => (
                      <span key={uid} className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-foreground">
                        #{uid}
                        <button
                          type="button"
                          aria-label={`移除客户 #${uid}`}
                          className="text-muted-foreground hover:text-destructive"
                          onClick={() => handleExcludeSample(uid)}
                        >
                          <X className="size-3" />
                        </button>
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
                <p className="text-xs text-muted-foreground">
                  勾选目标分组（订阅组匹配当前有效订阅客户；专属按量组匹配已授权客户；公开按量组匹配未受限活跃客户）：
                </p>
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
                    const kindLabel = mailGroupBadgeLabel(g)
                    return (
                      <button
                        key={g.id}
                        type="button"
                        aria-pressed={active}
                        onClick={() =>
                          change({
                            ...audience,
                            mode: "groups",
                            group_ids: toggleValue(audience.group_ids ?? [], g.id),
                          })
                        }
                        className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                          active
                            ? "border-primary/60 bg-primary text-primary-foreground"
                            : "border-border bg-background text-foreground hover:bg-muted/60"
                        }`}
                      >
                        {active && <Check className="size-3" />}
                        <span>{g.name}</span>
                        {kindLabel && (
                          <span
                            className={`rounded-full px-1.5 py-0.5 text-[10px] font-normal ${
                              active ? "bg-primary-foreground/20 text-primary-foreground" : "bg-muted text-muted-foreground"
                            }`}
                          >
                            {kindLabel}
                          </span>
                        )}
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
                将选取本站所有角色为普通用户或成员的活跃客户，自动排除退订名单与格式无效地址；可点击右上角「筛选并查看名单」进一步剔除个别对象。
              </div>
            )}

            {invalid && <p className="text-xs text-amber-700 dark:text-amber-300">{invalid}</p>}

            {/* 受众估算与候选名单二次剔除 */}
            {estimate && (
              <div
                role="status"
                className={`space-y-3 rounded-xl border p-3.5 ${
                  canSubmitMailEstimate(estimate)
                    ? "border-emerald-500/30 bg-emerald-500/[0.04]"
                    : "border-amber-500/40 bg-amber-500/[0.06]"
                }`}
              >
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  <div className="rounded-lg border bg-background px-3 py-2">
                    <p className="text-[11px] text-muted-foreground">{estimate.is_estimate ? "预计收件人" : "干跑匹配"}</p>
                    <p
                      className={`text-base font-bold tabular-nums ${
                        canSubmitMailEstimate(estimate)
                          ? "text-emerald-700 dark:text-emerald-300"
                          : "text-amber-700 dark:text-amber-300"
                      }`}
                    >
                      {estimate.recipient_count}
                    </p>
                  </div>
                  <div className="rounded-lg border bg-background px-3 py-2">
                    <p className="text-[11px] text-muted-foreground">条件/手动排除</p>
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

                {estimateStale && (
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-1.5 text-xs text-amber-800 dark:text-amber-200">
                    <span>你已调整排除名单，上方汇总人数待重新核算（点击「重新核算人数」或「核对并群发」时自动刷新）。</span>
                    <Button type="button" size="sm" variant="outline" className="h-6 px-2 text-[11px]" onClick={runAudiencePreview}>
                      立即核算
                    </Button>
                  </div>
                )}

                {!!estimate.samples?.length && (
                  <div className="space-y-2 rounded-lg border bg-background p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <p className="text-xs font-medium text-foreground">
                        命中候选名单（展示 {visibleSamples.length} / {activeSampleCount} 位
                        {estimate.recipient_count > estimate.samples.length ? `，总命中约 ${estimate.recipient_count} 位` : ""}）
                      </p>
                      <div className="relative w-full sm:w-56">
                        <Search className="pointer-events-none absolute left-2.5 top-2 size-3.5 text-muted-foreground" />
                        <Input
                          className="h-7 pl-8 text-xs"
                          placeholder="按 ID / 邮箱 / 套餐搜索…"
                          value={sampleQuery}
                          onChange={(e) => setSampleQuery(e.target.value)}
                        />
                      </div>
                    </div>

                    {visibleSamples.length === 0 ? (
                      <p className="py-3 text-center text-xs text-muted-foreground">当前搜索或剔除后无匹配候选人。</p>
                    ) : (
                      <div className="grid max-h-56 grid-cols-1 gap-1.5 overflow-y-auto pr-0.5 sm:grid-cols-2">
                        {visibleSamples.map((item) => (
                          <div
                            key={`${item.user_id}-${item.email_masked}`}
                            className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-2.5 py-1.5 text-xs"
                          >
                            <div className="flex min-w-0 items-center gap-1.5">
                              <span className="shrink-0 font-mono text-[11px] text-muted-foreground">#{item.user_id}</span>
                              <span className="truncate font-mono text-foreground">{item.email_masked}</span>
                              {item.plan_name && (
                                <Badge variant="secondary" className="hidden h-4.5 shrink-0 px-1.5 text-[10px] sm:inline-flex">
                                  {item.plan_name}
                                </Badge>
                              )}
                            </div>
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              className="h-6 shrink-0 px-1.5 text-[11px] text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                              onClick={() => handleExcludeSample(item.user_id, item.email_masked)}
                            >
                              <UserMinus className="size-3" />
                              剔除
                            </Button>
                          </div>
                        ))}
                      </div>
                    )}
                    {estimate.recipient_count > estimate.samples.length && (
                      <p className="text-[11px] text-muted-foreground">
                        当前预览最多展示前 {estimate.samples.length} 位候选；如需排除列表外的特定客户，可在下方输入客户 ID 追加剔除。
                      </p>
                    )}
                  </div>
                )}
              </div>
            )}

            {/* 二次剔除管理区（非指定客户模式） */}
            {audience.mode !== "selected" && (
              <div className="space-y-2.5 rounded-xl border border-dashed bg-muted/15 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-xs">
                    <UserMinus className="size-3.5 text-muted-foreground" />
                    <span className="font-medium text-foreground">从筛选结果中二次剔除</span>
                    <Badge variant={excludedIds.length ? "secondary" : "outline"} className="tabular-nums text-[10px]">
                      已排除 {excludedIds.length} 人
                    </Badge>
                  </div>
                  {excludedIds.length > 0 && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-6 px-2 text-[11px] text-muted-foreground"
                      onClick={handleClearExclusions}
                    >
                      <RotateCcw className="size-3" />
                      清空排除
                    </Button>
                  )}
                </div>

                {excludedIds.length > 0 && (
                  <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto">
                    {excludedIds.map((uid) => (
                      <span
                        key={uid}
                        className="inline-flex items-center gap-1 rounded-full border border-amber-500/35 bg-amber-500/10 px-2.5 py-0.5 text-[11px] text-amber-900 dark:text-amber-200"
                      >
                        <span className="font-mono">#{uid}</span>
                        {excludedHints[uid] && <span className="font-mono opacity-80">{excludedHints[uid]}</span>}
                        <button
                          type="button"
                          aria-label={`恢复客户 #${uid}`}
                          className="ml-0.5 rounded-full p-0.5 hover:bg-amber-500/20"
                          onClick={() => handleRestoreExcluded(uid)}
                        >
                          <X className="size-3" />
                        </button>
                      </span>
                    ))}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    className="h-8 min-w-52 flex-1 text-xs"
                    placeholder="也可直接输入不发送的客户 ID（逗号或空格分隔，如 #12, 35）"
                    value={manualExcludeText}
                    onChange={(e) => setManualExcludeText(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault()
                        handleAddManualExclusions()
                      }
                    }}
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-8 text-xs"
                    disabled={!parseManualUserIds(manualExcludeText).length}
                    onClick={handleAddManualExclusions}
                  >
                    添加排除
                  </Button>
                </div>
              </div>
            )}
          </CardContent>
        </Card>

        {/* 步骤 2：编辑通知内容与预览 */}
        <Card>
          <CardContent className="space-y-4 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
              <div className="flex items-center gap-2">
                <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] font-semibold text-primary-foreground">
                  2
                </span>
                <h3 className="text-sm font-semibold">编排通知内容与格式预览</h3>
              </div>

              <div className="inline-flex rounded-lg border bg-muted/35 p-0.5">
                <button
                  type="button"
                  aria-pressed={contentSource === "template"}
                  onClick={() => {
                    setContentSource("template")
                    setPreview(undefined)
                    setSavedNotice("")
                  }}
                  className={`inline-flex h-7 items-center gap-1.5 rounded-md px-3 text-xs font-medium transition-colors ${
                    contentSource === "template"
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  <FileText className="size-3.5" />
                  使用已存模板
                </button>
                <button
                  type="button"
                  aria-pressed={contentSource === "custom"}
                  onClick={() => {
                    setContentSource("custom")
                    setPreview(undefined)
                    setSavedNotice("")
                    onDirty(true)
                  }}
                  className={`inline-flex h-7 items-center gap-1.5 rounded-md px-3 text-xs font-medium transition-colors ${
                    contentSource === "custom"
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  <PenLine className="size-3.5" />
                  自定义本次通知
                </button>
              </div>
            </div>

            {contentSource === "template" ? (
              <div className="space-y-3">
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
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={!selected}
                      onClick={customizeFromSelectedTemplate}
                    >
                      <PenLine className="size-3.5" />
                      基于此模板微调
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
              </div>
            ) : (
              <div className="space-y-4">
                <MailCustomEditor
                  value={customForm}
                  effectiveHtml={effectiveCustomHtml}
                  onChange={(next) => {
                    setCustomForm(next)
                    setSavedNotice("")
                    onDirty(true)
                  }}
                  onSwitchMode={handleSwitchCustomEditorMode}
                />

                {savedNotice && (
                  <div
                    role="status"
                    className="flex items-center gap-2 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-800 dark:text-emerald-200"
                  >
                    <CheckCircle2 className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
                    <span>{savedNotice}</span>
                  </div>
                )}

                <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Button type="button" size="sm" variant="outline" disabled={!customReady} onClick={showPreview}>
                      <Eye className="size-3.5" />
                      {preview ? "刷新安全预览" : "生成安全预览"}
                    </Button>
                    <Button type="button" size="sm" variant="ghost" disabled={!customReady} onClick={saveCustomAsTemplate}>
                      <BookmarkPlus className="size-3.5" />
                      另存为模板
                    </Button>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    disabled={!!invalid || !customReady || !smtpReady}
                    onClick={prepareConfirmation}
                  >
                    <Send className="size-3.5" />
                    核对并群发
                  </Button>
                </div>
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
                提交后将进入后台队列按流控速率逐人独立投递，期间可随时取消尚未发送的邮件。
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-2 rounded-xl border bg-muted/25 p-3.5 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">通知内容</span>
                <span className="truncate font-medium text-foreground">
                  {confirmation.custom_content
                    ? `自定义通知 · ${confirmation.custom_content.name || confirmation.custom_content.subject}`
                    : selected?.name}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">受众范围</span>
                <div className="flex items-center gap-1.5">
                  <Badge variant="secondary">{modeLabels[audience.mode]}</Badge>
                  {excludedIds.length > 0 && (
                    <Badge variant="outline" className="text-[10px]">
                      已剔除 {excludedIds.length} 人
                    </Badge>
                  )}
                </div>
              </div>
              <div className="border-t pt-2 text-muted-foreground">
                {estimate ? audienceEstimate(estimate) : "最终人数由服务端准备批次时精确核定。"}
              </div>
              <div className="flex items-center gap-1.5 border-t pt-2 text-[11px] text-emerald-700 dark:text-emerald-300">
                <ShieldCheck className="size-3.5 shrink-0" />
                <span>每位客户单独成信投递（独立 To），收件人不会看到其他群发对象。</span>
              </div>
            </div>
            {!canSubmitMailEstimate(estimate) && (
              <div role="alert" className="flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">
                <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-400" />
                <span>当前筛选与排除条件未命中任何可发送客户（仅向活跃普通客户发信），请返回调整后再创建批次。</span>
              </div>
            )}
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
                disabled={action.busy || !canSubmitMailEstimate(estimate)}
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
