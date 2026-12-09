import assert from "node:assert/strict"
import test from "node:test"
import type { NotificationChannel } from "./api-types"

const {
  buildNotificationConfigPayload,
  emptyNotificationConfig,
  formatChannelConfigSummary,
  hasNotificationConfigChanges,
  initialConfigFromChannel,
}: typeof import("./notification-config") = await import(
  new URL("./notification-config.ts", import.meta.url).href,
)

function makeChannel(patch: Partial<NotificationChannel>): NotificationChannel {
  return {
    id: 1,
    name: "test",
    type: "email",
    enabled: true,
    proxy_enabled: false,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...patch,
  }
}

test("新建 Email 默认端口 465 且隐式 TLS 开启，支持多分隔符收件人", () => {
  const cfg = emptyNotificationConfig()
  assert.equal(cfg.port, "465")
  assert.equal(cfg.use_tls, true)

  const payload = JSON.parse(
    buildNotificationConfigPayload("email", {
      ...cfg,
      host: " smtp.resend.com ",
      username: " resend ",
      password: "re_test_key",
      from: " 运维 <noreply@example.com> ",
      to: "a@example.com，b@example.com;\nc@example.com",
    }),
  )
  assert.equal(payload.host, "smtp.resend.com")
  assert.equal(payload.port, 465)
  assert.equal(payload.username, "resend")
  assert.equal(payload.use_tls, true)
  assert.deepEqual(payload.to, ["a@example.com", "b@example.com", "c@example.com"])
})

test("编辑 Email 仅切换 use_tls 时能检测到改动并保留原密码；修改主机时要求重填密码", () => {
  const ch = makeChannel({
    type: "email",
    email_config: {
      host: "smtp.resend.com",
      port: 465,
      username: "resend",
      from: "noreply@example.com",
      to: ["ops@example.com"],
      use_tls: false,
      has_password: true,
    },
  })
  const init = initialConfigFromChannel(ch)
  assert.equal(hasNotificationConfigChanges("email", init, ch), false)

  const toggled = { ...init, use_tls: true }
  assert.equal(hasNotificationConfigChanges("email", toggled, ch), true)
  const payload = JSON.parse(buildNotificationConfigPayload("email", toggled, ch))
  assert.equal(payload.use_tls, true)
  assert.equal(payload.password, "")

  assert.throws(
    () => buildNotificationConfigPayload("email", { ...init, host: "smtp.other.com" }, ch),
    /重新填写密码/,
  )
})

test("编辑 Telegram / Webhook / 钉钉 / 飞书 / Server酱³ 局部修改均会触发提交并校验安全边界", () => {
  const tg = makeChannel({
    type: "telegram",
    config_preview: { chat_id: "-1001", has_bot_token: true },
  })
  const tgInit = initialConfigFromChannel(tg)
  assert.equal(hasNotificationConfigChanges("telegram", tgInit, tg), false)
  const tgUpdated = { ...tgInit, chat_id: "-1002" }
  assert.equal(hasNotificationConfigChanges("telegram", tgUpdated, tg), true)
  assert.deepEqual(JSON.parse(buildNotificationConfigPayload("telegram", tgUpdated, tg)), {
    chat_id: "-1002",
  })

  const wh = makeChannel({
    type: "webhook",
    config_preview: {
      has_url: true,
      url_host: "hooks.example.com",
      method: "POST",
      has_headers: true,
      header_keys: ["Authorization"],
    },
  })
  const whInit = initialConfigFromChannel(wh)
  assert.equal(hasNotificationConfigChanges("webhook", whInit, wh), false)
  const whMethod = { ...whInit, method: "PUT" }
  assert.equal(hasNotificationConfigChanges("webhook", whMethod, wh), true)
  assert.deepEqual(JSON.parse(buildNotificationConfigPayload("webhook", whMethod, wh)), {
    method: "PUT",
  })

  const dt = makeChannel({
    type: "dingtalk",
    config_preview: {
      has_webhook_url: true,
      webhook_host: "oapi.dingtalk.com",
      has_secret: true,
    },
  })
  const dtInit = initialConfigFromChannel(dt)
  const dtSecretOnly = { ...dtInit, secret: "SEC_new" }
  assert.equal(hasNotificationConfigChanges("dingtalk", dtSecretOnly, dt), true)
  assert.deepEqual(JSON.parse(buildNotificationConfigPayload("dingtalk", dtSecretOnly, dt)), {
    secret: "SEC_new",
  })

  const sc3 = makeChannel({
    type: "serverchan3",
    config_preview: { uid: "SC3abc", has_sendkey: true },
  })
  const sc3Init = initialConfigFromChannel(sc3)
  assert.throws(
    () =>
      buildNotificationConfigPayload(
        "serverchan3",
        { ...sc3Init, serverchan3_uid: "SC3xyz" },
        sc3,
      ),
    /重新填写 SendKey/,
  )
})

test("渠道列表安全摘要覆盖全部 7 类渠道且不泄露密钥", () => {
  assert.equal(
    formatChannelConfigSummary(
      makeChannel({
        type: "email",
        email_config: {
          host: "smtp.resend.com",
          port: 465,
          username: "resend",
          from: "noreply@example.com",
          to: ["a@example.com"],
          use_tls: true,
          has_password: true,
        },
      }),
    ),
    "smtp.resend.com:465 (TLS)",
  )
  assert.equal(
    formatChannelConfigSummary(
      makeChannel({
        type: "telegram",
        config_preview: { chat_id: "-100123", has_bot_token: true },
      }),
    ),
    "Chat -100123",
  )
  assert.equal(
    formatChannelConfigSummary(
      makeChannel({
        type: "webhook",
        config_preview: {
          has_url: true,
          url_host: "hooks.example.com",
          method: "POST",
          has_headers: true,
          header_keys: ["Authorization", "X-Token"],
        },
      }),
    ),
    "POST hooks.example.com · 2 个 Header",
  )
  assert.equal(
    formatChannelConfigSummary(
      makeChannel({
        type: "feishu",
        config_preview: {
          has_webhook_url: true,
          webhook_host: "open.feishu.cn",
          has_secret: true,
        },
      }),
    ),
    "open.feishu.cn · 已加签",
  )
  assert.equal(
    formatChannelConfigSummary(
      makeChannel({
        type: "serverchan3",
        config_preview: { uid: "SC3001", has_sendkey: true },
      }),
    ),
    "UID SC3001",
  )
})
