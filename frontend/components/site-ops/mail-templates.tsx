import { useCallback, useEffect, useRef, useState, type ReactNode } from "react"
import {
  AlertTriangle,
  CheckCircle2,
  Code2,
  Copy,
  Eye,
  FileText,
  LayoutTemplate,
  Monitor,
  Plus,
  Save,
  Smartphone,
  Sparkles,
  Trash2,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { useConfirm } from "@/components/ui/confirm-dialog"
import { Input } from "@/components/ui/input"
import { Textarea } from "@/components/ui/textarea"
import { copyScope, useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import {
  buildCustomMailCardHTML,
  byteLength,
  confirmMailDiscard,
  defaultMailCardDraft,
  leaveMailDraft,
  MAIL_TEMPLATE_VARIABLES,
  mailPreviewDocument,
} from "@/lib/site-ops-mail-state"
import type {
  MailCopySource,
  MailTemplateCategory,
  MailTemplatePreview,
  MailTemplateVar,
  MailTemplateView,
} from "@/lib/site-ops-mail-types"

const categories: Record<MailTemplateCategory, string> = {
  marketing: "营销",
  renewal: "续费",
  reactivation: "召回",
  announcement: "公告",
}

const categoryTones: Record<MailTemplateCategory, string> = {
  marketing: "border-violet-500/35 bg-violet-500/10 text-violet-700 dark:text-violet-300",
  renewal: "border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  reactivation: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  announcement: "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
}

const empty: MailTemplateView = {
  id: 0,
  name: "",
  subject: "",
  category: "marketing",
  html_body: "",
  text_body: "",
  revision: 0,
  updated_at: "",
  is_built_in: false,
}

const controlSelectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

export function MailPreview({
  preview,
  badgeText = "沙箱安全渲染",
  statusText,
  statusTone = "default",
  minHeightClass = "h-96",
  headerActions,
}: {
  preview: MailTemplatePreview
  badgeText?: string
  statusText?: string
  statusTone?: "default" | "success" | "warning" | "error"
  minHeightClass?: string
  headerActions?: ReactNode
}) {
  const [viewport, setViewport] = useState<"desktop" | "mobile">("desktop")

  const statusToneClass =
    statusTone === "success"
      ? "border-emerald-500/30 bg-emerald-500/[0.06] text-emerald-800 dark:text-emerald-200"
      : statusTone === "warning"
        ? "border-amber-500/35 bg-amber-500/[0.08] text-amber-800 dark:text-amber-200"
        : statusTone === "error"
          ? "border-destructive/35 bg-destructive/5 text-destructive"
          : "border-border bg-muted/25 text-muted-foreground"

  return (
    <section className="overflow-hidden rounded-xl border bg-card shadow-xs">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/35 px-3.5 py-2.5">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <Eye className="size-3.5 shrink-0 text-muted-foreground" />
          <div className="min-w-0 flex-1">
            <p className="text-[10px] leading-none text-muted-foreground">邮件主题预览</p>
            <h4 className="mt-1 truncate text-xs font-semibold text-foreground">{preview.subject}</h4>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <Badge variant="outline" className="h-6 px-2 text-[10px] font-normal">
            {badgeText}
          </Badge>
          <div className="inline-flex rounded-md border bg-background p-0.5" role="group" aria-label="预览视口宽度">
            <button
              type="button"
              title="桌面邮箱视图"
              aria-pressed={viewport === "desktop"}
              onClick={() => setViewport("desktop")}
              className={`inline-flex size-6 items-center justify-center rounded-sm transition-colors ${
                viewport === "desktop"
                  ? "bg-muted text-foreground"
                  : "text-muted-foreground hover:text-foreground"
              }`}
            >
              <Monitor className="size-3.5" />
            </button>
            <button
              type="button"
              title="手机邮箱视图"
              aria-pressed={viewport === "mobile"}
              onClick={() => setViewport("mobile")}
              className={`inline-flex size-6 items-center justify-center rounded-sm transition-colors ${
                viewport === "mobile"
                  ? "bg-muted text-foreground"
                  : "text-muted-foreground hover:text-foreground"
              }`}
            >
              <Smartphone className="size-3.5" />
            </button>
          </div>
          {headerActions}
        </div>
      </div>

      {statusText && (
        <div className={`border-b px-3.5 py-1.5 text-[11px] ${statusToneClass}`}>
          {statusText}
        </div>
      )}

      <div className="bg-muted/20 p-3">
        <div
          className={`mx-auto transition-[max-width] duration-200 ${
            viewport === "mobile" ? "max-w-[375px]" : "max-w-full"
          }`}
        >
          <iframe
            title="邮件效果安全预览"
            className={`${minHeightClass} w-full rounded-lg border bg-white shadow-xs`}
            sandbox=""
            referrerPolicy="no-referrer"
            srcDoc={mailPreviewDocument(preview.preview_html)}
          />
        </div>
      </div>

      <details className="border-t bg-muted/15 px-3.5 py-2 text-xs">
        <summary className="cursor-pointer select-none font-medium text-muted-foreground hover:text-foreground">
          纯文本兼容版（老旧邮箱自动显示，平时无需关注）
        </summary>
        <p className="mt-1.5 text-[11px] text-muted-foreground">
          当收件人的邮箱禁用了 HTML 图片/排版样式时，会自动展示以下纯文本内容（系统已自动生成，也有助于提升防垃圾信誉）。
        </p>
        <pre className="mt-2 max-h-44 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-background p-2.5 font-mono text-[11px] leading-relaxed">
          {preview.text || "（暂无纯文本内容）"}
        </pre>
      </details>
    </section>
  )
}

export function MailTemplates({
  api,
  scope,
  sources,
  onDirty,
  onChanged,
}: MailContext & {
  sources: MailCopySource[]
  onDirty: (dirty: boolean) => void
  onChanged: () => void
}) {
  const { confirm, dialog: confirmDialog } = useConfirm()
  const list = useMailRead(api.templates)
  const [sourceId, setSourceId] = useState(0)
  const source = sources.find((x) => x.instance_id === sourceId)
  const sourceList = useMailRead(
    useCallback((s: AbortSignal) => api.templates(s, "", sourceId), [api, sourceId]),
    !!source,
  )
  const [sourceTid, setSourceTid] = useState(0)
  const [form, setForm] = useState<MailTemplateView | null>(null)
  const [base, setBase] = useState<MailTemplateView | null>(null)
  const [preview, setPreview] = useState<MailTemplatePreview | null>(null)
  const [notice, setNotice] = useState("")
  const focus = useRef<"subject" | "html_body" | "text_body">("html_body")
  const fields = useRef<Partial<Record<typeof focus.current, HTMLInputElement | HTMLTextAreaElement | null>>>({})
  const dirty = JSON.stringify(form) !== JSON.stringify(base)

  useEffect(() => {
    onDirty(dirty)
    return () => onDirty(false)
  }, [dirty, onDirty])

  const action = useMailAction()
  const custom = list.data?.items?.filter((t) => !t.is_built_in).length ?? 0
  const htmlBytes = byteLength(form?.html_body ?? "")
  const textBytes = byteLength(form?.text_body ?? "")
  const htmlLimit = 24 * 1024
  const textLimit = 12 * 1024
  const tooLong = htmlBytes > htmlLimit || textBytes > textLimit

  function open(next: MailTemplateView | null) {
    setForm(next)
    setBase(next)
    setPreview(null)
    setNotice("")
  }
  function saved(next: MailTemplateView) {
    open(next)
    setNotice("模板已保存。")
    list.reload()
    onChanged()
  }
  function update(patch: Partial<MailTemplateView>) {
    if (form) setForm({ ...form, ...patch })
    setPreview(null)
    setNotice("")
  }
  function insert(variable: MailTemplateVar) {
    if (!form) return
    const key = focus.current
    const field = fields.current[key]
    const start = field?.selectionStart ?? form[key].length
    const end = field?.selectionEnd ?? start
    const token = "{{." + variable + "}}"
    update({ [key]: form[key].slice(0, start) + token + form[key].slice(end) })
    requestAnimationFrame(() => {
      field?.focus()
      field?.setSelectionRange(start + token.length, start + token.length)
    })
  }

  async function removeCurrent() {
    if (!form || !form.id || form.is_built_in) return
    const ok = await confirm({
      title: `删除模板「${form.name}」？`,
      description: "删除后将立即移除该自定义模板并放弃当前编辑内容，已创建的发送批次不受影响。",
      confirmLabel: "删除模板",
      destructive: true,
    })
    if (!ok) return
    void action.run(
      (s) => api.deleteTemplate(form.id, scope, form.revision, s),
      () => {
        open(null)
        list.reload()
        onChanged()
      },
    )
  }

  const selectedSource = sourceList.data?.items?.find((t) => t.id === sourceTid)

  return (
    <fieldset disabled={action.busy} className="grid items-start gap-4 text-sm lg:grid-cols-[minmax(16rem,1fr)_2.6fr]">
      {/* 左侧模板列表 */}
      <Card>
        <CardContent className="space-y-3.5 p-4">
          <div className="flex items-center justify-between gap-2">
            <div className="space-y-0.5">
              <h3 className="text-sm font-semibold">邮件模板库</h3>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                自定义配额 {list.data ? custom : "…"} / 50
              </p>
            </div>
            <Button
              size="sm"
              className="h-8 text-xs"
              disabled={custom >= 50}
              onClick={() => {
                if (leaveMailDraft(dirty, confirmMailDiscard)) open(empty)
              }}
            >
              <Plus className="size-3.5" />
              新建
            </Button>
          </div>

          {list.error && (
            <Button variant="outline" size="sm" className="w-full text-xs" onClick={list.reload}>
              {list.error} · 重试
            </Button>
          )}

          <div className="grid max-h-[28rem] gap-1.5 overflow-y-auto pr-0.5">
            {list.data?.items?.map((t) => {
              const active = form?.id === t.id
              return (
                <button
                  key={t.id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => {
                    if (leaveMailDraft(dirty, confirmMailDiscard)) void action.run((s) => api.template(t.id, s), open)
                  }}
                  className={`flex flex-col gap-1.5 rounded-lg border px-3 py-2.5 text-left transition-all ${
                    active
                      ? "border-primary/60 bg-primary/[0.05] shadow-xs"
                      : "border-border bg-card hover:border-foreground/20 hover:bg-muted/35"
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate text-xs font-semibold text-foreground">{t.name}</span>
                    {t.is_built_in && (
                      <Badge variant="secondary" className="h-4.5 shrink-0 px-1.5 text-[10px]">
                        内置
                      </Badge>
                    )}
                  </div>
                  <div className="flex items-center justify-between gap-2">
                    <Badge variant="outline" className={`h-4.5 px-1.5 text-[10px] ${categoryTones[t.category]}`}>
                      {categories[t.category]}
                    </Badge>
                    <span className="truncate text-[11px] text-muted-foreground">{t.subject}</span>
                  </div>
                </button>
              )
            })}
          </div>

          {!!sources.length && (
            <div className="space-y-2.5 border-t pt-3.5">
              <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                <Copy className="size-3.5" />
                <span>从其他站点复制</span>
              </div>
              <select
                aria-label="来源站点"
                className="h-8 w-full rounded-md border border-input bg-background px-2 text-xs outline-none focus-visible:border-ring"
                value={sourceId}
                onChange={(e) => {
                  setSourceId(Number(e.target.value))
                  setSourceTid(0)
                }}
              >
                <option value={0}>选择来源站点…</option>
                {sources.map((x) => (
                  <option key={x.instance_id} value={x.instance_id}>
                    {x.name}
                  </option>
                ))}
              </select>
              {source && (
                <>
                  <select
                    aria-label="来源模板"
                    className="h-8 w-full rounded-md border border-input bg-background px-2 text-xs outline-none focus-visible:border-ring"
                    value={sourceTid}
                    onChange={(e) => setSourceTid(Number(e.target.value))}
                  >
                    <option value={0}>选择来源模板…</option>
                    {sourceList.data?.items?.map((t) => (
                      <option key={t.id} value={t.id}>
                        {t.name}
                      </option>
                    ))}
                  </select>
                  {sourceList.error && (
                    <Button size="sm" variant="outline" className="w-full text-xs" onClick={sourceList.reload}>
                      {sourceList.error} · 重试
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="outline"
                    className="w-full text-xs"
                    disabled={!selectedSource || custom >= 50}
                    onClick={() => {
                      if (selectedSource && leaveMailDraft(dirty, confirmMailDiscard)) {
                        void action.run(
                          (s) =>
                            api.copyTemplate(
                              {
                                ...copyScope(source, scope, 0, selectedSource.revision),
                                source_template_id: selectedSource.id,
                              },
                              s,
                            ),
                          saved,
                        )
                      }
                    }}
                  >
                    复制为本站模板
                  </Button>
                </>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* 右侧编辑器 */}
      <Card>
        <CardContent className="space-y-4 p-4">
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

          {!form ? (
            <div className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed py-16 text-center">
              <div className="flex size-10 items-center justify-center rounded-full bg-muted text-muted-foreground">
                <FileText className="size-5" />
              </div>
              <p className="text-sm font-medium">选择一个模板开始编辑</p>
              <p className="text-xs text-muted-foreground">可从左侧打开现有模板进行安全预览，或点击「新建」创建自定义模板。</p>
            </div>
          ) : (
            <>
              <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
                <div className="flex items-center gap-2">
                  <h3 className="text-sm font-semibold">{form.id ? "编辑模板" : "新建模板"}</h3>
                  {form.is_built_in && <Badge variant="secondary">内置模板</Badge>}
                  {dirty && (
                    <Badge variant="outline" className="border-amber-500/40 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300">
                      未保存
                    </Badge>
                  )}
                </div>
                {!!form.id && !form.is_built_in && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-7 text-xs text-destructive hover:bg-destructive/10 hover:text-destructive"
                    onClick={() => {
                      void removeCurrent()
                    }}
                  >
                    <Trash2 className="size-3.5" />
                    删除模板
                  </Button>
                )}
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                <label className="grid gap-1.5">
                  <span className="text-xs font-medium text-muted-foreground">模板名称</span>
                  <Input
                    value={form.name}
                    placeholder="例如：套餐到期续费提醒"
                    onChange={(e) => update({ name: e.target.value })}
                  />
                </label>
                <label className="grid gap-1.5">
                  <span className="text-xs font-medium text-muted-foreground">分类</span>
                  <select
                    className={controlSelectClass}
                    value={form.category}
                    onChange={(e) => update({ category: e.target.value as MailTemplateCategory })}
                  >
                    {Object.entries(categories).map(([v, label]) => (
                      <option key={v} value={v}>
                        {label}
                      </option>
                    ))}
                  </select>
                </label>
              </div>

              <label className="grid gap-1.5">
                <span className="text-xs font-medium text-muted-foreground">邮件主题（Subject）</span>
                <Input
                  ref={(el) => {
                    fields.current.subject = el
                  }}
                  onFocus={() => {
                    focus.current = "subject"
                  }}
                  placeholder="支持插入下方模板变量"
                  value={form.subject}
                  onChange={(e) => update({ subject: e.target.value })}
                />
              </label>

              {/* 变量插入条 */}
              <div className="space-y-1.5 rounded-xl border bg-muted/25 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground">
                  <span className="inline-flex items-center gap-1.5">
                    <Sparkles className="size-3" />
                    <span>点击插入客户动态变量（将插入当前光标所在的主题或正文框）</span>
                  </span>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-6 px-2 text-[11px]"
                    onClick={async () => {
                      if (form.html_body.trim()) {
                        const ok = await confirm({
                          title: "套用标准卡片骨架？",
                          description: "将以当前分类对应的安全 HTML 卡片替换现有 HTML 正文（未保存前不会影响线上模板）。",
                          confirmLabel: "套用骨架",
                        })
                        if (!ok) return
                      }
                      const draft = defaultMailCardDraft(form.category)
                      update({
                        subject: form.subject.trim() || `{{.SiteName}} ${draft.badge}`,
                        html_body: buildCustomMailCardHTML(draft),
                      })
                    }}
                  >
                    <LayoutTemplate className="size-3" />
                    套用标准卡片骨架
                  </Button>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {MAIL_TEMPLATE_VARIABLES.map((v) => (
                    <button
                      key={v.key}
                      type="button"
                      title={`${v.desc}（{{.${v.key}}}）`}
                      onClick={() => insert(v.key)}
                      className="inline-flex items-center gap-1 rounded-md border bg-background px-2 py-0.5 text-[11px] text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
                    >
                      <span className="font-medium">{v.label}</span>
                      <span className="font-mono text-[10px] text-muted-foreground">{"{{." + v.key + "}}"}</span>
                    </button>
                  ))}
                </div>
              </div>

              <label className="grid gap-1.5">
                <span className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
                  <span className="inline-flex items-center gap-1.5">
                    <Code2 className="size-3.5" />
                    HTML 正文（安全白名单内联卡片，支持表格布局与常见配色样式）
                  </span>
                  <span className={`font-mono text-[11px] tabular-nums ${htmlBytes > htmlLimit ? "font-semibold text-destructive" : ""}`}>
                    {htmlBytes.toLocaleString()} / {htmlLimit.toLocaleString()} B
                  </span>
                </span>
                <Textarea
                  className="min-h-52 font-mono text-xs leading-relaxed"
                  value={form.html_body}
                  ref={(el) => {
                    fields.current.html_body = el
                  }}
                  onFocus={() => {
                    focus.current = "html_body"
                  }}
                  onChange={(e) => update({ html_body: e.target.value })}
                />
              </label>

              <details className="rounded-lg border bg-muted/15 px-3 py-2" open={Boolean(form.text_body.trim())}>
                <summary className="cursor-pointer select-none text-xs font-medium text-muted-foreground hover:text-foreground">
                  高级：自定义纯文本兼容版（可选，留空发信时自动生成）
                </summary>
                <label className="mt-2.5 grid gap-1.5">
                  <span className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
                    <span>仅用于禁用 HTML 的老旧邮箱显示，普通通知保持留空即可。</span>
                    <span className={`font-mono tabular-nums ${textBytes > textLimit ? "font-semibold text-destructive" : ""}`}>
                      {textBytes.toLocaleString()} / {textLimit.toLocaleString()} B
                    </span>
                  </span>
                  <Textarea
                    className="min-h-24 font-mono text-xs leading-relaxed"
                    value={form.text_body}
                    ref={(el) => {
                      fields.current.text_body = el
                    }}
                    onFocus={() => {
                      focus.current = "text_body"
                    }}
                    onChange={(e) => update({ text_body: e.target.value })}
                  />
                </label>
              </details>

              {tooLong && (
                <p role="alert" className="text-xs text-destructive">
                  请缩短超出字节上限的 HTML 或纯文本正文。
                </p>
              )}

              <div className="flex flex-wrap items-center gap-2 border-t pt-3">
                <Button
                  size="sm"
                  disabled={tooLong || !form.name.trim() || !form.subject.trim() || !form.html_body.trim()}
                  onClick={() =>
                    action.run(
                      (s) =>
                        api.saveTemplate(
                          form.id,
                          {
                            ...scope,
                            expected_revision: form.revision,
                            name: form.name,
                            category: form.category,
                            subject: form.subject,
                            html_body: form.html_body,
                            text_body: form.text_body,
                          },
                          s,
                        ),
                      saved,
                    )
                  }
                >
                  <Save className="size-3.5" />
                  保存模板
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={tooLong || !form.subject || !form.html_body}
                  onClick={() =>
                    action.run(
                      (s) =>
                        api.previewTemplate(
                          { ...scope, subject: form.subject, html_body: form.html_body, text_body: form.text_body },
                          s,
                        ),
                      setPreview,
                    )
                  }
                >
                  <Eye className="size-3.5" />
                  安全预览
                </Button>
              </div>

              {preview && <MailPreview preview={preview} />}
            </>
          )}
        </CardContent>
      </Card>
      {confirmDialog}
    </fieldset>
  )
}
