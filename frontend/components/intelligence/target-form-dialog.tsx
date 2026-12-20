import { useEffect, useRef, useState, type FormEvent } from "react"
import { toast } from "sonner"
import { KeyRound, Loader2 } from "lucide-react"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import { TagsInput } from "@/components/ui/tags-input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { apiFetch } from "@/lib/api"
import type { ProbeConnection } from "@/lib/intelligence-connection-types"
import { useChannels } from "@/lib/queries"
import { effectiveMultiplier, formatMultiplierBadge } from "@/lib/target-pricing"
import type {
  ChannelAPIKeyGroup,
  ProbeAPIKeySource,
  ProbeAuthStyle,
  ProbeFamily,
  ProbeProtocol,
  ProbeSourceKind,
  ProbeTarget,
  ProbeTargetInput,
} from "@/lib/api-types"
import { FAMILY_META, PROTOCOL_LABELS } from "@/components/intelligence/shared"

type TargetFormDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
} & ({
  target?: ProbeTarget | null
  onSaved: (target: ProbeTarget) => void
  connection?: never
  onConnectionSaved?: never
} | {
  connection: ProbeConnection | null
  onConnectionSaved: (connection: ProbeConnection) => void
  target?: never
  onSaved?: never
})

interface FormState {
  name: string
  slug: string
  family: ProbeFamily
  source_kind: ProbeSourceKind
  channel_id: string
  source_group_id: string
  source_group_name: string
  base_url: string
  api_key_source: ProbeAPIKeySource
  api_key: string
  protocol: ProbeProtocol
  auth_style: ProbeAuthStyle
  proxy_enabled: boolean
  user_agent: string
  extra_headers_json: string
  sort_order: string
  enabled: boolean
  embed_visible: boolean
  price_multiplier: string
  recharge_rate: string
  recharge_rate_mode: "auto" | "manual"
  tags: string[]
  tag_input: string
  notes: string
}

function normalizeTags(tags: string[]) {
  return [...new Set(tags.map((tag) => tag.trim()).filter(Boolean))]
}

function initialForm(t?: Partial<ProbeTarget> | null): FormState {
  if (!t) {
    return {
      name: "",
      slug: "",
      family: "other",
      source_kind: "direct",
      channel_id: "",
      source_group_id: "",
      source_group_name: "",
      base_url: "",
      api_key_source: "manual",
      api_key: "",
      protocol: "openai_chat",
      auth_style: "bearer",
      proxy_enabled: false,
      user_agent: "",
      extra_headers_json: "",
      sort_order: "0",
      enabled: true,
      embed_visible: false,
      price_multiplier: "",
      recharge_rate: "1",
      recharge_rate_mode: "auto",
      tags: [],
      tag_input: "",
      notes: "",
    }
  }
  return {
    name: t.name || "",
    slug: t.slug || "",
    family: t.family || "other",
    source_kind: t.source_kind || "direct",
    channel_id: t.channel_id ? String(t.channel_id) : "",
    source_group_id:
      t.source_group_id != null ? String(t.source_group_id) : "",
    source_group_name: t.source_group_name || "",
    base_url: t.base_url || "",
    api_key_source: t.api_key_source || "manual",
    api_key: "",
    protocol: t.protocol || "openai_chat",
    auth_style: t.auth_style || "bearer",
    proxy_enabled: Boolean(t.proxy_enabled),
    user_agent: t.user_agent || "",
    extra_headers_json: t.extra_headers_json || "",
    sort_order: String(t.sort_order ?? 0),
    enabled: Boolean(t.enabled),
    embed_visible: Boolean(t.embed_visible),
    price_multiplier: t.price_multiplier ? String(t.price_multiplier) : "",
    recharge_rate: String(t.recharge_rate && t.recharge_rate > 0 ? t.recharge_rate : 1),
    recharge_rate_mode: t.recharge_rate_mode ?? "auto",
    tags: t.tags ?? [],
    tag_input: "",
    notes: t.notes || "",
  }
}

const USER_AGENT_PRESETS: Array<{ label: string; value: string }> = [
  { label: "默认", value: "" },
  {
    label: "Codex CLI",
    value: "codex_cli_rs/0.163.0 (Windows 11; x86_64) WindowsTerminal",
  },
  {
    label: "Claude Code",
    value: "claude-cli/2.1.161 (external, cli)",
  },
]

export function TargetFormDialog({
  open,
  onOpenChange,
  target,
  onSaved,
  connection,
  onConnectionSaved,
}: TargetFormDialogProps) {
  const source = connection ?? target
  const isEdit = Boolean(source)
  const connectionMode = Boolean(onConnectionSaved)
  const shared = Boolean(target?.connection_id)
  const channels = useChannels()
  const [form, setForm] = useState<FormState>(() => initialForm(source))
  const [groups, setGroups] = useState<ChannelAPIKeyGroup[]>([])
  const [loadingGroups, setLoadingGroups] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [ensuringKey, setEnsuringKey] = useState(false)
  const [keyHint, setKeyHint] = useState(source?.api_key_hint || "")
  const [error, setError] = useState<string | null>(null)
  const [fetchingRate, setFetchingRate] = useState(false)
  const rateRequest = useRef<AbortController | null>(null)
  const channel = form.source_kind === "channel"
    ? channels.data?.find((c) => c.id === Number(form.channel_id))
    : undefined
  const rateBaseURL = form.base_url.trim() || channel?.site_url || ""
  const multiplier = effectiveMultiplier(Number(form.price_multiplier), Number(form.recharge_rate))

  useEffect(() => {
    setFetchingRate(false)
    return () => rateRequest.current?.abort()
  }, [open, target, rateBaseURL, form.proxy_enabled])

  useEffect(() => {
    if (open) {
      setForm(initialForm(source))
      setKeyHint(source?.api_key_hint || "")
      setError(null)
    }
  }, [open, source])

  // 选中监控渠道时尝试拉取上游分组供快速选择。
  useEffect(() => {
    if (!open || shared || form.source_kind !== "channel" || !form.channel_id) {
      setGroups([])
      return
    }
    let cancelled = false
    setLoadingGroups(true)
    apiFetch<ChannelAPIKeyGroup[]>(`/channels/${form.channel_id}/api-keys/groups`)
      .then((res) => {
        if (!cancelled) setGroups(Array.isArray(res) ? res : [])
      })
      .catch(() => {
        if (!cancelled) setGroups([])
      })
      .finally(() => {
        if (!cancelled) setLoadingGroups(false)
      })
    return () => {
      cancelled = true
    }
  }, [open, shared, form.source_kind, form.channel_id])

  async function fetchRate(mode: FormState["recharge_rate_mode"]) {
    rateRequest.current?.abort()
    const controller = new AbortController()
    rateRequest.current = controller
    const previous = mode === "auto" ? target?.recharge_rate : Number(form.recharge_rate)
    const fallback = previous && previous > 0 ? previous : 1
    setForm((prev) => ({ ...prev, recharge_rate_mode: mode, recharge_rate: String(fallback) }))
    if (!rateBaseURL) {
      toast.info("请先填写 Base URL 或选择监控渠道")
      return
    }
    setFetchingRate(true)
    try {
      const result = await apiFetch<{ found: boolean; rate: number }>(
        "/intelligence/targets/detect-recharge-rate",
        {
          method: "POST",
          signal: controller.signal,
          body: JSON.stringify(shared ? { target_id: target?.id } : { base_url: rateBaseURL, proxy_enabled: form.proxy_enabled }),
        },
      )
      if (controller.signal.aborted) return
      if (!result.found) {
        toast.info(`上游未提供有效汇率，沿用 ${fallback}`)
        return
      }
      setForm((prev) => ({ ...prev, recharge_rate: String(result.rate) }))
      toast.success(`最新充值汇率为 ${result.rate}`)
    } catch (err) {
      if (!controller.signal.aborted) toast.error(err instanceof Error ? err.message : "拉取汇率失败")
    } finally {
      if (!controller.signal.aborted) setFetchingRate(false)
    }
  }

  function setManualRate(value: string) {
    rateRequest.current?.abort()
    setFetchingRate(false)
    setForm({ ...form, recharge_rate_mode: "manual", recharge_rate: value })
  }

  async function handleDetach() {
    if (!target) return
    setSubmitting(true)
    try {
      const saved = await apiFetch<ProbeTarget>(
        `/intelligence/targets/${target.id}/detach-connection`,
        { method: "POST" },
      )
      onSaved(saved)
      onOpenChange(false)
      toast.success("已解除共享连接，当前凭据已保存到目标")
    } catch (err) {
      setError(err instanceof Error ? err.message : "解除共享连接失败")
    } finally {
      setSubmitting(false)
    }
  }

  async function handleEnsureKey() {
    if (!target) return
    setEnsuringKey(true)
    try {
      const updated = await apiFetch<ProbeTarget>(
        `/intelligence/targets/${target.id}/ensure-key`,
        { method: "POST" },
      )
      setKeyHint(updated.api_key_hint || "")
      toast.success(`已托管上游专用 Key：${updated.api_key_hint || updated.api_key_name}`)
      onSaved(updated)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "托管 Key 失败")
    } finally {
      setEnsuringKey(false)
    }
  }

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    setError(null)

    if (!form.name.trim()) {
      setError(connectionMode ? "请填写共享连接名称" : "请填写监测目标名称")
      return
    }
    if (form.source_kind === "channel" && !form.channel_id) {
      setError("请选择要绑定的监控渠道")
      return
    }
    if (form.source_kind === "direct" && !form.base_url.trim()) {
      setError("直连模式必须填写 Base URL")
      return
    }
    if (form.extra_headers_json.trim()) {
      try {
        const parsed = JSON.parse(form.extra_headers_json)
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
          throw new Error("格式必须为 JSON 对象")
        }
      } catch (err) {
        setError(
          `自定义请求头 JSON 无效：${err instanceof Error ? err.message : "解析失败"}`,
        )
        return
      }
    }

    const tags = normalizeTags([...form.tags, form.tag_input])
    if (tags.length > 8 || tags.some((tag) => Array.from(tag).length > 32)) {
      setError("最多添加 8 个标签，每个标签不超过 32 个字符")
      return
    }
    if (form.recharge_rate_mode === "manual" && !(Number(form.recharge_rate) > 0)) {
      setError("手动充值汇率必须大于 0")
      return
    }

    const connectionFields = {
      name: form.name.trim(),
      source_kind: form.source_kind,
      channel_id: form.source_kind === "channel" ? Number(form.channel_id) : 0,
      source_group_id:
        form.source_kind === "channel" && form.source_group_id.trim()
          ? Number(form.source_group_id)
          : null,
      source_group_name:
        form.source_kind === "channel" ? form.source_group_name.trim() : "",
      base_url: form.base_url.trim(),
      api_key_source: form.source_kind === "channel" ? form.api_key_source : ("manual" as const),
      api_key: form.api_key.trim() || undefined,
      proxy_enabled: form.proxy_enabled,
      user_agent: form.user_agent.trim() || undefined,
      extra_headers_json: form.extra_headers_json.trim() || undefined,
    }
    const payload: ProbeTargetInput = {
      ...connectionFields,
      slug: form.slug.trim() || undefined,
      family: form.family,
      protocol: form.protocol,
      auth_style: form.auth_style,
      sort_order: Number(form.sort_order || 0),
      enabled: form.enabled,
      embed_visible: form.embed_visible,
      price_multiplier: Number(form.price_multiplier),
      recharge_rate: Number(form.recharge_rate),
      recharge_rate_mode: form.recharge_rate_mode,
      tags,
      notes: form.notes.trim() || undefined,
    }

    setSubmitting(true)
    try {
      if (onConnectionSaved) {
        const saved = await apiFetch<ProbeConnection>(
          connection ? `/intelligence/connections/${connection.id}` : "/intelligence/connections",
          {
            method: connection ? "PUT" : "POST",
            body: JSON.stringify({ ...connectionFields, version: connection?.version }),
          },
        )
        toast.success("共享连接已保存")
        onConnectionSaved(saved)
        return
      }
      const saved = isEdit
        ? await apiFetch<ProbeTarget>(`/intelligence/targets/${target!.id}`, {
            method: "PUT",
            body: JSON.stringify(payload),
          })
        : await apiFetch<ProbeTarget>("/intelligence/targets", {
            method: "POST",
            body: JSON.stringify(payload),
          })
      toast.success(
        isEdit
          ? `已更新监测目标 ${saved.name}`
          : `已创建监测目标 ${saved.name}（请在插件矩阵中勾选开启检测项）`,
      )
      onSaved(saved)
      onOpenChange(false)
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存失败")
      toast.error(err instanceof Error ? err.message : "保存监测目标失败")
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {connectionMode
              ? (isEdit ? "编辑共享连接" : "新建共享连接")
              : (isEdit ? `编辑监测目标 · ${target?.name}` : "新增监测目标")}
          </DialogTitle>
          <DialogDescription>
            {connectionMode
              ? "保存后，所有关联目标将使用此连接的地址、密钥和请求设置。"
              : "新建目标默认关闭定时测活，可在插件配置中按需启用。"}
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="space-y-4">
          {error ? (
            <div
              role="alert"
              className="rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
            >
              {error}
            </div>
          ) : null}

          {shared && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-muted/40 p-3 text-sm">
              <p>连接凭据由共享连接「{target?.connection_name}」统一维护。</p>
              <Button type="button" variant="outline" size="sm" disabled={submitting} onClick={handleDetach}>
                解除共享连接
              </Button>
            </div>
          )}
          <div className={connectionMode ? "" : "grid gap-3 sm:grid-cols-2"}>
            <div className="space-y-1.5">
              <Label htmlFor="pt-name">{connectionMode ? "连接名称" : "目标名称"}</Label>
              <Input
                id="pt-name"
                placeholder="例如：主站 GPT-5 / Claude 专线"
                value={form.name}
                onChange={(e) => setForm({ ...form, name: e.target.value })}
                required
                disabled={submitting}
              />
              <p hidden={connectionMode} className="text-[11px] leading-4 text-muted-foreground">
                同一目标站可保存多个检测目标，建议写明模型或线路方便区分。
              </p>
            </div>
            <div hidden={connectionMode} className="space-y-1.5">
              <Label htmlFor="pt-slug">URL 标识 Slug（可选）</Label>
              <Input
                id="pt-slug"
                placeholder="留空自动生成唯一标识，如 api-example-2"
                value={form.slug}
                onChange={(e) => setForm({ ...form, slug: e.target.value })}
                disabled={submitting}
              />
              <p className="text-[11px] leading-4 text-muted-foreground">
                留空将自动生成且遇冲突自动加 -2/-3；手填须全局唯一（英文字母、数字、连字符）。
              </p>
            </div>
            <div hidden={connectionMode} className="space-y-1.5">
              <Label htmlFor="pt-family">模型家族标签</Label>
              <Select
                value={form.family}
                onValueChange={(v) =>
                  setForm({ ...form, family: v as ProbeFamily })
                }
                disabled={submitting}
              >
                <SelectTrigger id="pt-family" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {(Object.keys(FAMILY_META) as ProbeFamily[]).map((k) => (
                    <SelectItem key={k} value={k}>
                      {FAMILY_META[k].label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div hidden={connectionMode} className="space-y-1.5">
              <Label htmlFor="pt-order">排序权重（越小越靠前）</Label>
              <Input
                id="pt-order"
                type="number"
                value={form.sort_order}
                onChange={(e) =>
                  setForm({ ...form, sort_order: e.target.value })
                }
                disabled={submitting}
              />
            </div>
          </div>

          <div className="space-y-3 rounded-lg border border-border p-3.5">
            <div className={connectionMode || shared ? "" : "grid gap-3 sm:grid-cols-2"}>
              <div hidden={shared} className="space-y-1.5">
                <Label htmlFor="pt-source">来源模式</Label>
                <Select
                  value={form.source_kind}
                  onValueChange={(v) => {
                    const kind = v as ProbeSourceKind
                    setForm({
                      ...form,
                      source_kind: kind,
                      api_key_source:
                        kind === "channel" ? form.api_key_source : "manual",
                    })
                  }}
                  disabled={submitting}
                >
                  <SelectTrigger id="pt-source" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="direct">直连端点（BaseURL + Key）</SelectItem>
                    <SelectItem value="channel">绑定已有监控渠道</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div hidden={connectionMode} className="space-y-1.5">
                <Label htmlFor="pt-proto">探测协议</Label>
                <Select
                  value={form.protocol}
                  onValueChange={(v) => {
                    const proto = v as ProbeProtocol
                    setForm({
                      ...form,
                      protocol: proto,
                      auth_style:
                        proto === "anthropic" ? "x-api-key" : "bearer",
                    })
                  }}
                  disabled={submitting}
                >
                  <SelectTrigger id="pt-proto" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(Object.keys(PROTOCOL_LABELS) as ProbeProtocol[]).map(
                      (p) => (
                        <SelectItem key={p} value={p}>
                          {PROTOCOL_LABELS[p]}
                        </SelectItem>
                      ),
                    )}
                  </SelectContent>
                </Select>
              </div>
            </div>

            {shared ? null : form.source_kind === "channel" ? (
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="pt-ch">绑定监控渠道</Label>
                  <Select
                    value={form.channel_id}
                    onValueChange={(v) =>
                      setForm({
                        ...form,
                        channel_id: v,
                        source_group_id: "",
                        source_group_name: "",
                      })
                    }
                    disabled={submitting}
                  >
                    <SelectTrigger id="pt-ch" className="w-full">
                      <SelectValue placeholder="请选择监控渠道" />
                    </SelectTrigger>
                    <SelectContent>
                      {(channels.data ?? []).map((c) => (
                        <SelectItem key={c.id} value={String(c.id)}>
                          {c.name} ({c.type})
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="pt-group">
                    绑定上游分组（可选）
                    {loadingGroups ? " · 加载中..." : ""}
                  </Label>
                  {groups.length > 0 ? (
                    <Select
                      value={form.source_group_name || "__none__"}
                      onValueChange={(v) => {
                        if (v === "__none__") {
                          setForm({
                            ...form,
                            source_group_id: "",
                            source_group_name: "",
                          })
                          return
                        }
                        const found = groups.find((g) => g.name === v)
                        setForm({
                          ...form,
                          source_group_name: v,
                          source_group_id:
                            found?.id != null ? String(found.id) : "",
                        })
                      }}
                      disabled={submitting}
                    >
                      <SelectTrigger id="pt-group" className="w-full">
                        <SelectValue placeholder="不指定分组" />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="__none__">默认分组</SelectItem>
                        {form.source_group_name &&
                        !groups.some((g) => g.name === form.source_group_name) ? (
                          <SelectItem value={form.source_group_name}>
                            {form.source_group_name}（已保存）
                          </SelectItem>
                        ) : null}
                        {groups.map((g) => (
                          <SelectItem key={`${g.id ?? "n"}-${g.name}`} value={g.name}>
                            {g.name}
                            {g.description ? ` (${g.description})` : ""}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  ) : (
                    <Input
                      id="pt-group"
                      placeholder="可手动填写分组名，留空使用默认"
                      value={form.source_group_name}
                      onChange={(e) =>
                        setForm({ ...form, source_group_name: e.target.value })
                      }
                      disabled={submitting}
                    />
                  )}
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="pt-key-src">密钥来源</Label>
                  <Select
                    value={form.api_key_source}
                    onValueChange={(v) =>
                      setForm({
                        ...form,
                        api_key_source: v as ProbeAPIKeySource,
                      })
                    }
                    disabled={submitting}
                  >
                    <SelectTrigger id="pt-key-src" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="auto_channel_key">
                        自动托管渠道专用 Key
                      </SelectItem>
                      <SelectItem value="manual">手动填写 API Key</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="pt-base-override">
                    覆写 Base URL（可选，默认用渠道地址）
                  </Label>
                  <Input
                    id="pt-base-override"
                    placeholder="留空自动继承监控渠道站点地址"
                    value={form.base_url}
                    onChange={(e) =>
                      setForm({ ...form, base_url: e.target.value })
                    }
                    disabled={submitting}
                  />
                </div>
              </div>
            ) : (
              <div className="space-y-1.5">
                <Label htmlFor="pt-base-url">Base URL</Label>
                <Input
                  id="pt-base-url"
                  placeholder="https://api.example.com"
                  value={form.base_url}
                  onChange={(e) =>
                    setForm({ ...form, base_url: e.target.value })
                  }
                  required
                  disabled={submitting}
                />
              </div>
            )}

            <div className={connectionMode || shared ? "" : "grid gap-3 sm:grid-cols-2"}>
              {shared ? null : form.source_kind === "direct" ||
              form.api_key_source === "manual" ? (
                <div className="space-y-1.5">
                  <Label htmlFor="pt-key">
                    API Key
                    {isEdit && source?.api_key_hint
                      ? `（当前 ${source.api_key_hint}，留空保留原值）`
                      : ""}
                  </Label>
                  <Input
                    id="pt-key"
                    type="password"
                    placeholder={isEdit ? "留空则不修改密钥" : "sk-..."}
                    value={form.api_key}
                    onChange={(e) =>
                      setForm({ ...form, api_key: e.target.value })
                    }
                    disabled={submitting}
                  />
                </div>
              ) : (
                <div className="flex flex-col justify-end space-y-1.5">
                  <Label>托管状态</Label>
                  <div className="flex items-center gap-2">
                    <span className="truncate text-xs text-muted-foreground">
                      {keyHint
                        ? `已托管 ${keyHint}`
                        : "保存后可一键在渠道创建专用监测 Key"}
                    </span>
                    {isEdit && !connectionMode ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={handleEnsureKey}
                        disabled={ensuringKey || submitting}
                        className="shrink-0 gap-1"
                      >
                        {ensuringKey ? (
                          <Loader2 className="size-3.5 animate-spin" />
                        ) : (
                          <KeyRound className="size-3.5" />
                        )}
                        一键托管 Key
                      </Button>
                    ) : null}
                  </div>
                </div>
              )}

              <div hidden={connectionMode} className="space-y-1.5">
                <Label htmlFor="pt-auth-style">鉴权头格式</Label>
                <Select
                  value={form.auth_style}
                  onValueChange={(v) =>
                    setForm({ ...form, auth_style: v as ProbeAuthStyle })
                  }
                  disabled={submitting}
                >
                  <SelectTrigger id="pt-auth-style" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="bearer">Authorization: Bearer</SelectItem>
                    <SelectItem value="x-api-key">x-api-key</SelectItem>
                    <SelectItem value="both">同时发送两者</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
          </div>

          <div className={shared ? "hidden" : "grid gap-3 sm:grid-cols-2"}>
            <div className="space-y-1.5">
              <div className="flex flex-wrap items-center justify-between gap-1.5">
                <Label htmlFor="pt-ua">自定义 User-Agent（可选）</Label>
                <div className="flex flex-wrap items-center gap-1">
                  {USER_AGENT_PRESETS.map((preset) => {
                    const active = form.user_agent.trim() === preset.value
                    return (
                      <button
                        key={preset.label}
                        type="button"
                        disabled={submitting}
                        onClick={() =>
                          setForm({ ...form, user_agent: preset.value })
                        }
                        className={
                          active
                            ? "rounded border border-primary/45 bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium text-primary transition-colors"
                            : "rounded border border-border bg-muted/40 px-1.5 py-0.5 text-[10px] text-muted-foreground transition-colors hover:border-foreground/30 hover:text-foreground"
                        }
                      >
                        {preset.label}
                      </button>
                    )
                  })}
                </div>
              </div>
              <Input
                id="pt-ua"
                placeholder="留空使用默认探测 User-Agent"
                value={form.user_agent}
                onChange={(e) =>
                  setForm({ ...form, user_agent: e.target.value })
                }
                disabled={submitting}
              />
              <p className="text-[11px] leading-4 text-muted-foreground">
                选择预设后，保存即可生效。
              </p>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="pt-headers">额外请求头 JSON（可选）</Label>
              <Input
                id="pt-headers"
                placeholder={isEdit ? "敏感请求头留空保留，填写 {} 清除" : '{"X-Custom-Header":"value"}'}
                value={form.extra_headers_json}
                onChange={(e) =>
                  setForm({ ...form, extra_headers_json: e.target.value })
                }
                disabled={submitting}
              />
            </div>
          </div>

          <div className={connectionMode ? "" : shared ? "grid gap-2.5 sm:grid-cols-2" : "grid gap-2.5 sm:grid-cols-3"}>
            <div className={connectionMode ? "hidden" : "flex items-center justify-between rounded-lg border border-border px-3 py-2"}>
              <div>
                <p className="text-xs font-medium">启用</p>
                <p className="text-[11px] text-muted-foreground">停用暂停调度与公开</p>
              </div>
              <Switch
                checked={form.enabled}
                onCheckedChange={(v) => setForm({ ...form, enabled: v })}
                disabled={submitting}
              />
            </div>
            <div className={connectionMode ? "hidden" : "flex items-center justify-between rounded-lg border border-border px-3 py-2"}>
              <div>
                <p className="text-xs font-medium">对外 Embed</p>
                <p className="text-[11px] text-muted-foreground">允许嵌入展示</p>
              </div>
              <Switch
                checked={form.embed_visible}
                onCheckedChange={(v) => setForm({ ...form, embed_visible: v })}
                disabled={submitting}
              />
            </div>
            <div className={shared ? "hidden" : "flex items-center justify-between rounded-lg border border-border px-3 py-2"}>
              <div>
                <p className="text-xs font-medium">走系统代理</p>
                <p className="text-[11px] text-muted-foreground">使用全局代理</p>
              </div>
              <Switch
                checked={form.proxy_enabled}
                onCheckedChange={(v) => setForm({ ...form, proxy_enabled: v })}
                disabled={submitting}
              />
            </div>
          </div>

          <section hidden={connectionMode} className="space-y-3 rounded-lg border border-border p-3" aria-labelledby="pt-pricing">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 id="pt-pricing" className="text-sm font-medium">价格倍率与标签</h3>
              <output className="text-xs font-medium tabular-nums text-muted-foreground">
                对比官方：{multiplier === null ? "未配置" : formatMultiplierBadge(multiplier)}
              </output>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label htmlFor="pt-price">站内倍率</Label>
                <Input
                  id="pt-price"
                  type="number"
                  step="any"
                  min="0"
                  placeholder="如 0.02"
                  value={form.price_multiplier}
                  onChange={(e) => setForm({ ...form, price_multiplier: e.target.value })}
                  disabled={submitting}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="pt-rate">充值汇率</Label>
                <Input
                  id="pt-rate"
                  type="number"
                  step="any"
                  min="0"
                  value={form.recharge_rate}
                  onChange={(e) => setManualRate(e.target.value)}
                  disabled={submitting}
                />
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                variant={form.recharge_rate_mode === "auto" ? "secondary" : "outline"}
                aria-pressed={form.recharge_rate_mode === "auto"}
                onClick={() => fetchRate("auto")}
                disabled={submitting || fetchingRate}
              >
                自动同步
              </Button>
              <Button
                type="button"
                size="sm"
                variant={form.recharge_rate_mode === "manual" ? "secondary" : "outline"}
                aria-pressed={form.recharge_rate_mode === "manual"}
                onClick={() => setManualRate(form.recharge_rate)}
                disabled={submitting}
              >
                手动指定
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="ml-auto"
                onClick={() => fetchRate(form.recharge_rate_mode)}
                disabled={submitting || fetchingRate}
              >
                {fetchingRate && <Loader2 className="size-3.5 animate-spin" />}
                拉取最新汇率
              </Button>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="pt-tags">标签</Label>
              <TagsInput
                id="pt-tags"
                tags={form.tags}
                input={form.tag_input}
                maxLength={32}
                normalizeTags={normalizeTags}
                onChange={(tags, tag_input) => setForm({ ...form, tags, tag_input })}
                disabled={submitting}
              />
              <p className="text-[11px] text-muted-foreground">回车或逗号确认，最多 8 个，每个不超过 32 个字符</p>
            </div>
          </section>

          <div hidden={connectionMode} className="space-y-1.5">
            <Label htmlFor="pt-notes">备注（仅内部可见）</Label>
            <Textarea
              id="pt-notes"
              rows={2}
              placeholder="记录账号来源、分组说明等，绝不会暴露到外部 Embed"
              value={form.notes}
              onChange={(e) => setForm({ ...form, notes: e.target.value })}
              disabled={submitting}
            />
          </div>

          {error ? (
            <p className="text-sm text-destructive" role="alert">
              {error}
            </p>
          ) : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={submitting}
            >
              取消
            </Button>
            <Button type="submit" disabled={submitting || fetchingRate}>
              {submitting ? "保存中..." : connectionMode ? "保存连接" : "保存目标"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
