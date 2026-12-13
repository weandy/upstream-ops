import { useRef } from "react"
import { Code2, LayoutTemplate, Plus, Sparkles, Trash2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Textarea } from "@/components/ui/textarea"
import {
  byteLength,
  defaultMailCardDraft,
  MAIL_CARD_THEMES,
  MAIL_TEMPLATE_VARIABLES,
} from "@/lib/site-ops-mail-state"
import type {
  MailCardDraft,
  MailTemplateCategory,
  MailTemplateVar,
} from "@/lib/site-ops-mail-types"

export type CustomEditorMode = "visual" | "html"

export interface CustomMailFormState {
  name: string
  category: MailTemplateCategory
  subject: string
  editorMode: CustomEditorMode
  card: MailCardDraft
  htmlBody: string
  textBody: string
}

const categoryLabels: Record<MailTemplateCategory, string> = {
  marketing: "营销活动",
  renewal: "续费提醒",
  reactivation: "余额/召回",
  announcement: "站内公告",
}

const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

type FocusTarget =
  | { kind: "subject" }
  | { kind: "headline" }
  | { kind: "body" }
  | { kind: "footer" }
  | { kind: "html" }
  | { kind: "text" }

export function MailCustomEditor({
  value,
  effectiveHtml,
  onChange,
  onSwitchMode,
}: {
  value: CustomMailFormState
  effectiveHtml: string
  onChange: (next: CustomMailFormState) => void
  onSwitchMode: (mode: CustomEditorMode) => void
}) {
  const focusTarget = useRef<FocusTarget>({ kind: value.editorMode === "visual" ? "body" : "html" })
  const fieldRefs = useRef<Partial<Record<FocusTarget["kind"], HTMLInputElement | HTMLTextAreaElement | null>>>({})

  const htmlBytes = byteLength(effectiveHtml)
  const textBytes = byteLength(value.textBody)
  const htmlLimit = 24 * 1024
  const textLimit = 12 * 1024

  function updateCard(patch: Partial<MailCardDraft>) {
    onChange({ ...value, card: { ...value.card, ...patch } })
  }

  function insertVariable(variable: MailTemplateVar) {
    const token = "{{." + variable + "}}"
    let kind = focusTarget.current.kind
    if (value.editorMode === "visual" && (kind === "html" || kind === "text")) {
      kind = "body"
    } else if (value.editorMode === "html" && (kind === "headline" || kind === "body" || kind === "footer")) {
      kind = "html"
    }
    const el = fieldRefs.current[kind]
    const getCurrent = (): string => {
      switch (kind) {
        case "subject":
          return value.subject
        case "headline":
          return value.card.headline
        case "body":
          return value.card.body
        case "footer":
          return value.card.footerNote
        case "html":
          return value.htmlBody
        case "text":
          return value.textBody
      }
    }
    const current = getCurrent()
    const start = el?.selectionStart ?? current.length
    const end = el?.selectionEnd ?? start
    const nextText = current.slice(0, start) + token + current.slice(end)
    switch (kind) {
      case "subject":
        onChange({ ...value, subject: nextText })
        break
      case "headline":
        updateCard({ headline: nextText })
        break
      case "body":
        updateCard({ body: nextText })
        break
      case "footer":
        updateCard({ footerNote: nextText })
        break
      case "html":
        onChange({ ...value, htmlBody: nextText })
        break
      case "text":
        onChange({ ...value, textBody: nextText })
        break
    }
    requestAnimationFrame(() => {
      el?.focus()
      el?.setSelectionRange(start + token.length, start + token.length)
    })
  }

  function updateHighlight(index: number, field: "label" | "value", text: string) {
    const next = value.card.highlights.map((row, idx) => (idx === index ? { ...row, [field]: text } : row))
    updateCard({ highlights: next })
  }

  function addHighlight() {
    if (value.card.highlights.length >= 6) return
    updateCard({ highlights: [...value.card.highlights, { label: "", value: "" }] })
  }

  function removeHighlight(index: number) {
    updateCard({ highlights: value.card.highlights.filter((_, idx) => idx !== index) })
  }

  return (
    <div className="space-y-4">
      {/* 通知元信息 */}
      <div className="grid gap-3 sm:grid-cols-3">
        <label className="grid gap-1.5">
          <span className="text-xs font-medium text-muted-foreground">批次备注名称（可选）</span>
          <Input
            value={value.name}
            maxLength={80}
            placeholder="例如：12月节点优化通知"
            onChange={(e) => onChange({ ...value, name: e.target.value })}
          />
        </label>
        <label className="grid gap-1.5">
          <span className="text-xs font-medium text-muted-foreground">通知分类</span>
          <select
            className={selectClass}
            value={value.category}
            onChange={(e) => onChange({ ...value, category: e.target.value as MailTemplateCategory })}
          >
            {(Object.keys(categoryLabels) as MailTemplateCategory[]).map((cat) => (
              <option key={cat} value={cat}>
                {categoryLabels[cat]}
              </option>
            ))}
          </select>
        </label>
        <div className="grid gap-1.5">
          <span className="text-xs font-medium text-muted-foreground">编辑方式</span>
          <div className="grid grid-cols-2 rounded-lg border bg-muted/35 p-0.5">
            <button
              type="button"
              aria-pressed={value.editorMode === "visual"}
              onClick={() => onSwitchMode("visual")}
              className={`inline-flex h-8 items-center justify-center gap-1.5 rounded-md text-xs font-medium transition-colors ${
                value.editorMode === "visual"
                  ? "bg-background text-foreground shadow-xs"
                  : "text-muted-foreground hover:text-foreground"
              }`}
            >
              <LayoutTemplate className="size-3.5" />
              可视化排版
            </button>
            <button
              type="button"
              aria-pressed={value.editorMode === "html"}
              onClick={() => onSwitchMode("html")}
              className={`inline-flex h-8 items-center justify-center gap-1.5 rounded-md text-xs font-medium transition-colors ${
                value.editorMode === "html"
                  ? "bg-background text-foreground shadow-xs"
                  : "text-muted-foreground hover:text-foreground"
              }`}
            >
              <Code2 className="size-3.5" />
              HTML 源码
            </button>
          </div>
        </div>
      </div>

      {/* 邮件主题 */}
      <label className="grid gap-1.5">
        <span className="text-xs font-medium text-muted-foreground">邮件主题（Subject）</span>
        <Input
          ref={(el) => {
            fieldRefs.current.subject = el
          }}
          onFocus={() => {
            focusTarget.current = { kind: "subject" }
          }}
          maxLength={200}
          placeholder="例如：{{.SiteName}} 重要服务更新通知"
          value={value.subject}
          onChange={(e) => onChange({ ...value, subject: e.target.value })}
        />
      </label>

      {/* 中文变量快捷插入 */}
      <div className="space-y-1.5 rounded-xl border bg-muted/25 p-3">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <span className="inline-flex items-center gap-1.5 font-medium">
            <Sparkles className="size-3" />
            点击插入客户动态变量（自动插入当前光标所在的输入框）
          </span>
          <span className="font-mono tabular-nums">
            HTML {htmlBytes.toLocaleString()} / {htmlLimit.toLocaleString()} B
          </span>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {MAIL_TEMPLATE_VARIABLES.map((v) => (
            <button
              key={v.key}
              type="button"
              title={`${v.desc}（{{.${v.key}}}）`}
              onClick={() => insertVariable(v.key)}
              className="inline-flex items-center gap-1 rounded-md border bg-background px-2 py-0.5 text-[11px] text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
            >
              <span className="font-medium">{v.label}</span>
              <span className="font-mono text-[10px] text-muted-foreground">{"{{" + "." + v.key + "}}"}</span>
            </button>
          ))}
        </div>
      </div>

      {value.editorMode === "visual" ? (
        <div className="space-y-3.5 rounded-xl border bg-muted/15 p-3.5">
          {/* 配色主题 + 一键载入分类预设 */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="mr-1 text-xs font-medium text-muted-foreground">卡片风格</span>
              {MAIL_CARD_THEMES.map((preset) => {
                const active = value.card.theme === preset.key
                return (
                  <button
                    key={preset.key}
                    type="button"
                    aria-pressed={active}
                    onClick={() => updateCard({ theme: preset.key })}
                    className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs transition-colors ${
                      active
                        ? "border-primary/60 bg-background font-medium text-foreground shadow-xs"
                        : "border-border bg-background/70 text-muted-foreground hover:text-foreground"
                    }`}
                  >
                    <span
                      className="size-2.5 rounded-full"
                      style={{ backgroundColor: preset.accent }}
                    />
                    {preset.label}
                  </button>
                )
              })}
            </div>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-7 px-2 text-xs text-muted-foreground"
              onClick={() => updateCard(defaultMailCardDraft(value.category))}
            >
              套用当前分类示例文案
            </Button>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">顶部角标文字</span>
              <Input
                value={value.card.badge}
                maxLength={40}
                placeholder="例如：站内公告 / 限时活动"
                onChange={(e) => updateCard({ badge: e.target.value })}
              />
            </label>
            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">卡片主标题</span>
              <Input
                ref={(el) => {
                  fieldRefs.current.headline = el
                }}
                onFocus={() => {
                  focusTarget.current = { kind: "headline" }
                }}
                value={value.card.headline}
                maxLength={120}
                placeholder="一句话说明本次通知重点"
                onChange={(e) => updateCard({ headline: e.target.value })}
              />
            </label>
          </div>

          <label className="grid gap-1.5">
            <span className="text-xs font-medium text-muted-foreground">通知正文（空行自动分段，单行自动换行）</span>
            <Textarea
              ref={(el) => {
                fieldRefs.current.body = el
              }}
              onFocus={() => {
                focusTarget.current = { kind: "body" }
              }}
              className="min-h-28 text-xs leading-relaxed"
              placeholder="输入正文内容，可直接点击上方动态变量按钮插入客户信息…"
              value={value.card.body}
              onChange={(e) => updateCard({ body: e.target.value })}
            />
          </label>

          {/* 信息高亮行 */}
          <div className="space-y-2 rounded-lg border bg-background p-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-muted-foreground">重点信息条目（选填，最多 6 行）</span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 px-2 text-xs"
                disabled={value.card.highlights.length >= 6}
                onClick={addHighlight}
              >
                <Plus className="size-3" />
                添加一行
              </Button>
            </div>
            {value.card.highlights.length === 0 ? (
              <p className="text-[11px] text-muted-foreground">未添加重点信息框，邮件将仅显示标题、正文与行动按钮。</p>
            ) : (
              <div className="space-y-1.5">
                {value.card.highlights.map((row, idx) => (
                  <div key={idx} className="grid grid-cols-[minmax(6rem,1fr)_2fr_auto] items-center gap-2">
                    <Input
                      className="h-8 text-xs"
                      placeholder="项名称，如：生效时间"
                      value={row.label}
                      onChange={(e) => updateHighlight(idx, "label", e.target.value)}
                    />
                    <Input
                      className="h-8 text-xs"
                      placeholder="项内容，支持 {{.BalanceUSD}} 等变量"
                      value={row.value}
                      onChange={(e) => updateHighlight(idx, "value", e.target.value)}
                    />
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-8 w-8 p-0 text-muted-foreground hover:text-destructive"
                      aria-label="删除信息行"
                      onClick={() => removeHighlight(idx)}
                    >
                      <Trash2 className="size-3.5" />
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">主按钮文案（留空则隐藏按钮）</span>
              <Input
                value={value.card.ctaLabel}
                maxLength={40}
                placeholder="例如：前往控制台查看"
                onChange={(e) => updateCard({ ctaLabel: e.target.value })}
              />
            </label>
            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">按钮跳转链接（留空默认跳本站控制台）</span>
              <Input
                value={value.card.ctaUrl}
                maxLength={500}
                placeholder="https://... 或留空自动使用站点地址"
                onChange={(e) => updateCard({ ctaUrl: e.target.value })}
              />
            </label>
          </div>

          <label className="grid gap-1.5">
            <span className="text-xs font-medium text-muted-foreground">页脚备注</span>
            <Textarea
              ref={(el) => {
                fieldRefs.current.footer = el
              }}
              onFocus={() => {
                focusTarget.current = { kind: "footer" }
              }}
              className="min-h-16 text-xs leading-relaxed"
              placeholder="例如：发送日期：{{.TodayDate}} · 如需退订请联系站点管理员。"
              value={value.card.footerNote}
              onChange={(e) => updateCard({ footerNote: e.target.value })}
            />
          </label>
        </div>
      ) : (
        <div className="space-y-3">
          <label className="grid gap-1.5">
            <span className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
              <span>自定义 HTML 正文（仅保留安全邮件卡片标签与内联样式）</span>
              <span className={`font-mono text-[11px] tabular-nums ${htmlBytes > htmlLimit ? "font-semibold text-destructive" : ""}`}>
                {htmlBytes.toLocaleString()} / {htmlLimit.toLocaleString()} B
              </span>
            </span>
            <Textarea
              ref={(el) => {
                fieldRefs.current.html = el
              }}
              onFocus={() => {
                focusTarget.current = { kind: "html" }
              }}
              className="min-h-52 font-mono text-xs leading-relaxed"
              value={value.htmlBody}
              onChange={(e) => onChange({ ...value, htmlBody: e.target.value })}
            />
          </label>
          <label className="grid gap-1.5">
            <span className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
              <span>纯文本回退正文（可选，留空由系统自动提取）</span>
              <span className={`font-mono text-[11px] tabular-nums ${textBytes > textLimit ? "font-semibold text-destructive" : ""}`}>
                {textBytes.toLocaleString()} / {textLimit.toLocaleString()} B
              </span>
            </span>
            <Textarea
              ref={(el) => {
                fieldRefs.current.text = el
              }}
              onFocus={() => {
                focusTarget.current = { kind: "text" }
              }}
              className="min-h-20 font-mono text-xs leading-relaxed"
              value={value.textBody}
              onChange={(e) => onChange({ ...value, textBody: e.target.value })}
            />
          </label>
        </div>
      )}

      {(htmlBytes > htmlLimit || textBytes > textLimit) && (
        <p role="alert" className="text-xs text-destructive">
          内容超出字节上限（HTML 上限 24 KiB，纯文本上限 12 KiB），请适当精简。
        </p>
      )}
    </div>
  )
}
