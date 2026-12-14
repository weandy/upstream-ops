import assert from "node:assert/strict"
import test from "node:test"
import type { MailBatchStatus, SiteOpsMailDraft } from "./site-ops-mail-types"

const { mailRequestId, mailPreviewDocument, mailPollDelay, activeMailBatch, matchesMailDraft, clearMailDraft,
  leaveMailDraft, audienceError, audienceEstimate, audienceAutoPreviewKey, positiveIds, byteLength, toggleValue,
  isEmptyCompletedMailBatch, canSubmitMailEstimate, mailGroupBadgeLabel,
  MAIL_TEMPLATE_VARIABLES, defaultMailCardDraft, buildCustomMailCardHTML, renderMailLivePreview,
  excludeAudienceUser, restoreAudienceUser, parseManualUserIds }: typeof import("./site-ops-mail-state") =
  await import(new URL("./site-ops-mail-state.ts", import.meta.url).href)

test("预览文档在服务端正文前应用固定 CSP，仅允许内联样式", () => {
  const body = '<p style="color:blue">站点</p>'
  const doc = mailPreviewDocument(body)
  const policy = "default-src 'none'; style-src 'unsafe-inline'; img-src 'none'; font-src 'none'; script-src 'none'; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'"
  assert.ok(doc.includes(`<meta http-equiv="Content-Security-Policy" content="${policy}"></head><body>${body}</body>`))
})

test("写操作使用小写 UUID v4 请求键", () => {
  const id = mailRequestId()
  assert.match(id, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
  assert.notEqual(id, mailRequestId())
})

test("活跃状态与终态分开，轮询按失败类型退避并在成功时恢复", () => {
  for (const status of ["preparing", "queued", "running", "cancelling"] as MailBatchStatus[]) assert.equal(activeMailBatch(status), true)
  for (const status of ["cancelled", "completed", "completed_with_errors", "failed"] as MailBatchStatus[]) assert.equal(activeMailBatch(status), false)
  assert.equal(mailPollDelay(0), 3000)
  assert.equal(mailPollDelay(1), 6000)
  assert.equal(mailPollDelay(2, 503), 12000)
  assert.equal(mailPollDelay(8, 500), 30000)
  assert.equal(mailPollDelay(1, 429, 49), 49000)
  assert.equal(mailPollDelay(2, 429, NaN), 12000)
  assert.equal(mailPollDelay(2, 403), null)
})

test("草稿只在站点和两个代际匹配时消费一次，旧回调无法清除新草稿", () => {
  const draft: SiteOpsMailDraft = { nonce: "first", instanceId: 3, generation: 4, credGen: 5, sourceLabel: "当前页已勾选 1 人", userIds: [7] }
  const scope = { generation: 4, cred_gen: 5 }
  assert.ok(matchesMailDraft(draft, 3, scope, null))
  assert.ok(!matchesMailDraft(draft, 3, scope, "first"))
  assert.ok(!matchesMailDraft(draft, 2, scope, null))
  assert.ok(!matchesMailDraft(draft, 3, { ...scope, generation: 5 }, null))
  assert.ok(!matchesMailDraft(draft, 3, { ...scope, cred_gen: 6 }, null))
  assert.ok(!matchesMailDraft(null, 3, scope, null))
  assert.equal(clearMailDraft(draft, "previous"), draft)
  assert.equal(clearMailDraft(draft, "first"), null)
})

test("离开脏草稿须确认，干净草稿直接放行", () => {
  assert.ok(leaveMailDraft(false, () => assert.fail("不应弹窗")))
  assert.ok(!leaveMailDraft(true, () => false))
  assert.ok(leaveMailDraft(true, () => true))
})

test("客户与分组校验去重、正整数和范围边界", () => {
  assert.deepEqual(positiveIds([3, 0, -1, NaN, 3, 5, 2.5, Infinity]), [3, 5])
  for (const [mode, field, max] of [["selected", "user_ids", 500], ["groups", "group_ids", 50]] as const) {
    const ids = Array.from({ length: max }, (_, i) => i + 1)
    assert.equal(audienceError({ mode, [field]: ids }), "")
    for (const bad of [[], [1, 1], [0], [1.5], [...ids, max + 1]]) assert.ok(audienceError({ mode, [field]: bad }))
  }
  assert.ok(audienceError({ mode: "segment" }))
  assert.equal(audienceError({ mode: "segment", tags: ["expiring_soon"] }), "")
  assert.equal(audienceError({ mode: "segment", activity_states: ["active"] }), "")
  assert.equal(audienceError({ mode: "all" }), "")
  assert.deepEqual(toggleValue([1, 2], 2), [1])
  assert.deepEqual(toggleValue([1], 2), [1, 2])
})

test("区别估算与完整干跑，计入重复和退订；模板大小按 UTF-8 字节", () => {
  const result = { recipient_count: 4, excluded_count: 3, duplicate_count: 2, suppressed_count: 1, samples: [], is_estimate: true }
  assert.equal(audienceEstimate(result), "预计 4 人，排除 3，重复 2，退订 1。")
  assert.match(audienceEstimate({ ...result, is_estimate: false }), /^干跑匹配 4 人/)
  assert.equal(byteLength("A中🙂"), 8)
  assert.equal(byteLength("中".repeat(8192)), 24576)
})

test("空批次判定、0 人干跑提交拦截与分组类型标签", () => {
  assert.equal(isEmptyCompletedMailBatch({ status: "completed", recipient_count: 0 }), true)
  assert.equal(isEmptyCompletedMailBatch({ status: "completed", recipient_count: 3 }), false)
  assert.equal(isEmptyCompletedMailBatch({ status: "preparing", recipient_count: 0 }), false)
  assert.equal(isEmptyCompletedMailBatch({ status: "failed", recipient_count: 0 }), false)

  assert.equal(canSubmitMailEstimate(undefined), true)
  assert.equal(canSubmitMailEstimate({ recipient_count: 0, excluded_count: 39, duplicate_count: 0, suppressed_count: 0, samples: [], is_estimate: false }), false)
  assert.equal(canSubmitMailEstimate({ recipient_count: 0, excluded_count: 500, duplicate_count: 0, suppressed_count: 0, samples: [], is_estimate: true }), true)
  assert.equal(canSubmitMailEstimate({ recipient_count: 4, excluded_count: 35, duplicate_count: 0, suppressed_count: 0, samples: [], is_estimate: false }), true)

  assert.equal(mailGroupBadgeLabel({ id: 10, name: "CHATGPT", subscription_type: "subscription", is_exclusive: true }), "订阅")
  assert.equal(mailGroupBadgeLabel({ id: 4, name: "OpenAI", subscription_type: "standard", is_exclusive: true }), "专属按量")
  assert.equal(mailGroupBadgeLabel({ id: 21, name: "DeepSeek", subscription_type: "standard", is_exclusive: false }), "公开按量")
  assert.equal(mailGroupBadgeLabel({ id: 99, name: "Legacy" }), "")
})

test("受众二次剔除校验、剔除恢复与手填 ID 解析", () => {
  assert.equal(audienceError({ mode: "groups", group_ids: [4], exclude_user_ids: [10, 20] }), "")
  assert.ok(audienceError({ mode: "groups", group_ids: [4], exclude_user_ids: [10, 10] }))
  assert.ok(audienceError({ mode: "all", exclude_user_ids: [0] }))
  const tooMany = Array.from({ length: 501 }, (_, i) => i + 1)
  assert.ok(audienceError({ mode: "all", exclude_user_ids: tooMany }))

  const afterExclude = excludeAudienceUser({ mode: "groups", group_ids: [4] }, 35)
  assert.deepEqual(afterExclude.exclude_user_ids, [35])
  const afterDup = excludeAudienceUser(afterExclude, 35)
  assert.deepEqual(afterDup.exclude_user_ids, [35])
  const afterRestore = restoreAudienceUser(afterDup, 35)
  assert.equal(afterRestore.exclude_user_ids, undefined)

  // 指定客户模式下，剔除直接从 user_ids 移除
  const selectedRemoved = excludeAudienceUser({ mode: "selected", user_ids: [1, 2, 3] }, 2)
  assert.deepEqual(selectedRemoved.user_ids, [1, 3])
  assert.equal(selectedRemoved.exclude_user_ids, undefined)

  assert.deepEqual(parseManualUserIds("#12, 34\n#12 56；abc -3 0"), [12, 34, 56])
})

test("可视化卡片 HTML 生成器转义特殊字符、保留动态变量并符合安全白名单", () => {
  assert.equal(MAIL_TEMPLATE_VARIABLES.length, 9)
  assert.ok(MAIL_TEMPLATE_VARIABLES.some((item) => item.key === "BalanceUSD" && item.label.includes("余额")))

  const draft = defaultMailCardDraft("announcement")
  draft.headline = "线路维护 <重要> & 升级"
  draft.body = "第一段：你好 {{.EmailMasked}}\n第二行补充\n\n第二段：余额 {{.BalanceUSD}}"
  draft.highlights = [
    { label: "维护窗口", value: "{{.TodayDate}} 02:00-02:30" },
    { label: "", value: "" },
  ]
  draft.ctaLabel = "进入控制台"
  draft.ctaUrl = "javascript:alert(1)"
  const html = buildCustomMailCardHTML(draft)

  assert.ok(html.includes("&lt;重要&gt; &amp; 升级"))
  assert.ok(html.includes("{{.EmailMasked}}"))
  assert.ok(html.includes("{{.BalanceUSD}}"))
  assert.ok(html.includes("第一段：你好 {{.EmailMasked}}<br/>第二行补充"))
  assert.ok(html.includes("维护窗口"))
  // 非法协议链接自动回退为 {{.SiteURL}}
  assert.ok(html.includes('href="{{.SiteURL}}"'))
  assert.ok(!html.includes("javascript:"))
  assert.ok(!html.includes("<script"))
  assert.ok(!html.includes("box-shadow"))
})

test("受众自动刷新键在条件无效时为空，规范化顺序并响应实质变更", () => {
  assert.equal(audienceAutoPreviewKey({ mode: "selected", user_ids: [] }), "")
  assert.equal(audienceAutoPreviewKey({ mode: "groups", group_ids: [] }), "")
  assert.equal(audienceAutoPreviewKey({ mode: "segment" }), "")

  const allKey = audienceAutoPreviewKey({ mode: "all" })
  assert.ok(allKey.length > 0)
  assert.notEqual(allKey, audienceAutoPreviewKey({ mode: "all", exclude_user_ids: [12] }))

  // 分组与排除顺序不同应生成相同的稳定键，避免无效重拉
  assert.equal(
    audienceAutoPreviewKey({ mode: "groups", group_ids: [10, 4], exclude_user_ids: [9, 2] }),
    audienceAutoPreviewKey({ mode: "groups", group_ids: [4, 10], exclude_user_ids: [2, 9] }),
  )
  assert.notEqual(
    audienceAutoPreviewKey({ mode: "groups", group_ids: [4, 10] }),
    audienceAutoPreviewKey({ mode: "groups", group_ids: [4] }),
  )

  assert.equal(
    audienceAutoPreviewKey({ mode: "segment", tags: ["expiring_soon", "cache_anomaly"], activity_states: ["low", "drop"] }),
    audienceAutoPreviewKey({ mode: "segment", tags: ["cache_anomaly", "expiring_soon"], activity_states: ["drop", "low"] }),
  )
})

test("前端实时预览替换全部模板变量、转义 HTML 并自动提取纯文本兼容版", () => {
  const draft = defaultMailCardDraft("renewal")
  const htmlBody = buildCustomMailCardHTML(draft)
  const preview = renderMailLivePreview({
    subject: "{{.SiteName}} 续费提醒（{{.PlanName}} · {{.BalanceUSD}}）",
    htmlBody,
    siteName: "Alpha <Lab> & Co",
    siteUrl: "https://panel.example.com",
    todayDate: "2026-12-14",
  })

  // 主题保持纯文本显示，不二次转义实体
  assert.equal(preview.subject, "Alpha <Lab> & Co 续费提醒（示例套餐 · $28.50）")
  // HTML 内的站点名必须做实体转义
  assert.ok(preview.preview_html.includes("Alpha &lt;Lab&gt; &amp; Co"))
  assert.ok(preview.preview_html.includes("demo@example.com"))
  assert.ok(preview.preview_html.includes("2026-12-14"))
  assert.ok(preview.preview_html.includes("U#1042"))
  assert.ok(!preview.preview_html.includes("{{."))
  // 未手填纯文本时自动从 HTML 提取可读文本
  assert.ok(preview.text.includes("Alpha <Lab> & Co"))
  assert.ok(preview.text.includes("demo@example.com"))
  assert.ok(!preview.text.includes("<table"))
  assert.ok(preview.used_vars.includes("SiteName"))
  assert.ok(preview.used_vars.includes("ExpiresDate"))
  assert.ok(preview.used_vars.includes("ExpiresInDays"))

  // 手填纯文本时应直接替换变量并保留自定义内容
  const customTextPreview = renderMailLivePreview({
    subject: "测试 {{.UserID}}",
    htmlBody: "<p>你好 {{.EmailMasked}}</p>",
    textBody: "纯文本通知：{{.UserID}} / {{.SiteURL}}",
    siteUrl: "https://panel.example.com",
    todayDate: "2026-12-14",
  })
  assert.equal(customTextPreview.text, "纯文本通知：U#1042 / https://panel.example.com")
})
