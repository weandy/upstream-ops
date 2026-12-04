import { useState, type FormEvent } from "react"
import { AlertTriangle, Eye, EyeOff, KeyRound, Server, SlidersHorizontal } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { createSiteOpsInstance, isSiteOpsAuthRequiredError, updateSiteOpsInstance } from "@/lib/site-ops-api"
import type { SiteOpsInstanceView } from "@/lib/site-ops-types"

const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

export function InstanceFormDialog({
  instance, onClose, onSaved, onAuthRequired,
}: {
  instance: SiteOpsInstanceView | null
  onClose: () => void
  onSaved: (instance: SiteOpsInstanceView) => void
  onAuthRequired: () => void
}) {
  const [enabled, setEnabled] = useState(instance?.enabled ?? true)
  const [proxyEnabled, setProxyEnabled] = useState(instance?.proxy_enabled ?? false)
  const [showKey, setShowKey] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState("")

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving) return
    const form = new FormData(event.currentTarget)
    const name = String(form.get("name") ?? "").trim()
    const slug = String(form.get("slug") ?? "").trim()
    const baseUrl = String(form.get("base_url") ?? "").trim()
    const apiKey = String(form.get("api_key") ?? "").trim()
    const keyKind = form.get("key_kind") === "full" ? "full" : "scoped"
    if (!name || (!instance && !apiKey)) {
      setError("请填写名称和必需的 API Key。")
      return
    }
    try {
      const url = new URL(baseUrl)
      if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || url.search || url.hash) {
        setError("请输入 HTTP 或 HTTPS 站点地址，地址中请勿包含凭据、查询参数或片段。")
        return
      }
    } catch {
      setError("请输入有效的站点地址。")
      return
    }
    const fields = {
      name,
      slug: slug || undefined,
      base_url: baseUrl,
      key_kind: keyKind,
      proxy_enabled: proxyEnabled,
      enabled,
      poll_interval_seconds: Number(form.get("poll_interval_seconds")),
      sort_order: Number(form.get("sort_order")),
    } as const

    setSaving(true)
    setError("")
    try {
      const saved = instance
        ? await updateSiteOpsInstance(instance.id, { ...fields, api_key: apiKey || undefined })
        : await createSiteOpsInstance({ ...fields, api_key: apiKey })
      onSaved(saved)
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
      } else {
        const message = err instanceof Error ? err.message.trim() : ""
        const reason = apiKey ? message.split(apiKey).join("[已隐藏]") : message
        setError(`保存失败。请检查站点地址是否命中内网拦截规则、名称或 Slug 是否重复，以及各项配置。${reason ? ` ${reason.slice(0, 240)}` : ""}`)
      }
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !saving) onClose() }}>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
        <DialogHeader className="border-b pb-3.5">
          <div className="flex items-start gap-2.5">
            <div className="flex size-9 shrink-0 items-center justify-center rounded-lg border bg-primary/10 text-primary">
              <Server className="size-4" />
            </div>
            <div>
              <DialogTitle>{instance ? "编辑自有站点" : "添加自有站点"}</DialogTitle>
              <DialogDescription className="mt-1 text-xs leading-relaxed">
                默认放行公网 HTTP/HTTPS 地址并自动拦截内网、回环与云元数据地址；同机或内网直连可在 <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">config.yaml</code> 的 <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px]">siteOps</code> 中配置例外。
              </DialogDescription>
            </div>
          </div>
        </DialogHeader>
        <form onSubmit={save} className="space-y-4">
          <fieldset disabled={saving} className="space-y-3.5">
            <div className="space-y-3 rounded-xl border bg-muted/15 p-3.5">
              <p className="text-xs font-semibold text-foreground">站点连接信息</p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="site-ops-name" className="text-xs">名称</Label>
                  <Input id="site-ops-name" name="name" defaultValue={instance?.name} placeholder="主站生产环境" required maxLength={128} />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="site-ops-slug" className="text-xs">Slug（可选）</Label>
                  <Input id="site-ops-slug" name="slug" defaultValue={instance?.slug} placeholder="portal" className="font-mono text-sm" maxLength={64} />
                </div>
                <div className="space-y-1.5 sm:col-span-2">
                  <Label htmlFor="site-ops-url" className="text-xs">Base URL</Label>
                  <Input id="site-ops-url" name="base_url" type="url" defaultValue={instance?.base_url} placeholder="https://portal.example.com" className="font-mono text-sm" required maxLength={512} />
                </div>
              </div>
            </div>

            <div className="space-y-3 rounded-xl border bg-muted/15 p-3.5">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                <KeyRound className="size-3.5 text-muted-foreground" />
                <span>鉴权凭据</span>
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <div className="space-y-1.5 sm:col-span-2">
                  <Label htmlFor="site-ops-key" className="text-xs">Admin API Key</Label>
                  <div className="relative">
                    <Input
                      id="site-ops-key"
                      name="api_key"
                      type={showKey ? "text" : "password"}
                      autoComplete="new-password"
                      className="pr-9 font-mono text-sm"
                      placeholder={instance ? "留空则保留现有密钥" : "输入站点 Admin API Key"}
                      required={!instance}
                      aria-describedby={instance ? "site-ops-key-hint" : undefined}
                    />
                    <button
                      type="button"
                      onClick={() => setShowKey((prev) => !prev)}
                      aria-label={showKey ? "隐藏 API Key" : "显示 API Key"}
                      className="absolute top-1/2 right-2.5 -translate-y-1/2 text-muted-foreground transition-colors hover:text-foreground"
                    >
                      {showKey ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                    </button>
                  </div>
                  {instance && (
                    <p id="site-ops-key-hint" className="text-[11px] text-muted-foreground">
                      API Key 留空将保留已加密的旧密钥 · 当前提示：<code className="font-mono">{instance.api_key_hint || "无"}</code>
                    </p>
                  )}
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="site-ops-key-kind" className="text-xs">Key 类型</Label>
                  <select id="site-ops-key-kind" name="key_kind" defaultValue={instance?.key_kind === "full" ? "full" : "scoped"} className={selectClass}>
                    <option value="scoped">受限权限（scoped）</option>
                    <option value="full">完整权限（full）</option>
                  </select>
                </div>
              </div>
            </div>

            <div className="space-y-3 rounded-xl border bg-muted/15 p-3.5">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                <SlidersHorizontal className="size-3.5 text-muted-foreground" />
                <span>轮询与网络策略</span>
              </div>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="site-ops-interval" className="text-xs">轮询间隔（秒）</Label>
                  <Input id="site-ops-interval" name="poll_interval_seconds" type="number" min={30} defaultValue={instance?.poll_interval_seconds ?? 60} required />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="site-ops-sort" className="text-xs">排序权重</Label>
                  <Input id="site-ops-sort" name="sort_order" type="number" defaultValue={instance?.sort_order ?? 0} required />
                </div>
              </div>
              <div className="grid gap-2.5 sm:grid-cols-2">
                <div className="flex items-center justify-between gap-2 rounded-lg border bg-background px-3 py-2">
                  <div>
                    <Label htmlFor="site-ops-proxy" className="text-xs font-medium">使用全局代理</Label>
                    <p className="text-[11px] text-muted-foreground">经系统配置代理访问上游</p>
                  </div>
                  <Switch id="site-ops-proxy" checked={proxyEnabled} onCheckedChange={setProxyEnabled} disabled={saving} />
                </div>
                <div className="flex items-center justify-between gap-2 rounded-lg border bg-background px-3 py-2">
                  <div>
                    <Label htmlFor="site-ops-enabled" className="text-xs font-medium">启用轮询</Label>
                    <p className="text-[11px] text-muted-foreground">后台定时拉取运行与号池快照</p>
                  </div>
                  <Switch id="site-ops-enabled" checked={enabled} onCheckedChange={setEnabled} disabled={saving} />
                </div>
              </div>
            </div>
          </fieldset>

          {error && (
            <div role="alert" className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/10 px-3 py-2.5 text-xs text-destructive">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          <DialogFooter className="border-t pt-3.5">
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>取消</Button>
            <Button type="submit" disabled={saving}>{saving ? "保存中…" : "保存站点"}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
