import { useRef, useState, type FormEvent } from "react"
import { Download, KeyRound, PencilLine, Plus, Trash2 } from "lucide-react"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { useConfirm } from "@/components/ui/confirm-dialog"
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Textarea } from "@/components/ui/textarea"
import { FAMILY_META, PROTOCOL_LABELS } from "@/components/intelligence/shared"
import { TargetFormDialog } from "@/components/intelligence/target-form-dialog"
import { apiFetch } from "@/lib/api"
import { useIntelligenceConnections } from "@/lib/queries"
import type { DetectorMeta, ProbeAuthStyle, ProbeFamily, ProbeProtocol, ProbeTarget } from "@/lib/api-types"
import type { BatchCreateTargetsInput, ProbeConnection } from "@/lib/intelligence-connection-types"

interface MultiModelDialogProps {
  targets: ProbeTarget[]
  detectors: DetectorMeta[]
  onChanged: () => void
  onClose: () => void
}

const selectStyle = "h-9 w-full min-w-0 rounded-md border border-input bg-background px-2 text-sm"
const basePath = "/intelligence/connections"

function splitValues(raw: string) {
  return [...new Set(raw.split(/[\n,，]+/).map((v) => v.trim()).filter(Boolean))]
}

function toggle<T>(list: T[], item: T) {
  return list.includes(item) ? list.filter((current) => current !== item) : [...list, item]
}

export function MultiModelDialog({ targets, detectors, onChanged, onClose }: MultiModelDialogProps) {
  const connections = useIntelligenceConnections()
  const { confirm, dialog } = useConfirm()
  const [selected, setSelected] = useState<number>()
  const [editing, setEditing] = useState<ProbeConnection | null>()
  const [extracting, setExtracting] = useState(false)
  const [name, setName] = useState("")
  const [targetIds, setTargetIds] = useState<number[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const rows = connections.data ?? []
  const current = selected == null ? rows[0] : rows.find((row) => row.id === selected)
  const independent = targets.filter((target) => !target.connection_id)

  function changed(connection?: ProbeConnection) {
    setEditing(undefined)
    setSelected(connection?.id)
    setExtracting(false)
    setTargetIds([])
    setName("")
    setError("")
    connections.refetch()
    onChanged()
  }

  async function manage(action: "delete" | "extract" | "ensure-key") {
    setBusy(true)
    setError("")
    try {
      if (action === "extract") {
        const saved = await apiFetch<ProbeConnection>(`${basePath}/extract`, {
          method: "POST", body: JSON.stringify({ name, target_ids: targetIds }),
        })
        changed(saved)
        toast.success("已提取连接并关联所选目标")
        return
      }
      if (!current) return
      const path = `${basePath}/${current.id}`
      if (action === "delete") {
        const ok = await confirm({
          title: `删除共享连接「${current.name}」？`,
          confirmLabel: "删除", destructive: true,
        })
        if (!ok) return
        await apiFetch(path, { method: "DELETE" })
        changed()
        toast.success("已删除共享连接")
      } else {
        const saved = await apiFetch<ProbeConnection>(`${path}/ensure-key`, { method: "POST" })
        changed(saved)
        toast.success("已托管渠道密钥")
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "共享连接操作失败")
    } finally {
      setBusy(false)
    }
  }

  if (editing !== undefined) {
    return (
      <TargetFormDialog
        open connection={editing} onConnectionSaved={changed}
        onOpenChange={(open) => { if (!open) setEditing(undefined) }}
      />
    )
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose() }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>一站多模型</DialogTitle>
          <DialogDescription>每个模型对应一个独立目标，共用站点地址与凭据。新目标默认不公开。</DialogDescription>
        </DialogHeader>
        <fieldset disabled={busy} className="min-w-0 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Label htmlFor="connection-id" className="mr-auto">共享连接</Label>
            {independent.length > 0 && (
              <Button size="sm" variant="ghost" onClick={() => { setExtracting(!extracting); setError("") }}>
                {extracting ? "返回连接列表" : "从已有目标提取"}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => setEditing(null)}>
              <Plus />新建连接
            </Button>
          </div>
          {extracting ? (
            <div className="space-y-3">
              <Input placeholder="共享连接名称" aria-label="共享连接名称" value={name} onChange={(e) => setName(e.target.value)} />
              <p className="text-xs text-muted-foreground">请选择连接配置和密钥相同的目标，原有记录将随目标保留。</p>
              <div className="max-h-60 space-y-3 overflow-y-auto rounded-md border p-3">
                {independent.map((target) => (
                  <Label key={target.id}>
                    <Checkbox checked={targetIds.includes(target.id)} onCheckedChange={() => setTargetIds(toggle(targetIds, target.id))} />
                    {target.name} · {target.api_key_hint || "未设置密钥"}
                  </Label>
                ))}
              </div>
              <DialogFooter>
                <Button disabled={!name.trim() || !targetIds.length} onClick={() => manage("extract")}>提取并关联</Button>
              </DialogFooter>
            </div>
          ) : current ? (
            <>
              <div className="flex items-center gap-2">
                <select id="connection-id" className={selectStyle} value={current.id}
                  onChange={(e) => { setSelected(Number(e.target.value)); setError("") }}>
                  {rows.map((row) => <option key={row.id} value={row.id}>{row.name}（{row.target_count} 个目标）</option>)}
                </select>
                <Button size="sm" variant="outline" onClick={() => setEditing(current)}><PencilLine />编辑</Button>
                <Button size="sm" variant="outline" disabled={current.target_count > 0}
                  title={current.target_count ? "请先解除全部关联" : "删除共享连接"} onClick={() => manage("delete")}>
                  <Trash2 />删除
                </Button>
              </div>
              <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                <span className="truncate">{current.base_url || `监控渠道 #${current.channel_id}`}</span>
                <span>{current.api_key_hint || "未设置密钥"}</span>
                {current.api_key_source === "auto_channel_key" && (
                  <Button size="sm" variant="outline" onClick={() => manage("ensure-key")}><KeyRound />托管渠道密钥</Button>
                )}
              </div>
              <BatchForm key={current.id} connection={current} detectors={detectors} setBusy={setBusy}
                onCreated={() => { onChanged(); onClose() }} />
            </>
          ) : (
            <p className="rounded-md border border-dashed p-5 text-center text-sm text-muted-foreground">
              {connections.loading ? "正在读取共享连接…" : "请新建共享连接，或从已有目标提取。"}
            </p>
          )}
          {(error || connections.error) && <p role="alert" className="text-sm text-destructive">{error || connections.error}</p>}
        </fieldset>
        {dialog}
      </DialogContent>
    </Dialog>
  )
}

interface BatchFormProps {
  connection: ProbeConnection
  detectors: DetectorMeta[]
  setBusy: (busy: boolean) => void
  onCreated: () => void
}

function BatchForm({ connection, detectors, setBusy, onCreated }: BatchFormProps) {
  const [protocol, setProtocol] = useState<ProbeProtocol>("openai_chat")
  const [auth, setAuth] = useState<ProbeAuthStyle>("bearer")
  const [family, setFamily] = useState<ProbeFamily>("other")
  const [available, setAvailable] = useState<string[]>([])
  const [modelText, setModelText] = useState("")
  const [enabled, setEnabled] = useState<string[]>([])
  const [prompt, setPrompt] = useState("")
  const [expected, setExpected] = useState("")
  const [price, setPrice] = useState("")
  const [rate, setRate] = useState("")
  const [tags, setTags] = useState("")
  const [error, setError] = useState("")
  const [pending, setPending] = useState<"models" | "create">()
  const request = useRef<{ body: string; key: string } | null>(null)
  const models = splitValues(modelText)

  async function fetchModels() {
    setBusy(true)
    setPending("models")
    setError("")
    try {
      const list = await apiFetch<string[]>(`${basePath}/models`, {
        method: "POST", body: JSON.stringify({ connection_id: connection.id, protocol, auth_style: auth }),
      })
      setAvailable(list)
      if (!list.length) toast.info("上游未返回模型，请手动输入")
    } catch (err) {
      setError(err instanceof Error ? err.message : "拉取模型失败")
    } finally {
      setPending(undefined)
      setBusy(false)
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (pending || !models.length) return
    const labels = splitValues(tags)
    if (labels.length > 8 || labels.some((tag) => Array.from(tag).length > 32)) {
      setError("最多添加 8 个标签，每个标签不超过 32 个字符")
      return
    }
    const input: Omit<BatchCreateTargetsInput, "idempotency_key"> = {
      models, protocol, auth_style: auth, family, tags: labels,
      price_multiplier: Number(price), recharge_rate: Number(rate), recharge_rate_mode: rate ? "manual" : "auto",
      detectors: detectors.filter((item) => enabled.includes(item.key)).map((item) => ({
        detector_key: item.key, enabled: true, alert_enabled: item.default_alert_enabled ?? true,
        params_json: item.key === "custom_prompt" ? JSON.stringify({ prompt, expected, match_mode: "contains" }) : "",
      })),
    }
    const body = JSON.stringify(input)
    if (request.current?.body !== body) {
      request.current = { body, key: crypto.getRandomValues(new Uint32Array(4)).join("-") }
    }
    setBusy(true)
    setPending("create")
    setError("")
    try {
      const created = await apiFetch<ProbeTarget[]>(`${basePath}/${connection.id}/targets`, {
        method: "POST", body: JSON.stringify({ ...input, idempotency_key: request.current.key }),
      })
      toast.success(`已创建 ${created.length} 个监测目标`)
      onCreated()
    } catch (err) {
      setError(err instanceof Error ? err.message : "批量创建失败")
    } finally {
      setBusy(false)
      setPending(undefined)
    }
  }

  return (
    <form className="space-y-4 border-t pt-4" onSubmit={submit}>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <Label className="grid">探测协议
          <select className={selectStyle} value={protocol} onChange={(e) => {
            setProtocol(e.target.value as ProbeProtocol)
            setAuth(e.target.value === "anthropic" ? "x-api-key" : "bearer")
          }}>
            {Object.entries(PROTOCOL_LABELS).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
        </Label>
        <Label className="grid">鉴权头格式
          <select className={selectStyle} value={auth} onChange={(e) => setAuth(e.target.value as ProbeAuthStyle)}>
            <option value="bearer">Authorization: Bearer</option>
            <option value="x-api-key">x-api-key</option>
            <option value="both">同时发送两者</option>
          </select>
        </Label>
        <Label className="grid">模型家族
          <select className={selectStyle} value={family} onChange={(e) => setFamily(e.target.value as ProbeFamily)}>
            {Object.entries(FAMILY_META).map(([value, meta]) => <option key={value} value={value}>{meta.label}</option>)}
          </select>
        </Label>
      </div>
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <Label htmlFor="batch-models">模型名称（{models.length}）</Label>
          <Button type="button" size="sm" variant="outline" disabled={!connection.api_key_hint} onClick={fetchModels}>
            <Download />{pending === "models" ? "拉取中…" : "拉取可用模型"}
          </Button>
        </div>
        {available.length > 0 && (
          <div className="grid max-h-36 grid-cols-1 gap-3 overflow-auto rounded-md border p-3 sm:grid-cols-2">
            {available.map((model) => (
              <Label key={model} className="min-w-0">
                <Checkbox checked={models.includes(model)} onCheckedChange={() => setModelText(toggle(models, model).join("\n"))} />
                <span className="truncate" title={model}>{model}</span>
              </Label>
            ))}
          </div>
        )}
        <Textarea id="batch-models" placeholder="每行一个模型，或用逗号分隔" required rows={3}
          value={modelText} onChange={(e) => setModelText(e.target.value)} />
      </div>
      <div className="grid gap-3 sm:grid-cols-3">
        <Label className="grid">站内倍率<Input type="number" min="0" step="any" placeholder="可选" value={price} onChange={(e) => setPrice(e.target.value)} /></Label>
        <Label className="grid">充值汇率<Input type="number" min="0" step="any" placeholder="留空自动同步" value={rate} onChange={(e) => setRate(e.target.value)} /></Label>
        <Label className="grid">标签<Input placeholder="用逗号分隔" value={tags} onChange={(e) => setTags(e.target.value)} /></Label>
      </div>
      <fieldset className="space-y-2">
        <legend className="text-sm font-medium">启用探测器</legend>
        <div className="grid gap-3 sm:grid-cols-2">
          {detectors.map((item) => (
            <Label key={item.key}>
              <Checkbox checked={enabled.includes(item.key)} onCheckedChange={() => setEnabled(toggle(enabled, item.key))} />
              {item.name}
              <span className="text-xs text-muted-foreground">每 {item.default_interval_seconds} 秒</span>
            </Label>
          ))}
        </div>
        {enabled.includes("custom_prompt") && (
          <div className="grid gap-2 sm:grid-cols-2">
            <Input required aria-label="测试提示词" placeholder="测试提示词" value={prompt} onChange={(e) => setPrompt(e.target.value)} />
            <Input required aria-label="预期内容" placeholder="回复需包含的内容" value={expected} onChange={(e) => setExpected(e.target.value)} />
          </div>
        )}
      </fieldset>
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <DialogFooter className="sm:items-center sm:justify-between">
        <span className="text-xs text-muted-foreground">{enabled.length ? `每个目标启用 ${enabled.length} 项定时探测` : "未勾选时仅创建目标，定时探测关闭"}</span>
        <Button type="submit" disabled={!models.length || !!pending}>
          {pending === "create" ? "创建中…" : `创建 ${models.length} 个目标`}
        </Button>
      </DialogFooter>
    </form>
  )
}
