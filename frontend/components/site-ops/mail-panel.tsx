import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import {
  Activity,
  ArrowRight,
  Ban,
  FileText,
  LayoutGrid,
  List,
  Loader2,
  Mail,
  Send,
  Settings2,
  ShieldAlert,
  Sparkles,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { mailApi, useMailRead } from "@/lib/site-ops-mail-api"
import { confirmMailDiscard, leaveMailDraft, matchesMailDraft } from "@/lib/site-ops-mail-state"
import type { SiteOpsMailDraft } from "@/lib/site-ops-mail-types"
import type { SiteOpsInstanceView } from "@/lib/site-ops-types"
import { MailBatches } from "./mail-batches"
import { MailCompose } from "./mail-compose"
import { MailSMTPDialog } from "./mail-smtp-dialog"
import { MailSuppressionDialog } from "./mail-suppression-dialog"
import { MailTemplates } from "./mail-templates"

type View = "compose" | "batches" | "templates"
const views = [
  { id: "compose", label: "发起群发", icon: Send },
  { id: "batches", label: "发送批次", icon: List },
  { id: "templates", label: "邮件模板", icon: FileText },
] as const

export function MailPanel({
  instance,
  draft,
  onConsume,
  onDirty,
  onActiveBatch,
}: {
  instance: SiteOpsInstanceView
  draft: SiteOpsMailDraft | null
  onActiveBatch: (id: number | null) => void
  onConsume: (nonce: string) => void
  onDirty: (dirty: boolean) => void
}) {
  const [denied, setDenied] = useState(false)
  const [accessCheck, setAccessCheck] = useState(0)
  const api = useMemo(() => mailApi(instance.id, () => setDenied(true)), [instance.id, accessCheck])
  const scope = useMemo(
    () => ({ generation: instance.generation, cred_gen: instance.cred_gen }),
    [instance.generation, instance.cred_gen],
  )
  const overview = useMailRead(api.overview, !denied)
  const [view, setView] = useState<View | null>(null)
  const [batchId, setBatchId] = useState<number | null>(null)
  const [dialog, setDialog] = useState<"smtp" | "suppressions" | null>(null)
  const [seed, setSeed] = useState<SiteOpsMailDraft | null>(null)
  const consumed = useRef<string | null>(null)
  const dirty = useRef(false)
  const dialogDirty = useRef(false)

  const markDialogDirty = useCallback(
    (value: boolean) => {
      dialogDirty.current = value
      onDirty(value || dirty.current)
    },
    [onDirty],
  )
  const markDirty = useCallback(
    (value: boolean) => {
      dirty.current = value
      onDirty(value || dialogDirty.current)
    },
    [onDirty],
  )
  useEffect(() => () => onDirty(false), [onDirty])

  const data = overview.data
  const validScope = data?.generation === scope.generation && data.cred_gen === scope.cred_gen

  useEffect(() => {
    onActiveBatch(validScope && !denied ? data?.active_batch?.id ?? null : null)
  }, [validScope, denied, data, onActiveBatch])

  useEffect(() => {
    if (validScope && matchesMailDraft(draft, instance.id, scope, consumed.current)) {
      consumed.current = draft.nonce
      setSeed(draft)
      setView("compose")
      onConsume(draft.nonce)
    }
  }, [validScope, draft, instance.id, scope, onConsume])

  function changeView(next: View | null, bid: number | null = null) {
    if (next === view && next !== "batches") return
    if (!leaveMailDraft(dirty.current, confirmMailDiscard)) return
    markDirty(false)
    setSeed(null)
    setBatchId(bid)
    setView(next)
  }

  function created(id: number) {
    markDirty(false)
    setSeed(null)
    setBatchId(id)
    setView("batches")
    overview.reload()
  }

  if (denied) {
    return (
      <Card className="border-amber-500/35 bg-amber-500/[0.04]">
        <CardContent className="flex items-start gap-3.5 py-5">
          <div className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-amber-500/15 text-amber-700 dark:text-amber-300">
            <ShieldAlert className="size-4.5" />
          </div>
          <div className="space-y-2">
            <h3 className="text-sm font-semibold">营销邮件需要管理鉴权或本机直连</h3>
            <p className="text-xs leading-relaxed text-muted-foreground">
              请从本机回环地址直接访问；公网或经反向代理部署时，请开启 <code className="font-mono">auth.enabled</code> 并登录管理台。
            </p>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setDialog(null)
                setView(null)
                setSeed(null)
                setAccessCheck((n) => n + 1)
                setDenied(false)
              }}
            >
              重新检查权限
            </Button>
          </div>
        </CardContent>
      </Card>
    )
  }

  if (!data || !validScope) {
    return (
      <Card>
        <CardContent role="status" className="flex flex-wrap items-center justify-between gap-3 py-6 text-sm">
          <span className="flex items-center gap-2 text-muted-foreground">
            {!overview.error && !data && <Loader2 className="size-4 animate-spin" />}
            {overview.error || (data ? "站点版本已变化，请刷新站点数据。" : "正在读取邮件通道概览…")}
          </span>
          <Button size="sm" variant="outline" onClick={overview.reload}>
            重新读取
          </Button>
        </CardContent>
      </Card>
    )
  }

  return (
    <section className="space-y-4">
      {/* 顶部通道状态与导航条 */}
      <Card className="overflow-hidden">
        <CardContent className="space-y-3.5 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <div className="flex size-9 items-center justify-center rounded-xl border bg-muted/40">
                <Mail className="size-4 text-foreground" />
              </div>
              <div className="space-y-0.5">
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="text-sm font-semibold tracking-tight">营销与通知邮件</h2>
                  <Badge
                    variant="outline"
                    className={
                      data.smtp_ready
                        ? "border-emerald-500/35 bg-emerald-500/10 text-[11px] text-emerald-700 dark:text-emerald-300"
                        : "border-amber-500/35 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-300"
                    }
                  >
                    <span
                      className={`mr-1.5 size-1.5 rounded-full ${
                        data.smtp_ready ? "bg-emerald-500" : "bg-amber-500"
                      }`}
                    />
                    {data.smtp_ready ? `Resend / SMTP 就绪 · ${data.smtp_from_masked}` : "发信通道待配置"}
                  </Badge>
                </div>
                <p className="text-xs text-muted-foreground">
                  通过 Resend 或自定义 SMTP 向筛选客户发送续费提醒、活动营销与站内公告。
                </p>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {data.active_batch && (
                <Button
                  size="sm"
                  variant="outline"
                  className="h-8 border-sky-500/40 bg-sky-500/10 text-xs text-sky-700 hover:bg-sky-500/15 dark:text-sky-300"
                  onClick={() => changeView("batches", data.active_batch!.id)}
                >
                  <Activity className="size-3.5 animate-pulse" />
                  活跃批次 #{data.active_batch.id}
                </Button>
              )}
              <Button size="sm" variant="outline" className="h-8 text-xs" onClick={() => setDialog("smtp")}>
                <Settings2 className="size-3.5" />
                发信通道设置
              </Button>
              <Button size="sm" variant="outline" className="h-8 text-xs" onClick={() => setDialog("suppressions")}>
                <Ban className="size-3.5" />
                退订名单
                <Badge variant="secondary" className="ml-1 h-4.5 px-1.5 text-[10px] tabular-nums">
                  {data.suppression_count}
                </Badge>
              </Button>
            </div>
          </div>

          {data.security_mode === "local_loopback_only" && (
            <p className="rounded-lg border border-amber-500/30 bg-amber-500/[0.06] px-3 py-1.5 text-xs text-amber-800 dark:text-amber-300">
              当前为本机回环免登模式。如面向公网或经反向代理访问，请开启管理鉴权。
            </p>
          )}

          {/* 精致分段导航 */}
          <nav
            aria-label="营销邮件功能"
            className="inline-flex w-fit max-w-full flex-wrap items-center gap-1 rounded-lg border bg-muted/50 p-1"
          >
            <button
              type="button"
              aria-pressed={view === null}
              onClick={() => changeView(null)}
              className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-all ${
                view === null
                  ? "bg-background text-foreground shadow-xs"
                  : "text-muted-foreground hover:text-foreground"
              }`}
            >
              <LayoutGrid className="size-3.5" />
              工作台概览
            </button>
            {views.map(({ id, label, icon: Icon }) => {
              const active = view === id
              return (
                <button
                  key={id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => changeView(id)}
                  className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-all ${
                    active
                      ? "bg-background text-foreground shadow-xs"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  <Icon className="size-3.5" />
                  {label}
                </button>
              )
            })}
          </nav>
        </CardContent>
      </Card>

      {overview.error && (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive">
          <span>{overview.error}</span>
          <Button size="sm" variant="outline" className="h-7 text-xs" onClick={overview.reload}>
            刷新概览
          </Button>
        </div>
      )}

      {/* 概览工作台 */}
      {view === null && (
        <div className="space-y-4">
          <div className="grid gap-3 md:grid-cols-3">
            {/* 卡 1：发信通道 Resend / SMTP */}
            <Card className="transition-colors hover:border-foreground/20">
              <CardContent className="flex h-full flex-col justify-between gap-4 p-4">
                <div className="space-y-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <div
                      className={`flex size-9 items-center justify-center rounded-lg ${
                        data.smtp_ready
                          ? "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300"
                          : "bg-amber-500/12 text-amber-700 dark:text-amber-300"
                      }`}
                    >
                      <Sparkles className="size-4" />
                    </div>
                    <Badge
                      variant="outline"
                      className={
                        data.smtp_ready
                          ? "border-emerald-500/35 bg-emerald-500/10 text-[11px] text-emerald-700 dark:text-emerald-300"
                          : "border-amber-500/35 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-300"
                      }
                    >
                      {data.smtp_ready ? "已就绪" : "待配置"}
                    </Badge>
                  </div>
                  <div className="space-y-1">
                    <p className="text-xs font-medium text-muted-foreground">发信服务（Resend / SMTP）</p>
                    <p className="truncate font-mono text-sm font-semibold">
                      {data.smtp_ready ? data.smtp_from_masked : "尚未配置发信账号"}
                    </p>
                    <p className="text-xs text-muted-foreground">
                      {data.smtp_ready
                        ? "已加密保存凭据，支持在线发送测试信验证通道。"
                        : "一键应用 Resend 预设，填入 API Key 与已验证域名即可发信。"}
                    </p>
                  </div>
                </div>
                <Button
                  size="sm"
                  variant={data.smtp_ready ? "outline" : "default"}
                  className="w-full justify-between"
                  onClick={() => setDialog("smtp")}
                >
                  <span>{data.smtp_ready ? "管理或测试发信通道" : "立即配置 Resend"}</span>
                  <ArrowRight className="size-3.5" />
                </Button>
              </CardContent>
            </Card>

            {/* 卡 2：邮件模板 */}
            <Card className="transition-colors hover:border-foreground/20">
              <CardContent className="flex h-full flex-col justify-between gap-4 p-4">
                <div className="space-y-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex size-9 items-center justify-center rounded-lg bg-primary/10 text-primary">
                      <FileText className="size-4" />
                    </div>
                    <span className="text-[11px] text-muted-foreground">支持变量渲染</span>
                  </div>
                  <div className="space-y-1">
                    <p className="text-xs font-medium text-muted-foreground">本站邮件模板</p>
                    <p className="text-xl font-bold tracking-tight tabular-nums">
                      {data.template_count} <span className="text-xs font-normal text-muted-foreground">套可用模板</span>
                    </p>
                    <p className="text-xs text-muted-foreground">
                      内置营销、续费与召回模板，支持 HTML 沙箱安全预览与跨站复制。
                    </p>
                  </div>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  className="w-full justify-between"
                  onClick={() => changeView("templates")}
                >
                  <span>管理模板与安全预览</span>
                  <ArrowRight className="size-3.5" />
                </Button>
              </CardContent>
            </Card>

            {/* 卡 3：退订名单 */}
            <Card className="transition-colors hover:border-foreground/20">
              <CardContent className="flex h-full flex-col justify-between gap-4 p-4">
                <div className="space-y-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex size-9 items-center justify-center rounded-lg bg-muted text-muted-foreground">
                      <Ban className="size-4" />
                    </div>
                    <span className="text-[11px] text-muted-foreground">发信自动排除</span>
                  </div>
                  <div className="space-y-1">
                    <p className="text-xs font-medium text-muted-foreground">本站退订与硬退信名单</p>
                    <p className="text-xl font-bold tracking-tight tabular-nums">
                      {data.suppression_count} <span className="text-xs font-normal text-muted-foreground">个排除地址</span>
                    </p>
                    <p className="text-xs text-muted-foreground">
                      保护域名发信信誉，避免重复向已退订或硬退信邮箱投递。
                    </p>
                  </div>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  className="w-full justify-between"
                  onClick={() => setDialog("suppressions")}
                >
                  <span>维护退订名单</span>
                  <ArrowRight className="size-3.5" />
                </Button>
              </CardContent>
            </Card>
          </div>

          {/* 底部快速动作条 */}
          <Card className="border-dashed bg-muted/20">
            <CardContent className="flex flex-wrap items-center justify-between gap-3 p-4">
              <div className="space-y-0.5">
                <p className="text-sm font-medium">准备向目标客户发送通知或活动邮件？</p>
                <p className="text-xs text-muted-foreground">
                  可按指定客户、订阅分组、风险标签或全站活跃客户圈选受众，先估算人数再创建发送批次。
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Button size="sm" onClick={() => changeView("compose")}>
                  <Send className="size-3.5" />
                  发起新群发
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => changeView("batches", data.active_batch?.id ?? null)}
                >
                  <List className="size-3.5" />
                  {data.active_batch ? `查看活跃批次 #${data.active_batch.id}` : "查看历史发送批次"}
                </Button>
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {view === "compose" && (
        <MailCompose
          key={seed?.nonce ?? "manual"}
          api={api}
          scope={scope}
          seed={seed}
          smtpReady={data.smtp_ready}
          onDirty={markDirty}
          onCreated={created}
          onOpenSMTP={() => setDialog("smtp")}
        />
      )}
      {view === "batches" && (
        <MailBatches
          api={api}
          scope={scope}
          batchId={batchId}
          onSelect={setBatchId}
          visible={!dialog}
          onChanged={overview.reload}
        />
      )}
      {view === "templates" && (
        <MailTemplates
          api={api}
          scope={scope}
          sources={data.copyable_sources ?? []}
          onDirty={markDirty}
          onChanged={overview.reload}
        />
      )}
      {dialog === "smtp" && (
        <MailSMTPDialog
          api={api}
          scope={scope}
          sources={data.copyable_sources ?? []}
          onDirty={markDialogDirty}
          onClose={() => setDialog(null)}
          onChanged={overview.reload}
          onOpenBatch={(id) => {
            setBatchId(id)
            setView("batches")
          }}
        />
      )}
      {dialog === "suppressions" && (
        <MailSuppressionDialog
          api={api}
          scope={scope}
          onDirty={markDialogDirty}
          onClose={() => setDialog(null)}
          onChanged={overview.reload}
        />
      )}
    </section>
  )
}
