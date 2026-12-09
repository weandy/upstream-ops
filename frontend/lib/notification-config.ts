import type {
  NotificationBotWebhookConfigPreview,
  NotificationChannel,
  NotificationChannelType,
  NotificationEmailConfigPreview,
  NotificationServerChan3ConfigPreview,
  NotificationTelegramConfigPreview,
  NotificationWebhookConfigPreview,
} from "./api-types"

export interface NotificationConfigState {
  // telegram
  bot_token: string
  chat_id: string
  // webhook
  url: string
  method: string
  headers: string // 原始 JSON 字符串，留空 = 不改 / 不传
  // email
  host: string
  port: string
  username: string
  password: string
  from: string
  to: string // 逗号/分号/换行分隔
  use_tls: boolean
  // wecom / dingtalk / feishu
  webhook_url: string
  secret: string
  // Server酱³
  serverchan3_uid: string
  serverchan3_sendkey: string
}

export function emptyNotificationConfig(): NotificationConfigState {
  return {
    bot_token: "",
    chat_id: "",
    url: "",
    method: "POST",
    headers: "",
    host: "",
    port: "465",
    username: "",
    password: "",
    from: "",
    to: "",
    use_tls: true,
    webhook_url: "",
    secret: "",
    serverchan3_uid: "",
    serverchan3_sendkey: "",
  }
}

export function splitEmailRecipients(raw: string): string[] {
  return raw
    .split(/[,，;\r\n]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

function asRecord(v: unknown): Record<string, unknown> | null {
  return v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : null
}

export function getEmailPreview(channel?: NotificationChannel | null): NotificationEmailConfigPreview | undefined {
  if (!channel || channel.type !== "email") return undefined
  if (channel.email_config) return channel.email_config
  const rec = asRecord(channel.config_preview)
  if (rec && typeof rec.host === "string") {
    return rec as unknown as NotificationEmailConfigPreview
  }
  return undefined
}

export function getTelegramPreview(
  channel?: NotificationChannel | null,
): NotificationTelegramConfigPreview | undefined {
  if (!channel || channel.type !== "telegram") return undefined
  const rec = asRecord(channel.config_preview)
  if (rec && typeof rec.chat_id === "string") {
    return rec as unknown as NotificationTelegramConfigPreview
  }
  return undefined
}

export function getWebhookPreview(
  channel?: NotificationChannel | null,
): NotificationWebhookConfigPreview | undefined {
  if (!channel || channel.type !== "webhook") return undefined
  const rec = asRecord(channel.config_preview)
  if (rec && typeof rec.has_url === "boolean") {
    return rec as unknown as NotificationWebhookConfigPreview
  }
  return undefined
}

export function getBotWebhookPreview(
  channel?: NotificationChannel | null,
): NotificationBotWebhookConfigPreview | undefined {
  if (!channel || (channel.type !== "wecom" && channel.type !== "dingtalk" && channel.type !== "feishu")) {
    return undefined
  }
  const rec = asRecord(channel.config_preview)
  if (rec && typeof rec.has_webhook_url === "boolean") {
    return rec as unknown as NotificationBotWebhookConfigPreview
  }
  return undefined
}

export function getServerChan3Preview(
  channel?: NotificationChannel | null,
): NotificationServerChan3ConfigPreview | undefined {
  if (!channel || channel.type !== "serverchan3") return undefined
  const rec = asRecord(channel.config_preview)
  if (rec && typeof rec.uid === "string") {
    return rec as unknown as NotificationServerChan3ConfigPreview
  }
  return undefined
}

export function initialConfigFromChannel(channel?: NotificationChannel | null): NotificationConfigState {
  const cfg = emptyNotificationConfig()
  if (!channel) return cfg

  switch (channel.type) {
    case "email": {
      const p = getEmailPreview(channel)
      if (p) {
        cfg.host = p.host ?? ""
        cfg.port = p.port ? String(p.port) : "465"
        cfg.username = p.username ?? ""
        cfg.from = p.from ?? ""
        cfg.to = (p.to ?? []).join(", ")
        cfg.use_tls = Boolean(p.use_tls)
      } else {
        cfg.port = ""
      }
      break
    }
    case "telegram": {
      const p = getTelegramPreview(channel)
      if (p) cfg.chat_id = p.chat_id ?? ""
      break
    }
    case "webhook": {
      const p = getWebhookPreview(channel)
      if (p) cfg.method = p.method || "POST"
      break
    }
    case "serverchan3": {
      const p = getServerChan3Preview(channel)
      if (p) cfg.serverchan3_uid = p.uid ?? ""
      break
    }
    default:
      break
  }
  return cfg
}

export function emailConfigChanged(
  cfg: NotificationConfigState,
  preview: NotificationEmailConfigPreview,
): boolean {
  if (cfg.password) return true
  if (cfg.host.trim() !== (preview.host ?? "").trim()) return true
  if (Number(cfg.port.trim()) !== preview.port) return true
  if (cfg.username.trim() !== (preview.username ?? "").trim()) return true
  if (cfg.from.trim() !== (preview.from ?? "").trim()) return true
  if (cfg.use_tls !== Boolean(preview.use_tls)) return true
  const curTo = splitEmailRecipients(cfg.to)
  const prevTo = (preview.to ?? []).map((s) => s.trim()).filter(Boolean)
  if (curTo.length !== prevTo.length) return true
  return curTo.some((addr, idx) => addr !== prevTo[idx])
}

export function hasNotificationConfigChanges(
  type: NotificationChannelType,
  cfg: NotificationConfigState,
  channel?: NotificationChannel | null,
): boolean {
  const isEdit = !!channel
  switch (type) {
    case "telegram": {
      const p = isEdit ? getTelegramPreview(channel) : undefined
      if (p) return !!cfg.bot_token.trim() || cfg.chat_id.trim() !== (p.chat_id ?? "").trim()
      return !!(cfg.bot_token.trim() || cfg.chat_id.trim())
    }
    case "webhook": {
      const p = isEdit ? getWebhookPreview(channel) : undefined
      if (p) {
        return (
          !!cfg.url.trim() ||
          (cfg.method || "POST") !== (p.method || "POST") ||
          !!cfg.headers.trim()
        )
      }
      return !!(cfg.url.trim() || cfg.headers.trim() || (cfg.method && cfg.method !== "POST"))
    }
    case "email": {
      const p = isEdit ? getEmailPreview(channel) : undefined
      if (p) return emailConfigChanged(cfg, p)
      return !!(
        cfg.host.trim() ||
        cfg.port.trim() ||
        cfg.username.trim() ||
        cfg.password ||
        cfg.from.trim() ||
        cfg.to.trim()
      )
    }
    case "serverchan3": {
      const p = isEdit ? getServerChan3Preview(channel) : undefined
      if (p) {
        return (
          cfg.serverchan3_uid.trim() !== (p.uid ?? "").trim() ||
          !!cfg.serverchan3_sendkey.trim()
        )
      }
      return !!(cfg.serverchan3_uid.trim() || cfg.serverchan3_sendkey.trim())
    }
    case "dingtalk":
    case "feishu":
      return !!(cfg.webhook_url.trim() || cfg.secret.trim())
    case "wecom":
      return !!cfg.webhook_url.trim()
  }
}

export function buildNotificationConfigPayload(
  type: NotificationChannelType,
  cfg: NotificationConfigState,
  channel?: NotificationChannel | null,
): string {
  const isEdit = !!channel

  switch (type) {
    case "telegram": {
      const botToken = cfg.bot_token.trim()
      const chatId = cfg.chat_id.trim()
      if (!isEdit && (!botToken || !chatId)) {
        throw new Error("请填写 Telegram Bot Token 和 Chat ID")
      }
      if (!chatId) throw new Error("请填写 Chat ID")
      const body: Record<string, unknown> = { chat_id: chatId }
      if (botToken) body.bot_token = botToken
      return JSON.stringify(body)
    }
    case "webhook": {
      const url = cfg.url.trim()
      if (!isEdit && !url) throw new Error("请填写 Webhook URL")
      const body: Record<string, unknown> = { method: cfg.method || "POST" }
      if (url) body.url = url
      if (cfg.headers.trim()) {
        const parsed = JSON.parse(cfg.headers)
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
          body.headers = parsed
        } else {
          throw new Error('headers 必须是 JSON 对象，例如 {"Authorization":"Bearer ..."}')
        }
      }
      return JSON.stringify(body)
    }
    case "email": {
      const emailPreview = isEdit ? getEmailPreview(channel) : undefined
      const host = cfg.host.trim()
      if (!host) throw new Error("请填写 SMTP 主机")
      const port = Number(cfg.port.trim())
      if (!Number.isInteger(port) || port < 1 || port > 65535) {
        throw new Error("端口必须是 1–65535 之间的整数")
      }
      const from = cfg.from.trim()
      if (!from) throw new Error("请填写发件人（From）")
      const to = splitEmailRecipients(cfg.to)
      if (to.length === 0) throw new Error("收件人至少一个")
      const username = cfg.username.trim()
      if (
        emailPreview?.has_password &&
        !cfg.password &&
        username !== "" &&
        (host.toLowerCase() !== emailPreview.host.trim().toLowerCase() ||
          username !== emailPreview.username.trim())
      ) {
        throw new Error("修改了 SMTP 主机或用户名，请重新填写密码 / API Key")
      }
      return JSON.stringify({
        host,
        port,
        username,
        password: cfg.password,
        from,
        to,
        use_tls: cfg.use_tls,
      })
    }
    case "wecom": {
      const webhookURL = cfg.webhook_url.trim()
      if (!isEdit && !webhookURL) throw new Error("请填写企业微信 Webhook URL")
      const body: Record<string, unknown> = {}
      if (webhookURL) body.webhook_url = webhookURL
      return JSON.stringify(body)
    }
    case "dingtalk":
    case "feishu": {
      const webhookURL = cfg.webhook_url.trim()
      const secret = cfg.secret.trim()
      if (!isEdit && !webhookURL) {
        throw new Error(`请填写${type === "dingtalk" ? "钉钉" : "飞书"} Webhook URL`)
      }
      const body: Record<string, unknown> = {}
      if (webhookURL) body.webhook_url = webhookURL
      if (secret) body.secret = secret
      return JSON.stringify(body)
    }
    case "serverchan3": {
      const preview = isEdit ? getServerChan3Preview(channel) : undefined
      const uid = cfg.serverchan3_uid.trim()
      const sendkey = cfg.serverchan3_sendkey.trim()
      if (!uid) throw new Error("请填写 Server酱³ UID")
      if (!isEdit && !sendkey) throw new Error("请填写 Server酱³ SendKey")
      if (
        preview?.has_sendkey &&
        !sendkey &&
        uid.toLowerCase() !== preview.uid.trim().toLowerCase()
      ) {
        throw new Error("修改了 Server酱³ UID，请重新填写 SendKey")
      }
      const body: Record<string, unknown> = { uid }
      if (sendkey) body.sendkey = sendkey
      return JSON.stringify(body)
    }
  }
}

export function formatChannelConfigSummary(channel: NotificationChannel): string | null {
  switch (channel.type) {
    case "email": {
      const p = getEmailPreview(channel)
      return p?.host ? `${p.host}:${p.port} (${p.use_tls ? "TLS" : "STARTTLS"})` : null
    }
    case "telegram": {
      const p = getTelegramPreview(channel)
      return p?.chat_id ? `Chat ${p.chat_id}` : null
    }
    case "webhook": {
      const p = getWebhookPreview(channel)
      if (!p?.url_host) return null
      const headerNote = p.has_headers ? ` · ${p.header_keys?.length ?? 0} 个 Header` : ""
      return `${p.method || "POST"} ${p.url_host}${headerNote}`
    }
    case "wecom":
    case "dingtalk":
    case "feishu": {
      const p = getBotWebhookPreview(channel)
      if (!p?.webhook_host) return null
      return p.has_secret ? `${p.webhook_host} · 已加签` : p.webhook_host
    }
    case "serverchan3": {
      const p = getServerChan3Preview(channel)
      return p?.uid ? `UID ${p.uid}` : null
    }
  }
}
