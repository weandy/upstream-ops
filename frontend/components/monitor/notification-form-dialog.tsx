"use client"

import { useEffect, useMemo, useState, type FormEvent } from "react"
import { ChevronsUpDown, Eye, EyeOff, Plus, Trash2 } from "lucide-react"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Button } from "@/components/ui/button"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { Checkbox } from "@/components/ui/checkbox"
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"
import { ScrollArea } from "@/components/ui/scroll-area"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { apiFetch } from "@/lib/api"
import {
  buildNotificationConfigPayload,
  emptyNotificationConfig,
  getBotWebhookPreview,
  getEmailPreview,
  getServerChan3Preview,
  getTelegramPreview,
  getWebhookPreview,
  hasNotificationConfigChanges,
  initialConfigFromChannel,
  type NotificationConfigState,
} from "@/lib/notification-config"
import { useTriggerRefresh } from "@/lib/refresh-context"
import { useChannels, useMultiChannelRates } from "@/lib/queries"
import { fetchSiteOpsInstances } from "@/lib/site-ops-api"
import type { SiteOpsInstanceView, SiteOpsSubscriptionConfig } from "@/lib/site-ops-types"
import type {
  NotificationChannel,
  NotificationChannelType,
  NotificationEvent,
} from "@/lib/api-types"

interface NotificationFormDialogProps {
  open: boolean
  onOpenChange: (v: boolean) => void
  channel?: NotificationChannel | null
}

type ConfigState = NotificationConfigState

interface SubRow {
  channel_ids: number[]
  event_mode: "all" | "custom"
  events: NotificationEvent[]
  mode: "all" | "groups"
  groups: string[]
}

interface FormState {
  name: string
  type: NotificationChannelType
  enabled: boolean
  proxy_enabled: boolean
  cfg: ConfigState
  subs: SubRow[]
  siteOps: SiteOpsSubscriptionConfig
}

const notificationEventOptions: Array<{ id: string; label: string; events: NotificationEvent[] }> = [
  { id: "balance_low", label: "余额不足", events: ["balance_low"] },
  { id: "rate_changed", label: "倍率变化", events: ["rate_changed"] },
  {
    id: "rate_group_changed",
    label: "分组变动",
    events: ["rate_structure_changed", "rate_added", "rate_removed"],
  },
  { id: "announcement", label: "上游公告", events: ["announcement"] },
  { id: "login_failed", label: "登录失败", events: ["login_failed"] },
  { id: "captcha_failed", label: "验证码失败", events: ["captcha_failed"] },
  { id: "monitor_failed", label: "采集失败", events: ["monitor_failed"] },
  {
    id: "subscription_notice",
    label: "订阅通知",
    events: [
      "subscription_daily_remaining_low",
      "subscription_weekly_remaining_low",
      "subscription_monthly_remaining_low",
      "subscription_expiring",
    ],
  },
  {
    id: "probe_liveness",
    label: "测活掉线/恢复",
    events: ["probe_down", "probe_recovered"],
  },
  {
    id: "intelligence_alert",
    label: "模型降智/探测异常",
    events: ["intelligence_suspected", "intelligence_error"],
  },
]

const allNotificationEvents = Array.from(
  new Set(notificationEventOptions.flatMap((option) => option.events)),
)

const rateEventSet = new Set<NotificationEvent>([
  "rate_changed",
  "rate_structure_changed",
  "rate_added",
  "rate_removed",
])

function hasRateEvents(row: SubRow) {
  return row.event_mode === "all" || row.events.some((event) => rateEventSet.has(event))
}

const siteOpsEventGroups: Array<{
  group: string
  items: Array<{ key: string; label: string }>
}> = [
  {
    group: "站点与基础设施",
    items: [
      { key: "site_offline", label: "站点离线 (site_offline)" },
      { key: "auth_invalid", label: "鉴权失效 (auth_invalid)" },
      { key: "infra_down", label: "DB / Redis 故障 (infra_down)" },
      { key: "resource_pressure", label: "主机资源压力 (resource_pressure)" },
      { key: "job_or_cache_unhealthy", label: "后台任务 / 缓存异常 (job_or_cache_unhealthy)" },
    ],
  },
  {
    group: "服务质量与容量",
    items: [
      { key: "group_pool_exhausted", label: "分组号池耗尽 (group_pool_exhausted)" },
      { key: "sla_degraded", label: "SLA 降级 (sla_degraded)" },
      { key: "concurrency_saturated", label: "并发饱和 (concurrency_saturated)" },
      { key: "high_switch_spike", label: "高频切号激增 (high_switch_spike)" },
    ],
  },
  {
    group: "账号池异常",
    items: [
      { key: "account_error_new", label: "新增报错账号 (account_error_new)" },
      { key: "account_rate_limit_wave", label: "账号限流波动 (account_rate_limit_wave)" },
    ],
  },
  {
    group: "恢复与周期日报",
    items: [
      { key: "recovery", label: "恢复通知 (recovery)" },
      { key: "daily_report", label: "每日运维简报 (daily_report)" },
    ],
  },
]

function emptySiteOpsSubscription(): SiteOpsSubscriptionConfig {
  return {
    enabled: false,
    instance_ids: [],
    events: [],
  }
}

function parseSiteOpsSubscriptions(raw?: string): SiteOpsSubscriptionConfig {
  if (!raw || !raw.trim()) return emptySiteOpsSubscription()
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return emptySiteOpsSubscription()
    }
    const obj = parsed as Record<string, unknown>
    if (obj.enabled !== true) {
      return emptySiteOpsSubscription()
    }
    const rawIds = Array.isArray(obj.instance_ids) ? obj.instance_ids : []
    const instanceIds = Array.from(
      new Set(
        rawIds
          .map((item) => {
            if (typeof item === "string") return item.trim()
            if (typeof item === "number" && Number.isInteger(item) && item > 0) {
              return String(item)
            }
            return ""
          })
          .filter(Boolean),
      ),
    )
    const rawEvents = Array.isArray(obj.events) ? obj.events : []
    const events = Array.from(
      new Set(
        rawEvents
          .map((item) => (typeof item === "string" ? item.trim() : ""))
          .filter(Boolean),
      ),
    )
    return {
      enabled: true,
      instance_ids: instanceIds,
      events,
    }
  } catch {
    return emptySiteOpsSubscription()
  }
}

function initialState(c?: NotificationChannel | null): FormState {
  let subs: SubRow[] = []
  if (c?.subscriptions) {
    try {
      // 宽松解析：兼容历史 channel_id 单值格式（旧数据由后端原样返回）
      const parsed = JSON.parse(c.subscriptions) as Array<Record<string, unknown>>
      subs = parsed.map((s) => {
        const ids = (s.channel_ids as number[] | undefined) ?? []
        const legacyId = s.channel_id as number | undefined
        const channel_ids =
          ids.length > 0 ? ids : legacyId != null ? [legacyId] : []
        const events = (s.events as NotificationEvent[] | undefined) ?? []
        return {
          channel_ids,
          event_mode: events.length > 0 ? "custom" : "all",
          events,
          mode: s.mode === "groups" ? "groups" : "all",
          groups: (s.groups as string[] | undefined) ?? [],
        }
      })
    } catch {
      subs = []
    }
  }
  return {
    name: c?.name ?? "",
    type: c?.type ?? "telegram",
    enabled: c?.enabled ?? true,
    proxy_enabled: c?.proxy_enabled ?? false,
    cfg: initialConfigFromChannel(c),
    subs,
    siteOps: parseSiteOpsSubscriptions(c?.site_ops_subscriptions),
  }
}

export function NotificationFormDialog({
  open,
  onOpenChange,
  channel,
}: NotificationFormDialogProps) {
  const [form, setForm] = useState<FormState>(() => initialState(channel))
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [siteOpsInstances, setSiteOpsInstances] = useState<SiteOpsInstanceView[]>([])
  const [siteOpsLoading, setSiteOpsLoading] = useState(false)
  const [siteOpsLoadFailed, setSiteOpsLoadFailed] = useState(false)
  const [siteOpsFetchedForOpen, setSiteOpsFetchedForOpen] = useState(false)
  const refresh = useTriggerRefresh()
  const channels = useChannels()

  useEffect(() => {
    if (open) {
      setForm(initialState(channel))
      setError(null)
      setSiteOpsLoadFailed(false)
      setSiteOpsFetchedForOpen(false)
    }
  }, [open, channel])

  useEffect(() => {
    if (!open || !form.siteOps.enabled || siteOpsFetchedForOpen) return
    let cancelled = false
    setSiteOpsLoading(true)
    setSiteOpsLoadFailed(false)
    fetchSiteOpsInstances()
      .then((list) => {
        if (cancelled) return
        setSiteOpsInstances(list ?? [])
        setSiteOpsFetchedForOpen(true)
      })
      .catch(() => {
        if (cancelled) return
        setSiteOpsInstances([])
        setSiteOpsLoadFailed(true)
        setSiteOpsFetchedForOpen(true)
      })
      .finally(() => {
        if (!cancelled) setSiteOpsLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [open, form.siteOps.enabled, siteOpsFetchedForOpen])

  const isEdit = !!channel

  function updateSiteOps(patch: Partial<SiteOpsSubscriptionConfig>) {
    setForm((f) => ({ ...f, siteOps: { ...f.siteOps, ...patch } }))
  }

  function updateCfg(patch: Partial<ConfigState>) {
    setForm((f) => ({ ...f, cfg: { ...f.cfg, ...patch } }))
  }

  function addSub() {
    setForm((f) => ({
      ...f,
      subs: [...f.subs, { channel_ids: [], event_mode: "all", events: [], mode: "all", groups: [] }],
    }))
  }

  function updateSub(idx: number, patch: Partial<SubRow>) {
    setForm((f) => {
      const next = f.subs.slice()
      next[idx] = { ...next[idx], ...patch }
      return { ...f, subs: next }
    })
  }

  function removeSub(idx: number) {
    setForm((f) => ({ ...f, subs: f.subs.filter((_, i) => i !== idx) }))
  }

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    setError(null)
    setSubmitting(true)
    try {
      // 校验订阅：未选上游的行禁止保存
      for (const s of form.subs) {
        if (s.channel_ids.length === 0) {
          throw new Error("订阅列表里有未选择上游的规则，请补全或删除")
        }
        if (s.event_mode === "custom" && s.events.length === 0) {
          throw new Error("指定事件模式下至少选择一个事件")
        }
      }

      if (form.siteOps.enabled) {
        if (form.siteOps.instance_ids.length === 0) {
          throw new Error("开启自有站点运维订阅后，请至少选择一个站点或勾选「全部自有站点 (*)」")
        }
        if (form.siteOps.events.length === 0) {
          throw new Error("开启自有站点运维订阅后，请至少选择一个事件或勾选「全部事件 (*)」")
        }
      }

      let configJSON = ""
      const requireConfig = !isEdit
      const hasConfigInput = hasNotificationConfigChanges(form.type, form.cfg, channel)

      if (requireConfig || hasConfigInput) {
        configJSON = buildNotificationConfigPayload(form.type, form.cfg, channel)
      }

      const subscriptions = JSON.stringify(
        form.subs.map((s) => {
          const rateEventsEnabled = hasRateEvents(s)
          const mode = rateEventsEnabled ? s.mode : "all"
          return {
            channel_ids: s.channel_ids,
            mode,
            groups: mode === "groups" ? s.groups : [],
            events: s.event_mode === "custom" ? s.events : [],
          }
        }),
      )

      const siteOpsSubscriptions = form.siteOps.enabled
        ? JSON.stringify({
            enabled: true,
            instance_ids: form.siteOps.instance_ids,
            events: form.siteOps.events,
          })
        : ""

      const body: Record<string, unknown> = {
        name: form.name,
        type: form.type,
        enabled: form.enabled,
        proxy_enabled: form.proxy_enabled,
        subscriptions,
        site_ops_subscriptions: siteOpsSubscriptions,
      }
      if (configJSON) body.config = configJSON

      if (isEdit) {
        await apiFetch(`/notifications/channels/${channel!.id}`, {
          method: "PUT",
          body: JSON.stringify(body),
        })
      } else {
        await apiFetch(`/notifications/channels`, {
          method: "POST",
          body: JSON.stringify(body),
        })
      }
      onOpenChange(false)
      refresh()
    } catch (e) {
      const err = e as Error
      setError(err.message || "保存失败")
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[90vh] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl">
        <DialogHeader className="shrink-0 border-b border-border px-6 py-4">
          <DialogTitle>{isEdit ? "编辑通知渠道" : "新增通知渠道"}</DialogTitle>
          <DialogDescription>
            订阅留空表示接收所有上游的所有事件（向后兼容）。配置好订阅后只会收到关心的事件。
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="flex min-h-0 flex-1 flex-col">
          <div className="flex-1 space-y-3 overflow-y-auto px-6 py-4">
          <div className="space-y-1.5">
            <Label htmlFor="notify-name">渠道名</Label>
            <Input
              id="notify-name"
              placeholder="例如：TG-运维群"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
              required
              disabled={submitting}
            />
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="notify-type">类型</Label>
            <Select
              value={form.type}
              onValueChange={(v) =>
                setForm({
                  ...form,
                  type: v as NotificationChannelType,
                  cfg: emptyNotificationConfig(),
                })
              }
              disabled={isEdit || submitting}
            >
              <SelectTrigger id="notify-type" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="telegram">Telegram</SelectItem>
                <SelectItem value="webhook">Webhook</SelectItem>
                <SelectItem value="email">Email</SelectItem>
                <SelectItem value="wecom">企业微信</SelectItem>
                <SelectItem value="dingtalk">钉钉</SelectItem>
                <SelectItem value="feishu">飞书</SelectItem>
                <SelectItem value="serverchan3">Server酱³</SelectItem>
              </SelectContent>
            </Select>
            {isEdit ? (
              <p className="text-[11px] text-muted-foreground">类型创建后不可修改</p>
            ) : null}
          </div>

          <ConfigFields
            type={form.type}
            cfg={form.cfg}
            updateCfg={updateCfg}
            disabled={submitting}
            isEdit={isEdit}
            channel={channel}
          />

          <div className="flex items-center justify-between rounded-lg border border-border px-3 py-2">
            <div>
              <p className="text-sm font-medium">启用</p>
              <p className="text-xs text-muted-foreground">关闭后调度器不会向此渠道推送</p>
            </div>
            <Switch
              checked={form.enabled}
              onCheckedChange={(v) => setForm({ ...form, enabled: v })}
              disabled={submitting}
            />
          </div>

          <div className="flex items-center justify-between rounded-lg border border-border px-3 py-2">
            <div>
              <p className="text-sm font-medium">启用代理 IP</p>
              <p className="text-xs text-muted-foreground">全局代理启用后，此通知渠道请求走系统代理配置</p>
            </div>
            <Switch
              checked={form.proxy_enabled}
              onCheckedChange={(v) => setForm({ ...form, proxy_enabled: v })}
              disabled={submitting}
            />
          </div>

          <div className="space-y-2 rounded-lg border border-border p-3">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-sm font-medium">订阅规则</p>
                <p className="text-[11px] text-muted-foreground">
                  留空 = 收到所有上游的所有事件；添加规则后只收命中的
                </p>
              </div>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 text-xs"
                onClick={addSub}
                disabled={submitting}
              >
                <Plus className="size-3" />
                添加
              </Button>
            </div>

            {form.subs.length === 0 ? (
              <p className="rounded border border-dashed border-border px-3 py-2 text-xs text-muted-foreground">
                暂无订阅，所有事件都会收到
              </p>
            ) : (
              <div className="space-y-2">
                {form.subs.map((row, idx) => (
                  <SubRowEditor
                    key={idx}
                    rowIndex={idx}
                    row={row}
                    channels={(channels.data ?? []).map((c) => ({ id: c.id, name: c.name }))}
                    onChange={(patch) => updateSub(idx, patch)}
                    onRemove={() => removeSub(idx)}
                    disabled={submitting}
                  />
                ))}
              </div>
            )}
          </div>

          <SiteOpsSubscriptionSection
            value={form.siteOps}
            instances={siteOpsInstances}
            loadingInstances={siteOpsLoading}
            loadFailed={siteOpsLoadFailed}
            disabled={submitting}
            onChange={updateSiteOps}
          />

          {error ? (
            <p className="text-sm text-destructive" role="alert">
              {error}
            </p>
          ) : null}
          </div>

          <DialogFooter className="shrink-0 border-t border-border px-6 py-3">
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={submitting}
            >
              取消
            </Button>
            <Button type="submit" disabled={submitting}>
              {submitting ? "保存中…" : "保存"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

interface SecretInputProps {
  id: string
  value: string
  placeholder?: string
  required?: boolean
  disabled?: boolean
  onChange: (value: string) => void
}

function SecretInput({ id, value, placeholder, required, disabled, onChange }: SecretInputProps) {
  const [visible, setVisible] = useState(false)
  return (
    <div className="relative">
      <Input
        id={id}
        type={visible ? "text" : "password"}
        className="pr-9"
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        required={required}
        disabled={disabled}
      />
      <button
        type="button"
        aria-label={visible ? "隐藏密钥" : "显示密钥"}
        onClick={() => setVisible((v) => !v)}
        disabled={disabled}
        className="absolute top-1/2 right-2.5 -translate-y-1/2 text-muted-foreground transition-colors hover:text-foreground disabled:opacity-50"
      >
        {visible ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
      </button>
    </div>
  )
}

interface ConfigFieldsProps {
  type: NotificationChannelType
  cfg: ConfigState
  updateCfg: (patch: Partial<ConfigState>) => void
  disabled: boolean
  isEdit: boolean
  channel?: NotificationChannel | null
}

function ConfigFields({ type, cfg, updateCfg, disabled, isEdit, channel }: ConfigFieldsProps) {
  const hint = isEdit ? (
    <p className="text-[11px] text-muted-foreground">编辑模式下留空保留原值</p>
  ) : null

  if (type === "telegram") {
    const tgPreview = isEdit ? getTelegramPreview(channel) : undefined
    return (
      <div className="space-y-2 rounded-lg border border-border p-3">
        <p className="text-xs font-medium text-muted-foreground">Telegram</p>
        <div className="space-y-1.5">
          <Label htmlFor="tg-token">Bot Token</Label>
          <SecretInput
            id="tg-token"
            placeholder={tgPreview?.has_bot_token ? "已保存，留空保留原 Token" : "123456:ABC-..."}
            value={cfg.bot_token}
            onChange={(bot_token) => updateCfg({ bot_token })}
            required={!isEdit}
            disabled={disabled}
          />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="tg-chat">Chat ID</Label>
          <Input
            id="tg-chat"
            placeholder="-1001234567890 或 @channelname"
            value={cfg.chat_id}
            onChange={(e) => updateCfg({ chat_id: e.target.value })}
            required={!isEdit || !!tgPreview}
            disabled={disabled}
          />
        </div>
        {isEdit && tgPreview ? (
          <p className="text-[11px] text-muted-foreground">
            已回显 Chat ID；仅修改 Chat ID 时 Bot Token 留空可保留原值。
          </p>
        ) : (
          hint
        )}
      </div>
    )
  }

  if (type === "webhook") {
    const whPreview = isEdit ? getWebhookPreview(channel) : undefined
    const replacingURL = isEdit && !!cfg.url.trim()
    return (
      <div className="space-y-2 rounded-lg border border-border p-3">
        <p className="text-xs font-medium text-muted-foreground">Webhook</p>
        <div className="space-y-1.5">
          <Label htmlFor="wh-url">URL</Label>
          <Input
            id="wh-url"
            placeholder={
              whPreview?.has_url
                ? `已保存（${whPreview.url_host}），留空保留原 URL`
                : "https://example.com/hook"
            }
            value={cfg.url}
            onChange={(e) => updateCfg({ url: e.target.value })}
            required={!isEdit}
            disabled={disabled}
          />
        </div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <div className="space-y-1.5">
            <Label htmlFor="wh-method">Method</Label>
            <Select
              value={cfg.method || "POST"}
              onValueChange={(v) => updateCfg({ method: v })}
              disabled={disabled}
            >
              <SelectTrigger id="wh-method">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="POST">POST</SelectItem>
                <SelectItem value="PUT">PUT</SelectItem>
                <SelectItem value="PATCH">PATCH</SelectItem>
                <SelectItem value="GET">GET</SelectItem>
                <SelectItem value="DELETE">DELETE</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-1.5 sm:col-span-2">
            <Label htmlFor="wh-headers">Headers (JSON, 可选)</Label>
            <Input
              id="wh-headers"
              placeholder={
                whPreview?.has_headers
                  ? `已保存：${whPreview.header_keys.join(", ")}（留空保留，填 {} 清空）`
                  : '{"Authorization":"Bearer xxx"}'
              }
              value={cfg.headers}
              onChange={(e) => updateCfg({ headers: e.target.value })}
              disabled={disabled}
            />
          </div>
        </div>
        {replacingURL && whPreview?.has_headers && !cfg.headers.trim() ? (
          <p className="text-[11px] text-amber-600 dark:text-amber-400">
            更换 Webhook URL 后原有 Headers 不会自动带到新目标；如需保留请重新填写 Headers JSON。
          </p>
        ) : isEdit && whPreview ? (
          <p className="text-[11px] text-muted-foreground">
            已回显请求方法{whPreview.has_headers ? `（含 ${whPreview.header_keys.length} 个 Header）` : ""}；URL / Headers 留空保留原值，Headers 填 {"{}"} 可清空。
          </p>
        ) : (
          hint
        )}
      </div>
    )
  }

  if (type === "email") {
    const emailPreview = isEdit ? getEmailPreview(channel) : undefined
    const isResend = cfg.host.trim().toLowerCase() === "smtp.resend.com"
    const hostOrUserChanged =
      isEdit &&
      !!emailPreview?.has_password &&
      (cfg.host.trim().toLowerCase() !== emailPreview.host.trim().toLowerCase() ||
        cfg.username.trim() !== emailPreview.username.trim())

    function handlePortChange(nextPort: string) {
      const trimmed = nextPort.trim()
      if (trimmed === "465" || trimmed === "2465") {
        updateCfg({ port: nextPort, use_tls: true })
      } else if (trimmed === "587" || trimmed === "2587" || trimmed === "25") {
        updateCfg({ port: nextPort, use_tls: false })
      } else {
        updateCfg({ port: nextPort })
      }
    }

    return (
      <div className="space-y-2 rounded-lg border border-border p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="text-xs font-medium text-muted-foreground">Email (SMTP)</p>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-6 px-2 text-[11px]"
              disabled={disabled}
              onClick={() =>
                updateCfg({
                  host: "smtp.resend.com",
                  port: "465",
                  username: "resend",
                  use_tls: true,
                })
              }
            >
              填入 Resend 预设
            </Button>
            {isResend ? (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                className="h-6 px-2 font-mono text-[11px]"
                disabled={disabled}
                onClick={() =>
                  updateCfg(
                    cfg.port.trim() === "587"
                      ? { port: "465", use_tls: true }
                      : { port: "587", use_tls: false },
                  )
                }
              >
                {cfg.port.trim() === "587" ? "切回 465 TLS" : "切换 587 STARTTLS"}
              </Button>
            ) : null}
          </div>
        </div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <div className="space-y-1.5 sm:col-span-2">
            <Label htmlFor="em-host">Host</Label>
            <Input
              id="em-host"
              placeholder="smtp.resend.com"
              value={cfg.host}
              onChange={(e) => updateCfg({ host: e.target.value })}
              required={!isEdit || !!emailPreview}
              disabled={disabled}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="em-port">Port</Label>
            <Input
              id="em-port"
              type="number"
              min={1}
              max={65535}
              placeholder="465"
              value={cfg.port}
              onChange={(e) => handlePortChange(e.target.value)}
              required={!isEdit || !!emailPreview}
              disabled={disabled}
            />
          </div>
        </div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="em-user">Username</Label>
            <Input
              id="em-user"
              placeholder={isResend ? "resend" : "无认证可留空"}
              value={cfg.username}
              onChange={(e) => updateCfg({ username: e.target.value })}
              disabled={disabled}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="em-pass">{isResend ? "Resend API Key" : "Password"}</Label>
            <SecretInput
              id="em-pass"
              placeholder={
                isEdit && emailPreview?.has_password && !hostOrUserChanged
                  ? "已保存，留空保留原密码"
                  : isResend
                    ? "re_xxxxxxxxxxxxxxxx"
                    : "SMTP 密码 / 授权码"
              }
              value={cfg.password}
              onChange={(password) => updateCfg({ password })}
              disabled={disabled}
            />
          </div>
        </div>
        {hostOrUserChanged && !cfg.password ? (
          <p className="text-[11px] text-amber-600 dark:text-amber-400">
            修改了 SMTP 主机或用户名，保存时需重新填写密码 / API Key。
          </p>
        ) : null}
        <div className="space-y-1.5">
          <Label htmlFor="em-from">From</Label>
          <Input
            id="em-from"
            placeholder="noreply@yourdomain.com 或 运维告警 <noreply@yourdomain.com>"
            value={cfg.from}
            onChange={(e) => updateCfg({ from: e.target.value })}
            required={!isEdit || !!emailPreview}
            disabled={disabled}
          />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="em-to">To（支持逗号、分号或换行分隔多个）</Label>
          <Input
            id="em-to"
            placeholder="a@example.com, b@example.com"
            value={cfg.to}
            onChange={(e) => updateCfg({ to: e.target.value })}
            required={!isEdit || !!emailPreview}
            disabled={disabled}
          />
        </div>
        <div className="flex items-center justify-between gap-2">
          <Label htmlFor="em-tls" className="text-sm font-normal">
            隐式 TLS（465 / 2465 开启；587 / 2587 走 STARTTLS 请关闭）
          </Label>
          <Switch
            id="em-tls"
            checked={cfg.use_tls}
            onCheckedChange={(v) => updateCfg({ use_tls: v })}
            disabled={disabled}
          />
        </div>
        {isEdit && emailPreview ? (
          <p className="text-[11px] text-muted-foreground">
            已回显当前非敏感配置；密码留空保留原值（仅修改主机或用户名时需重填）。
          </p>
        ) : (
          hint
        )}
      </div>
    )
  }

  if (type === "serverchan3") {
    const sc3Preview = isEdit ? getServerChan3Preview(channel) : undefined
    const uidChanged =
      isEdit &&
      !!sc3Preview?.has_sendkey &&
      cfg.serverchan3_uid.trim().toLowerCase() !== sc3Preview.uid.trim().toLowerCase()
    return (
      <div className="space-y-2 rounded-lg border border-border p-3">
        <p className="text-xs font-medium text-muted-foreground">Server酱³</p>
        <div className="space-y-1.5">
          <Label htmlFor="sc3-uid">UID</Label>
          <Input
            id="sc3-uid"
            placeholder="例如：SC3xxxx"
            value={cfg.serverchan3_uid}
            onChange={(e) => updateCfg({ serverchan3_uid: e.target.value })}
            required={!isEdit || !!sc3Preview}
            disabled={disabled}
          />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="sc3-sendkey">SendKey</Label>
          <SecretInput
            id="sc3-sendkey"
            placeholder={
              sc3Preview?.has_sendkey && !uidChanged
                ? "已保存，留空保留原 SendKey"
                : "填写 Server酱³ SendKey"
            }
            value={cfg.serverchan3_sendkey}
            onChange={(serverchan3_sendkey) => updateCfg({ serverchan3_sendkey })}
            required={!isEdit || uidChanged}
            disabled={disabled}
          />
        </div>
        {uidChanged && !cfg.serverchan3_sendkey.trim() ? (
          <p className="text-[11px] text-amber-600 dark:text-amber-400">
            修改了 UID，保存时需重新填写对应的 SendKey。
          </p>
        ) : isEdit && sc3Preview ? (
          <p className="text-[11px] text-muted-foreground">
            已回显 UID；SendKey 留空保留原值（修改 UID 时需重填）。
          </p>
        ) : (
          hint
        )}
      </div>
    )
  }

  // wecom / dingtalk / feishu
  const botPreview = isEdit ? getBotWebhookPreview(channel) : undefined
  const supportsSecret = type === "dingtalk" || type === "feishu"
  const replacingWebhook = isEdit && !!cfg.webhook_url.trim()
  return (
    <div className="space-y-2 rounded-lg border border-border p-3">
      <p className="text-xs font-medium text-muted-foreground">
        {type === "wecom" ? "企业微信" : type === "dingtalk" ? "钉钉" : "飞书"}
      </p>
      <div className="space-y-1.5">
        <Label htmlFor="wb-url">Webhook URL</Label>
        <Input
          id="wb-url"
          placeholder={
            botPreview?.has_webhook_url
              ? `已保存（${botPreview.webhook_host}），留空保留原 Webhook URL`
              : "https://..."
          }
          value={cfg.webhook_url}
          onChange={(e) => updateCfg({ webhook_url: e.target.value })}
          required={!isEdit}
          disabled={disabled}
        />
      </div>
      {supportsSecret ? (
        <div className="space-y-1.5">
          <Label htmlFor="wb-secret">Secret (可选, HMAC 签名)</Label>
          <SecretInput
            id="wb-secret"
            placeholder={
              botPreview?.has_secret && !replacingWebhook
                ? "已配置加签，留空保留原 Secret"
                : "未配置可留空"
            }
            value={cfg.secret}
            onChange={(secret) => updateCfg({ secret })}
            disabled={disabled}
          />
        </div>
      ) : null}
      {supportsSecret && replacingWebhook && botPreview?.has_secret && !cfg.secret.trim() ? (
        <p className="text-[11px] text-amber-600 dark:text-amber-400">
          更换 Webhook URL 后原加签 Secret 不会自动复用；若新机器人开启了加签，请一并填写 Secret。
        </p>
      ) : isEdit && botPreview ? (
        <p className="text-[11px] text-muted-foreground">
          已配置目标 {botPreview.webhook_host}
          {supportsSecret && botPreview.has_secret ? "（已加签）" : ""}；留空字段将保留原值。
        </p>
      ) : (
        hint
      )}
    </div>
  )
}

interface SubRowEditorProps {
  rowIndex: number
  row: SubRow
  channels: Array<{ id: number; name: string }>
  onChange: (patch: Partial<SubRow>) => void
  onRemove: () => void
  disabled: boolean
}

function SubRowEditor({ rowIndex, row, channels, onChange, onRemove, disabled }: SubRowEditorProps) {
  // 只有真正展开 "指定分组" 时才拉 rates，避免每行都打一次接口
  const showRateGroupFilter = hasRateEvents(row)
  const rateFetchIDs =
    showRateGroupFilter && row.mode === "groups" ? row.channel_ids : []
  const rates = useMultiChannelRates(rateFetchIDs)

  const channelNameMap = useMemo(() => {
    const map = new Map<number, string>()
    for (const c of channels) map.set(c.id, c.name)
    return map
  }, [channels])

  const groupsByChannel = useMemo(() => {
    const map = new Map<number, Set<string>>()
    for (const r of rates.data ?? []) {
      if (!map.has(r.channel_id)) map.set(r.channel_id, new Set())
      map.get(r.channel_id)!.add(r.model_name)
    }
    return Array.from(map.entries())
      .map(([channelId, groups]) => ({
        channelId,
        channelName: channelNameMap.get(channelId) ?? `渠道 ${channelId}`,
        groups: Array.from(groups).sort((a, b) => a.localeCompare(b)),
      }))
      .sort((a, b) => a.channelName.localeCompare(b.channelName))
  }, [rates.data, channelNameMap])

  const groupNames = useMemo(() => {
    const set = new Set<string>()
    for (const r of rates.data ?? []) set.add(r.model_name)
    return Array.from(set).sort((a, b) => a.localeCompare(b))
  }, [rates.data])
  const selectedGroupCount = groupNames.filter((name) => row.groups.includes(name)).length
  const allGroupsSelected = groupNames.length > 0 && selectedGroupCount === groupNames.length
  const someGroupsSelected = selectedGroupCount > 0 && !allGroupsSelected
  const allGroupsChecked = allGroupsSelected ? true : someGroupsSelected ? "indeterminate" : false
  const selectedEventCount = notificationEventOptions.filter((option) =>
    option.events.some((event) => row.events.includes(event)),
  ).length
  const allEventsSelected =
    allNotificationEvents.length > 0 &&
    allNotificationEvents.every((event) => row.events.includes(event))
  const someEventsSelected = row.events.length > 0 && !allEventsSelected
  const allEventsChecked = allEventsSelected ? true : someEventsSelected ? "indeterminate" : false

  function toggleGroup(name: string, checked: boolean) {
    const next = checked
      ? Array.from(new Set([...row.groups, name]))
      : row.groups.filter((g) => g !== name)
    onChange({ groups: next })
  }

  function eventOptionChecked(events: NotificationEvent[]) {
    const matched = events.filter((event) => row.events.includes(event)).length
    if (matched === events.length) return true
    if (matched > 0) return "indeterminate"
    return false
  }

  function toggleEventOption(events: NotificationEvent[], checked: boolean) {
    const eventSet = new Set(events)
    const next = checked
      ? Array.from(new Set([...row.events, ...events]))
      : row.events.filter((item) => !eventSet.has(item))
    onChange({ events: next })
  }

  const selectedChannelCount = row.channel_ids.length
  const allChannelsSelected =
    channels.length > 0 && selectedChannelCount === channels.length
  const someChannelsSelected = selectedChannelCount > 0 && !allChannelsSelected
  const allChannelsChecked = allChannelsSelected ? true : someChannelsSelected ? "indeterminate" : false

  function toggleChannel(id: number, checked: boolean) {
    const next = checked
      ? Array.from(new Set([...row.channel_ids, id]))
      : row.channel_ids.filter((c) => c !== id)
    onChange({ channel_ids: next })
  }

  return (
    <div className="space-y-2 rounded-md border border-border p-2.5">
      <div className="space-y-1.5">
        <div className="flex items-center justify-between gap-2 text-xs">
          <span className="font-medium">选择渠道</span>
          <div className="flex items-center gap-1">
            <span className="text-[11px] text-muted-foreground">
              已选 {selectedChannelCount}/{channels.length}
            </span>
            <Button
              type="button"
              size="icon"
              variant="ghost"
              className="h-7 w-7 text-destructive hover:bg-destructive/10 hover:text-destructive"
              onClick={onRemove}
              disabled={disabled}
            >
              <Trash2 className="size-3.5" />
            </Button>
          </div>
        </div>
        {channels.length === 0 ? (
          <p className="text-[11px] text-muted-foreground">暂无可选上游渠道</p>
        ) : (
          <Popover>
            <PopoverTrigger asChild>
              <Button
                type="button"
                variant="outline"
                role="combobox"
                className="h-8 w-full justify-between text-xs font-normal"
                disabled={disabled}
              >
                <span className="truncate">
                  {selectedChannelCount === 0
                    ? "请选择渠道"
                    : selectedChannelCount === channels.length
                      ? "全部渠道"
                      : `已选 ${selectedChannelCount} 个渠道`}
                </span>
                <ChevronsUpDown className="ml-2 size-3.5 shrink-0 opacity-50" />
              </Button>
            </PopoverTrigger>
            <PopoverContent className="w-[var(--radix-popover-trigger-width)] p-0" align="start">
              <ScrollArea className="max-h-[min(320px,var(--radix-popover-content-available-height))]">
                <div className="space-y-1 p-2">
                  <label className="flex cursor-pointer items-center gap-1.5 rounded px-2 py-1 text-xs hover:bg-accent">
                    <Checkbox
                      checked={allChannelsChecked}
                      onCheckedChange={(v) =>
                        onChange({ channel_ids: v === true ? channels.map((c) => c.id) : [] })
                      }
                      disabled={disabled}
                    />
                    <span className="font-medium">全选</span>
                  </label>
                  <div className="h-px bg-border" />
                  {channels.map((c) => {
                    const id = `ch-${rowIndex}-${c.id}`
                    const checked = row.channel_ids.includes(c.id)
                    return (
                      <label
                        key={c.id}
                        htmlFor={id}
                        className="flex cursor-pointer items-center gap-1.5 rounded px-2 py-1 text-xs hover:bg-accent"
                      >
                        <Checkbox
                          id={id}
                          checked={checked}
                          onCheckedChange={(v) => toggleChannel(c.id, !!v)}
                          disabled={disabled}
                        />
                        <span className="truncate">{c.name}</span>
                      </label>
                    )
                  })}
                </div>
              </ScrollArea>
            </PopoverContent>
          </Popover>
        )}
      </div>

      <RadioGroup
        value={row.event_mode}
        onValueChange={(v) => {
          const eventMode = v as "all" | "custom"
          onChange({ event_mode: eventMode, events: eventMode === "all" ? [] : row.events })
        }}
        className="flex flex-wrap gap-4"
        disabled={disabled}
      >
        <div className="flex items-center gap-1.5">
          <RadioGroupItem value="all" id={`event-all-${rowIndex}`} />
          <Label
            htmlFor={`event-all-${rowIndex}`}
            className="text-xs font-normal"
          >
            全部事件
          </Label>
        </div>
        <div className="flex items-center gap-1.5">
          <RadioGroupItem value="custom" id={`event-custom-${rowIndex}`} />
          <Label
            htmlFor={`event-custom-${rowIndex}`}
            className="text-xs font-normal"
          >
            指定事件
          </Label>
        </div>
      </RadioGroup>

      {row.event_mode === "custom" ? (
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2 text-xs">
            <label className="flex cursor-pointer items-center gap-1.5">
              <Checkbox
                checked={allEventsChecked}
                onCheckedChange={(v) =>
                  onChange({
                    events: v === true ? allNotificationEvents : [],
                  })
                }
                disabled={disabled}
              />
              <span>全选事件</span>
            </label>
            <span className="text-[11px] text-muted-foreground">
              已选 {selectedEventCount}/{notificationEventOptions.length}
            </span>
          </div>
          <ScrollArea className="max-h-56 rounded border border-border bg-muted/30">
            <div className="grid grid-cols-1 gap-1.5 p-2 sm:grid-cols-2">
              {notificationEventOptions.map((option) => {
                const id = `event-${rowIndex}-${option.id}`
                const checked = eventOptionChecked(option.events)
                return (
                  <label
                    key={option.id}
                    htmlFor={id}
                    className="flex cursor-pointer items-center gap-1.5 text-xs"
                  >
                    <Checkbox
                      id={id}
                      checked={checked}
                      onCheckedChange={(v) => toggleEventOption(option.events, v === true)}
                      disabled={disabled}
                    />
                    <span className="truncate">{option.label}</span>
                  </label>
                )
              })}
            </div>
          </ScrollArea>
        </div>
      ) : null}

      {showRateGroupFilter ? (
        <div className="space-y-1.5">
          <p className="text-xs font-medium text-muted-foreground">倍率分组</p>
          <RadioGroup
            value={row.mode}
            onValueChange={(v) => onChange({ mode: v as "all" | "groups", groups: [] })}
            className="flex flex-wrap gap-4"
            disabled={disabled}
          >
            <div className="flex items-center gap-1.5">
              <RadioGroupItem value="all" id={`mode-all-${rowIndex}`} />
              <Label htmlFor={`mode-all-${rowIndex}`} className="text-xs font-normal">
                所有分组
              </Label>
            </div>
            <div className="flex items-center gap-1.5">
              <RadioGroupItem value="groups" id={`mode-grp-${rowIndex}`} />
              <Label htmlFor={`mode-grp-${rowIndex}`} className="text-xs font-normal">
                指定分组
              </Label>
            </div>
          </RadioGroup>
        </div>
      ) : null}

      {showRateGroupFilter && row.mode === "groups" ? (
        <div className="space-y-1.5">
          {row.channel_ids.length === 0 ? (
            <p className="text-[11px] text-muted-foreground">请先选择上游</p>
          ) : rates.loading ? (
            <p className="text-[11px] text-muted-foreground">加载分组…</p>
          ) : groupNames.length === 0 ? (
            <p className="text-[11px] text-muted-foreground">
              所选上游暂未采集到分组数据，先去渠道页"手动刷新倍率"
            </p>
          ) : (
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 text-xs">
                <label className="flex cursor-pointer items-center gap-1.5">
                  <Checkbox
                    checked={allGroupsChecked}
                    onCheckedChange={(v) => onChange({ groups: v === true ? groupNames : [] })}
                    disabled={disabled}
                  />
                  <span>全选</span>
                </label>
                <span className="text-[11px] text-muted-foreground">
                  已选 {selectedGroupCount}/{groupNames.length}
                </span>
              </div>
              <ScrollArea className="max-h-64 rounded border border-border bg-muted/30">
                <div className="space-y-2 p-2">
                  {groupsByChannel.map(({ channelId, channelName, groups }) => (
                    <div key={channelId} className="space-y-1">
                      <p className="text-[11px] font-medium text-muted-foreground px-1">
                        {channelName}
                      </p>
                      <div className="grid grid-cols-1 gap-1 sm:grid-cols-2">
                        {groups.map((name) => {
                          const id = `grp-${rowIndex}-${channelId}-${name}`
                          const checked = row.groups.includes(name)
                          return (
                            <label
                              key={name}
                              htmlFor={id}
                              className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 text-xs hover:bg-accent/50"
                            >
                              <Checkbox
                                id={id}
                                checked={checked}
                                onCheckedChange={(v) => toggleGroup(name, !!v)}
                                disabled={disabled}
                              />
                              <span className="truncate">{name}</span>
                            </label>
                          )
                        })}
                      </div>
                    </div>
                  ))}
                </div>
              </ScrollArea>
            </div>
          )}
          {row.mode === "groups" && row.groups.length === 0 && row.channel_ids.length > 0 ? (
            <p className="text-[11px] text-warning">未勾选任何分组，倍率类事件不会命中</p>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

interface SiteOpsSubscriptionSectionProps {
  value: SiteOpsSubscriptionConfig
  instances: SiteOpsInstanceView[]
  loadingInstances: boolean
  loadFailed: boolean
  disabled: boolean
  onChange: (patch: Partial<SiteOpsSubscriptionConfig>) => void
}

function SiteOpsSubscriptionSection({
  value,
  instances,
  loadingInstances,
  loadFailed,
  disabled,
  onChange,
}: SiteOpsSubscriptionSectionProps) {
  const allInstancesSelected = value.instance_ids.includes("*")
  const allEventsSelected = value.events.includes("*")

  const knownInstanceIds = useMemo(
    () => new Set(instances.map((inst) => String(inst.id))),
    [instances],
  )
  const extraInstanceIds = useMemo(
    () => value.instance_ids.filter((id) => id !== "*" && !knownInstanceIds.has(id)),
    [value.instance_ids, knownInstanceIds],
  )

  function toggleAllInstances(checked: boolean) {
    onChange({ instance_ids: checked ? ["*"] : [] })
  }

  function toggleInstanceId(idStr: string, checked: boolean) {
    const base = value.instance_ids.filter((item) => item !== "*")
    const next = checked
      ? Array.from(new Set([...base, idStr]))
      : base.filter((item) => item !== idStr)
    onChange({ instance_ids: next })
  }

  function toggleAllEvents(checked: boolean) {
    onChange({ events: checked ? ["*"] : [] })
  }

  function toggleEventKey(eventKey: string, checked: boolean) {
    const base = value.events.filter((item) => item !== "*")
    const next = checked
      ? Array.from(new Set([...base, eventKey]))
      : base.filter((item) => item !== eventKey)
    onChange({ events: next })
  }

  return (
    <div className="space-y-3 rounded-lg border border-border p-3">
      <div className="flex items-start justify-between gap-3">
        <div>
          <p className="text-sm font-medium">自有站点运维订阅（默认关闭 · 零广播）</p>
          <p className="text-[11px] text-muted-foreground">
            老渠道与未开启此项的渠道一律不会收到自有站点运维告警与日报
          </p>
        </div>
        <Switch
          checked={value.enabled}
          onCheckedChange={(checked) => onChange({ enabled: checked })}
          disabled={disabled}
          aria-label="开启自有站点运维订阅"
        />
      </div>

      {value.enabled ? (
        <div className="space-y-3 border-t border-border pt-3">
          {/* 订阅站点 */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="font-medium">订阅站点</span>
              <span className="text-[11px] text-muted-foreground">
                {allInstancesSelected
                  ? "已选全部自有站点 (*)"
                  : `已选 ${value.instance_ids.length} 个站点`}
              </span>
            </div>

            <label className="flex cursor-pointer items-center gap-1.5 rounded border border-border bg-muted/30 px-2.5 py-1.5 text-xs">
              <Checkbox
                checked={allInstancesSelected}
                onCheckedChange={(v) => toggleAllInstances(v === true)}
                disabled={disabled}
              />
              <span className="font-medium">全部自有站点 (*)</span>
            </label>

            {!allInstancesSelected ? (
              <div className="space-y-1.5 rounded border border-border bg-muted/20 p-2">
                {loadingInstances ? (
                  <p className="text-[11px] text-muted-foreground">正在加载自有站点列表…</p>
                ) : loadFailed ? (
                  <p className="text-[11px] text-muted-foreground">
                    无法拉取自有站点列表（可能未开启鉴权或服务暂不可用），可直接勾选上方「全部自有站点 (*)」。
                  </p>
                ) : instances.length === 0 && extraInstanceIds.length === 0 ? (
                  <p className="text-[11px] text-muted-foreground">
                    暂无已配置的自有站点，可先勾选上方「全部自有站点 (*)」。
                  </p>
                ) : (
                  <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                    {instances.map((inst) => {
                      const idStr = String(inst.id)
                      const fieldId = `siteops-inst-${idStr}`
                      const checked = value.instance_ids.includes(idStr)
                      return (
                        <label
                          key={idStr}
                          htmlFor={fieldId}
                          className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 text-xs hover:bg-accent/50"
                        >
                          <Checkbox
                            id={fieldId}
                            checked={checked}
                            onCheckedChange={(v) => toggleInstanceId(idStr, v === true)}
                            disabled={disabled}
                          />
                          <span className="truncate">
                            {inst.name}{" "}
                            <span className="font-mono text-[11px] text-muted-foreground">
                              #{inst.id}
                            </span>
                          </span>
                        </label>
                      )
                    })}
                    {extraInstanceIds.map((idStr) => {
                      const fieldId = `siteops-inst-extra-${idStr}`
                      return (
                        <label
                          key={idStr}
                          htmlFor={fieldId}
                          className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 text-xs hover:bg-accent/50"
                        >
                          <Checkbox
                            id={fieldId}
                            checked
                            onCheckedChange={(v) => toggleInstanceId(idStr, v === true)}
                            disabled={disabled}
                          />
                          <span className="truncate text-muted-foreground">
                            站点 #{idStr}（未在当前列表）
                          </span>
                        </label>
                      )
                    })}
                  </div>
                )}
              </div>
            ) : null}
          </div>

          {/* 订阅事件 */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="font-medium">订阅事件</span>
              <span className="text-[11px] text-muted-foreground">
                {allEventsSelected ? "已选全部事件 (*)" : `已选 ${value.events.length} 项事件`}
              </span>
            </div>

            <label className="flex cursor-pointer items-center gap-1.5 rounded border border-border bg-muted/30 px-2.5 py-1.5 text-xs">
              <Checkbox
                checked={allEventsSelected}
                onCheckedChange={(v) => toggleAllEvents(v === true)}
                disabled={disabled}
              />
              <span className="font-medium">全部事件 (*)</span>
            </label>

            {!allEventsSelected ? (
              <ScrollArea className="max-h-60 rounded border border-border bg-muted/20">
                <div className="space-y-2.5 p-2.5">
                  {siteOpsEventGroups.map((group) => (
                    <div key={group.group} className="space-y-1">
                      <p className="text-[11px] font-medium text-muted-foreground">
                        {group.group}
                      </p>
                      <div className="grid grid-cols-1 gap-1 sm:grid-cols-2">
                        {group.items.map((item) => {
                          const fieldId = `siteops-event-${item.key}`
                          const checked = value.events.includes(item.key)
                          return (
                            <label
                              key={item.key}
                              htmlFor={fieldId}
                              className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 text-xs hover:bg-accent/50"
                            >
                              <Checkbox
                                id={fieldId}
                                checked={checked}
                                onCheckedChange={(v) => toggleEventKey(item.key, v === true)}
                                disabled={disabled}
                              />
                              <span className="truncate">{item.label}</span>
                            </label>
                          )
                        })}
                      </div>
                    </div>
                  ))}
                </div>
              </ScrollArea>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  )
}
