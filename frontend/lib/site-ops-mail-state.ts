import type {
  MailAudiencePreview,
  MailAudienceSpec,
  MailBatchStatus,
  MailBatchView,
  MailCardDraft,
  MailCardThemeKey,
  MailGroupOption,
  MailScopeInput,
  MailTemplateCategory,
  MailTemplatePreview,
  MailTemplateVar,
  SiteOpsMailDraft,
} from "./site-ops-mail-types"

const previewPolicy = "default-src 'none'; style-src 'unsafe-inline'; img-src 'none'; font-src 'none'; script-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'"

// Only pass preview_html returned by the server's link-neutralizing renderer.
export function mailPreviewDocument(previewHtml: string) {
  return `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${previewPolicy}"></head><body>${previewHtml}</body></html>`
}

export function activeMailBatch(status: MailBatchStatus) {
  return ["preparing", "queued", "running", "cancelling"].includes(status)
}

export function mailPollDelay(failures: number, status?: number, retrySeconds?: number): number | null {
  if (!failures) return 3000
  if (status === 429 && retrySeconds && Number.isFinite(retrySeconds) && retrySeconds > 0) {
    return Math.min(2147483647, Math.max(3000, Math.ceil(retrySeconds * 1000)))
  }
  if (status && status !== 429 && status < 500) return null
  return Math.min(30000, 3000 * 2 ** Math.min(failures, 4))
}

export function matchesMailDraft(draft: SiteOpsMailDraft | null, id: number, scope: MailScopeInput, consumed: string | null): draft is SiteOpsMailDraft {
  return !!draft && !!draft.nonce && draft.nonce !== consumed && draft.instanceId === id &&
    draft.generation === scope.generation && draft.credGen === scope.cred_gen
}

export function clearMailDraft(draft: SiteOpsMailDraft | null, nonce: string) {
  return draft?.nonce === nonce ? null : draft
}

export function leaveMailDraft(dirty: boolean, confirmDiscard: () => boolean) {
  return !dirty || confirmDiscard()
}
export function confirmMailDiscard() {
  return window.confirm("放弃尚未保存的邮件草稿？")
}

// getRandomValues also works on authenticated self-hosted HTTP consoles.
export function mailRequestId() {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("")
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join("-")
}

export function positiveIds(values: number[]) {
  return [...new Set(values.filter(id => Number.isSafeInteger(id) && id > 0))]
}

export function audienceError(audience: MailAudienceSpec) {
  if (audience.mode === "selected" || audience.mode === "groups") {
    const users = audience.mode === "selected"
    const ids = (users ? audience.user_ids : audience.group_ids) ?? []
    if (!ids.length || ids.length > (users ? 500 : 50) || positiveIds(ids).length !== ids.length) {
      return users ? "请选择 1 至 500 位不同的客户。" : "请选择 1 至 50 个不同的分组。"
    }
  }
  if (audience.mode === "segment" && !audience.tags?.length && !audience.activity_states?.length) return "请至少选择一个标签或活跃度。"
  if (audience.exclude_user_ids?.length) {
    const excluded = audience.exclude_user_ids
    if (excluded.length > 500 || positiveIds(excluded).length !== excluded.length) {
      return "二次排除客户最多 500 位，且须为不重复正整数。"
    }
  }
  return ""
}

export function excludeAudienceUser(audience: MailAudienceSpec, userId: number): MailAudienceSpec {
  if (!Number.isSafeInteger(userId) || userId <= 0) return audience
  if (audience.mode === "selected") {
    return {
      ...audience,
      user_ids: (audience.user_ids ?? []).filter((id) => id !== userId),
    }
  }
  const next = positiveIds([...(audience.exclude_user_ids ?? []), userId])
  return { ...audience, exclude_user_ids: next.length ? next : undefined }
}

export function restoreAudienceUser(audience: MailAudienceSpec, userId: number): MailAudienceSpec {
  const next = (audience.exclude_user_ids ?? []).filter((id) => id !== userId)
  const copy: MailAudienceSpec = { ...audience }
  if (next.length) {
    copy.exclude_user_ids = next
  } else {
    delete copy.exclude_user_ids
  }
  return copy
}

export function parseManualUserIds(raw: string): number[] {
  const matches = raw.match(/(?<![-\d])#?(\d+)/g) ?? []
  const ids = matches.map((token) => Number(token.replace(/^#/, "")))
  return positiveIds(ids)
}

export function audienceEstimate(result: MailAudiencePreview) {
  return `${result.is_estimate ? "预计" : "干跑匹配"} ${result.recipient_count} 人，排除 ${result.excluded_count}，重复 ${result.duplicate_count}，退订 ${result.suppressed_count}。`
}

// 稳定序列化合法受众条件，供防抖自动筛选名单使用；条件不完整时返回空字符串。
export function audienceAutoPreviewKey(audience: MailAudienceSpec): string {
  if (audienceError(audience)) return ""
  const sortedNumbers = (list?: number[]) => (list ? [...list].sort((a, b) => a - b) : [])
  const sortedStrings = (list?: string[]) => (list ? [...new Set(list)].sort() : [])
  return JSON.stringify({
    mode: audience.mode,
    user_ids: audience.mode === "selected" ? sortedNumbers(audience.user_ids) : [],
    group_ids: audience.mode === "groups" ? sortedNumbers(audience.group_ids) : [],
    tags: audience.mode === "segment" ? sortedStrings(audience.tags) : [],
    activity_states: audience.mode === "segment" ? sortedStrings(audience.activity_states) : [],
    exclude_user_ids: audience.mode === "selected" ? [] : sortedNumbers(audience.exclude_user_ids),
  })
}

export function byteLength(value: string) {
  return new TextEncoder().encode(value).length
}

export function toggleValue<T>(list: T[], value: T) {
  return list.includes(value) ? list.filter(item => item !== value) : [...list, value]
}

export function isEmptyCompletedMailBatch(batch: Pick<MailBatchView, "status" | "recipient_count">) {
  return batch.status === "completed" && batch.recipient_count === 0
}

export function canSubmitMailEstimate(estimate?: MailAudiencePreview) {
  if (!estimate) return true
  return estimate.recipient_count > 0 || estimate.is_estimate
}

export function mailGroupBadgeLabel(group: MailGroupOption) {
  if (group.subscription_type === "subscription") return "订阅"
  if (group.subscription_type === "standard" || group.subscription_type === "balance") {
    return group.is_exclusive ? "专属按量" : "公开按量"
  }
  return ""
}

export interface MailTemplateVariableMeta {
  key: MailTemplateVar
  label: string
  desc: string
}

export const MAIL_TEMPLATE_VARIABLES: ReadonlyArray<MailTemplateVariableMeta> = [
  { key: "SiteName", label: "站点名称", desc: "当前站点显示名" },
  { key: "SiteURL", label: "站点链接", desc: "站点控制台地址" },
  { key: "UserID", label: "客户 ID", desc: "客户数字编号" },
  { key: "EmailMasked", label: "客户邮箱", desc: "如 user@example.com" },
  { key: "BalanceUSD", label: "当前余额", desc: "如 $12.50" },
  { key: "PlanName", label: "套餐/分组", desc: "当前套餐或所属分组" },
  { key: "ExpiresDate", label: "到期日期", desc: "订阅到期日" },
  { key: "ExpiresInDays", label: "剩余天数", desc: "距离到期天数" },
  { key: "TodayDate", label: "今日日期", desc: "发送当天日期" },
]

export interface MailCardThemePreset {
  key: MailCardThemeKey
  label: string
  accent: string
  badge: string
  boxBg: string
  boxBorder: string
  labelColor: string
  ctaBg: string
}

export const MAIL_CARD_THEMES: ReadonlyArray<MailCardThemePreset> = [
  {
    key: "blue",
    label: "商务蓝",
    accent: "#1d4ed8",
    badge: "#1d4ed8",
    boxBg: "#f8fafc",
    boxBorder: "#e2e8f0",
    labelColor: "#475569",
    ctaBg: "#1d4ed8",
  },
  {
    key: "amber",
    label: "提醒琥珀",
    accent: "#d97706",
    badge: "#b45309",
    boxBg: "#fffbeb",
    boxBorder: "#fde68a",
    labelColor: "#78350f",
    ctaBg: "#b45309",
  },
  {
    key: "emerald",
    label: "公告翠绿",
    accent: "#059669",
    badge: "#047857",
    boxBg: "#f0fdf4",
    boxBorder: "#bbf7d0",
    labelColor: "#065f46",
    ctaBg: "#047857",
  },
  {
    key: "sky",
    label: "晴空蓝",
    accent: "#0284c7",
    badge: "#0369a1",
    boxBg: "#f0f9ff",
    boxBorder: "#bae6fd",
    labelColor: "#0c4a6e",
    ctaBg: "#0284c7",
  },
  {
    key: "slate",
    label: "极简深灰",
    accent: "#334155",
    badge: "#334155",
    boxBg: "#f8fafc",
    boxBorder: "#cbd5e1",
    labelColor: "#475569",
    ctaBg: "#1e293b",
  },
]

export function defaultMailCardDraft(category: MailTemplateCategory = "announcement"): MailCardDraft {
  switch (category) {
    case "marketing":
      return {
        theme: "blue",
        badge: "限时活动",
        headline: "新一期充值与套餐优惠已开启",
        body: "您好，感谢您一直支持 {{.SiteName}}。\n\n本期活动现已开放，欢迎前往控制台查看详情并参与优惠。",
        highlights: [
          { label: "当前账户", value: "{{.EmailMasked}}" },
          { label: "当前余额", value: "{{.BalanceUSD}}" },
        ],
        ctaLabel: "立即查看活动详情",
        ctaUrl: "",
        footerNote: "发送日期：{{.TodayDate}} · 账号编号：{{.UserID}}\n如不希望继续接收活动通知，可联系站点管理员退订。",
      }
    case "renewal":
      return {
        theme: "amber",
        badge: "订阅续费提醒",
        headline: "您的订阅套餐将在 {{.ExpiresInDays}} 天后到期",
        body: "您好，账号 {{.EmailMasked}} 的套餐即将到期。为避免正在使用的 API Key 中断，建议提前完成续费。",
        highlights: [
          { label: "当前套餐", value: "{{.PlanName}}" },
          { label: "到期时间", value: "{{.ExpiresDate}}（剩余 {{.ExpiresInDays}} 天）" },
        ],
        ctaLabel: "前往控制台续费",
        ctaUrl: "",
        footerNote: "发送日期：{{.TodayDate}} · 账号编号：{{.UserID}}\n如已完成续费请忽略本提醒。",
      }
    case "reactivation":
      return {
        theme: "sky",
        badge: "账户余额提醒",
        headline: "当前可用余额：{{.BalanceUSD}}",
        body: "您好，账号 {{.EmailMasked}} 的当前余额已同步如下。如需持续调用按量模型，请及时登录查看消费或补充额度。",
        highlights: [
          { label: "可用余额", value: "{{.BalanceUSD}}" },
          { label: "当前套餐/分组", value: "{{.PlanName}}" },
        ],
        ctaLabel: "查看余额与消费明细",
        ctaUrl: "",
        footerNote: "发送日期：{{.TodayDate}} · 账号编号：{{.UserID}}\n如有疑问可直接回复本邮件联系站点管理员。",
      }
    case "announcement":
    default:
      return {
        theme: "emerald",
        badge: "站内通知",
        headline: "重要服务通知",
        body: "您好，感谢使用 {{.SiteName}}。\n\n以下为本次站内更新与使用说明，请留意相关信息。",
        highlights: [
          { label: "通知日期", value: "{{.TodayDate}}" },
          { label: "当前套餐/分组", value: "{{.PlanName}}" },
        ],
        ctaLabel: "进入站点控制台",
        ctaUrl: "",
        footerNote: "发送日期：{{.TodayDate}} · 账户：{{.EmailMasked}}\n此为站点运行通知，如有疑问可联系站点管理员。",
      }
  }
}

function escapeMailHTML(value: string) {
  return value
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
}

function safeCardCtaHref(rawUrl: string) {
  const trimmed = rawUrl.trim()
  if (!trimmed || trimmed === "{{.SiteURL}}") return "{{.SiteURL}}"
  if (/[\s<>"{}\\]/.test(trimmed)) return "{{.SiteURL}}"
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === "https:" && parsed.hostname && !parsed.username && !parsed.password) {
      return escapeMailHTML(trimmed)
    }
  } catch {
    return "{{.SiteURL}}"
  }
  return "{{.SiteURL}}"
}

function renderMultilineHTML(text: string) {
  return escapeMailHTML(text.trim()).replaceAll("\r\n", "\n").replaceAll("\n", "<br/>")
}

// Strict subset of backend/siteops/mail_html.go whitelist so server validation always preserves layout.
export function buildCustomMailCardHTML(draft: MailCardDraft) {
  const preset = MAIL_CARD_THEMES.find((item) => item.key === draft.theme) ?? MAIL_CARD_THEMES[0]
  const badgeText = escapeMailHTML(draft.badge.trim() || "站内通知")
  const headline = escapeMailHTML(draft.headline.trim() || "重要通知")
  const paragraphs = draft.body
    .replaceAll("\r\n", "\n")
    .split(/\n{2,}/)
    .map((p) => p.trim())
    .filter(Boolean)

  const bodyBlocks = paragraphs.length
    ? paragraphs
        .map(
          (p) =>
            `<p style="margin: 0 0 14px 0; font-size: 14px; line-height: 1.65; color: #334155">${renderMultilineHTML(p)}</p>`,
        )
        .join("")
    : `<p style="margin: 0 0 14px 0; font-size: 14px; line-height: 1.65; color: #334155">您好，感谢使用 {{.SiteName}}。</p>`

  const rows = draft.highlights
    .map((item) => ({ label: item.label.trim(), value: item.value.trim() }))
    .filter((item) => item.label || item.value)

  const highlightBlock = rows.length
    ? `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: ${preset.boxBg}; border: 1px solid ${preset.boxBorder}; border-radius: 6px; margin: 0 0 18px 0">` +
      rows
        .map((row, idx) => {
          const borderStyle = idx < rows.length - 1 ? `; border-bottom: 1px solid ${preset.boxBorder}` : ""
          return (
            `<tr>` +
            `<td style="padding: 10px 14px; font-size: 13px; color: ${preset.labelColor}${borderStyle}">${escapeMailHTML(row.label)}</td>` +
            `<td align="right" style="padding: 10px 14px; font-size: 13px; font-weight: bold; color: #0f172a${borderStyle}">${escapeMailHTML(row.value)}</td>` +
            `</tr>`
          )
        })
        .join("") +
      `</table>`
    : ""

  const ctaLabel = draft.ctaLabel.trim()
  const ctaBlock = ctaLabel
    ? `<p style="margin: 0 0 16px 0"><a href="${safeCardCtaHref(draft.ctaUrl)}" style="display: inline-block; padding: 10px 20px; background-color: ${preset.ctaBg}; color: #ffffff; font-size: 13px; font-weight: bold; text-decoration: none; border-radius: 6px">${escapeMailHTML(ctaLabel)}</a></p>`
    : ""

  const footerText = draft.footerNote.trim()
    ? renderMultilineHTML(draft.footerNote)
    : "发送日期：{{.TodayDate}} · 账户：{{.EmailMasked}}"

  return (
    `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: #f4f6f9; padding: 20px 12px">` +
    `<tr><td align="center">` +
    `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width: 560px; background-color: #ffffff; border: 1px solid #e2e8f0; border-top: 3px solid ${preset.accent}; border-radius: 8px">` +
    `<tr><td style="padding: 24px 26px 20px 26px; font-family: sans-serif; color: #0f172a">` +
    `<p style="margin: 0 0 6px 0; font-size: 12px; font-weight: bold; color: ${preset.badge}">{{.SiteName}} · ${badgeText}</p>` +
    `<h2 style="margin: 0 0 12px 0; font-size: 19px; line-height: 1.4; color: #0f172a">${headline}</h2>` +
    bodyBlocks +
    highlightBlock +
    ctaBlock +
    `<p style="margin: 0; padding-top: 14px; border-top: 1px solid #f1f5f9; font-size: 12px; line-height: 1.6; color: #64748b">${footerText}</p>` +
    `</td></tr></table></td></tr></table>`
  )
}

function formatUtc8Date(now = new Date()) {
  const shifted = new Date(now.getTime() + 8 * 3600 * 1000)
  return shifted.toISOString().slice(0, 10)
}

function decodePreviewEntities(text: string) {
  return text
    .replaceAll("&nbsp;", " ")
    .replaceAll("&quot;", '"')
    .replaceAll("&#39;", "'")
    .replaceAll("&lt;", "<")
    .replaceAll("&gt;", ">")
    .replaceAll("&amp;", "&")
}

function extractPlainTextFromHTML(html: string) {
  const cleaned = html
    .replace(/<(script|style)\b[^>]*>[\s\S]*?<\/\1>/gi, "")
    .replace(/<br\s*\/?>/gi, "\n")
    .replace(/<\/(p|div|h[1-6]|tr|li|blockquote)>/gi, "\n")
    .replace(/<\/td>/gi, "  ")
    .replace(/<[^>]+>/g, "")
  return decodePreviewEntities(cleaned)
    .replace(/\r\n/g, "\n")
    .split("\n")
    .map((line) => line.replace(/[ \t]+$/g, "").trimStart())
    .join("\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim()
}

export interface MailLivePreviewInput {
  subject: string
  htmlBody: string
  textBody?: string
  siteName?: string
  siteUrl?: string
  todayDate?: string
}

// 与后端 MailSite.PreviewTemplate 保持一致的样例变量，实现 0 延迟客户端实时渲染预览。
export function renderMailLivePreview(input: MailLivePreviewInput): MailTemplatePreview {
  const today = input.todayDate?.trim() || formatUtc8Date()
  const rawSiteUrl = input.siteUrl?.trim() || ""
  const safeSiteUrl = /^https:\/\/[^\s<>"{}\\]+$/.test(rawSiteUrl) ? rawSiteUrl : "https://example.com"
  const sampleValues: Record<MailTemplateVar, string> = {
    SiteName: input.siteName?.trim() || "示例站点",
    SiteURL: safeSiteUrl,
    UserID: "U#1042",
    EmailMasked: "demo@example.com",
    BalanceUSD: "$28.50",
    PlanName: "示例套餐",
    ExpiresDate: today,
    ExpiresInDays: "0",
    TodayDate: today,
  }

  const usedSet = new Set<MailTemplateVar>()
  const replaceVars = (source: string, escapeHtml: boolean) => {
    let out = source
    for (const meta of MAIL_TEMPLATE_VARIABLES) {
      const token = `{{.${meta.key}}}`
      if (out.includes(token)) {
        usedSet.add(meta.key)
        const replacement = escapeHtml ? escapeMailHTML(sampleValues[meta.key]) : sampleValues[meta.key]
        out = out.replaceAll(token, replacement)
      }
    }
    return out
  }

  const renderedSubject = replaceVars(input.subject.trim(), false) || "（未填写邮件主题）"
  const renderedHtml = replaceVars(input.htmlBody, true)
  const rawText = input.textBody?.trim()
  const renderedText = rawText ? replaceVars(rawText, false) : extractPlainTextFromHTML(renderedHtml)
  const usedVars = MAIL_TEMPLATE_VARIABLES.map((v) => v.key).filter((key) => usedSet.has(key))

  return {
    subject: renderedSubject,
    preview_html: renderedHtml,
    text: renderedText,
    used_vars: usedVars,
  }
}
