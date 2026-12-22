import { useEffect, useId, useRef, useState } from "react"
import { toast } from "sonner"
import {
  ChevronDown,
  ChevronRight,
  KeyRound,
  Loader2,
  RefreshCw,
  Save,
  Sparkles,
} from "lucide-react"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { serializeDetectorFields } from "@/lib/detector-params"
import { DetectorQuietHours, validateOverride } from "@/components/intelligence/quiet-hours"
import { apiFetch } from "@/lib/api"
import type {
  DetectorConfigInput,
  DetectorMeta,
  DetectorParamField,
  ProbeDetectorConfig,
  ProbeTarget,
  QuietHoursConfig,
  QuietHoursOverride,
} from "@/lib/api-types"
import {
  formatIntervalHuman,
  REASONING_EFFORT_OPTIONS,
} from "@/components/intelligence/shared"
import { cn } from "@/lib/utils"

interface DetectorsDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  target: ProbeTarget | null
  detectors: DetectorMeta[]
  onSaved: () => void
}

interface EditableDetector {
  quiet_hours: QuietHoursOverride
  speed_quiet_hours: QuietHoursOverride
  detector_key: string
  enabled: boolean
  model_name: string
  reasoning_effort: string
  interval_seconds: string
  timeout_seconds: string
  originalTimeout?: number
  originalBudget?: number | bigint
  alert_enabled: boolean
  alert_threshold: string
  embed_visible: boolean
  params: Record<string, unknown>
}

function parseDetectorIntInput(
  raw: string,
  fallback: number,
  min: number,
  max?: number,
  allowEmptyFallback = false,
): number | null {
  const trimmed = raw.trim()
  if (trimmed === "") {
    return allowEmptyFallback ? fallback : null
  }
  const n = Number(trimmed)
  if (!Number.isFinite(n) || !Number.isInteger(n) || n < min) {
    return null
  }
  if (max !== undefined && n > max) {
    return null
  }
  return n
}

function parseRunLimit<T extends number | bigint>(
  raw: unknown,
  min: number,
  max: number,
  original?: T,
): number | T | null {
  if (raw != null && typeof raw !== "string" && typeof raw !== "number" && typeof raw !== "bigint") {
    return null
  }
  const text = String(raw ?? "").trim()
  if (text === "") return 0
  if (original !== undefined && text === String(original)) return original
  if (!/^[0-9]+$/.test(text)) return null
  const n = Number(text)
  return Number.isSafeInteger(n) && (n === 0 || (n >= min && n <= max))
    ? n
    : null
}

function runLimitHelp(min: number, max: number, unit: string, legacy: boolean) {
  const range = `留空或填 0 使用默认值，有效范围为 ${min}–${max} ${unit}。`
  return legacy ? `${range} 旧值可保留，修改后使用新范围。` : range
}

function parseParamsObject(raw?: string): Record<string, unknown> {
  if (!raw || !raw.trim()) return {}
  try {
    const params = JSON.parse(raw) as Record<string, unknown> | null
    if (!params || typeof params !== "object" || Array.isArray(params)) return {}

    // Read the original top-level token before JSON.parse can round a legacy integer.
    // Go's struct decoder matches this field case-insensitively and skips null.
    delete params.max_tokens
    let depth = 0
    for (const match of raw.matchAll(/"(?:[^"\\]|\\.)*"|[{}[\]]/g)) {
      const token = match[0]
      if (token === "{" || token === "[") {
        depth += 1
      } else if (token === "}" || token === "]") {
        depth -= 1
      } else if (depth === 1 && String(JSON.parse(token)).toLowerCase() === "max_tokens") {
        const source = raw.slice(match.index + token.length).match(/^\s*:\s*("(?:[^"\\]|\\.)*"|[^,}\s]+)/)?.[1]
        if (source === undefined || source === "null") continue
        if (/^-?[0-9]+$/.test(source)) {
          const value = Number(source)
          params.max_tokens = Number.isSafeInteger(value) ? value : BigInt(source)
        } else {
          params.max_tokens = source
        }
      }
    }
    return params
  } catch {
    // ignore malformed
  }
  return {}
}

function buildDefaultParams(meta: DetectorMeta): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const f of meta.params_schema ?? []) {
    if (f.default !== undefined && (f.key !== "max_tokens" || f.max === undefined)) {
      out[f.key] = f.default
    }
  }
  return normalizePelicanParams(meta, out)
}

function normalizeSelectParams(
  meta: DetectorMeta,
  params: Record<string, unknown>,
): Record<string, unknown> {
  const out = { ...params }
  for (const field of meta.params_schema ?? []) {
    if (field.type !== "select" || !field.options?.length) continue
    const current = String(out[field.key] ?? "")
    if (!field.options.includes(current)) {
      out[field.key] = field.default ?? field.options[0]
    }
  }
  return normalizePelicanParams(meta, out)
}

const pelicanBuiltinVersion = "鹈鹕原版html"

interface PelicanVersion {
  name: string
  prompt: string
}

function pelicanVersions(params: Record<string, unknown>): PelicanVersion[] {
  if (!Array.isArray(params.versions)) return []
  return params.versions.flatMap((item) => {
    if (!item || typeof item !== "object") return []
    const row = item as { name?: unknown; prompt?: unknown }
    const name = String(row.name ?? "").trim()
    const prompt = String(row.prompt ?? "")
    return name ? [{ name, prompt }] : []
  })
}

function pelicanBuiltinPrompt(meta: DetectorMeta): string {
  const field = meta.params_schema?.find((item) => item.key === "prompt")
  return String(field?.default ?? "")
}

function normalizePelicanParams(
  meta: DetectorMeta,
  params: Record<string, unknown>,
): Record<string, unknown> {
  if (meta.key !== "pelican") return params
  const versions = pelicanVersions(params)
  const names = new Set(versions.map((item) => item.name))
  let version = String(params.version ?? "").trim()
  if (!version) {
    const legacy = String(params.variant ?? "").trim().toLowerCase()
    version =
      legacy === "original" || legacy === "all-in-one" || legacy === ""
        ? pelicanBuiltinVersion
        : String(params.variant ?? "").trim()
  }
  if (version !== pelicanBuiltinVersion && !names.has(version)) {
    version = pelicanBuiltinVersion
  }
  const builtin = pelicanBuiltinPrompt(meta)
  let prompt = String(params.prompt ?? "")
  if (version !== pelicanBuiltinVersion) {
    prompt = versions.find((item) => item.name === version)?.prompt ?? prompt
  } else if (!prompt.trim()) {
    prompt = builtin
  }
  return { ...params, version, prompt, versions }
}

function serializeParams(
  meta: DetectorMeta,
  params: Record<string, unknown>,
): string {
  const { out, legacyBudget } = serializeDetectorFields(meta, params)
  if (meta.key === "pelican") {
    const builtin = pelicanBuiltinPrompt(meta).trim()
    const version = String(params.version ?? pelicanBuiltinVersion).trim() || pelicanBuiltinVersion
    const prompt = String(params.prompt ?? "").trim()
    const versions = pelicanVersions(params).map((item) =>
      item.name === version ? { ...item, prompt } : item,
    )
    out.version = version
    if (version === pelicanBuiltinVersion) {
      if (prompt && prompt !== builtin) out.prompt = prompt
      else delete out.prompt
      if (versions.length > 0) out.versions = versions
    } else {
      delete out.prompt
      out.versions = versions
    }
    delete out.variant
  }
  if (legacyBudget !== undefined) {
    // params_json embeds an integer literal so persisted 64-bit values stay exact.
    const fields = JSON.stringify(out).slice(1, -1)
    return `{${fields ? `${fields},` : ""}"max_tokens":${legacyBudget}}`
  }
  return Object.keys(out).length > 0 ? JSON.stringify(out) : ""
}

// 记录正在托管渠道 Key 的目标 ID，保证关闭并重开抽屉时仍与拉取模型保持互斥。
const ensuringKeyTargetIDs = new Set<number>()

export function DetectorsDrawer({
  open,
  onOpenChange,
  target,
  detectors,
  onSaved,
}: DetectorsDrawerProps) {
  const targetID = target?.id ?? null
  const [rows, setRows] = useState<Record<string, EditableDetector>>({})
  const [quietHours, setQuietHours] = useState<QuietHoursConfig | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadedTargetID, setLoadedTargetID] = useState<number | null>(null)
  const canSave = targetID !== null && loadedTargetID === targetID && !loading
  const [saving, setSaving] = useState(false)
  const [models, setModels] = useState<string[]>([])
  const [loadingModels, setLoadingModels] = useState(false)
  const [ensuringKey, setEnsuringKey] = useState(false)
  const [openSelectKey, setOpenSelectKey] = useState<string | null>(null)
  const [advancedOpen, setAdvancedOpen] = useState<Record<string, boolean>>({})

  const sessionRef = useRef(0)
  const currentTargetIDRef = useRef<number | null>(null)
  const modelsReqSeqRef = useRef(0)
  const inFlightModelsRef = useRef<Promise<string[]> | null>(null)

  useEffect(() => {
    const session = ++sessionRef.current
    currentTargetIDRef.current = open ? targetID : null
    modelsReqSeqRef.current += 1
    inFlightModelsRef.current = null
    setLoadingModels(false)
    setOpenSelectKey(null)
    setAdvancedOpen({})
    setModels([])
    setRows({})
    setQuietHours(null)
    setLoadedTargetID(null)

    if (!open || !targetID) {
      setEnsuringKey(false)
      return
    }

    let cancelled = false
    setLoading(true)
    setEnsuringKey(ensuringKeyTargetIDs.has(targetID))

    Promise.all([
      apiFetch<ProbeDetectorConfig[]>(`/intelligence/targets/${targetID}/detectors`),
      apiFetch<QuietHoursConfig>("/intelligence/quiet-hours"),
    ])
      .then(([savedList, globalQuietHours]) => {
        if (cancelled || sessionRef.current !== session) return
        setQuietHours(globalQuietHours)
        const byKey = new Map<string, ProbeDetectorConfig>()
        for (const item of savedList ?? []) {
          byKey.set(item.detector_key, item)
        }
        const next: Record<string, EditableDetector> = {}
        for (const meta of detectors) {
          const existing = byKey.get(meta.key)
          const savedParams = parseParamsObject(existing?.params_json)
          const savedBudget = savedParams.max_tokens
          const budgetLimit = meta.params_schema?.find((field) => field.key === "max_tokens")?.max
          if (budgetLimit !== undefined && savedBudget === 0) delete savedParams.max_tokens
          const savedTimeout = existing?.timeout_seconds
          const timeoutRange = meta.timeout_range
          const originalTimeout = timeoutRange && savedTimeout !== undefined &&
            parseRunLimit(savedTimeout, timeoutRange.min, timeoutRange.max) === null
            ? savedTimeout
            : undefined
          const originalBudget = meta.key === "custom_prompt" &&
            (typeof savedBudget === "bigint" ||
              (typeof savedBudget === "number" && Number.isSafeInteger(savedBudget) &&
                budgetLimit !== undefined && (savedBudget < 0 || savedBudget > budgetLimit)))
            ? savedBudget
            : undefined
          next[meta.key] = {
            quiet_hours: existing?.quiet_hours ?? {},
            speed_quiet_hours: existing?.speed_quiet_hours ?? {},
            detector_key: meta.key,
            enabled: existing ? existing.enabled : false,
            model_name: existing?.model_name ?? "",
            reasoning_effort: existing?.reasoning_effort || "omit",
            interval_seconds: String(
              existing?.interval_seconds || meta.default_interval_seconds,
            ),
            timeout_seconds: savedTimeout && savedTimeout !== meta.default_timeout_seconds
              ? String(savedTimeout)
              : "",
            originalTimeout,
            originalBudget,
            alert_enabled: existing
              ? existing.alert_enabled
              : (meta.default_alert_enabled ?? true),
            alert_threshold: String(
              existing?.alert_threshold || meta.default_alert_threshold,
            ),
            embed_visible: existing
              ? existing.embed_visible
              : meta.supports_embed,
            params: normalizeSelectParams(meta, {
              ...buildDefaultParams(meta),
              ...savedParams,
            }),
          }
        }
        setRows(next)
        setLoadedTargetID(targetID)
      })
      .catch((err) => {
        if (!cancelled && sessionRef.current === session) {
          toast.error(err instanceof Error ? err.message : "加载插件配置失败")
        }
      })
      .finally(() => {
        if (!cancelled && sessionRef.current === session) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [open, targetID, detectors])

  function updateRow(key: string, patch: Partial<EditableDetector>) {
    setRows((prev) => {
      const cur = prev[key]
      if (!cur) return prev
      return { ...prev, [key]: { ...cur, ...patch } }
    })
  }

  function updateParams(detectorKey: string, patch: Record<string, unknown>) {
    setRows((prev) => {
      const cur = prev[detectorKey]
      if (!cur) return prev
      return {
        ...prev,
        [detectorKey]: {
          ...cur,
          params: { ...cur.params, ...patch },
        },
      }
    })
  }
  function updateParam(detectorKey: string, paramKey: string, value: unknown) {
    updateParams(detectorKey, { [paramKey]: value })
  }

  function applyModelToAll(modelName: string) {
    if (!modelName) return
    setRows((prev) => {
      const next: Record<string, EditableDetector> = {}
      for (const [k, v] of Object.entries(prev)) {
        next[k] = { ...v, model_name: modelName }
      }
      return next
    })
    toast.success(`已将全部插件模型设为 ${modelName}`)
  }

  async function handleFetchModels(triggerDetectorKey?: string) {
    if (!targetID || ensuringKeyTargetIDs.has(targetID)) return
    if (inFlightModelsRef.current) return

    const session = sessionRef.current
    const reqSeq = ++modelsReqSeqRef.current
    const hadExisting = models.length > 0
    setLoadingModels(true)

    const req = apiFetch<string[]>(`/intelligence/targets/${targetID}/models`)
    inFlightModelsRef.current = req

    try {
      const raw = await req
      if (sessionRef.current !== session || modelsReqSeqRef.current !== reqSeq) {
        return
      }
      const list = Array.isArray(raw) ? raw : []
      setModels(list)
      if (list.length === 0) {
        setOpenSelectKey(null)
        toast.warning("上游返回空模型列表")
      } else {
        toast.success(`成功拉取 ${list.length} 个可用模型`)
        if (triggerDetectorKey) {
          setOpenSelectKey(triggerDetectorKey)
        }
      }
    } catch (err) {
      if (sessionRef.current !== session || modelsReqSeqRef.current !== reqSeq) {
        return
      }
      toast.error(
        err instanceof Error
          ? err.message
          : hadExisting
            ? "刷新模型失败，已保留上次列表"
            : "拉取模型失败",
      )
    } finally {
      if (inFlightModelsRef.current === req) {
        inFlightModelsRef.current = null
      }
      if (sessionRef.current === session && modelsReqSeqRef.current === reqSeq) {
        setLoadingModels(false)
      }
    }
  }

  async function handleEnsureKey() {
    if (!targetID || ensuringKeyTargetIDs.has(targetID) || inFlightModelsRef.current) {
      return
    }
    const tid = targetID
    ensuringKeyTargetIDs.add(tid)
    setEnsuringKey(true)
    try {
      const updated = await apiFetch<ProbeTarget>(
        `/intelligence/targets/${tid}/ensure-key`,
        { method: "POST" },
      )
      if (currentTargetIDRef.current === tid) {
        modelsReqSeqRef.current += 1
        inFlightModelsRef.current = null
        setLoadingModels(false)
        setModels([])
        setOpenSelectKey(null)
        toast.success(
          `已托管 Key：${updated.api_key_hint || updated.api_key_name}，可重新拉取模型列表`,
        )
      } else {
        toast.success(`已托管 Key：${updated.api_key_hint || updated.api_key_name}`)
      }
      onSaved()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "托管 Key 失败")
    } finally {
      ensuringKeyTargetIDs.delete(tid)
      if (currentTargetIDRef.current === tid) {
        setEnsuringKey(false)
      }
    }
  }

  async function handleSave() {
    if (!target || !canSave || saving) return
    const items: DetectorConfigInput[] = []
    for (const meta of detectors) {
      const row = rows[meta.key]
      if (!row) continue
      const quietError = validateOverride(row.quiet_hours)
      const speedError = meta.key === "liveness" && validateOverride(row.speed_quiet_hours)
      if (quietError || speedError) {
        toast.error(`「${meta.name}」${quietError ?? "测速" + speedError}`)
        return
      }
      if (row.enabled) {
        if (!row.model_name.trim()) {
          toast.error(`请为已开启的「${meta.name}」填写测试模型 ID`)
          return
        }
        for (const field of meta.params_schema ?? []) {
          if (!field.required) continue
          const val = row.params[field.key]
          if (
            val === undefined ||
            val === null ||
            (typeof val === "string" && val.trim() === "")
          ) {
            toast.error(`请为已开启的「${meta.name}」填写「${field.label}」`)
            return
          }
        }
      }
      const intervalSeconds = parseDetectorIntInput(
        row.interval_seconds,
        meta.default_interval_seconds,
        60,
        undefined,
        !row.enabled,
      )
      if (intervalSeconds === null) {
        toast.error(`「${meta.name}」执行周期须为不少于 60 的整数秒`)
        return
      }
      const timeoutRange = meta.timeout_range
      const timeoutSeconds = timeoutRange
        ? parseRunLimit(row.timeout_seconds, timeoutRange.min, timeoutRange.max, row.originalTimeout)
        : parseDetectorIntInput(row.timeout_seconds, meta.default_timeout_seconds, 5, undefined, true)
      if (timeoutSeconds === null) {
        if (meta.key === "prompt_cache") {
          setAdvancedOpen((prev) => ({ ...prev, [meta.key]: true }))
        }
        toast.error(timeoutRange
          ? `「${meta.name}」单次超时须为 0 或 ${timeoutRange.min}–${timeoutRange.max} 的整数秒`
          : `「${meta.name}」单次超时须为不少于 5 的整数秒`)
        return
      }
      const params = { ...row.params }
      for (const field of meta.params_schema ?? []) {
        if (field.type !== "number" || field.max === undefined) continue
        const min = Math.max(1, field.min ?? 1)
        if (field.key === "max_tokens") {
          const budget = parseRunLimit(params.max_tokens, min, field.max, row.originalBudget)
          if (budget === null) {
            if (meta.key === "prompt_cache") {
              setAdvancedOpen((prev) => ({ ...prev, [meta.key]: true }))
            }
            toast.error(`「${meta.name}」${field.label}须为 0 或 ${min}–${field.max} 的整数`)
            return
          }
          params.max_tokens = budget
          continue
        }
        const fallback = typeof field.default === "number" ? field.default : min
        const rawText = params[field.key] === undefined || params[field.key] === null
          ? ""
          : String(params[field.key])
        const parsed = parseDetectorIntInput(rawText, fallback, min, field.max, true)
        if (parsed === null) {
          if (meta.key === "prompt_cache") {
            setAdvancedOpen((prev) => ({ ...prev, [meta.key]: true }))
          }
          toast.error(
            `「${meta.name}」${field.label}须为 ${min}–${field.max}${field.unit ? ` ${field.unit}` : ""} 的整数`,
          )
          return
        }
        params[field.key] = parsed
      }
      const alertThreshold = parseDetectorIntInput(
        row.alert_threshold,
        meta.default_alert_threshold,
        1,
        20,
        !row.enabled,
      )
      if (alertThreshold === null) {
        toast.error(`「${meta.name}」连续异常次数须为 1~20 的整数`)
        return
      }
      items.push({
        detector_key: meta.key,
        quiet_hours: row.quiet_hours,
        speed_quiet_hours: meta.key === "liveness" ? row.speed_quiet_hours : undefined,
        enabled: row.enabled,
        model_name: row.model_name.trim(),
        reasoning_effort: meta.supports_reasoning
          ? row.reasoning_effort || "omit"
          : "omit",
        interval_seconds: intervalSeconds,
        timeout_seconds: timeoutSeconds,
        alert_enabled: row.alert_enabled,
        alert_threshold: alertThreshold,
        params_json: serializeParams(meta, params),
        embed_visible: meta.supports_embed ? row.embed_visible : false,
      })
    }

    const session = sessionRef.current
    setSaving(true)
    try {
      await apiFetch(`/intelligence/targets/${target.id}/detectors`, {
        method: "PUT",
        body: JSON.stringify({ items }),
      })
      toast.success("插拔式检测配置已保存并立即纳入后台调度")
      onSaved()
      if (sessionRef.current === session) onOpenChange(false)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "保存插件配置失败")
    } finally {
      setSaving(false)
    }
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className="flex w-full flex-col gap-0 p-0 sm:max-w-2xl"
      >
        <SheetHeader className="border-b border-border px-5 py-4">
          <SheetTitle>
            插拔式检测配置 · {target?.name ?? ""}
          </SheetTitle>
          <SheetDescription>
            {quietHours?.enabled
              ? `全站低谷 ${quietHours.start} 至 ${quietHours.end < quietHours.start ? "次日 " : ""}${quietHours.end}（${quietHours.timezone}）`
              : "可按需开启检测器并分别指定模型、周期与告警阈值。"}
          </SheetDescription>
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => handleFetchModels()}
              disabled={loadingModels || ensuringKey || !target}
              className="h-8 gap-1.5 text-xs"
            >
              {loadingModels ? (
                <Loader2 className="size-3.5 animate-spin" />
              ) : (
                <RefreshCw className="size-3.5" />
              )}
              {models.length > 0
                ? `刷新模型 (${models.length})`
                : "拉取上游模型列表"}
            </Button>
            {target?.source_kind === "channel" &&
            target.api_key_source === "auto_channel_key" ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={handleEnsureKey}
                disabled={ensuringKey || loadingModels}
                className="h-8 gap-1.5 text-xs"
              >
                {ensuringKey ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <KeyRound className="size-3.5" />
                )}
                托管/刷新渠道 Key
              </Button>
            ) : null}
            {models.length > 0 ? (
              <Select value="" onValueChange={applyModelToAll}>
                <SelectTrigger
                  size="sm"
                  disabled={loadingModels || ensuringKey}
                  className="w-56 max-w-full text-xs"
                >
                  <SelectValue placeholder="一键批量应用模型到所有插件" />
                </SelectTrigger>
                <SelectContent>
                  {models.map((m) => (
                    <SelectItem key={m} value={m} className="font-mono text-xs">
                      {m}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : null}
          </div>
        </SheetHeader>

        <div className="flex-1 space-y-3 overflow-y-auto px-5 py-4">
          {loading ? (
            <div className="flex items-center justify-center py-12 text-sm text-muted-foreground">
              <Loader2 className="mr-2 size-4 animate-spin" />
              加载插件配置中...
            </div>
          ) : !canSave ? (
            <p className="py-12 text-center text-sm text-muted-foreground">
              插件配置未加载，请关闭抽屉后重试。
            </p>
          ) : (
            detectors.map((meta) => {
              const row = rows[meta.key]
              if (!row) return null
              const budgetField = meta.params_schema?.find((field) => field.key === "max_tokens")
              const timeoutRange = meta.timeout_range
              const isPromptCache = meta.key === "prompt_cache"
              const otherFields = (meta.params_schema ?? []).filter(
                (field) => isPromptCache || field.key !== "max_tokens",
              )
              const promptCacheAdvancedOpen = Boolean(advancedOpen[meta.key])
              const hasCustomAdvanced =
                isPromptCache &&
                (row.timeout_seconds.trim() !== "" ||
                  otherFields.some((field) => {
                    const cur = row.params[field.key]
                    if (cur === undefined || cur === null || String(cur).trim() === "") {
                      return false
                    }
                    return String(cur) !== String(field.default ?? "")
                  }))
              const timeoutControl = (
                <div className="min-w-0 space-y-1">
                  <Label htmlFor={`${meta.key}-timeout`} className="text-xs">
                    {isPromptCache ? "单次检测最长等待（秒）" : "单次超时（秒）"}
                  </Label>
                  <Input
                    id={`${meta.key}-timeout`}
                    aria-describedby={timeoutRange ? `${meta.key}-timeout-help` : undefined}
                    type={timeoutRange ? "text" : "number"}
                    inputMode="numeric"
                    pattern={timeoutRange && row.originalTimeout === undefined ? "[0-9]+" : undefined}
                    min={timeoutRange ? undefined : 5}
                    className="h-8 font-mono text-xs"
                    value={row.timeout_seconds}
                    placeholder={String(meta.default_timeout_seconds)}
                    onChange={(e) => updateRow(meta.key, { timeout_seconds: e.target.value })}
                  />
                  {timeoutRange ? (
                    <p id={`${meta.key}-timeout-help`} className="text-[11px] leading-4 text-muted-foreground">
                      {runLimitHelp(timeoutRange.min, timeoutRange.max, "秒", row.originalTimeout !== undefined)}{" "}
                      {timeoutRange.description}
                    </p>
                  ) : null}
                </div>
              )
              return (
                <div
                  key={meta.key}
                  className={cn(
                    "rounded-xl border p-4 transition-colors",
                    row.enabled
                      ? "border-foreground/25 bg-card"
                      : "border-border bg-muted/20",
                  )}
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <h3 className="text-sm font-semibold text-foreground">
                          {meta.name}
                        </h3>
                        <Badge
                          variant="outline"
                          className="font-mono text-[10px]"
                        >
                          {meta.key}
                        </Badge>
                        <Badge
                          variant="secondary"
                          className="text-[10px] font-normal"
                        >
                          {meta.category === "liveness" ? "主动测活" : "智力监测"}
                        </Badge>
                      </div>
                      <p className="text-xs leading-5 text-muted-foreground">
                        {meta.description}
                      </p>
                    </div>
                    <Switch
                      checked={row.enabled}
                      onCheckedChange={(v) => updateRow(meta.key, { enabled: v })}
                      aria-label={`开关 ${meta.name}`}
                    />
                  </div>

                  <div className="mt-3.5 space-y-3">
                    <div className="min-w-0 space-y-1.5">
                      <Label className="text-xs">测试模型 ID</Label>
                      <div className="flex min-w-0 items-center gap-2">
                        <Input
                          value={row.model_name}
                          placeholder="例如：gpt-6.2-sol / claude-opus-4-6"
                          className="h-8 w-0 min-w-0 flex-1 font-mono text-xs"
                          onChange={(e) =>
                            updateRow(meta.key, { model_name: e.target.value })
                          }
                        />
                        {models.length > 0 ? (
                          <Select
                            open={openSelectKey === meta.key}
                            onOpenChange={(nextOpen) =>
                              setOpenSelectKey((prev) =>
                                nextOpen
                                  ? meta.key
                                  : prev === meta.key
                                    ? null
                                    : prev,
                              )
                            }
                            value={
                              models.includes(row.model_name)
                                ? row.model_name
                                : ""
                            }
                            onValueChange={(v) =>
                              updateRow(meta.key, { model_name: v })
                            }
                          >
                            <SelectTrigger
                              size="sm"
                              disabled={loadingModels || ensuringKey}
                              aria-label={`为 ${meta.name} 选用上游模型`}
                              className="shrink-0 gap-1.5 px-2.5 text-xs"
                            >
                              {loadingModels ? (
                                <Loader2 className="size-3.5 animate-spin" />
                              ) : (
                                <Sparkles className="size-3.5" />
                              )}
                              <span>{loadingModels ? "刷新中" : "选用模型"}</span>
                            </SelectTrigger>
                            <SelectContent align="end" className="max-w-sm">
                              {models.map((m) => (
                                <SelectItem
                                  key={m}
                                  value={m}
                                  className="font-mono text-xs"
                                >
                                  {m}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        ) : (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => handleFetchModels(meta.key)}
                            disabled={loadingModels || ensuringKey || !target}
                            className="h-8 shrink-0 gap-1.5 px-2.5 text-xs"
                          >
                            {loadingModels ? (
                              <Loader2 className="size-3.5 animate-spin" />
                            ) : (
                              <RefreshCw className="size-3.5" />
                            )}
                            <span>{loadingModels ? "拉取中" : "拉取模型"}</span>
                          </Button>
                        )}
                      </div>
                    </div>

                    <div
                      className={cn(
                        "grid gap-3",
                        meta.supports_reasoning
                          ? "sm:grid-cols-3"
                          : "sm:grid-cols-2",
                      )}
                    >
                      {meta.supports_reasoning ? (
                        <div className="min-w-0 space-y-1.5">
                          <Label className="text-xs">推理强度 reasoning_effort</Label>
                          <Select
                            value={row.reasoning_effort || "omit"}
                            onValueChange={(v) =>
                              updateRow(meta.key, { reasoning_effort: v })
                            }
                          >
                            <SelectTrigger size="sm" className="w-full text-xs">
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {REASONING_EFFORT_OPTIONS.map((opt) => (
                                <SelectItem key={opt.value} value={opt.value}>
                                  {opt.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </div>
                      ) : null}

                      <div className="min-w-0 space-y-1.5">
                        <Label className="text-xs">
                          平时周期（秒 · 当前{" "}
                          {formatIntervalHuman(Number(row.interval_seconds))}）
                        </Label>
                        <Input
                          type="number"
                          min={60}
                          className="h-8 font-mono text-xs"
                          value={row.interval_seconds}
                          onChange={(e) =>
                            updateRow(meta.key, {
                              interval_seconds: e.target.value,
                            })
                          }
                        />
                      </div>

                    </div>
                    {!isPromptCache ? (
                      <div className="grid gap-2.5 sm:grid-cols-2">
                        {budgetField ? (
                          <DynamicParamControl
                            field={budgetField}
                            value={row.params.max_tokens}
                            legacy={row.originalBudget !== undefined}
                            supportsReasoning={meta.supports_reasoning}
                            onChange={(value) => updateParam(meta.key, "max_tokens", value)}
                          />
                        ) : null}
                        {timeoutControl}
                      </div>
                    ) : null}
                  </div>

                  <div className="mt-3 space-y-1.5 border-t border-border/60 pt-3">
                    <div className="flex flex-wrap items-center gap-4">
                      <label className="flex items-center gap-2 text-xs">
                        <Switch
                          checked={row.alert_enabled}
                          onCheckedChange={(v) =>
                            updateRow(meta.key, { alert_enabled: v })
                          }
                        />
                        <span>异常推送告警</span>
                      </label>
                      <div className="flex items-center gap-1.5 text-xs">
                        <span className="text-muted-foreground">连续异常</span>
                        <Input
                          type="number"
                          min={isPromptCache ? 3 : 1}
                          max={20}
                          className="h-7 w-16 font-mono text-xs"
                          value={row.alert_threshold}
                          onChange={(e) =>
                            updateRow(meta.key, {
                              alert_threshold: e.target.value,
                            })
                          }
                        />
                        <span className="text-muted-foreground">次触发</span>
                      </div>
                      {meta.supports_embed ? (
                        <label className="ml-auto flex items-center gap-2 text-xs">
                          <Switch
                            checked={row.embed_visible}
                            onCheckedChange={(v) =>
                              updateRow(meta.key, { embed_visible: v })
                            }
                          />
                          <span>对外 Embed 可见</span>
                        </label>
                      ) : null}
                    </div>
                    {isPromptCache ? (
                      <p className="text-[11px] leading-4 text-muted-foreground">
                        默认关闭通知；开启后至少连续 3 次定时异常才推送，手动测试与无缓存字段不会触发告警。
                      </p>
                    ) : null}
                  </div>

                  {quietHours && (
                    <div className="mt-3 divide-y rounded-lg border border-border/70 bg-muted/25 px-2.5">
                      <DetectorQuietHours
                        detector={meta.key}
                        global={quietHours}
                        interval={Number(row.interval_seconds || meta.default_interval_seconds)}
                        value={row.quiet_hours}
                        onChange={quiet_hours => updateRow(meta.key, { quiet_hours })}
                      />
                      {meta.key === "liveness" && (
                        <DetectorQuietHours
                          detector="speed"
                          global={quietHours}
                          interval={Number(row.params.speed_interval_seconds === "" ? 900 : row.params.speed_interval_seconds ?? 900)}
                          value={row.speed_quiet_hours}
                          onChange={speed_quiet_hours => updateRow(meta.key, { speed_quiet_hours })}
                        />
                      )}
                    </div>
                  )}

                  {isPromptCache ? (
                    <div className="mt-3 rounded-lg border border-border/70 bg-muted/25">
                      <button
                        type="button"
                        onClick={() =>
                          setAdvancedOpen((prev) => ({
                            ...prev,
                            [meta.key]: !prev[meta.key],
                          }))
                        }
                        className="flex w-full items-center justify-between px-3 py-2 text-left text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
                      >
                        <span className="inline-flex items-center gap-1.5">
                          {promptCacheAdvancedOpen ? (
                            <ChevronDown className="size-3.5" />
                          ) : (
                            <ChevronRight className="size-3.5" />
                          )}
                          高级参数
                          {hasCustomAdvanced ? (
                            <Badge variant="secondary" className="h-4 px-1.5 text-[10px] font-normal">
                              已自定义
                            </Badge>
                          ) : null}
                        </span>
                        <span className="text-[11px] font-normal opacity-80">
                          {promptCacheAdvancedOpen ? "收起" : "输出上限、测试次数、间隔与对照策略"}
                        </span>
                      </button>
                      {promptCacheAdvancedOpen ? (
                        <div className="grid gap-2.5 border-t border-border/60 p-3 sm:grid-cols-2">
                          {otherFields.map((field) => (
                            <DynamicParamControl
                              key={field.key}
                              field={field}
                              value={row.params[field.key]}
                              onChange={(val) =>
                                updateParam(meta.key, field.key, val)
                              }
                            />
                          ))}
                          {timeoutControl}
                        </div>
                      ) : null}
                    </div>
                  ) : otherFields.length > 0 ? (
                    <div className="mt-3 space-y-2.5 rounded-lg border border-border/70 bg-muted/30 p-3">
                      <p className="text-[11px] font-medium text-muted-foreground">
                        插件专属参数
                      </p>
                      <div className="grid gap-2.5 sm:grid-cols-2">
                        {meta.key === "pelican" ? (
                          <PelicanVersionControls
                            params={row.params}
                            builtinPrompt={pelicanBuiltinPrompt(meta)}
                            onChange={(patch) => updateParams(meta.key, patch)}
                          />
                        ) : null}
                        {otherFields.map((field) => (
                          <DynamicParamControl
                            key={field.key}
                            field={field}
                            value={row.params[field.key]}
                            onChange={(val) =>
                              updateParam(meta.key, field.key, val)
                            }
                          />
                        ))}
                      </div>
                    </div>
                  ) : null}
                </div>
              )
            })
          )}
        </div>

        <SheetFooter className="flex-row items-center justify-end gap-2 border-t border-border px-5 py-3">
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={saving}
          >
            取消
          </Button>
          <Button
            type="button"
            onClick={handleSave}
            disabled={saving || !canSave}
            className="gap-1.5"
          >
            {saving ? (
              <Loader2 className="size-3.5 animate-spin" />
            ) : (
              <Save className="size-3.5" />
            )}
            {saving ? "保存中..." : "保存配置"}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}

const SELECT_OPTION_LABELS: Record<string, Record<string, string>> = {
  control_round: {
    auto: "按需追加（推荐）",
    always: "每次都做对照",
    off: "关闭对照",
  },
  prefix_tokens_mode: {
    auto: "自动（按协议与模型选择）",
    "1500": "约 1500 Token（常规模型）",
    "2600": "约 2600 Token（Opus 4）",
    "4800": "约 4800 Token（Responses / Haiku 4.5 / Opus 4.6+）",
  },
  session_mode: {
    sticky: "发送同一会话标识（推荐）",
    bare: "不发送会话标识（排查用）",
  },
}

function DynamicParamControl({
  field,
  value,
  onChange,
  legacy = false,
  supportsReasoning = false,
}: {
  field: DetectorParamField
  value: unknown
  onChange: (val: unknown) => void
  legacy?: boolean
  supportsReasoning?: boolean
}) {
  const inputId = useId()
  const helpId = field.description || field.max !== undefined ? `${inputId}-help` : undefined
  const fullWidth = field.type === "textarea"
  const bounded = field.type === "number" && field.max !== undefined
  const isZeroDefaultBudget = field.key === "max_tokens" && bounded
  const optionLabels = SELECT_OPTION_LABELS[field.key]
  const minVal = Math.max(1, field.min ?? 1)
  return (
    <div className={cn("space-y-1", fullWidth && "sm:col-span-2")}>
      <Label htmlFor={inputId} className="text-xs">
        {field.label}
        {field.required ? <span className="ml-0.5 text-destructive">*</span> : null}
      </Label>
      {field.type === "textarea" ? (
        <Textarea
          id={inputId}
          aria-describedby={helpId}
          rows={3}
          className="text-xs"
          value={String(value ?? "")}
          placeholder={field.description}
          onChange={(e) => onChange(e.target.value)}
        />
      ) : field.type === "select" ? (
        <Select
          value={String(value ?? field.default ?? "")}
          onValueChange={(v) => onChange(v)}
        >
          <SelectTrigger id={inputId} aria-describedby={helpId} className="h-8 w-full text-xs">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {(field.options ?? []).map((opt) => (
              <SelectItem key={opt} value={opt}>
                {optionLabels?.[opt] ?? opt}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      ) : field.type === "boolean" ? (
        <div className="flex h-8 items-center">
          <Switch
            id={inputId}
            aria-describedby={helpId}
            checked={Boolean(value ?? field.default ?? false)}
            onCheckedChange={(v) => onChange(v)}
          />
        </div>
      ) : field.type === "number" ? (
        <Input
          id={inputId}
          aria-describedby={helpId}
          type={bounded ? "text" : "number"}
          inputMode={bounded ? "numeric" : undefined}
          pattern={bounded && !legacy ? "[0-9]+" : undefined}
          step={bounded ? undefined : field.step}
          className="h-8 font-mono text-xs"
          value={String(value ?? "")}
          placeholder={
            field.default !== undefined ? String(field.default) : undefined
          }
          onChange={(e) =>
            onChange(bounded || e.target.value === "" ? e.target.value : Number(e.target.value))
          }
        />
      ) : (
        <Input
          id={inputId}
          aria-describedby={helpId}
          className="h-8 text-xs"
          value={String(value ?? "")}
          placeholder={field.description}
          onChange={(e) => onChange(e.target.value)}
        />
      )}
      {field.description || bounded ? (
        <p id={helpId} className="text-[11px] leading-4 text-muted-foreground">
          {isZeroDefaultBudget && field.max !== undefined
            ? runLimitHelp(minVal, field.max, field.unit ?? "", legacy)
            : bounded && field.max !== undefined
              ? `有效范围 ${minVal}–${field.max}${field.unit ? ` ${field.unit}` : ""}${field.default !== undefined ? `（默认 ${field.default}）` : ""}。`
              : null}
          {field.description &&
          !(isZeroDefaultBudget && field.description.trim() === "留空或设为 0 使用默认值。")
            ? ` ${field.description}`
            : null}
          {field.key === "max_tokens" && supportsReasoning
            ? " 上游可能将思考 Token 计入输出总预算。"
            : null}
        </p>
      ) : null}
    </div>
  )
}

function PelicanVersionControls({
  params,
  builtinPrompt,
  onChange,
}: {
  params: Record<string, unknown>
  builtinPrompt: string
  onChange: (patch: Record<string, unknown>) => void
}) {
  const [naming, setNaming] = useState(false)
  const [draftName, setDraftName] = useState("")
  const versions = pelicanVersions(params)
  const version = String(params.version ?? pelicanBuiltinVersion)
  const prompt = String(params.prompt ?? "")
  const custom = version !== pelicanBuiltinVersion
  const dirtyBuiltin = !custom && prompt.trim() !== builtinPrompt.trim()

  function rememberCurrent(nextVersions = versions) {
    if (!custom) return nextVersions
    return nextVersions.map((item) =>
      item.name === version ? { ...item, prompt } : item,
    )
  }

  function selectVersion(next: string) {
    const stored = rememberCurrent()
    if (next === pelicanBuiltinVersion) {
      const restored = String(params.builtin_prompt ?? "").trim()
        ? String(params.builtin_prompt)
        : builtinPrompt
      onChange({
        version: next,
        versions: stored,
        prompt: restored,
        builtin_prompt: "",
      })
      return
    }
    onChange({
      version: next,
      versions: stored,
      prompt: stored.find((item) => item.name === next)?.prompt ?? "",
      builtin_prompt:
        !custom && prompt !== builtinPrompt ? prompt : params.builtin_prompt ?? "",
    })
  }

  function saveAs() {
    const name = draftName.trim()
    if (!name) return
    if (name === pelicanBuiltinVersion || versions.some((item) => item.name === name)) {
      toast.error("版本名称已存在")
      return
    }
    if (!prompt.trim()) {
      toast.error("题目不能为空")
      return
    }
    onChange({
      version: name,
      versions: [...rememberCurrent(), { name, prompt: prompt.trim() }],
      prompt,
    })
    setDraftName("")
    setNaming(false)
  }

  function removeVersion() {
    if (!custom) return
    onChange({
      version: pelicanBuiltinVersion,
      versions: versions.filter((item) => item.name !== version),
      prompt: builtinPrompt,
    })
  }

  return (
    <div className="space-y-1 sm:col-span-2">
      <div className="flex items-center gap-1.5">
        <Label className="shrink-0 text-xs">题型版本</Label>
        <Select value={version} onValueChange={selectVersion}>
          <SelectTrigger className="h-8 min-w-0 flex-1 text-xs">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={pelicanBuiltinVersion}>{pelicanBuiltinVersion}</SelectItem>
            {versions.map((item) => (
              <SelectItem key={item.name} value={item.name}>
                {item.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {dirtyBuiltin ? (
          <Button
            type="button"
            variant="ghost"
            className="h-8 shrink-0 px-2 text-xs"
            onClick={() => onChange({ prompt: builtinPrompt })}
          >
            恢复默认
          </Button>
        ) : null}
        {custom ? (
          <Button
            type="button"
            variant="ghost"
            className="h-8 shrink-0 px-2 text-xs"
            onClick={removeVersion}
          >
            删除
          </Button>
        ) : null}
        <Button
          type="button"
          variant="ghost"
          className="h-8 shrink-0 px-2 text-xs"
          onClick={() => setNaming((open) => !open)}
        >
          另存
        </Button>
      </div>
      {naming ? (
        <div className="flex items-center gap-1.5">
          <Input
            className="h-8 text-xs"
            value={draftName}
            placeholder="新版本名称"
            onChange={(e) => setDraftName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") saveAs()
            }}
          />
          <Button type="button" variant="outline" className="h-8 px-2 text-xs" onClick={saveAs}>
            确认
          </Button>
        </div>
      ) : null}
    </div>
  )
}
