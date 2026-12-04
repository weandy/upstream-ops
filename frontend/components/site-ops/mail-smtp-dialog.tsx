import { useCallback, useEffect, useRef, useState } from "react"
import {
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  Copy,
  Eye,
  EyeOff,
  Gauge,
  Info,
  KeyRound,
  Loader2,
  Mail,
  Send,
  Server,
  ShieldCheck,
  Sparkles,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { useConfirm } from "@/components/ui/confirm-dialog"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { copyScope, mailErrorDetails, useMailAction, useMailRead, type MailContext } from "@/lib/site-ops-mail-api"
import { activeMailBatch, confirmMailDiscard, leaveMailDraft, mailRequestId } from "@/lib/site-ops-mail-state"
import type {
  ErrorCode,
  MailBatchStatus,
  MailCopySource,
  MailSMTPStage,
  MailSMTPView,
  MailTLSMode,
  MailTestResult,
  SaveMailSMTPInput,
} from "@/lib/site-ops-mail-types"

const RESEND_HOST = "smtp.resend.com"
const RESEND_USERNAME = "resend"

const RESEND_PORTS: ReadonlyArray<{ port: number; tls: MailTLSMode; label: string; tag?: string }> = [
  { port: 465, tls: "implicit", label: "465 · 隐式 TLS", tag: "推荐" },
  { port: 587, tls: "starttls", label: "587 · STARTTLS" },
  { port: 2465, tls: "implicit", label: "2465 · 隐式 TLS" },
]

const defaults: MailSMTPView = {
  revision: 0,
  host: RESEND_HOST,
  port: 465,
  tls_mode: "implicit",
  auth_mode: "auto",
  from_name: "",
  from_masked: "",
  has_username: false,
  has_password: false,
  reply_to: "",
  unsubscribe_url: "",
  rate_per_minute: 60,
  max_concurrency: 1,
  reconnect_every: 50,
}

const controlSelectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none transition-colors focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

const stageLabels: Record<MailSMTPStage, string> = {
  "": "—",
  config: "配置校验",
  render: "邮件渲染",
  guard: "出站策略",
  dial: "建立连接",
  tls: "TLS 握手",
  ehlo: "EHLO 协商",
  auth: "身份认证",
  mail_from: "发件人校验",
  rcpt_to: "收件人校验",
  data_cmd: "请求发信",
  data_write: "写入正文",
  data_commit: "投递确认",
}

const batchStatusLabels: Record<MailBatchStatus, string> = {
  preparing: "准备中",
  queued: "排队中",
  running: "发送中",
  cancelling: "取消中",
  cancelled: "已取消",
  completed: "已接收",
  completed_with_errors: "部分异常",
  failed: "发送失败",
}

const testErrorHints: Partial<Record<ErrorCode, string>> = {
  MAIL_SMTP_CONFIG_BLOCKED: "认证、TLS 证书或出站策略被拦截，请核对主机、端口、用户名与 API Key。",
  MAIL_SMTP_REJECTED: "发信服务商拒收，请检查 From 域名是否已在 Resend Domains 完成 DNS 验证，或收件地址是否有效。",
  MAIL_SMTP_UNAVAILABLE: "暂时无法连接到发信服务器，请检查网络或稍后重试。",
  MAIL_DELIVERY_UNCERTAIN: "正文提交阶段连接中断，结果未知，请前往发送批次核实。",
  MAIL_TEST_RATE_LIMITED: "每站点每分钟仅允许发起一次测试发信，请稍后再试。",
}

function isResendHost(host: string) {
  return host.trim().toLowerCase() === RESEND_HOST
}

type Props = MailContext & {
  sources: MailCopySource[]
  onClose: () => void
  onChanged: () => void
  onDirty: (dirty: boolean) => void
  onOpenBatch?: (batchId: number) => void
}

export function MailSMTPDialog(props: Props) {
  const { api } = props
  const read = useMailRead(
    useCallback(
      async (signal: AbortSignal) => {
        try {
          const view = await api.smtp(signal)
          return view?.revision ? view : defaults
        } catch (err) {
          const { code } = mailErrorDetails(err)
          if (code === "MAIL_RESOURCE_NOT_FOUND" || code === "MAIL_SMTP_NOT_READY") return defaults
          throw err
        }
      },
      [api],
    ),
  )
  const guard = useRef<() => boolean>(() => true)

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && guard.current()) props.onClose()
      }}
    >
      <DialogContent className="flex max-h-[90vh] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl">
        <DialogHeader className="border-b bg-muted/25 px-6 py-4">
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex size-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <Mail className="size-4" />
            </div>
            <div className="min-w-0 flex-1">
              <DialogTitle className="flex flex-wrap items-center gap-2 text-base">
                <span>发信通道设置</span>
                {read.data?.revision ? (
                  <Badge
                    variant="outline"
                    className="border-emerald-500/35 bg-emerald-500/10 text-[11px] text-emerald-700 dark:text-emerald-300"
                  >
                    <span className="mr-1 size-1.5 rounded-full bg-emerald-500" />
                    {isResendHost(read.data.host) ? "Resend SMTP 已配置" : "SMTP 已配置"} · r{read.data.revision}
                  </Badge>
                ) : (
                  <Badge
                    variant="outline"
                    className="border-amber-500/35 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-300"
                  >
                    待配置
                  </Badge>
                )}
              </DialogTitle>
              <DialogDescription className="mt-0.5 text-xs">
                推荐使用 Resend SMTP 服务发送站点运营邮件，也可切换为任意标准 TLS / STARTTLS SMTP 服务器。
              </DialogDescription>
            </div>
          </div>
        </DialogHeader>

        <div className="flex-1 overflow-y-auto px-6 py-5">
          {read.loading && (
            <div className="flex items-center gap-2 rounded-lg border border-dashed py-10 text-sm text-muted-foreground justify-center">
              <Loader2 className="size-4 animate-spin" />
              <span>正在读取发信通道配置…</span>
            </div>
          )}
          {read.error && (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-3 text-sm text-destructive">
              <span>{read.error}</span>
              <Button size="sm" variant="outline" onClick={read.reload}>
                重试读取
              </Button>
            </div>
          )}
          {read.data && <SMTPForm {...props} initial={read.data} guard={guard} />}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function SMTPForm({
  api,
  scope,
  initial,
  guard,
  sources,
  onChanged,
  onDirty,
  onClose,
  onOpenBatch,
}: Props & {
  initial: MailSMTPView
  guard: { current: () => boolean }
}) {
  const { confirm, dialog: confirmDialog } = useConfirm()
  const [saved, setSaved] = useState(initial)
  const [form, setForm] = useState(initial)
  const [username, setUsername] = useState(() => (!initial.revision && isResendHost(initial.host) ? RESEND_USERNAME : ""))
  const [password, setPassword] = useState("")
  const [showPassword, setShowPassword] = useState(false)
  const [from, setFrom] = useState("")
  const [sourceId, setSourceId] = useState(0)
  const [savedNotice, setSavedNotice] = useState("")
  const [testResult, setTestResult] = useState<MailTestResult | null>(null)
  const action = useMailAction()
  const requestId = useRef("")

  const resendMode = isResendHost(form.host)
  const auth = form.auth_mode !== "none"
  const initialUsername = !initial.revision && isResendHost(initial.host) ? RESEND_USERNAME : ""
  const effectiveDirty =
    JSON.stringify(form) !== JSON.stringify(saved) ||
    username !== (saved.revision === 0 ? initialUsername : "") ||
    !!password ||
    !!from

  const passwordRequired =
    auth &&
    (!saved.has_password ||
      !!username.trim() ||
      form.host.trim().toLowerCase() !== saved.host.toLowerCase() ||
      form.port !== saved.port)
  const source = sources.find((item) => item.instance_id === sourceId)
  const copyableSources = sources.filter((item) => item.smtp_revision > 0)

  useEffect(() => {
    onDirty(effectiveDirty)
    guard.current = () => !action.busy && leaveMailDraft(effectiveDirty, confirmMailDiscard)
    return () => {
      guard.current = () => true
      onDirty(false)
    }
  }, [guard, effectiveDirty, action.busy, onDirty])

  function accept(value: MailSMTPView, message = "已保存发信通道设置。") {
    setSaved(value)
    setForm(value)
    setUsername("")
    setPassword("")
    setFrom("")
    requestId.current = ""
    setSavedNotice(message)
    onChanged()
  }

  function applyResendPreset(port = 465, tls: MailTLSMode = "implicit") {
    const keepSavedResendCreds = saved.revision > 0 && isResendHost(saved.host) && saved.has_username
    setForm((current) => ({
      ...current,
      host: RESEND_HOST,
      port,
      tls_mode: tls,
      auth_mode: "auto",
      rate_per_minute: saved.revision === 0 ? 60 : current.rate_per_minute,
      max_concurrency: saved.revision === 0 ? 1 : current.max_concurrency,
    }))
    if (!keepSavedResendCreds) {
      setUsername(RESEND_USERNAME)
    }
    setSavedNotice("")
  }

  function switchToCustomSMTP() {
    if (!resendMode) return
    setForm((current) => ({
      ...current,
      host: saved.revision > 0 && !isResendHost(saved.host) ? saved.host : "",
    }))
    if (username === RESEND_USERNAME) setUsername("")
    setSavedNotice("")
  }

  function save() {
    const normalizedUsername = auth ? username.trim() || undefined : undefined
    const input: SaveMailSMTPInput = {
      ...scope,
      expected_revision: saved.revision,
      host: form.host.trim(),
      port: form.port,
      tls_mode: form.tls_mode,
      auth_mode: form.auth_mode,
      from_name: form.from_name,
      reply_to: form.reply_to,
      unsubscribe_url: form.unsubscribe_url,
      rate_per_minute: form.rate_per_minute,
      max_concurrency: form.max_concurrency,
      reconnect_every: form.reconnect_every,
      username: normalizedUsername,
      password: auth && password ? password : undefined,
      from_email: from.trim() || undefined,
    }
    void action.run((signal) => api.saveSMTP(input, signal), (value) => accept(value))
  }

  function runTest() {
    requestId.current ||= mailRequestId()
    setSavedNotice("")
    void action.run(
      (signal) => api.testSMTP({ ...scope, expected_revision: saved.revision, request_id: requestId.current }, signal),
      (result) => {
        requestId.current = ""
        setTestResult(result)
        onChanged()
      },
    )
  }

  async function runCopy() {
    if (!source) return
    const ok = await confirm({
      title: `覆盖本站发信配置？`,
      description: `将使用站点「${source.name}」的已保存 SMTP 凭据与发信设置覆盖当前站点配置。`,
      confirmLabel: "确认覆盖",
    })
    if (!ok) return
    void action.run(
      (signal) => api.copySMTP(copyScope(source, scope, saved.revision, source.smtp_revision), signal),
      (value) => accept(value, `已从「${source.name}」复制发信通道配置。`),
    )
  }

  return (
    <fieldset disabled={action.busy} className="space-y-5 text-sm">
      {/* 服务商模式切换 */}
      <div className="space-y-3">
        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
          <button
            type="button"
            aria-pressed={resendMode}
            onClick={() => applyResendPreset(resendMode ? form.port : 465, resendMode ? form.tls_mode : "implicit")}
            className={`group flex items-start gap-3 rounded-xl border p-3.5 text-left transition-all ${
              resendMode
                ? "border-primary/60 bg-primary/[0.04] ring-1 ring-primary/25 shadow-xs"
                : "border-border bg-card hover:border-foreground/25 hover:bg-muted/35"
            }`}
          >
            <div
              className={`mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border transition-colors ${
                resendMode
                  ? "border-primary/30 bg-primary text-primary-foreground"
                  : "border-border bg-muted text-muted-foreground"
              }`}
            >
              <Sparkles className="size-4" />
            </div>
            <div className="min-w-0 flex-1 space-y-0.5">
              <div className="flex items-center gap-1.5">
                <span className="font-semibold text-foreground">Resend</span>
                <Badge variant="secondary" className="h-4.5 px-1.5 text-[10px] font-medium">
                  推荐
                </Badge>
              </div>
              <p className="font-mono text-[11px] text-muted-foreground">smtp.resend.com · API Key 鉴权</p>
            </div>
          </button>

          <button
            type="button"
            aria-pressed={!resendMode}
            onClick={switchToCustomSMTP}
            className={`group flex items-start gap-3 rounded-xl border p-3.5 text-left transition-all ${
              !resendMode
                ? "border-primary/60 bg-primary/[0.04] ring-1 ring-primary/25 shadow-xs"
                : "border-border bg-card hover:border-foreground/25 hover:bg-muted/35"
            }`}
          >
            <div
              className={`mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border transition-colors ${
                !resendMode
                  ? "border-primary/30 bg-primary text-primary-foreground"
                  : "border-border bg-muted text-muted-foreground"
              }`}
            >
              <Server className="size-4" />
            </div>
            <div className="min-w-0 flex-1 space-y-0.5">
              <span className="font-semibold text-foreground">自定义 SMTP</span>
              <p className="text-[11px] text-muted-foreground">支持任意 TLS / STARTTLS 标准发信网关</p>
            </div>
          </button>
        </div>

        {resendMode && (
          <div className="rounded-xl border border-sky-500/25 bg-sky-500/[0.06] px-3.5 py-2.5 text-xs text-sky-950 dark:text-sky-100">
            <div className="flex items-start gap-2">
              <Info className="mt-0.5 size-3.5 shrink-0 text-sky-600 dark:text-sky-400" />
              <div className="space-y-1 leading-relaxed">
                <p className="font-medium">Resend 接入要点</p>
                <ul className="list-disc space-y-0.5 pl-4 text-sky-900/85 dark:text-sky-200/85">
                  <li>
                    用户名固定为 <code className="rounded bg-sky-500/15 px-1 py-0.5 font-mono text-[11px]">resend</code>，密码填写具备 <strong>Sending access</strong> 权限的 API Key（<code className="font-mono text-[11px]">re_…</code>）。
                  </li>
                  <li>
                    发件邮箱（From）须使用已在 Resend Domains 完成验证的域名邮箱；默认测试地址 <code className="font-mono text-[11px]">onboarding@resend.dev</code> 无法用于群发或自发自收测试。
                  </li>
                </ul>
              </div>
            </div>
          </div>
        )}
      </div>

      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          save()
        }}
      >
        {/* 分区 1：连接与鉴权 */}
        <section className="space-y-3.5 rounded-xl border bg-card p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <KeyRound className="size-4 text-muted-foreground" />
              <h3 className="text-xs font-semibold tracking-wide text-foreground">连接与鉴权</h3>
            </div>
            {resendMode && (
              <div className="flex flex-wrap items-center gap-1">
                {RESEND_PORTS.map((preset) => {
                  const active = form.port === preset.port && form.tls_mode === preset.tls
                  return (
                    <button
                      key={preset.port}
                      type="button"
                      onClick={() => setForm((c) => ({ ...c, port: preset.port, tls_mode: preset.tls }))}
                      className={`rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors ${
                        active
                          ? "border-primary/50 bg-primary/10 font-medium text-primary"
                          : "border-border bg-muted/40 text-muted-foreground hover:text-foreground"
                      }`}
                    >
                      {preset.label}
                      {preset.tag ? ` · ${preset.tag}` : ""}
                    </button>
                  )
                })}
              </div>
            )}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">SMTP 主机</span>
              <Input
                required
                className="font-mono text-xs"
                placeholder="smtp.resend.com"
                value={form.host}
                onChange={(e) => setForm({ ...form, host: e.target.value })}
              />
            </label>

            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">端口</span>
              <Input
                type="number"
                required
                min={1}
                max={65535}
                className="font-mono text-xs tabular-nums"
                value={form.port || ""}
                onChange={(e) => setForm({ ...form, port: Number(e.target.value) })}
              />
            </label>

            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">传输加密</span>
              <select
                className={controlSelectClass}
                value={form.tls_mode}
                onChange={(e) => setForm({ ...form, tls_mode: e.target.value as MailTLSMode })}
              >
                <option value="implicit">隐式 TLS（端口 465 / 2465）</option>
                <option value="starttls">STARTTLS（端口 587 / 2587）</option>
              </select>
            </label>

            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">认证方式</span>
              <select
                className={controlSelectClass}
                value={form.auth_mode}
                onChange={(e) => setForm({ ...form, auth_mode: e.target.value as typeof form.auth_mode })}
              >
                <option value="auto">AUTO（自动协商 PLAIN / LOGIN）</option>
                <option value="plain">PLAIN</option>
                <option value="login">LOGIN</option>
                <option value="none">NONE（无认证）</option>
              </select>
            </label>

            {auth && (
              <>
                <label className="grid gap-1.5">
                  <span className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
                    <span>用户名</span>
                    {saved.has_username && !username && (
                      <span className="inline-flex items-center gap-1 text-[11px] font-normal text-emerald-700 dark:text-emerald-300">
                        <ShieldCheck className="size-3" />
                        已保存
                      </span>
                    )}
                  </span>
                  <div className="flex gap-1.5">
                    <Input
                      autoComplete="off"
                      required={!saved.has_username}
                      className="font-mono text-xs"
                      value={username}
                      placeholder={
                        saved.has_username
                          ? "留空保留已保存用户名"
                          : resendMode
                            ? RESEND_USERNAME
                            : "SMTP 用户名"
                      }
                      onChange={(e) => setUsername(e.target.value)}
                    />
                    {resendMode && username !== RESEND_USERNAME && !saved.has_username && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="shrink-0 font-mono text-xs"
                        onClick={() => setUsername(RESEND_USERNAME)}
                      >
                        填 resend
                      </Button>
                    )}
                  </div>
                </label>

                <label className="grid gap-1.5">
                  <span className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
                    <span>{resendMode ? "Resend API Key" : "SMTP 密码"}</span>
                    {saved.has_password && !passwordRequired && !password && (
                      <span className="inline-flex items-center gap-1 text-[11px] font-normal text-emerald-700 dark:text-emerald-300">
                        <ShieldCheck className="size-3" />
                        已加密保存
                      </span>
                    )}
                  </span>
                  <div className="relative">
                    <Input
                      type={showPassword ? "text" : "password"}
                      autoComplete="new-password"
                      required={passwordRequired}
                      className="pr-9 font-mono text-xs"
                      value={password}
                      placeholder={
                        passwordRequired
                          ? resendMode
                            ? "re_xxxxxxxxxxxxxxxx"
                            : "请填写 SMTP 密码"
                          : resendMode
                            ? "留空保留已保存 API Key"
                            : "留空保留已保存密码"
                      }
                      onChange={(e) => setPassword(e.target.value)}
                    />
                    <button
                      type="button"
                      aria-label={showPassword ? "隐藏密钥" : "显示密钥"}
                      onClick={() => setShowPassword((v) => !v)}
                      className="absolute top-1/2 right-2.5 -translate-y-1/2 text-muted-foreground transition-colors hover:text-foreground"
                    >
                      {showPassword ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                    </button>
                  </div>
                </label>
              </>
            )}
          </div>

          {auth && passwordRequired && saved.has_password && (
            <p className="flex items-center gap-1.5 rounded-md border border-amber-500/35 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-800 dark:text-amber-300">
              <AlertTriangle className="size-3.5 shrink-0" />
              <span>修改主机、端口或用户名后，保存时须重新填写 {resendMode ? "Resend API Key" : "密码"}。</span>
            </p>
          )}
        </section>

        {/* 分区 2：发件人身份 */}
        <section className="space-y-3.5 rounded-xl border bg-card p-4">
          <div className="flex items-center gap-2">
            <Mail className="size-4 text-muted-foreground" />
            <h3 className="text-xs font-semibold tracking-wide text-foreground">发件人身份与退订</h3>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="grid gap-1.5">
              <span className="flex items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
                <span>发件邮箱（From）</span>
                {saved.from_masked && !from && (
                  <span className="truncate font-mono text-[11px] font-normal text-muted-foreground">
                    当前 {saved.from_masked}
                  </span>
                )}
              </span>
              <Input
                type="email"
                required={!saved.from_masked}
                className="font-mono text-xs"
                value={from}
                placeholder={saved.from_masked ? `留空保留 ${saved.from_masked}` : "noreply@yourdomain.com"}
                onChange={(e) => setFrom(e.target.value)}
              />
            </label>

            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">发件人显示名称</span>
              <Input
                value={form.from_name}
                placeholder="例如：MySite 运维团队"
                onChange={(e) => setForm({ ...form, from_name: e.target.value })}
              />
            </label>

            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">回复邮箱（Reply-To，可选）</span>
              <Input
                type="email"
                className="font-mono text-xs"
                value={form.reply_to}
                placeholder="support@yourdomain.com"
                onChange={(e) => setForm({ ...form, reply_to: e.target.value })}
              />
            </label>

            <label className="grid gap-1.5">
              <span className="text-xs font-medium text-muted-foreground">退订链接（可选）</span>
              <Input
                className="font-mono text-xs"
                value={form.unsubscribe_url}
                placeholder="mailto:unsub@... 或本站 https://..."
                onChange={(e) => setForm({ ...form, unsubscribe_url: e.target.value })}
              />
            </label>
          </div>
          <p className="text-[11px] leading-relaxed text-muted-foreground">
            From / Reply-To 请填写裸邮箱（不含尖括号与姓名）；退订链接支持无参数 <code className="font-mono">mailto:</code>，或与本站地址同 Host 的 <code className="font-mono">https://</code> 链接。
          </p>
        </section>

        {/* 分区 3：速率控制 */}
        <section className="space-y-3 rounded-xl border bg-card p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Gauge className="size-4 text-muted-foreground" />
              <h3 className="text-xs font-semibold tracking-wide text-foreground">流控与连接复用</h3>
            </div>
            {resendMode && (
              <span className="text-[11px] text-muted-foreground">Resend 基础档建议 30–100 封/分 · 并发 1–2</span>
            )}
          </div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            {(
              [
                ["rate_per_minute", "每分钟上限", "封/分", 300],
                ["max_concurrency", "并发连接数", "连接", 4],
                ["reconnect_every", "单连接重连", "封/次", 200],
              ] as const
            ).map(([key, label, unit, max]) => (
              <label key={key} className="grid gap-1.5">
                <span className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                  <span>{label}</span>
                  <span className="text-[10px] font-normal">1–{max} {unit}</span>
                </span>
                <Input
                  required
                  type="number"
                  min={1}
                  max={max}
                  className="font-mono text-xs tabular-nums"
                  value={form[key] || ""}
                  onChange={(e) => setForm({ ...form, [key]: Number(e.target.value) })}
                />
              </label>
            ))}
          </div>
        </section>

        {/* 动作与测试栏 */}
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border bg-muted/25 px-4 py-3">
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" type="submit" disabled={action.busy}>
              {action.busy ? <Loader2 className="size-3.5 animate-spin" /> : <CheckCircle2 className="size-3.5" />}
              保存通道配置
            </Button>
            <Button
              size="sm"
              variant="outline"
              type="button"
              disabled={effectiveDirty || !saved.revision || action.busy}
              onClick={runTest}
            >
              <Send className="size-3.5" />
              测试发信至 {saved.from_masked || "已保存 From"}
            </Button>
          </div>
          <span className="text-[11px] text-muted-foreground">
            {effectiveDirty ? "有未保存修改，保存后可测试发信" : "每分钟限测 1 次"}
          </span>
        </div>
      </form>

      {/* 反馈与测试结果卡片 */}
      {action.error && (
        <div role="alert" className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{action.error}</span>
        </div>
      )}

      {savedNotice && (
        <div role="status" className="flex items-center gap-2 rounded-xl border border-emerald-500/35 bg-emerald-500/10 px-3.5 py-2.5 text-xs text-emerald-800 dark:text-emerald-200">
          <CheckCircle2 className="size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
          <span>{savedNotice}</span>
        </div>
      )}

      {testResult && (
        <div
          role="status"
          className={`space-y-2 rounded-xl border px-4 py-3 text-xs ${
            testResult.status === "completed"
              ? "border-emerald-500/35 bg-emerald-500/[0.07]"
              : activeMailBatch(testResult.status)
                ? "border-sky-500/35 bg-sky-500/[0.07]"
                : "border-destructive/40 bg-destructive/5"
          }`}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-semibold">测试批次 #{testResult.batch_id}</span>
              <Badge
                variant="outline"
                className={
                  testResult.status === "completed"
                    ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                    : activeMailBatch(testResult.status)
                      ? "border-sky-500/40 bg-sky-500/10 text-sky-700 dark:text-sky-300"
                      : "border-destructive/40 bg-destructive/10 text-destructive"
                }
              >
                {batchStatusLabels[testResult.status]}
              </Badge>
              <span className="font-mono text-muted-foreground">{testResult.from_masked}</span>
            </div>
            {onOpenBatch && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 gap-1 px-2.5 text-xs"
                onClick={() => {
                  onClose()
                  onOpenBatch(testResult.batch_id)
                }}
              >
                查看批次进度
                <ArrowUpRight className="size-3" />
              </Button>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground tabular-nums">
            <span>阶段：{stageLabels[testResult.smtp_stage]}</span>
            {testResult.smtp_code > 0 && <span>SMTP 响应码：<code className="font-mono font-medium text-foreground">{testResult.smtp_code}</code></span>}
            {testResult.error_code && <span>错误码：<code className="font-mono text-destructive">{testResult.error_code}</code></span>}
          </div>
          {testResult.status === "completed" && (
            <p className="text-muted-foreground">服务商已接受该测试信（SMTP 250），请前往目标邮箱查收验证送达。</p>
          )}
          {activeMailBatch(testResult.status) && (
            <p className="text-muted-foreground">测试任务仍在后台投递中，可点击右上角「查看批次进度」跟踪最终状态。</p>
          )}
          {testResult.error_code && testErrorHints[testResult.error_code] && (
            <p className="text-destructive">{testErrorHints[testResult.error_code]}</p>
          )}
        </div>
      )}

      {/* 跨站复制配置 */}
      {copyableSources.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 border-t pt-4">
          <Copy className="size-3.5 text-muted-foreground" />
          <span className="text-xs text-muted-foreground">从其他站点复制配置：</span>
          <select
            aria-label="复制 SMTP 来源站点"
            className="h-8 rounded-md border border-input bg-background px-2.5 text-xs outline-none focus-visible:border-ring"
            value={sourceId}
            onChange={(e) => setSourceId(Number(e.target.value))}
          >
            <option value={0}>选择来源站点…</option>
            {copyableSources.map((x) => (
              <option key={x.instance_id} value={x.instance_id}>
                {x.name}
              </option>
            ))}
          </select>
          <Button
            size="sm"
            variant="outline"
            className="h-8 text-xs"
            disabled={!source}
            onClick={() => {
              void runCopy()
            }}
          >
            复制并覆盖
          </Button>
        </div>
      )}

      {confirmDialog}
    </fieldset>
  )
}
