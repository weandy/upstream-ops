import { useCallback, useEffect, useMemo, useState } from "react"
import {
  AlertTriangle,
  BookmarkPlus,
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
  RefreshCw,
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
import { mailErrorMessage, useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import {
  audienceAutoPreviewKey,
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
  renderMailLivePreview,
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
  MailTemplateCategory,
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
  hint: string
  icon: typeof UserCheck
}> = [
  {
    key: "selected",
    label: "指定客户",
    hint: "按客户 ID 精准勾选或沿用当前筛选结果，勾选后自动匹配名单。",
    icon: UserCheck,
  },
  {
    key: "groups",
    label: "按分组",
    hint: "勾选分组后自动筛选名单：订阅组匹配有效订阅；专属按量组匹配已授权客户；公开按量组匹配未受限活跃客户。",
    icon: Layers,
  },
  {
    key: "segment",
    label: "标签与活跃度",
    hint: "同类条件命中任一项即可；同时勾选风险标签与活跃度时须同时满足，点选后自动出名单。",
    icon: Tags,
  },
  {
    key: "all",
    label: "全部活跃客户",
    hint: "选取本站所有普通活跃客户并自动排除退订与无效地址，可在下方名单中继续二次剔除。",
    icon: Globe,
  },
]

const modeLabels: Record<MailAudienceMode, string> = {
  selected: "指定客户",
  groups: "按分组",
  segment: "标签与活跃度",
  all: "全部活跃客户",
}

const templateCategoryLabels: Record<MailTemplateCategory, string> = {
  marketing: "营销活动",
  renewal: "续费提醒",
  reactivation: "余额/召回",
  announcement: "站内公告",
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

function parseAudiencePreviewKey(key: string): MailAudienceSpec | null {
  if (!key) return null
  const raw = JSON.parse(key) as MailAudienceSpec
  const out: MailAudienceSpec = { mode: raw.mode }
  if (raw.user_ids?.length) out.user_ids = raw.user_ids
  if (raw.group_ids?.length) out.group_ids = raw.group_ids
  if (raw.tags?.length) out.tags = raw.tags
  if (raw.activity_states?.length) out.activity_states = raw.activity_states
  if (raw.exclude_user_ids?.length) out.exclude_user_ids = raw.exclude_user_ids
  return out
}

export function MailCompose({
  api,
  scope,
  seed,
  smtpReady,
  siteName,
  siteUrl,
  onDirty,
  onCreated,
  onOpenSMTP,
}: MailContext & {
  seed: SiteOpsMailDraft | null
  smtpReady: boolean
  siteName?: string
  siteUrl?: string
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

  const [estimateTick, setEstimateTick] = useState(0)
  const [audienceResult, setAudienceResult] = useState<{
    key: string
    mode: MailAudienceMode
    tick: number
    data?: MailAudiencePreview
    error?: string
  }>()

  const [contentSource, setContentSource] = useState<"template" | "custom">("template")
  const [templateId, setTemplateId] = useState(0)
  const [customForm, setCustomForm] = useState<CustomMailFormState>(createInitialCustomForm)
  const [savedNotice, setSavedNotice] = useState("")
  const [confirmation, setConfirmation] = useState<CreateMailBatchInput | null>(null)

  const [templatePreviewTick, setTemplatePreviewTick] = useState(0)
  const [templatePreviewState, setTemplatePreviewState] = useState<{
    tid: number
    tick: number
    data?: MailTemplatePreview
    error?: string
  }>()

  const [htmlPreviewTick, setHtmlPreviewTick] = useState(0)
  const [serverHtmlPreviewState, setServerHtmlPreviewState] = useState<{
    key: string
    tick: number
    data?: MailTemplatePreview
    error?: string
  }>()

  const templates = useMailRead(api.templates)
  const groups = useMailRead(api.groups, audience.mode === "groups")
  const candidates = useMailRead(
    useCallback((s: AbortSignal) => api.candidates(candidatePage, s), [api, candidatePage]),
    picker && audience.mode === "selected",
  )
  const action = useMailAction()
  const selected = templates.data?.items?.find((t) => t.id === templateId)
  const invalid = audienceError(audience)
  const audienceKey = useMemo(() => audienceAutoPreviewKey(audience), [audience])
  const activeModeMeta = modeOptions.find((m) => m.key === audience.mode) ?? modeOptions[0]

  // 选好受众条件或调整排除名单后自动防抖拉取筛选名单，不锁死表单操作。
  useEffect(() => {
    const payload = parseAudiencePreviewKey(audienceKey)
    if (!payload) return
    const controller = new AbortController()
    const delayMs = estimateTick > 0 ? 0 : 260
    const timer = window.setTimeout(() => {
      api
        .previewAudience({ ...scope, audience: payload }, controller.signal)
        .then((data) => {
          if (!controller.signal.aborted) {
            setAudienceResult({ key: audienceKey, mode: payload.mode, tick: estimateTick, data })
          }
        })
        .catch((err) => {
          if (!controller.signal.aborted) {
            setAudienceResult((prev) => ({
              key: audienceKey,
              mode: payload.mode,
              tick: estimateTick,
              error: mailErrorMessage(err),
              data: prev?.mode === payload.mode ? prev.data : undefined,
            }))
          }
        })
    }, delayMs)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [audienceKey, estimateTick, api, scope])

  const estimateExact =
    Boolean(audienceKey) && audienceResult?.key === audienceKey && audienceResult.tick === estimateTick
  const estimating = Boolean(audienceKey) && !estimateExact
  const estimate = audienceKey && audienceResult?.mode === audience.mode ? audienceResult.data : undefined
  const estimateError = estimateExact ? audienceResult?.error : undefined
  const estimateFresh = estimateExact && Boolean(audienceResult?.data)

  const effectiveCustomHtml = useMemo(
    () => (customForm.editorMode === "visual" ? buildCustomMailCardHTML(customForm.card) : customForm.htmlBody),
    [customForm.editorMode, customForm.card, customForm.htmlBody],
  )
  const customHtmlBytes = byteLength(effectiveCustomHtml)
  const customTextBytes = byteLength(customForm.textBody)
  const customTooLong = customHtmlBytes > 24 * 1024 || customTextBytes > 12 * 1024
  const customReady = Boolean(customForm.subject.trim() && effectiveCustomHtml.trim() && !customTooLong)
  const contentReady = contentSource === "template" ? Boolean(selected) : customReady

  // 前端 0 延迟实时预览（可视化排版实时同步 + HTML 源码即时反馈）。
  const liveCustomPreview = useMemo(
    () =>
      renderMailLivePreview({
        subject: customForm.subject,
        htmlBody: effectiveCustomHtml,
        textBody: customForm.textBody,
        siteName,
        siteUrl,
      }),
    [customForm.subject, effectiveCustomHtml, customForm.textBody, siteName, siteUrl],
  )

  // 已存模板模式：选中模板后自动在右侧加载安全预览。
  useEffect(() => {
    if (contentSource !== "template" || templateId <= 0) return
    const controller = new AbortController()
    api
      .template(templateId, controller.signal)
      .then((detail) =>
        api.previewTemplate(
          { ...scope, subject: detail.subject, html_body: detail.html_body, text_body: detail.text_body },
          controller.signal,
        ),
      )
      .then((data) => {
        if (!controller.signal.aborted) {
          setTemplatePreviewState({ tid: templateId, tick: templatePreviewTick, data })
        }
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setTemplatePreviewState({ tid: templateId, tick: templatePreviewTick, error: mailErrorMessage(err) })
        }
      })
    return () => controller.abort()
  }, [contentSource, templateId, templatePreviewTick, api, scope])

  const templatePreviewExact =
    contentSource === "template" &&
    templateId > 0 &&
    templatePreviewState?.tid === templateId &&
    templatePreviewState.tick === templatePreviewTick
  const templatePreviewLoading = contentSource === "template" && templateId > 0 && !templatePreviewExact
  const templatePreview = templatePreviewExact ? templatePreviewState?.data : undefined
  const templatePreviewError = templatePreviewExact ? templatePreviewState?.error : undefined

  // HTML 源码模式：在本地即时渲染之外，静默防抖调用服务端白名单清洗与语法校验。
  const htmlValidationKey = useMemo(() => {
    if (contentSource !== "custom" || customForm.editorMode !== "html" || !customReady) return ""
    return JSON.stringify({
      subject: customForm.subject.trim(),
      html_body: customForm.htmlBody,
      text_body: customForm.textBody,
    })
  }, [contentSource, customForm.editorMode, customForm.subject, customForm.htmlBody, customForm.textBody, customReady])

  useEffect(() => {
    if (!htmlValidationKey) return
    const parsed = JSON.parse(htmlValidationKey) as { subject: string; html_body: string; text_body: string }
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      api
        .previewTemplate({ ...scope, ...parsed }, controller.signal)
        .then((data) => {
          if (!controller.signal.aborted) {
            setServerHtmlPreviewState({ key: htmlValidationKey, tick: htmlPreviewTick, data })
          }
        })
        .catch((err) => {
          if (!controller.signal.aborted) {
            setServerHtmlPreviewState({
              key: htmlValidationKey,
              tick: htmlPreviewTick,
              error: mailErrorMessage(err),
            })
          }
        })
    }, 450)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [htmlValidationKey, htmlPreviewTick, api, scope])

  const htmlValidationExact =
    Boolean(htmlValidationKey) &&
    serverHtmlPreviewState?.key === htmlValidationKey &&
    serverHtmlPreviewState.tick === htmlPreviewTick
  const htmlValidating = Boolean(htmlValidationKey) && !htmlValidationExact
  const serverHtmlPreview = htmlValidationExact ? serverHtmlPreviewState?.data : undefined
  const serverHtmlError = htmlValidationExact ? serverHtmlPreviewState?.error : undefined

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
    setEstimateTick(0)
    if (next.mode !== audience.mode) {
      setSampleQuery("")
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
    setEstimateTick(0)
    onDirty(true)
  }

  function handleRestoreExcluded(userId: number) {
    setAudience((prev) => restoreAudienceUser(prev, userId))
    setEstimateTick(0)
    onDirty(true)
  }

  function handleClearExclusions() {
    setAudience((prev) => {
      const next: MailAudienceSpec = { ...prev }
      delete next.exclude_user_ids
      return next
    })
    setExcludedHints({})
    setEstimateTick(0)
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
    setEstimateTick(0)
    onDirty(true)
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
    setSavedNotice("")
    onDirty(true)
  }

  function customizeFromSelectedTemplate() {
    if (!selected) return
    void action.run(
      async (s) => {
        const detail = await api.template(selected.id, s)
        return detail
      },
      (detail) => {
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
        setSavedNotice("")
        onDirty(true)
      },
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
    const currentKey = audienceKey
    const currentTick = estimateTick
    const payload = parseAudiencePreviewKey(currentKey) ?? audience
    void action.run(
      async (s) => {
        const [smtp, previewResult] = await Promise.all([
          api.smtp(s),
          estimateFresh && estimate ? Promise.resolve(estimate) : api.previewAudience({ ...scope, audience: payload }, s),
        ])
        if (!smtp.revision) {
          throw Object.assign(new Error("MAIL_SMTP_NOT_READY"), { status: 409, body: { code: "MAIL_SMTP_NOT_READY" } })
        }
        return { smtp, previewResult }
      },
      ({ smtp, previewResult }) => {
        if (currentKey) {
          setAudienceResult({ key: currentKey, mode: payload.mode, tick: currentTick, data: previewResult })
        }
        if (contentSource === "template" && selected) {
          setConfirmation({
            ...scope,
            request_id: mailRequestId(),
            smtp_revision: smtp.revision,
            template_id: selected.id,
            template_revision: selected.revision,
            audience: payload,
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
            audience: payload,
          })
        }
      },
    )
  }

  const submitDisabled =
    action.busy ||
    !!confirmation ||
    !!invalid ||
    !contentReady ||
    !smtpReady ||
    (estimateFresh && estimate !== undefined && !canSubmitMailEstimate(estimate))

  const submitCountLabel =
    estimateFresh && estimate !== undefined ? `（${estimate.recipient_count} 人）` : ""

  return (
    <div className="space-y-4 text-sm">
      {!smtpReady && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-amber-500/[0.06] px-4 py-2.5 text-xs text-amber-900 dark:text-amber-200">
          <div className="flex items-center gap-2">
            <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <span>尚未配置本站发信通道（Resend / SMTP），可先编排受众与实时预览通知，保存配置后即可创建发送批次。</span>
          </div>
          {onOpenSMTP && (
            <Button size="sm" variant="outline" className="h-7 text-xs" onClick={onOpenSMTP}>
              <Settings2 className="size-3.5" />
              去配置发信通道
            </Button>
          )}
        </div>
      )}

      {/* 步骤 1：筛选发送对象（单向自上而下，条件选完自动出名单） */}
      <Card>
        <CardContent className="space-y-3.5 p-4">
          <div className="flex flex-wrap items-center justify-between gap-2.5 border-b pb-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <div className="flex items-center gap-2">
                <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] font-semibold text-primary-foreground">
                  1
                </span>
                <h3 className="text-sm font-semibold">筛选发送对象</h3>
              </div>

              {/* 紧凑分段模式切换：目光不用在 4 张大卡片之间左右折返 */}
              <div className="inline-flex flex-wrap rounded-lg border bg-muted/35 p-0.5" role="group" aria-label="受众筛选方式">
                {modeOptions.map(({ key, label, icon: Icon }) => {
                  const active = audience.mode === key
                  return (
                    <button
                      key={key}
                      type="button"
                      aria-pressed={active}
                      onClick={() => change({ mode: key })}
                      className={`inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium transition-colors ${
                        active
                          ? "bg-background text-foreground shadow-xs"
                          : "text-muted-foreground hover:text-foreground"
                      }`}
                    >
                      <Icon className={`size-3.5 ${active ? "text-primary" : ""}`} />
                      {label}
                    </button>
                  )
                })}
              </div>
            </div>

            {estimating && (
              <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                <Loader2 className="size-3.5 animate-spin" />
                正在自动筛选名单…
              </span>
            )}
          </div>

          <p className="text-xs text-muted-foreground">{activeModeMeta.hint}</p>

          {/* 按当前模式展示对应条件区 */}
          {audience.mode === "selected" && (
            <div className="space-y-3 rounded-lg border bg-muted/15 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Users className="size-4 text-muted-foreground" />
                  <span className="text-xs font-medium">{source || "已选客户"}</span>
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
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 text-xs"
                    onClick={() => setPicker(!picker)}
                  >
                    {picker ? "收起客户目录" : "从客户目录勾选"}
                  </Button>
                </div>
              </div>

              {!!audience.user_ids?.length && (
                <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto rounded-md border bg-background p-2 font-mono text-[11px] text-muted-foreground">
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
                <div className="space-y-2.5 rounded-md border bg-background p-3">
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
                  <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
                    {candidates.data?.items?.map((c) => {
                      const checked = audience.user_ids?.includes(c.user_id) ?? false
                      return (
                        <label
                          key={c.user_id}
                          className={`flex cursor-pointer items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors ${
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
                  <div className="flex items-center justify-end gap-2 border-t pt-2 text-xs text-muted-foreground">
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
            <div className="space-y-2 rounded-lg border bg-muted/15 p-3">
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
            <div className="grid gap-3 rounded-lg border bg-muted/15 p-3 md:grid-cols-2">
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
                            ? "border-primary/60 bg-primary font-medium text-primary-foreground"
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
                            ? "border-primary/60 bg-primary font-medium text-primary-foreground"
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

          {/* 条件提示 / 自动筛选结果区 */}
          {invalid ? (
            <div className="rounded-lg border border-dashed bg-muted/15 px-3 py-2 text-xs text-muted-foreground">
              {invalid} 选择完成后下方将自动显示匹配名单。
            </div>
          ) : (
            <div className="space-y-2.5">
              {estimateError && (
                <div
                  role="alert"
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive"
                >
                  <span>筛选名单加载失败：{estimateError}</span>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 text-xs"
                    onClick={() => setEstimateTick((n) => n + 1)}
                  >
                    <RefreshCw className="size-3" />
                    重试
                  </Button>
                </div>
              )}

              {estimating && !estimate && !estimateError && (
                <div className="flex items-center gap-2 rounded-lg border bg-muted/20 px-3.5 py-3 text-xs text-muted-foreground">
                  <Loader2 className="size-3.5 animate-spin text-primary" />
                  <span>正在根据所选条件自动匹配收件人名单…</span>
                </div>
              )}

              {estimate && (
                <div
                  role="status"
                  className={`space-y-2.5 rounded-lg border p-3 ${
                    canSubmitMailEstimate(estimate)
                      ? "border-emerald-500/30 bg-emerald-500/[0.03]"
                      : "border-amber-500/40 bg-amber-500/[0.05]"
                  }`}
                >
                  {/* 紧凑单行汇总条 */}
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs">
                      <span className="inline-flex items-baseline gap-1.5">
                        <span className="text-muted-foreground">
                          {estimate.is_estimate ? "预计发送" : "匹配收件人"}
                        </span>
                        <span
                          className={`text-base font-bold tabular-nums ${
                            canSubmitMailEstimate(estimate)
                              ? "text-emerald-700 dark:text-emerald-300"
                              : "text-amber-700 dark:text-amber-300"
                          }`}
                        >
                          {estimate.recipient_count}
                        </span>
                        <span className="text-muted-foreground">人</span>
                      </span>
                      <span className="text-muted-foreground tabular-nums">
                        排除 {estimate.excluded_count} · 去重 {estimate.duplicate_count} · 退订 {estimate.suppressed_count}
                      </span>
                    </div>

                    <div className="flex items-center gap-2">
                      {estimating && (
                        <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                          <Loader2 className="size-3 animate-spin" />
                          更新中…
                        </span>
                      )}
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
                        disabled={estimating}
                        onClick={() => setEstimateTick((n) => n + 1)}
                      >
                        <RefreshCw className="size-3" />
                        刷新
                      </Button>
                    </div>
                  </div>

                  {/* 命中候选名单 */}
                  {!!estimate.samples?.length && (
                    <div className="space-y-2 rounded-md border bg-background p-2.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <p className="text-xs font-medium text-foreground">
                          命中名单（展示 {visibleSamples.length} / {activeSampleCount} 位
                          {estimate.recipient_count > estimate.samples.length
                            ? `，总命中约 ${estimate.recipient_count} 位`
                            : ""}
                          ）
                        </p>
                        <div className="relative w-full sm:w-56">
                          <Search className="pointer-events-none absolute left-2.5 top-2 size-3.5 text-muted-foreground" />
                          <Input
                            className="h-7 pl-8 text-xs"
                            placeholder="搜索 ID / 邮箱 / 套餐…"
                            value={sampleQuery}
                            onChange={(e) => setSampleQuery(e.target.value)}
                          />
                        </div>
                      </div>

                      {visibleSamples.length === 0 ? (
                        <p className="py-2.5 text-center text-xs text-muted-foreground">当前搜索或剔除后无匹配候选人。</p>
                      ) : (
                        <div className="grid max-h-48 grid-cols-1 gap-1.5 overflow-y-auto pr-0.5 sm:grid-cols-2 lg:grid-cols-3">
                          {visibleSamples.map((item) => (
                            <div
                              key={`${item.user_id}-${item.email_masked}`}
                              className="flex items-center justify-between gap-1.5 rounded-md border bg-muted/20 px-2.5 py-1.5 text-xs"
                            >
                              <div className="flex min-w-0 items-center gap-1.5">
                                <span className="shrink-0 font-mono text-[11px] text-muted-foreground">#{item.user_id}</span>
                                <span className="truncate font-mono text-foreground">{item.email_masked}</span>
                                {item.plan_name && (
                                  <Badge variant="secondary" className="hidden h-4 shrink-0 px-1.5 text-[10px] md:inline-flex">
                                    {item.plan_name}
                                  </Badge>
                                )}
                              </div>
                              <button
                                type="button"
                                title="从本次发送中剔除"
                                className="inline-flex shrink-0 items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive"
                                onClick={() => handleExcludeSample(item.user_id, item.email_masked)}
                              >
                                <UserMinus className="size-3" />
                                剔除
                              </button>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  )}

                  {/* 整合在结果区底部的紧凑二次排除条（非指定客户模式） */}
                  {audience.mode !== "selected" && (
                    <div className="space-y-2 border-t pt-2.5">
                      {excludedIds.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-[11px] font-medium text-muted-foreground">
                            已二次剔除（{excludedIds.length}）：
                          </span>
                          {excludedIds.map((uid) => (
                            <span
                              key={uid}
                              className="inline-flex items-center gap-1 rounded-full border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[11px] text-amber-900 dark:text-amber-200"
                            >
                              <span className="font-mono">#{uid}</span>
                              {excludedHints[uid] && <span className="font-mono opacity-80">{excludedHints[uid]}</span>}
                              <button
                                type="button"
                                aria-label={`恢复客户 #${uid}`}
                                className="rounded-full p-0.5 hover:bg-amber-500/20"
                                onClick={() => handleRestoreExcluded(uid)}
                              >
                                <X className="size-3" />
                              </button>
                            </span>
                          ))}
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            className="h-6 px-1.5 text-[11px] text-muted-foreground"
                            onClick={handleClearExclusions}
                          >
                            <RotateCcw className="size-3" />
                            清空
                          </Button>
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-2">
                        <Input
                          className="h-7 min-w-52 flex-1 bg-background text-xs"
                          placeholder="手填不发送的客户 ID 并自动重算（如 #12, 35）"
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
                          className="h-7 text-xs"
                          disabled={!parseManualUserIds(manualExcludeText).length}
                          onClick={handleAddManualExclusions}
                        >
                          <UserMinus className="size-3" />
                          追加剔除
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* 步骤 2：编辑邮件内容（左编辑 + 右悬浮实时预览工作台） */}
      <Card>
        <CardContent className="space-y-4 p-4">
          <div className="flex flex-wrap items-center gap-3 border-b pb-3">
            <div className="flex items-center gap-2">
              <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] font-semibold text-primary-foreground">
                2
              </span>
              <h3 className="text-sm font-semibold">编辑邮件内容</h3>
            </div>

            {/* 来源切换紧跟标题，无需跑到最右侧寻找 */}
            <div className="inline-flex rounded-lg border bg-muted/35 p-0.5" role="group" aria-label="邮件内容来源">
              <button
                type="button"
                aria-pressed={contentSource === "template"}
                onClick={() => {
                  setContentSource("template")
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

          {/* 左右双栏：左编辑表单，右悬浮实时渲染预览 */}
          <div className="grid grid-cols-1 items-start gap-5 lg:grid-cols-[minmax(0,1.05fr)_minmax(0,0.95fr)]">
            {/* 左栏：编辑与操作收口 */}
            <div className="space-y-4">
              {contentSource === "template" ? (
                <div className="space-y-3.5">
                  <label className="grid gap-1.5">
                    <span className="text-xs font-medium text-foreground">选择邮件模板（选中后右侧自动呈现预览）</span>
                    <select
                      className={controlSelectClass}
                      value={templateId}
                      onChange={(e) => {
                        setTemplateId(Number(e.target.value))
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

                  {templates.error && (
                    <div className="flex items-center gap-2 text-xs text-destructive">
                      <span>{templates.error}</span>
                      <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={templates.reload}>
                        重试读取模板
                      </Button>
                    </div>
                  )}

                  {selected && (
                    <div className="space-y-2.5 rounded-lg border bg-muted/20 p-3.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <span className="text-xs font-semibold text-foreground">{selected.name}</span>
                          <Badge variant="outline" className="text-[10px]">
                            {templateCategoryLabels[selected.category]}
                          </Badge>
                          {selected.is_built_in && (
                            <Badge variant="secondary" className="text-[10px]">
                              内置
                            </Badge>
                          )}
                        </div>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          className="h-7 text-xs"
                          disabled={action.busy}
                          onClick={customizeFromSelectedTemplate}
                        >
                          <PenLine className="size-3.5" />
                          基于此模板自定义修改
                        </Button>
                      </div>
                      <p className="text-xs text-muted-foreground">
                        主题模板：<span className="font-mono text-foreground">{selected.subject}</span>
                      </p>
                    </div>
                  )}
                </div>
              ) : (
                <div className="space-y-3.5">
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
                </div>
              )}

              {/* 左栏底部统一动作收口 */}
              <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3.5">
                <div className="flex flex-wrap items-center gap-2">
                  {contentSource === "custom" ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={action.busy || !customReady}
                      onClick={saveCustomAsTemplate}
                    >
                      <BookmarkPlus className="size-3.5" />
                      另存为模板
                    </Button>
                  ) : (
                    <span className="text-xs text-muted-foreground">
                      每位客户独立成信投递，互不可见
                    </span>
                  )}
                </div>

                <Button type="button" size="sm" disabled={submitDisabled} onClick={prepareConfirmation}>
                  {action.busy && !confirmation ? (
                    <Loader2 className="size-3.5 animate-spin" />
                  ) : (
                    <Send className="size-3.5" />
                  )}
                  核对并群发{submitCountLabel}
                </Button>
              </div>
            </div>

            {/* 右栏：悬浮实时预览区 */}
            <div className="lg:sticky lg:top-4">
              {contentSource === "custom" ? (
                customForm.editorMode === "visual" ? (
                  <MailPreview
                    preview={liveCustomPreview}
                    badgeText="实时预览"
                    statusText="左侧修改任何文字、配色或重点条目，此处将即时同步更新（变量以示例客户数据填充）。"
                    minHeightClass="h-[520px]"
                  />
                ) : (
                  <MailPreview
                    preview={serverHtmlPreview ?? liveCustomPreview}
                    badgeText={
                      htmlValidating
                        ? "校验中…"
                        : serverHtmlPreview
                          ? "服务端已校验"
                          : serverHtmlError
                            ? "校验未通过"
                            : "实时预览"
                    }
                    statusText={
                      serverHtmlError
                        ? `服务端安全校验提示：${serverHtmlError}`
                        : htmlValidating
                          ? "已实时渲染当前 HTML，正在同步进行服务端白名单安全校验…"
                          : serverHtmlPreview
                            ? "已通过服务端安全白名单渲染，所见即发信实际效果。"
                            : "输入完整主题与 HTML 后将自动执行服务端安全校验。"
                    }
                    statusTone={
                      serverHtmlError ? "error" : serverHtmlPreview ? "success" : "default"
                    }
                    minHeightClass="h-[520px]"
                    headerActions={
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-6 w-6 p-0 text-muted-foreground hover:text-foreground"
                        title="重新执行服务端安全校验"
                        disabled={!customReady || htmlValidating}
                        onClick={() => setHtmlPreviewTick((n) => n + 1)}
                      >
                        <RefreshCw className={`size-3.5 ${htmlValidating ? "animate-spin" : ""}`} />
                      </Button>
                    }
                  />
                )
              ) : templateId <= 0 ? (
                <div className="flex min-h-[420px] flex-col items-center justify-center gap-2.5 rounded-xl border border-dashed bg-muted/15 px-6 py-12 text-center">
                  <div className="flex size-10 items-center justify-center rounded-full bg-muted text-muted-foreground">
                    <Eye className="size-5" />
                  </div>
                  <p className="text-sm font-medium text-foreground">右侧实时预览区</p>
                  <p className="max-w-xs text-xs text-muted-foreground">
                    在左侧选择一个已存模板，或切换到「自定义本次通知」，此处将同步展示客户收到的真实邮件卡片效果。
                  </p>
                </div>
              ) : templatePreviewLoading ? (
                <div className="flex min-h-[420px] flex-col items-center justify-center gap-2 rounded-xl border bg-muted/15 p-8 text-xs text-muted-foreground">
                  <Loader2 className="size-5 animate-spin text-primary" />
                  <span>正在加载模板安全预览…</span>
                </div>
              ) : templatePreviewError ? (
                <div
                  role="alert"
                  className="flex min-h-[260px] flex-col items-center justify-center gap-3 rounded-xl border border-destructive/35 bg-destructive/5 p-6 text-center text-xs text-destructive"
                >
                  <AlertTriangle className="size-5" />
                  <span>模板预览加载失败：{templatePreviewError}</span>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => setTemplatePreviewTick((n) => n + 1)}
                  >
                    重试加载
                  </Button>
                </div>
              ) : templatePreview ? (
                <MailPreview
                  preview={templatePreview}
                  badgeText="模板预览"
                  statusText="以下为服务端安全沙箱渲染效果（变量以示例客户数据填充）。"
                  minHeightClass="h-[520px]"
                />
              ) : null}
            </div>
          </div>
        </CardContent>
      </Card>

      {action.error && !confirmation && (
        <div
          role="alert"
          className="flex items-center gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive"
        >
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
              <div
                role="alert"
                className="flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200"
              >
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
