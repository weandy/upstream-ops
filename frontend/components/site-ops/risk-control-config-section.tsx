import { useState, type FormEvent } from "react"
import {
  Ban,
  CheckCircle2,
  Filter,
  FlaskConical,
  Gauge,
  KeyRound,
  Loader2,
  RefreshCw,
  Save,
  ShieldAlert,
  ShieldCheck,
  Trash2,
} from "lucide-react"
import { toast } from "sonner"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import type { ApiError } from "@/lib/api"
import { decimal, formatDurationMS } from "@/lib/format"
import {
  isSiteOpsAuthRequiredError,
  testSiteOpsRiskControlAPIKeys,
  updateSiteOpsRiskControlConfig,
} from "@/lib/site-ops-api"
import type {
  SiteOpsRiskControlAPIKeyStatus,
  SiteOpsRiskControlAPIKeyTestResult,
  SiteOpsRiskControlConfig,
  SiteOpsRiskControlEngine,
  SiteOpsRiskControlKeywordMode,
  SiteOpsRiskControlMode,
  SiteOpsRiskControlModelFilterType,
  SiteOpsRiskControlUpdateConfigInput,
} from "@/lib/site-ops-types"

const selectClass =
  "h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

const categoryLabels: Record<string, string> = {
  harassment: "骚扰 (harassment)",
  "harassment/threatening": "威胁性骚扰",
  hate: "仇恨 (hate)",
  "hate/threatening": "威胁性仇恨",
  illicit: "违法内容 (illicit)",
  "illicit/violent": "暴力违法",
  "self-harm": "自残自伤 (self-harm)",
  "self-harm/intent": "自残意图",
  "self-harm/instructions": "自残指导",
  sexual: "色情成人 (sexual)",
  "sexual/minors": "未成年人色情",
  violence: "暴力 (violence)",
  "violence/graphic": "血腥暴力",
}

function parseIntField(raw: string, min: number, max: number): number | null {
  const s = raw.trim()
  if (s === "" || !/^-?\d+$/.test(s)) return null
  const n = Number(s)
  if (!Number.isInteger(n) || n < min || n > max) return null
  return n
}

function parseThresholdField(raw: string): number | null {
  const s = raw.trim()
  if (s === "") return null
  const n = Number(s)
  if (!Number.isFinite(n) || n < 0 || n > 1) return null
  return n
}

function parseLines(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
}

function parseModelList(raw: string): string[] {
  return raw
    .split(/[\r\n,]+/)
    .map((item) => item.trim())
    .filter(Boolean)
}

function keyStatusBadge(status: string) {
  switch (status) {
    case "ok":
      return (
        <Badge variant="outline" className="border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300">
          正常
        </Badge>
      )
    case "frozen":
      return (
        <Badge variant="outline" className="border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300">
          冷却冻结
        </Badge>
      )
    case "error":
      return <Badge variant="destructive">异常</Badge>
    default:
      return <Badge variant="outline">未知</Badge>
  }
}

export function extractRiskControlErrorMessage(err: unknown, fallback: string): string {
  const apiErr = err as ApiError | undefined
  const body = apiErr?.body as { error?: string; message?: string; code?: string } | undefined
  if (body?.code === "SITE_OPS_FORBIDDEN") {
    return "当前站点 Admin API Key 无风控中心接口权限，请授予完整权限 Key。"
  }
  if (body?.code === "SITE_OPS_UNSUPPORTED_ROUTE") {
    return "上游站点版本暂不支持风控中心接口（404）。"
  }
  if (body?.code === "SITE_OPS_INSTANCE_DISABLED") {
    return "站点实例已禁用，请先启用该站点实例。"
  }
  if (body?.code === "SITE_OPS_UNAUTHORIZED") {
    return "上游 Admin API Key 已失效（401），请检查站点凭据。"
  }
  if (body?.code === "SITE_OPS_RATE_LIMITED") {
    return "上游触发限流（429），请稍后再试。"
  }
  return body?.error || body?.message || (err instanceof Error ? err.message : fallback)
}

function RiskControlConfigForm({
  instanceId,
  config,
  disabled,
  onReset,
  onUpdated,
  onAuthRequired,
}: {
  instanceId: number
  config: SiteOpsRiskControlConfig
  disabled?: boolean
  onReset: () => void
  onUpdated: (next: SiteOpsRiskControlConfig) => void
  onAuthRequired: () => void
}) {
  const [enabled, setEnabled] = useState(config.enabled)
  const [mode, setMode] = useState<SiteOpsRiskControlMode>(config.mode || "off")
  const [engine, setEngine] = useState<SiteOpsRiskControlEngine>(config.engine || "openai")
  const [baseURL, setBaseURL] = useState(config.base_url || "")
  const [model, setModel] = useState(config.model || "")
  const [timeoutMS, setTimeoutMS] = useState(String(config.timeout_ms ?? 3000))
  const [retryCount, setRetryCount] = useState(String(config.retry_count ?? 2))
  const [sampleRate, setSampleRate] = useState(String(config.sample_rate ?? 100))
  const [recordNonHits, setRecordNonHits] = useState(config.record_non_hits)
  const [preHashCheckEnabled, setPreHashCheckEnabled] = useState(config.pre_hash_check_enabled)
  const [emailOnHit, setEmailOnHit] = useState(config.email_on_hit)
  const [allGroups, setAllGroups] = useState(config.all_groups)
  const [groupIDsText, setGroupIDsText] = useState((config.group_ids ?? []).join(", "))

  const [autoBanEnabled, setAutoBanEnabled] = useState(config.auto_ban_enabled)
  const [banThreshold, setBanThreshold] = useState(String(config.ban_threshold ?? 10))
  const [violationWindowHours, setViolationWindowHours] = useState(String(config.violation_window_hours ?? 720))
  const [cyberPolicyExclude, setCyberPolicyExclude] = useState(config.cyber_policy_exclude_from_ban_count)
  const [blockStatus, setBlockStatus] = useState(String(config.block_status ?? 403))
  const [blockMessage, setBlockMessage] = useState(config.block_message || "")

  const [keywordMode, setKeywordMode] = useState<SiteOpsRiskControlKeywordMode>(
    config.keyword_blocking_mode || "keyword_and_api",
  )
  const [blockedKeywordsText, setBlockedKeywordsText] = useState((config.blocked_keywords ?? []).join("\n"))
  const [modelFilterType, setModelFilterType] = useState<SiteOpsRiskControlModelFilterType>(
    config.model_filter?.type || "all",
  )
  const [modelFilterModelsText, setModelFilterModelsText] = useState((config.model_filter?.models ?? []).join("\n"))

  const [workerCount, setWorkerCount] = useState(String(config.worker_count ?? 4))
  const [queueSize, setQueueSize] = useState(String(config.queue_size ?? 32768))
  const [hitRetentionDays, setHitRetentionDays] = useState(String(config.hit_retention_days ?? 180))
  const [nonHitRetentionDays, setNonHitRetentionDays] = useState(String(config.non_hit_retention_days ?? 3))

  const [thresholdDrafts, setThresholdDrafts] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = {}
    for (const [k, v] of Object.entries(config.thresholds ?? {})) {
      out[k] = String(v)
    }
    return out
  })

  const [apiKeysMode, setApiKeysMode] = useState<"append" | "replace">("append")
  const [newAPIKeysText, setNewAPIKeysText] = useState("")
  const [pendingDeleteHashes, setPendingDeleteHashes] = useState<string[]>([])
  const [clearAPIKey, setClearAPIKey] = useState(false)

  const [testPrompt, setTestPrompt] = useState("")
  const [testingKeys, setTestingKeys] = useState(false)
  const [testResult, setTestResult] = useState<SiteOpsRiskControlAPIKeyTestResult | null>(null)
  const [saving, setSaving] = useState(false)
  const [formError, setFormError] = useState("")

  const sortedThresholdKeys = Object.keys(thresholdDrafts).sort()

  function toggleDeleteHash(keyHash: string) {
    setPendingDeleteHashes((prev) =>
      prev.includes(keyHash) ? prev.filter((item) => item !== keyHash) : [...prev, keyHash],
    )
  }

  function buildThresholdPayload(): { ok: true; value: Record<string, number> } | { ok: false; key: string } {
    const out: Record<string, number> = {}
    for (const key of sortedThresholdKeys) {
      const parsed = parseThresholdField(thresholdDrafts[key] ?? "")
      if (parsed === null) {
        return { ok: false, key }
      }
      out[key] = parsed
    }
    return { ok: true, value: out }
  }

  async function handleSave(e: FormEvent) {
    e.preventDefault()
    if (disabled || saving) return

    const parsedTimeout = parseIntField(timeoutMS, 100, 30000)
    if (parsedTimeout === null) {
      setFormError("请求超时须为 100 ~ 30000 之间的整数（毫秒）。")
      return
    }
    const parsedRetry = parseIntField(retryCount, 0, 5)
    if (parsedRetry === null) {
      setFormError("失败重试次数须为 0 ~ 5 之间的整数。")
      return
    }
    const parsedSample = parseIntField(sampleRate, 0, 100)
    if (parsedSample === null) {
      setFormError("抽样比例须为 0 ~ 100 之间的整数。")
      return
    }
    const parsedBanThreshold = parseIntField(banThreshold, 1, 100000)
    if (parsedBanThreshold === null) {
      setFormError("自动封号阈值须为大于等于 1 的整数。")
      return
    }
    const parsedWindowHours = parseIntField(violationWindowHours, 1, 8760)
    if (parsedWindowHours === null) {
      setFormError("违规统计窗口须为 1 ~ 8760 之间的整数（小时）。")
      return
    }
    const parsedBlockStatus = parseIntField(blockStatus, 400, 599)
    if (parsedBlockStatus === null) {
      setFormError("拦截 HTTP 状态码须为 400 ~ 599 之间的整数。")
      return
    }
    const parsedWorkers = parseIntField(workerCount, 1, 64)
    if (parsedWorkers === null) {
      setFormError("异步工作线程数须为 1 ~ 64 之间的整数。")
      return
    }
    const parsedQueue = parseIntField(queueSize, 16, 1000000)
    if (parsedQueue === null) {
      setFormError("异步队列容量须为至少 16 的整数。")
      return
    }
    const parsedHitDays = parseIntField(hitRetentionDays, 1, 3650)
    const parsedNonHitDays = parseIntField(nonHitRetentionDays, 1, 3650)
    if (parsedHitDays === null || parsedNonHitDays === null) {
      setFormError("日志留存天数须为 1 ~ 3650 之间的整数。")
      return
    }

    const parsedGroupIDs: number[] = []
    if (!allGroups && groupIDsText.trim() !== "") {
      for (const token of groupIDsText.split(/[\s,，]+/)) {
        const s = token.trim()
        if (!s) continue
        if (!/^\d+$/.test(s) || Number(s) <= 0) {
          setFormError(`分组 ID 无效：${s}`)
          return
        }
        parsedGroupIDs.push(Number(s))
      }
    }

    const thresholdsRes = buildThresholdPayload()
    if (!thresholdsRes.ok) {
      setFormError(`类别阈值「${thresholdsRes.key}」须在 0 ~ 1 之间。`)
      return
    }

    setFormError("")
    setSaving(true)

    const newKeys = parseLines(newAPIKeysText)
    const payload: SiteOpsRiskControlUpdateConfigInput = {
      enabled,
      mode,
      engine,
      base_url: baseURL.trim(),
      model: model.trim(),
      timeout_ms: parsedTimeout,
      retry_count: parsedRetry,
      sample_rate: parsedSample,
      record_non_hits: recordNonHits,
      pre_hash_check_enabled: preHashCheckEnabled,
      email_on_hit: emailOnHit,
      all_groups: allGroups,
      group_ids: allGroups ? [] : parsedGroupIDs,
      auto_ban_enabled: autoBanEnabled,
      ban_threshold: parsedBanThreshold,
      violation_window_hours: parsedWindowHours,
      cyber_policy_exclude_from_ban_count: cyberPolicyExclude,
      block_status: parsedBlockStatus,
      block_message: blockMessage,
      keyword_blocking_mode: keywordMode,
      blocked_keywords: parseLines(blockedKeywordsText),
      model_filter: {
        type: modelFilterType,
        models: modelFilterType === "all" ? [] : parseModelList(modelFilterModelsText),
      },
      worker_count: parsedWorkers,
      queue_size: parsedQueue,
      hit_retention_days: parsedHitDays,
      non_hit_retention_days: parsedNonHitDays,
      ...(sortedThresholdKeys.length > 0 ? { thresholds: thresholdsRes.value } : {}),
    }

    if (clearAPIKey) {
      payload.clear_api_key = true
    } else {
      if (newKeys.length > 0) {
        payload.api_keys = newKeys
        payload.api_keys_mode = apiKeysMode
      }
      if (apiKeysMode !== "replace" && pendingDeleteHashes.length > 0) {
        payload.delete_api_key_hashes = pendingDeleteHashes
      }
    }

    try {
      const updated = await updateSiteOpsRiskControlConfig(instanceId, payload)
      toast.success("风控配置已保存到上游站点")
      onUpdated(updated)
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      const msg = extractRiskControlErrorMessage(err, "保存风控配置失败")
      setFormError(msg)
      toast.error(msg)
    } finally {
      setSaving(false)
    }
  }

  async function handleTestKeys() {
    if (disabled || testingKeys) return
    const parsedTimeout = parseIntField(timeoutMS, 100, 30000) ?? 3000
    const thresholdsRes = buildThresholdPayload()
    const newKeys = parseLines(newAPIKeysText)
    setTestingKeys(true)
    setFormError("")
    try {
      const res = await testSiteOpsRiskControlAPIKeys(instanceId, {
        engine,
        base_url: baseURL.trim() || undefined,
        model: model.trim() || undefined,
        timeout_ms: parsedTimeout,
        ...(thresholdsRes.ok && sortedThresholdKeys.length > 0 ? { thresholds: thresholdsRes.value } : {}),
        ...(newKeys.length > 0 ? { api_keys: newKeys } : {}),
        ...(testPrompt.trim() ? { prompt: testPrompt.trim() } : {}),
      })
      setTestResult(res)
      const okCount = (res.items ?? []).filter((item) => item.status === "ok").length
      toast.success(`测试完成：${okCount}/${res.items?.length ?? 0} 个 Key 可用`)
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      const msg = extractRiskControlErrorMessage(err, "测试审计 API Key 失败")
      setFormError(msg)
      toast.error(msg)
    } finally {
      setTestingKeys(false)
    }
  }

  const displayedKeyStatuses: SiteOpsRiskControlAPIKeyStatus[] =
    testResult?.items && testResult.items.length > 0 ? testResult.items : config.api_key_statuses ?? []

  return (
    <form className="space-y-4" onSubmit={handleSave}>
      {formError && (
        <div role="alert" className="flex items-start gap-2.5 rounded-xl border border-destructive/40 bg-destructive/10 px-4 py-3 text-xs text-destructive">
          <ShieldAlert className="mt-0.5 size-4 shrink-0" />
          <span>{formError}</span>
        </div>
      )}

      {/* 1. 基础策略 */}
      <Card className="gap-0 overflow-hidden rounded-xl shadow-xs">
        <CardHeader className="border-b bg-muted/25 px-4 py-3.5 [.border-b]:pb-3.5">
          <div className="flex items-center gap-2.5">
            <div className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <ShieldCheck className="size-3.5" />
            </div>
            <div>
              <CardTitle className="text-sm">基础策略与审计引擎</CardTitle>
              <CardDescription className="text-xs">直接读取并在线更新上游 Sub2API 站点的风控审核策略</CardDescription>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-4 py-4">
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
            <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2">
              <Label htmlFor="rc-enabled" className="text-xs font-medium">启用风控模块</Label>
              <Switch id="rc-enabled" checked={enabled} onCheckedChange={setEnabled} disabled={disabled} checkedChildren="开启" unCheckedChildren="关闭" />
            </div>
            <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2">
              <Label htmlFor="rc-record-non-hits" className="text-xs">记录未命中放行日志</Label>
              <Switch id="rc-record-non-hits" checked={recordNonHits} onCheckedChange={setRecordNonHits} disabled={disabled} />
            </div>
            <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2">
              <Label htmlFor="rc-pre-hash" className="text-xs">前置高危哈希缓存拦截</Label>
              <Switch id="rc-pre-hash" checked={preHashCheckEnabled} onCheckedChange={setPreHashCheckEnabled} disabled={disabled} />
            </div>
            <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2">
              <Label htmlFor="rc-email-hit" className="text-xs">违规命中时邮件告警</Label>
              <Switch id="rc-email-hit" checked={emailOnHit} onCheckedChange={setEmailOnHit} disabled={disabled} />
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">运行模式 (mode)</span>
              <select className={selectClass} value={mode} onChange={(e) => setMode(e.target.value)} disabled={disabled}>
                <option value="off">关闭 (off)</option>
                <option value="observe">仅观察记录 (observe)</option>
                <option value="pre_block">前置阻断 (pre_block)</option>
              </select>
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">审计引擎 (engine)</span>
              <select className={selectClass} value={engine} onChange={(e) => setEngine(e.target.value)} disabled={disabled}>
                <option value="openai">OpenAI Moderation</option>
                <option value="typesafe">TypeSafe SystemOne</option>
              </select>
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">审计模型</span>
              <Input value={model} onChange={(e) => setModel(e.target.value)} placeholder="omni-moderation-latest" disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">抽样比例 % (0~100)</span>
              <Input type="number" min={0} max={100} value={sampleRate} onChange={(e) => setSampleRate(e.target.value)} disabled={disabled} />
            </label>
          </div>

          <div className="grid gap-3 sm:grid-cols-3">
            <label className="grid gap-1 text-xs sm:col-span-2">
              <span className="text-muted-foreground">审计服务 Base URL</span>
              <Input value={baseURL} onChange={(e) => setBaseURL(e.target.value)} placeholder="https://api.openai.com" disabled={disabled} />
            </label>
            <div className="grid grid-cols-2 gap-2">
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">超时 (ms)</span>
                <Input type="number" min={100} max={30000} value={timeoutMS} onChange={(e) => setTimeoutMS(e.target.value)} disabled={disabled} />
              </label>
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">重试次数</span>
                <Input type="number" min={0} max={5} value={retryCount} onChange={(e) => setRetryCount(e.target.value)} disabled={disabled} />
              </label>
            </div>
          </div>

          <div className="space-y-2 rounded-xl border bg-muted/20 p-3">
            <div className="flex items-center gap-2">
              <Switch id="rc-all-groups" checked={allGroups} onCheckedChange={setAllGroups} disabled={disabled} />
              <Label htmlFor="rc-all-groups" className="text-xs font-medium">对全部分组生效</Label>
            </div>
            {!allGroups && (
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">限定生效分组 ID（英文逗号或空格分隔）</span>
                <Input value={groupIDsText} onChange={(e) => setGroupIDsText(e.target.value)} placeholder="例如: 1, 2, 5" disabled={disabled} />
              </label>
            )}
          </div>
        </CardContent>
      </Card>

      {/* 2. 自动封号与拦截响应 */}
      <Card className="gap-0 overflow-hidden rounded-xl shadow-xs">
        <CardHeader className="border-b bg-muted/25 px-4 py-3.5 [.border-b]:pb-3.5">
          <div className="flex items-center gap-2.5">
            <div className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-destructive/10 text-destructive">
              <Ban className="size-3.5" />
            </div>
            <CardTitle className="text-sm">自动封号与阻断响应</CardTitle>
          </div>
        </CardHeader>
        <CardContent className="space-y-4 py-4">
          <div className="grid gap-2 sm:grid-cols-2">
            <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2">
              <Label htmlFor="rc-auto-ban" className="text-xs font-medium">命中累计自动封号</Label>
              <Switch id="rc-auto-ban" checked={autoBanEnabled} onCheckedChange={setAutoBanEnabled} disabled={disabled} checkedChildren="启用" unCheckedChildren="关闭" />
            </div>
            <div className="flex items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2">
              <Label htmlFor="rc-cyber-excl" className="text-xs">排除 cyber_policy 命中出封号计数</Label>
              <Switch id="rc-cyber-excl" checked={cyberPolicyExclude} onCheckedChange={setCyberPolicyExclude} disabled={disabled} />
            </div>
          </div>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">封号累计次数阈值</span>
              <Input type="number" min={1} value={banThreshold} onChange={(e) => setBanThreshold(e.target.value)} disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">统计窗口（小时）</span>
              <Input type="number" min={1} max={8760} value={violationWindowHours} onChange={(e) => setViolationWindowHours(e.target.value)} disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">阻断 HTTP 状态码</span>
              <Input type="number" min={400} max={599} value={blockStatus} onChange={(e) => setBlockStatus(e.target.value)} disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">阻断提示消息</span>
              <Input value={blockMessage} onChange={(e) => setBlockMessage(e.target.value)} disabled={disabled} />
            </label>
          </div>
        </CardContent>
      </Card>

      {/* 3. 关键词、模型过滤与队列留存 */}
      <Card className="gap-0 overflow-hidden rounded-xl shadow-xs">
        <CardHeader className="border-b bg-muted/25 px-4 py-3.5 [.border-b]:pb-3.5">
          <div className="flex items-center gap-2.5">
            <div className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <Filter className="size-3.5" />
            </div>
            <CardTitle className="text-sm">关键词规则、模型范围与队列留存</CardTitle>
          </div>
        </CardHeader>
        <CardContent className="space-y-4 py-4">
          <div className="grid gap-4 lg:grid-cols-2">
            <div className="space-y-2">
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">关键词拦截策略</span>
                <select className={selectClass} value={keywordMode} onChange={(e) => setKeywordMode(e.target.value)} disabled={disabled}>
                  <option value="keyword_and_api">本地关键词 + API 审计 (keyword_and_api)</option>
                  <option value="keyword_only">仅本地关键词 (keyword_only)</option>
                  <option value="api_only">仅 API 审计 (api_only)</option>
                </select>
              </label>
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">敏感拦截关键词（每行一个，当前 {(parseLines(blockedKeywordsText)).length} 条）</span>
                <Textarea rows={4} value={blockedKeywordsText} onChange={(e) => setBlockedKeywordsText(e.target.value)} placeholder="每行输入一个关键词" disabled={disabled} />
              </label>
            </div>
            <div className="space-y-2">
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">模型过滤范围</span>
                <select className={selectClass} value={modelFilterType} onChange={(e) => setModelFilterType(e.target.value)} disabled={disabled}>
                  <option value="all">审计全部模型 (all)</option>
                  <option value="include">仅审计指定模型 (include)</option>
                  <option value="exclude">排除指定模型 (exclude)</option>
                </select>
              </label>
              {modelFilterType !== "all" && (
                <label className="grid gap-1 text-xs">
                  <span className="text-muted-foreground">模型列表（每行或英文逗号分隔）</span>
                  <Textarea rows={4} value={modelFilterModelsText} onChange={(e) => setModelFilterModelsText(e.target.value)} placeholder="gpt-4o&#10;claude-sonnet-4-5" disabled={disabled} />
                </label>
              )}
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">异步工作线程数</span>
              <Input type="number" min={1} max={64} value={workerCount} onChange={(e) => setWorkerCount(e.target.value)} disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">异步队列容量</span>
              <Input type="number" min={16} value={queueSize} onChange={(e) => setQueueSize(e.target.value)} disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">命中日志保留天数</span>
              <Input type="number" min={1} max={3650} value={hitRetentionDays} onChange={(e) => setHitRetentionDays(e.target.value)} disabled={disabled} />
            </label>
            <label className="grid gap-1 text-xs">
              <span className="text-muted-foreground">未命中日志保留天数</span>
              <Input type="number" min={1} max={3650} value={nonHitRetentionDays} onChange={(e) => setNonHitRetentionDays(e.target.value)} disabled={disabled} />
            </label>
          </div>
        </CardContent>
      </Card>

      {/* 4. 风险分类阈值 */}
      {sortedThresholdKeys.length > 0 && (
        <Card className="gap-0 overflow-hidden rounded-xl shadow-xs">
          <CardHeader className="border-b bg-muted/25 px-4 py-3.5 [.border-b]:pb-3.5">
            <div className="flex items-center gap-2.5">
              <div className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-amber-500/10 text-amber-600 dark:text-amber-400">
                <Gauge className="size-3.5" />
              </div>
              <div>
                <CardTitle className="text-sm">分类风险阈值 (0 ~ 1)</CardTitle>
                <CardDescription className="text-xs">得分大于或等于对应类别阈值时判定为命中</CardDescription>
              </div>
            </div>
          </CardHeader>
          <CardContent className="py-4">
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              {sortedThresholdKeys.map((cat) => (
                <label key={cat} className="grid gap-1 text-xs">
                  <span className="truncate text-muted-foreground" title={cat}>
                    {categoryLabels[cat] ?? cat}
                  </span>
                  <Input
                    type="number"
                    step="0.01"
                    min={0}
                    max={1}
                    value={thresholdDrafts[cat] ?? ""}
                    onChange={(e) => setThresholdDrafts((prev) => ({ ...prev, [cat]: e.target.value }))}
                    disabled={disabled}
                  />
                </label>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      {/* 5. 审计 API Keys 与在线试测 */}
      <Card className="gap-0 overflow-hidden rounded-xl shadow-xs">
        <CardHeader className="border-b bg-muted/25 px-4 py-3.5 [.border-b]:pb-3.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2.5">
              <div className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-emerald-500/10 text-emerald-600 dark:text-emerald-400">
                <KeyRound className="size-3.5" />
              </div>
              <div>
                <CardTitle className="text-sm">审计 API Keys 与在线连通性 / Prompt 试测</CardTitle>
                <CardDescription className="text-xs">
                  当前已配置 {config.api_key_count} 个 Key（主掩码：{config.api_key_masked || "未配置"}）；新录入 Key 提交后不会回显明文
                </CardDescription>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Checkbox id="rc-clear-keys" checked={clearAPIKey} onCheckedChange={(v) => setClearAPIKey(v === true)} disabled={disabled} />
              <Label htmlFor="rc-clear-keys" className="text-xs text-destructive">保存时清空全部已有 Key</Label>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-4 py-4">
          {displayedKeyStatuses.length > 0 && (
            <div className="space-y-2 rounded-xl border bg-muted/15 p-3.5">
              <p className="text-xs font-medium text-muted-foreground">已保存 Key 状态</p>
              <div className="divide-y text-xs">
                {displayedKeyStatuses.map((item) => {
                  const markedDelete = pendingDeleteHashes.includes(item.key_hash)
                  return (
                    <div key={`${item.index}-${item.key_hash}`} className="flex flex-wrap items-center justify-between gap-2 py-2.5 first:pt-0 last:pb-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-mono font-medium">#{item.index + 1} {item.masked || item.key_hash}</span>
                        {keyStatusBadge(item.status)}
                        <span className="text-muted-foreground tabular-nums">
                          成功 {item.success_count} · 失败 {item.failure_count} · 延迟 {formatDurationMS(item.last_latency_ms)}
                        </span>
                        {item.last_http_status > 0 && (
                          <Badge variant="outline" className="tabular-nums">HTTP {item.last_http_status}</Badge>
                        )}
                      </div>
                      {item.key_hash && !clearAPIKey && (
                        <Button
                          type="button"
                          size="sm"
                          variant={markedDelete ? "destructive" : "ghost"}
                          className="h-7 px-2 text-xs"
                          disabled={disabled}
                          onClick={() => toggleDeleteHash(item.key_hash)}
                        >
                          <Trash2 className="size-3.5" />
                          {markedDelete ? "已标记删除（点击撤销）" : "删除此 Key"}
                        </Button>
                      )}
                      {item.last_error && (
                        <p className="w-full break-all text-[11px] text-destructive">{item.last_error}</p>
                      )}
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {!clearAPIKey && (
            <div className="grid gap-3 lg:grid-cols-3">
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">新增 Key 写入方式</span>
                <select
                  className={selectClass}
                  value={apiKeysMode}
                  onChange={(e) => setApiKeysMode(e.target.value as "append" | "replace")}
                  disabled={disabled}
                >
                  <option value="append">追加到现有 Key 池 (append)</option>
                  <option value="replace">替换全部现有 Key (replace)</option>
                </select>
              </label>
              <label className="grid gap-1 text-xs lg:col-span-2">
                <span className="text-muted-foreground">录入新审计 API Keys（每行一个，留空表示不新增）</span>
                <Textarea
                  rows={2}
                  value={newAPIKeysText}
                  onChange={(e) => setNewAPIKeysText(e.target.value)}
                  placeholder="sk-..."
                  disabled={disabled}
                />
              </label>
            </div>
          )}

          <div className="space-y-3 rounded-xl border bg-muted/20 p-3.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold">在线测试 Key / Prompt 试审</span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 gap-1.5 text-xs"
                disabled={disabled || testingKeys}
                onClick={() => { void handleTestKeys() }}
              >
                <FlaskConical className="size-3.5" />
                {testingKeys ? "正在测试…" : "测试 Key 连通性与审计效果"}
              </Button>
            </div>
            <Textarea
              rows={2}
              value={testPrompt}
              onChange={(e) => setTestPrompt(e.target.value)}
              placeholder="可选：输入一段测试文本（Prompt），验证当前阈值下是否触发命中"
              disabled={disabled || testingKeys}
            />
            {testResult?.audit_result && (
              <div className="space-y-2.5 rounded-xl border bg-background p-3.5 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-medium">试审结果：</span>
                    {testResult.audit_result.flagged ? (
                      <Badge variant="destructive">命中风险规则</Badge>
                    ) : (
                      <Badge variant="outline" className="border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300">
                        <CheckCircle2 className="mr-1 size-3" />
                        安全放行
                      </Badge>
                    )}
                    <span className="text-muted-foreground">
                      最高分类：{testResult.audit_result.highest_category || "-"}（得分 {decimal(testResult.audit_result.highest_score, 4)}）
                    </span>
                  </div>
                  {testResult.audit_result.engine_meta && (
                    <span className="font-mono text-[11px] text-muted-foreground">
                      {testResult.audit_result.engine_meta.engine} · {testResult.audit_result.engine_meta.model}
                    </span>
                  )}
                </div>
                {Object.keys(testResult.audit_result.category_scores ?? {}).length > 0 && (
                  <div className="grid gap-1.5 sm:grid-cols-3 lg:grid-cols-4">
                    {Object.entries(testResult.audit_result.category_scores)
                      .sort((a, b) => b[1] - a[1])
                      .map(([cat, score]) => {
                        const th = testResult.audit_result?.thresholds?.[cat]
                        const hit = th !== undefined && score >= th
                        return (
                          <div key={cat} className={`rounded-lg border px-2.5 py-1.5 tabular-nums ${hit ? "border-destructive/50 bg-destructive/10 text-destructive" : "bg-muted/20 text-muted-foreground"}`}>
                            <div className="truncate font-medium">{cat}</div>
                            <div>{decimal(score, 4)} {th !== undefined ? `/ 阈值 ${decimal(th, 2)}` : ""}</div>
                          </div>
                        )
                      })}
                  </div>
                )}
              </div>
            )}
          </div>
        </CardContent>
      </Card>

      <div className="flex flex-wrap items-center justify-end gap-2 rounded-xl border bg-card p-3 shadow-xs">
        <Button type="button" variant="outline" size="sm" className="h-8 text-xs" disabled={saving} onClick={onReset}>
          放弃未保存修改
        </Button>
        <Button type="submit" size="sm" className="h-8 gap-1.5 text-xs" disabled={disabled || saving}>
          <Save className="size-3.5" />
          {saving ? "保存中…" : "保存风控配置"}
        </Button>
      </div>
    </form>
  )
}

export function RiskControlConfigSection({
  instanceId,
  config,
  loading,
  error,
  disabled,
  onReload,
  onUpdated,
  onAuthRequired,
}: {
  instanceId: number
  config: SiteOpsRiskControlConfig | null
  loading: boolean
  error?: string
  disabled?: boolean
  onReload: () => void
  onUpdated: (next: SiteOpsRiskControlConfig) => void
  onAuthRequired: () => void
}) {
  const [configVersion, setConfigVersion] = useState(0)
  const [resetCount, setResetCount] = useState(0)
  const [lastConfigRef, setLastConfigRef] = useState<SiteOpsRiskControlConfig | null>(config)

  if (config !== lastConfigRef) {
    setLastConfigRef(config)
    setConfigVersion((v) => v + 1)
  }

  if (loading && !config) {
    return (
      <div role="status" className="flex items-center gap-2 rounded-xl border bg-card px-4 py-6 text-xs text-muted-foreground shadow-xs">
        <Loader2 className="size-4 animate-spin text-primary" />
        <span>正在从上游站点读取风控配置…</span>
      </div>
    )
  }

  if (!config) {
    return (
      <Card className="rounded-xl shadow-xs">
        <CardContent className="flex flex-wrap items-center justify-between gap-3 py-5">
          <p role={error ? "alert" : "status"} className={error ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
            {error || "暂未获取到风控配置。"}
          </p>
          <Button size="sm" variant="outline" className="h-8 gap-1.5 text-xs" onClick={onReload} disabled={loading}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            重新读取配置
          </Button>
        </CardContent>
      </Card>
    )
  }

  return (
    <div className="space-y-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        {error ? (
          <div role="alert" className="flex items-center gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            <ShieldAlert className="size-3.5 shrink-0" />
            <span>{error}</span>
          </div>
        ) : <span />}
        <Button size="sm" variant="outline" className="h-8 gap-1.5 text-xs" onClick={onReload} disabled={loading}>
          <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
          从上游重载配置
        </Button>
      </div>
      <RiskControlConfigForm
        key={`${instanceId}:${configVersion}:${resetCount}`}
        instanceId={instanceId}
        config={config}
        disabled={disabled}
        onReset={() => setResetCount((c) => c + 1)}
        onUpdated={onUpdated}
        onAuthRequired={onAuthRequired}
      />
    </div>
  )
}
