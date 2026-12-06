import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import {
  AlertTriangle,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  ChevronsLeft,
  ChevronsRight,
  Eye,
  Loader2,
  RotateCcw,
  Save,
  Search,
  ShieldAlert,
  SlidersHorizontal,
  Sparkles,
  X,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { ApiError } from "@/lib/api"
import { money } from "@/lib/format"
import { hasMeaningfulUsageAuditGap, usageAuditUserDisplay } from "@/lib/site-ops-analytics"
import {
  analyzeSiteOpsUsageAuditAnomalies,
  fetchSiteOpsUsageAuditAnomalyConfig,
  isSiteOpsAuthRequiredError,
  updateSiteOpsUsageAuditAnomalyConfig,
} from "@/lib/site-ops-api"
import type {
  SiteOpsInstanceView,
  SiteOpsUsageAuditAnomalyAnalyzeResult,
  SiteOpsUsageAuditAnomalyBillingType,
  SiteOpsUsageAuditAnomalyConfigInput,
  SiteOpsUsageAuditAnomalyConfigResult,
  SiteOpsUsageAuditAnomalyPreset,
  SiteOpsUsageAuditAnomalyPresetOrCustom,
  SiteOpsUsageAuditAnomalyRuleKind,
  SiteOpsUsageAuditAnomalySeverity,
  SiteOpsUsageAuditAnomalyThresholds,
  SiteOpsUsageAuditWindow,
} from "@/lib/site-ops-types"
import {
  anomalyErrorMessage,
  anomalyThresholdsEqual,
  buildAnomalyConfigInput,
  fallbackAnomalyPresets,
  formatAnomalyBillingTypes,
  matchAnomalyPreset,
  usageAuditAnomalyPresetHints,
  usageAuditAnomalyPresetLabels,
  usageAuditAnomalyRuleMap,
  usageAuditAnomalyRules,
  usageAuditAnomalySeverityMeta,
  usageAuditAnomalyThresholdFields,
  validateAnomalyThresholds,
} from "@/lib/site-ops-usage-audit-anomalies"
import { analyticsTime } from "./analytics-lights-bar"
import { UsageAuditAnomalyDetailDialog } from "./usage-audit-anomaly-detail-dialog"

type Props = {
  instance: Pick<SiteOpsInstanceView, "id" | "generation" | "cred_gen" | "enabled">
  readOnly?: boolean
  windowRange: SiteOpsUsageAuditWindow
  syncDataRevision?: string
  coverageComplete?: boolean
  onJumpToLogs: (seed: { userId?: string; apiKeyId?: string; ip?: string }) => void
  onComposeMail?: (userIds: number[], sourceLabel: string) => void
  onSummaryChange?: (flaggedUsers: number | null) => void
  onAuthRequired: () => void
}

interface AnalyzeSpec {
  window: SiteOpsUsageAuditWindow
  configOverride?: SiteOpsUsageAuditAnomalyConfigInput
  billingType?: SiteOpsUsageAuditAnomalyBillingType
  severities: SiteOpsUsageAuditAnomalySeverity[]
  ruleKinds: SiteOpsUsageAuditAnomalyRuleKind[]
  q: string
  page: number
  pageSize: number
  snapshot?: string
  silent?: boolean
  seq: number
}

const PAGE_SIZE_OPTIONS = [20, 50, 100, 200] as const
const PRESET_ORDER: ReadonlyArray<SiteOpsUsageAuditAnomalyPreset> = ["relaxed", "standard", "strict"]
const THRESHOLD_GROUPS: ReadonlyArray<"基础与加权" | "拼车与共享" | "多号与全天候刷量"> = [
  "基础与加权",
  "拼车与共享",
  "多号与全天候刷量",
]

function errorCodeOf(error: unknown): string | undefined {
  const { body } = (error ?? {}) as Partial<ApiError>
  return (body as { code?: string } | undefined)?.code
}

function isAuthErr(error: unknown): boolean {
  const { status } = (error ?? {}) as Partial<ApiError>
  return status === 401 || isSiteOpsAuthRequiredError(error)
}

function isSnapExpired(error: unknown): boolean {
  const { status } = (error ?? {}) as Partial<ApiError>
  return status === 409 && errorCodeOf(error) === "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED"
}

export function UsageAuditAnomaliesPanel({
  instance,
  readOnly = false,
  windowRange,
  syncDataRevision,
  coverageComplete = true,
  onJumpToLogs,
  onComposeMail,
  onSummaryChange,
  onAuthRequired,
}: Props) {
  const { id, generation, cred_gen } = instance

  const [configLoaded, setConfigLoaded] = useState(false)
  const [savedConfig, setSavedConfig] = useState<SiteOpsUsageAuditAnomalyConfigResult | null>(null)
  const [presets, setPresets] = useState<Record<SiteOpsUsageAuditAnomalyPreset, SiteOpsUsageAuditAnomalyThresholds>>(
    fallbackAnomalyPresets,
  )
  const [draftPreset, setDraftPreset] = useState<SiteOpsUsageAuditAnomalyPresetOrCustom>("standard")
  const [draftThresholds, setDraftThresholds] = useState<SiteOpsUsageAuditAnomalyThresholds>(
    fallbackAnomalyPresets.standard,
  )
  const [showThresholds, setShowThresholds] = useState(false)
  const [savingConfig, setSavingConfig] = useState(false)
  const [saveSuccess, setSaveSuccess] = useState(false)
  const [configError, setConfigError] = useState("")

  // Filters on analysis results
  const [billingFilter, setBillingFilter] = useState<"" | "0" | "1">("")
  const [severityFilter, setSeverityFilter] = useState<SiteOpsUsageAuditAnomalySeverity[]>([])
  const [ruleFilter, setRuleFilter] = useState<SiteOpsUsageAuditAnomalyRuleKind[]>([])
  const [searchInput, setSearchInput] = useState("")
  const [debouncedQuery, setDebouncedQuery] = useState("")

  // Execution state
  const [spec, setSpec] = useState<AnalyzeSpec | null>(null)
  const [result, setResult] = useState<SiteOpsUsageAuditAnomalyAnalyzeResult | null>(null)
  const [busy, setBusy] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState("")

  // Detail dialog state
  const [detailOpen, setDetailOpen] = useState(false)
  const [detailUserId, setDetailUserId] = useState<string | null>(null)

  const authRef = useRef(onAuthRequired)
  const summaryCbRef = useRef(onSummaryChange)
  const saveTimerRef = useRef<number | null>(null)
  const lastSyncRevRef = useRef<string | undefined>(syncDataRevision)
  const prevWindowKeyRef = useRef<string>("")
  const mountedQueryRef = useRef<string>("")
  useEffect(() => {
    authRef.current = onAuthRequired
    summaryCbRef.current = onSummaryChange
  }, [onAuthRequired, onSummaryChange])

  useEffect(() => {
    return () => {
      if (saveTimerRef.current !== null) window.clearTimeout(saveTimerRef.current)
    }
  }, [])

  // Debounce search input
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(searchInput.trim())
    }, 240)
    return () => window.clearTimeout(timer)
  }, [searchInput])

  // Load persisted anomaly config on mount
  useEffect(() => {
    const controller = new AbortController()
    void fetchSiteOpsUsageAuditAnomalyConfig(id, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return
        setSavedConfig(res)
        setPresets(res.presets)
        setDraftPreset(res.preset)
        setDraftThresholds(res.thresholds)
        setConfigLoaded(true)
        setConfigError("")
      })
      .catch((err) => {
        if (controller.signal.aborted) return
        if (isAuthErr(err)) authRef.current()
        setConfigError(anomalyErrorMessage(err))
        setConfigLoaded(true)
      })
    return () => {
      controller.abort()
    }
  }, [id])

  const isDirty = useMemo(() => {
    if (!savedConfig) return false
    return (
      draftPreset !== savedConfig.preset ||
      !anomalyThresholdsEqual(draftThresholds, savedConfig.thresholds)
    )
  }, [savedConfig, draftPreset, draftThresholds])

  const currentConfigOverride = useMemo<SiteOpsUsageAuditAnomalyConfigInput | undefined>(() => {
    if (!isDirty) return undefined
    return buildAnomalyConfigInput(draftPreset, draftThresholds)
  }, [isDirty, draftPreset, draftThresholds])

  const billingValue = useMemo<SiteOpsUsageAuditAnomalyBillingType | undefined>(() => {
    if (billingFilter === "0") return 0
    if (billingFilter === "1") return 1
    return undefined
  }, [billingFilter])

  // Auto-run analysis once config is loaded or whenever shared windowRange changes
  const windowFrom = windowRange.from
  const windowTo = windowRange.to
  useEffect(() => {
    if (!configLoaded) return
    const wKey = `${windowFrom}|${windowTo}`
    if (prevWindowKeyRef.current === wKey) return
    prevWindowKeyRef.current = wKey
    const win: SiteOpsUsageAuditWindow = { from: windowFrom, to: windowTo }
    setSpec((prev) => ({
      window: win,
      configOverride: currentConfigOverride,
      billingType: billingValue,
      severities: severityFilter,
      ruleKinds: ruleFilter,
      q: debouncedQuery,
      page: 1,
      pageSize: prev?.pageSize ?? 50,
      snapshot: undefined,
      seq: (prev?.seq ?? 0) + 1,
    }))
  }, [configLoaded, windowFrom, windowTo])

  // Re-filter on same snapshot when debouncedQuery changes
  useEffect(() => {
    if (!spec) return
    if (mountedQueryRef.current === debouncedQuery) return
    mountedQueryRef.current = debouncedQuery
    setSpec((prev) =>
      prev
        ? {
            ...prev,
            q: debouncedQuery,
            page: 1,
            snapshot: result?.snapshot,
            seq: prev.seq + 1,
          }
        : prev,
    )
  }, [debouncedQuery])

  // Silently re-analyze when background sync advances data_revision
  useEffect(() => {
    if (!syncDataRevision || syncDataRevision === lastSyncRevRef.current) return
    lastSyncRevRef.current = syncDataRevision
    setSpec((prev) =>
      prev
        ? {
            ...prev,
            snapshot: undefined,
            silent: true,
            seq: prev.seq + 1,
          }
        : prev,
    )
  }, [syncDataRevision])

  // Execute analysis when spec updates
  useEffect(() => {
    if (!spec) return
    const controller = new AbortController()
    if (spec.silent) {
      setRefreshing(true)
    } else {
      setBusy(true)
      setError("")
    }

    const payload = {
      generation,
      cred_gen,
      window: spec.window,
      config_override: spec.configOverride,
      snapshot: spec.snapshot,
      page: spec.page,
      page_size: spec.pageSize,
      filters: {
        billing_type: spec.billingType,
        severities: spec.severities.length > 0 ? spec.severities : undefined,
        rule_kinds: spec.ruleKinds.length > 0 ? spec.ruleKinds : undefined,
        q: spec.q || undefined,
      },
    }

    async function runAnalyze() {
      try {
        return await analyzeSiteOpsUsageAuditAnomalies(id, payload, controller.signal)
      } catch (err) {
        if (controller.signal.aborted) throw err
        if (payload.snapshot && isSnapExpired(err)) {
          return await analyzeSiteOpsUsageAuditAnomalies(
            id,
            { ...payload, snapshot: undefined },
            controller.signal,
          )
        }
        throw err
      }
    }

    void runAnalyze()
      .then((res) => {
        if (controller.signal.aborted) return
        setResult(res)
        setError("")
        summaryCbRef.current?.(res.summary.flagged_users)
        if (res.total_pages > 0 && res.page > res.total_pages) {
          setSpec((prev) =>
            prev && prev.seq === spec.seq
              ? {
                  ...prev,
                  page: res.total_pages,
                  snapshot: res.snapshot,
                  silent: true,
                  seq: prev.seq + 1,
                }
              : prev,
          )
        }
      })
      .catch((err) => {
        if (controller.signal.aborted) return
        if (isAuthErr(err)) authRef.current()
        setError(anomalyErrorMessage(err))
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setBusy(false)
          setRefreshing(false)
        }
      })

    return () => {
      controller.abort()
    }
  }, [spec, id, generation, cred_gen])

  const runAnalysisNow = useCallback(
    (
      overridePreset: SiteOpsUsageAuditAnomalyPresetOrCustom = draftPreset,
      overrideThresholds: SiteOpsUsageAuditAnomalyThresholds = draftThresholds,
      useSaved = false,
    ) => {
      const validationErr = validateAnomalyThresholds(overrideThresholds)
      if (validationErr) {
        setConfigError(validationErr)
        return
      }
      setConfigError("")
      const override =
        useSaved ||
        (savedConfig &&
          overridePreset === savedConfig.preset &&
          anomalyThresholdsEqual(overrideThresholds, savedConfig.thresholds))
          ? undefined
          : buildAnomalyConfigInput(overridePreset, overrideThresholds)
      setSpec((prev) => ({
        window: windowRange,
        configOverride: override,
        billingType: billingValue,
        severities: severityFilter,
        ruleKinds: ruleFilter,
        q: debouncedQuery,
        page: 1,
        pageSize: prev?.pageSize ?? 50,
        snapshot: undefined,
        seq: (prev?.seq ?? 0) + 1,
      }))
    },
    [
      draftPreset,
      draftThresholds,
      savedConfig,
      windowRange,
      billingValue,
      severityFilter,
      ruleFilter,
      debouncedQuery,
    ],
  )

  function handleSelectPreset(preset: SiteOpsUsageAuditAnomalyPreset) {
    const nextThresholds = { ...presets[preset] }
    setDraftPreset(preset)
    setDraftThresholds(nextThresholds)
    setConfigError("")
    runAnalysisNow(preset, nextThresholds)
  }

  function handleThresholdChange(key: keyof SiteOpsUsageAuditAnomalyThresholds, raw: string) {
    const parsed = raw.trim() === "" ? 0 : Number(raw)
    const nextThresholds: SiteOpsUsageAuditAnomalyThresholds = {
      ...draftThresholds,
      [key]: Number.isFinite(parsed) ? Math.trunc(parsed) : 0,
    }
    setDraftThresholds(nextThresholds)
    setDraftPreset(matchAnomalyPreset(nextThresholds, presets))
    setConfigError("")
  }

  async function handleSaveConfig() {
    if (readOnly || savingConfig) return
    const validationErr = validateAnomalyThresholds(draftThresholds)
    if (validationErr) {
      setConfigError(validationErr)
      return
    }
    setSavingConfig(true)
    setConfigError("")
    try {
      const saved = await updateSiteOpsUsageAuditAnomalyConfig(id, {
        generation,
        ...buildAnomalyConfigInput(draftPreset, draftThresholds),
      })
      setSavedConfig(saved)
      setPresets(saved.presets)
      setDraftPreset(saved.preset)
      setDraftThresholds(saved.thresholds)
      setSaveSuccess(true)
      if (saveTimerRef.current !== null) window.clearTimeout(saveTimerRef.current)
      saveTimerRef.current = window.setTimeout(() => setSaveSuccess(false), 2200)
      runAnalysisNow(saved.preset, saved.thresholds, true)
    } catch (err) {
      if (isAuthErr(err)) authRef.current()
      setConfigError(anomalyErrorMessage(err))
    } finally {
      setSavingConfig(false)
    }
  }

  function handleRestoreSaved() {
    if (!savedConfig) return
    setDraftPreset(savedConfig.preset)
    setDraftThresholds(savedConfig.thresholds)
    setConfigError("")
    runAnalysisNow(savedConfig.preset, savedConfig.thresholds, true)
  }

  function updateResultFilters(next: {
    billing?: "" | "0" | "1"
    severities?: SiteOpsUsageAuditAnomalySeverity[]
    rules?: SiteOpsUsageAuditAnomalyRuleKind[]
  }) {
    const nextBilling = next.billing ?? billingFilter
    const nextSev = next.severities ?? severityFilter
    const nextRules = next.rules ?? ruleFilter
    setBillingFilter(nextBilling)
    setSeverityFilter(nextSev)
    setRuleFilter(nextRules)
    setSpec((prev) =>
      prev
        ? {
            ...prev,
            billingType: nextBilling === "0" ? 0 : nextBilling === "1" ? 1 : undefined,
            severities: nextSev,
            ruleKinds: nextRules,
            page: 1,
            snapshot: result?.snapshot,
            seq: prev.seq + 1,
          }
        : prev,
    )
  }

  function toggleSeverity(sev: SiteOpsUsageAuditAnomalySeverity) {
    const next = severityFilter.includes(sev)
      ? severityFilter.filter((s) => s !== sev)
      : [...severityFilter, sev]
    updateResultFilters({ severities: next })
  }

  function toggleRule(kind: SiteOpsUsageAuditAnomalyRuleKind) {
    const next = ruleFilter.includes(kind)
      ? ruleFilter.filter((k) => k !== kind)
      : [...ruleFilter, kind]
    updateResultFilters({ rules: next })
  }

  function clearResultFilters() {
    setSearchInput("")
    setDebouncedQuery("")
    mountedQueryRef.current = ""
    setBillingFilter("")
    setSeverityFilter([])
    setRuleFilter([])
    setSpec((prev) =>
      prev
        ? {
            ...prev,
            billingType: undefined,
            severities: [],
            ruleKinds: [],
            q: "",
            page: 1,
            snapshot: result?.snapshot,
            seq: prev.seq + 1,
          }
        : prev,
    )
  }

  function handlePageChange(nextPage: number) {
    if (!result || nextPage < 1 || nextPage > Math.max(result.total_pages, 1) || nextPage === result.page) {
      return
    }
    setSpec((prev) =>
      prev
        ? {
            ...prev,
            page: nextPage,
            snapshot: result.snapshot,
            silent: false,
            seq: prev.seq + 1,
          }
        : prev,
    )
  }

  function handlePageSizeChange(nextSize: number) {
    setSpec((prev) =>
      prev
        ? {
            ...prev,
            page: 1,
            pageSize: nextSize,
            snapshot: result?.snapshot,
            silent: false,
            seq: prev.seq + 1,
          }
        : prev,
    )
  }

  function openUserDetail(userId: string) {
    setDetailUserId(userId)
    setDetailOpen(true)
  }

  const hasResultFilter =
    billingFilter !== "" ||
    severityFilter.length > 0 ||
    ruleFilter.length > 0 ||
    debouncedQuery !== ""

  return (
    <div className="min-w-0 space-y-3.5 text-sm">
      {/* 灵敏度预设 + 一键分析 + 持久化阈值配置面板 */}
      <section className="space-y-3 rounded-xl border bg-card p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-medium text-muted-foreground">检测灵敏度：</span>
            <div
              className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-muted/70 p-0.5"
              role="group"
              aria-label="异常检测灵敏度档位"
            >
              {PRESET_ORDER.map((preset) => {
                const active = draftPreset === preset
                return (
                  <Tooltip key={preset}>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        aria-pressed={active}
                        onClick={() => handleSelectPreset(preset)}
                        className={`rounded-md px-2.5 py-1 text-xs font-medium transition-all ${
                          active
                            ? "bg-background text-foreground shadow-xs"
                            : "text-muted-foreground hover:text-foreground"
                        }`}
                      >
                        {usageAuditAnomalyPresetLabels[preset]}
                      </button>
                    </TooltipTrigger>
                    <TooltipContent className="text-xs">
                      {usageAuditAnomalyPresetHints[preset]}
                    </TooltipContent>
                  </Tooltip>
                )
              })}
              {draftPreset === "custom" && (
                <span className="rounded-md bg-primary/15 px-2.5 py-1 text-xs font-semibold text-primary">
                  自定义
                </span>
              )}
            </div>

            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-8 gap-1.5 text-xs"
              onClick={() => setShowThresholds((v) => !v)}
            >
              <SlidersHorizontal className="size-3.5" />
              自定义阈值
              {isDirty && <span className="size-1.5 rounded-full bg-amber-500" />}
              {showThresholds ? <ChevronUp className="size-3.5" /> : <ChevronDown className="size-3.5" />}
            </Button>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {isDirty && (
              <>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-8 gap-1 text-xs text-muted-foreground"
                  onClick={handleRestoreSaved}
                >
                  <RotateCcw className="size-3.5" />
                  还原
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  className="h-8 gap-1.5 text-xs"
                  disabled={readOnly || savingConfig}
                  title={readOnly ? "只读模式下无法保存持久化阈值" : "将当前档位与阈值持久化保存到服务端"}
                  onClick={() => void handleSaveConfig()}
                >
                  {savingConfig ? (
                    <Loader2 className="size-3.5 animate-spin" />
                  ) : (
                    <Save className="size-3.5" />
                  )}
                  保存为默认阈值
                </Button>
              </>
            )}

            {saveSuccess && (
              <span className="inline-flex items-center gap-1 text-xs font-medium text-emerald-600 dark:text-emerald-400">
                <Check className="size-3.5" />
                已持久化保存
              </span>
            )}

            <Button
              type="button"
              size="sm"
              className="h-8 gap-1.5 text-xs"
              disabled={busy}
              onClick={() => runAnalysisNow()}
            >
              {busy ? (
                <Loader2 className="size-3.5 animate-spin" />
              ) : (
                <Sparkles className="size-3.5" />
              )}
              {busy ? "正在分析…" : "一键分析异常用户"}
            </Button>
          </div>
        </div>

        {/* 状态说明行 */}
        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <span>
            {isDirty ? (
              <span className="text-amber-700 dark:text-amber-300">
                当前使用未保存的临时阈值，点击「保存为默认阈值」可持久化到本站点配置。
              </span>
            ) : (
              <>
                当前已持久化档位：
                <strong className="text-foreground">
                  {usageAuditAnomalyPresetLabels[savedConfig?.preset ?? draftPreset]}
                </strong>
                {savedConfig?.updated_at && (
                  <span className="ml-2 tabular-nums">
                    （上次保存 {analyticsTime(savedConfig.updated_at)}）
                  </span>
                )}
              </>
            )}
          </span>
          <span>纯本地缓存单遍扫描 · 原样展示邮箱、IP 与 User-Agent · 点击任意用户查看详情窗口</span>
        </div>

        {/* 可折叠 12 项持久化阈值微调 */}
        {showThresholds && (
          <div className="space-y-3 rounded-lg border border-dashed bg-muted/20 p-3">
            {THRESHOLD_GROUPS.map((group) => {
              const fields = usageAuditAnomalyThresholdFields.filter((f) => f.group === group)
              return (
                <div key={group} className="space-y-2">
                  <h4 className="text-[11px] font-semibold tracking-wide text-muted-foreground">
                    {group}
                  </h4>
                  <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
                    {fields.map((field) => (
                      <label key={field.key} className="grid gap-1">
                        <span className="flex items-center justify-between gap-1 text-xs font-medium text-foreground">
                          <span>{field.label}</span>
                          <span className="font-mono text-[10px] text-muted-foreground">
                            {field.min}–{field.max.toLocaleString()} {field.unit}
                          </span>
                        </span>
                        <Input
                          type="number"
                          min={field.min}
                          max={field.max}
                          step={1}
                          className="h-8 font-mono text-xs"
                          value={draftThresholds[field.key]}
                          onChange={(e) => handleThresholdChange(field.key, e.target.value)}
                        />
                        <span className="text-[10px] leading-snug text-muted-foreground">
                          {field.hint}
                        </span>
                      </label>
                    ))}
                  </div>
                </div>
              )
            })}
            <div className="flex flex-wrap items-center justify-end gap-2 border-t pt-2.5">
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 text-xs"
                onClick={() => runAnalysisNow()}
              >
                用当前阈值试跑分析
              </Button>
              <Button
                type="button"
                size="sm"
                className="h-7 gap-1 text-xs"
                disabled={readOnly || savingConfig || !isDirty}
                onClick={() => void handleSaveConfig()}
              >
                {savingConfig ? <Loader2 className="size-3 animate-spin" /> : <Save className="size-3" />}
                持久化保存并分析
              </Button>
            </div>
          </div>
        )}

        {configError && (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2 text-xs text-destructive"
          >
            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
            <span>{configError}</span>
          </div>
        )}
      </section>

      {error && (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3.5 py-2.5 text-xs text-destructive"
        >
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{error}</span>
        </div>
      )}

      {!result && busy && (
        <div className="flex items-center justify-center gap-2 rounded-xl border bg-card py-14 text-xs text-muted-foreground">
          <Loader2 className="size-4 animate-spin text-primary" />
          正在分析所选时间段内的异常用户…
        </div>
      )}

      {result && (
        <>
          {/* 分析结果 4 格 KPI */}
          <div className="grid grid-cols-2 gap-2.5 lg:grid-cols-4">
            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">检出异常 / 已扫描用户</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                <span className={result.summary.flagged_users > 0 ? "text-destructive" : ""}>
                  {result.summary.flagged_users.toLocaleString()}
                </span>{" "}
                <span className="text-xs font-normal text-muted-foreground">
                  / {result.summary.analyzed_users.toLocaleString()} 位
                </span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                异常占比{" "}
                {result.summary.analyzed_users > 0
                  ? `${((result.summary.flagged_users / result.summary.analyzed_users) * 100).toFixed(1)}%`
                  : "0%"}
              </p>
            </div>

            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">按风险等级分布（可点击筛选）</p>
              <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                {(
                  [
                    ["high", result.summary.high_count],
                    ["medium", result.summary.medium_count],
                    ["low", result.summary.low_count],
                  ] as const
                ).map(([sev, count]) => {
                  const active = severityFilter.includes(sev)
                  const meta = usageAuditAnomalySeverityMeta[sev]
                  return (
                    <button
                      key={sev}
                      type="button"
                      aria-pressed={active}
                      onClick={() => toggleSeverity(sev)}
                      className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs font-medium tabular-nums transition-all ${
                        active
                          ? `${meta.badgeCls} ring-2 ring-ring/40`
                          : "border-border bg-muted/30 text-foreground hover:bg-muted/60"
                      }`}
                    >
                      <span>{meta.label}</span>
                      <strong>{count}</strong>
                    </button>
                  )
                })}
              </div>
            </div>

            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">窗口总调用 / 总实耗</p>
              <p className="mt-1 text-lg font-bold tracking-tight tabular-nums">
                {result.summary.total_requests.toLocaleString()}{" "}
                <span className="text-xs font-normal text-muted-foreground">次</span>
              </p>
              <p className="text-[11px] text-muted-foreground tabular-nums">
                实际消耗 {money(result.summary.total_actual_cost, { precise: true })}
              </p>
            </div>

            <div className="rounded-xl border bg-card px-3.5 py-3">
              <p className="text-[11px] text-muted-foreground">本次分析规则与快照</p>
              <p className="mt-1 text-base font-bold tracking-tight">
                {usageAuditAnomalyPresetLabels[result.effective_config.preset] ??
                  result.effective_config.preset}
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                  （门槛 ≥ {result.effective_config.thresholds.min_user_requests} 次）
                </span>
              </p>
              <p className="text-[11px] text-muted-foreground">
                {!hasMeaningfulUsageAuditGap(result.coverage, result.window)
                  ? "基于已同步本地缓存分析"
                  : "后台补齐历史时段中，完成后自动刷新"}
              </p>
            </div>
          </div>

          {/* 8 项规则命中筛选条 + 邮箱/计费筛选 */}
          <section className="space-y-2.5 rounded-xl border bg-card p-3.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <div className="relative w-60 max-w-full">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    className="h-8 pl-8 text-xs"
                    placeholder="按邮箱或用户 ID 筛选异常列表…"
                    value={searchInput}
                    onChange={(e) => setSearchInput(e.target.value)}
                  />
                </div>

                <div className="inline-flex rounded-lg bg-muted/60 p-0.5 text-xs" role="group" aria-label="计费方式筛选">
                  {(
                    [
                      ["", "全部计费"],
                      ["1", "仅订阅套餐"],
                      ["0", "仅按量余额"],
                    ] as const
                  ).map(([val, label]) => (
                    <button
                      key={val || "all"}
                      type="button"
                      aria-pressed={billingFilter === val}
                      onClick={() => updateResultFilters({ billing: val })}
                      className={`rounded-md px-2.5 py-1 font-medium transition-all ${
                        billingFilter === val
                          ? "bg-background text-foreground shadow-xs"
                          : "text-muted-foreground hover:text-foreground"
                      }`}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              </div>

              {hasResultFilter && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-7 gap-1 px-2 text-xs text-muted-foreground"
                  onClick={clearResultFilters}
                >
                  <X className="size-3.5" />
                  清空列表筛选
                </Button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[11px] text-muted-foreground">按异常原因筛选：</span>
              {usageAuditAnomalyRules.map((rule) => {
                const count = result.summary.rule_counts[rule.kind] ?? 0
                const active = ruleFilter.includes(rule.kind)
                return (
                  <Tooltip key={rule.kind}>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        aria-pressed={active}
                        onClick={() => toggleRule(rule.kind)}
                        className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] transition-all tabular-nums ${
                          active
                            ? "border-primary bg-primary text-primary-foreground font-medium"
                            : count > 0
                              ? "border-border bg-background text-foreground hover:border-primary/50 hover:bg-muted/50"
                              : "border-transparent bg-muted/35 text-muted-foreground opacity-65 hover:opacity-100"
                        }`}
                      >
                        <span>{rule.shortLabel}</span>
                        <span className="font-mono text-[10px] opacity-85">{count}</span>
                      </button>
                    </TooltipTrigger>
                    <TooltipContent className="max-w-xs text-xs">
                      <p className="font-semibold">{rule.label}</p>
                      <p className="mt-0.5 text-muted-foreground">{rule.description}</p>
                    </TooltipContent>
                  </Tooltip>
                )
              })}
            </div>
          </section>

          {/* 异常用户列表 */}
          <section className="overflow-hidden rounded-xl border bg-card">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/25 px-4 py-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <ShieldAlert className="size-4 text-primary" />
                <h3 className="text-sm font-semibold">异常用户列表</h3>
                <span className="text-xs text-muted-foreground tabular-nums">
                  当前匹配 <strong className="text-foreground">{result.total.toLocaleString()}</strong> 位 · 第{" "}
                  <strong className="text-foreground">{result.page}</strong> /{" "}
                  {Math.max(result.total_pages, 1)} 页
                </span>
                {(busy || refreshing) && <Loader2 className="size-3.5 animate-spin text-primary" />}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <label className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                  <span>每页</span>
                  <select
                    aria-label="异常用户每页条数"
                    value={spec?.pageSize ?? 50}
                    onChange={(e) => handlePageSizeChange(Number(e.target.value))}
                    className="h-7 rounded-md border border-input bg-background px-2 text-xs text-foreground shadow-xs outline-none focus-visible:border-ring"
                  >
                    {PAGE_SIZE_OPTIONS.map((size) => (
                      <option key={size} value={size}>
                        {size} 位
                      </option>
                    ))}
                  </select>
                </label>

                <AnomalyPagination
                  page={result.page}
                  totalPages={result.total_pages}
                  disabled={busy}
                  onPageChange={handlePageChange}
                />
              </div>
            </div>

            {result.items.length === 0 ? (
              <div className="py-12 text-center text-xs text-muted-foreground">
                {hasResultFilter
                  ? "当前列表筛选条件下没有匹配的异常用户，尝试清空筛选或调整灵敏度。"
                  : coverageComplete
                    ? "该时间窗在当前灵敏度下未检出异常用户。"
                    : "当前已缓存区间内暂未检出异常用户，后台仍在补齐其余时段。"}
              </div>
            ) : (
              <div className="overflow-x-auto">
                <Table className="min-w-[62rem] table-fixed">
                  <TableHeader>
                    <TableRow>
                      <TableHead className="w-56">客户邮箱 / 计费</TableHead>
                      <TableHead className="w-28">风险评分</TableHead>
                      <TableHead>异常原因（点击行打开取证窗口）</TableHead>
                      <TableHead className="w-40">网络 / 客户端</TableHead>
                      <TableHead className="w-36">活跃 / 消耗</TableHead>
                      <TableHead className="w-24 text-right">操作</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {result.items.map((user) => {
                      const sevMeta = usageAuditAnomalySeverityMeta[user.severity]
                      const disp = usageAuditUserDisplay(user.user_id, user)
                      const hasSub = user.billing_types.includes(1)
                      return (
                        <TableRow
                          key={user.user_id}
                          onClick={() => openUserDetail(user.user_id)}
                          className={`cursor-pointer border-l-3 transition-colors hover:bg-muted/45 ${sevMeta.rowBorderCls}`}
                        >
                          <TableCell className="align-top whitespace-normal overflow-hidden">
                            <p className="truncate font-mono text-xs font-semibold text-foreground" title={disp.primary}>
                              {disp.primary}
                            </p>
                            <div className="mt-1 flex flex-wrap items-center gap-1.5">
                              {disp.secondary && (
                                <span className="font-mono text-[11px] text-muted-foreground">
                                  {disp.secondary}
                                </span>
                              )}
                              <Badge
                                variant="outline"
                                className={
                                  hasSub
                                    ? "h-4.5 border-violet-500/40 bg-violet-500/10 px-1.5 text-[10px] text-violet-700 dark:text-violet-300"
                                    : "h-4.5 px-1.5 text-[10px] text-muted-foreground"
                                }
                              >
                                {formatAnomalyBillingTypes(user.billing_types)}
                              </Badge>
                            </div>
                          </TableCell>

                          <TableCell className="align-top whitespace-normal overflow-hidden">
                            <Badge variant="outline" className={`text-[11px] font-semibold ${sevMeta.badgeCls}`}>
                              {sevMeta.label}
                            </Badge>
                            <p className="mt-1 font-mono text-xs font-bold tabular-nums">
                              {user.risk_score} <span className="text-[10px] font-normal text-muted-foreground">/ 100</span>
                            </p>
                          </TableCell>

                          <TableCell className="align-top whitespace-normal overflow-hidden">
                            <div className="flex flex-wrap gap-1.5">
                              {user.reasons.map((reason) => {
                                const rMeta = usageAuditAnomalyRuleMap[reason.kind]
                                const rSev = usageAuditAnomalySeverityMeta[reason.severity]
                                return (
                                  <Tooltip key={reason.kind}>
                                    <TooltipTrigger asChild>
                                      <Badge
                                        variant="outline"
                                        className={`h-5 gap-1 px-1.5 text-[11px] ${rSev.badgeCls}`}
                                      >
                                        <span>{rMeta?.shortLabel ?? reason.title}</span>
                                        <span className="font-mono text-[10px] opacity-80">+{reason.score}</span>
                                      </Badge>
                                    </TooltipTrigger>
                                    <TooltipContent className="max-w-xs text-xs">
                                      <p className="font-semibold">{rMeta?.label ?? reason.title}</p>
                                      <p className="mt-0.5">{reason.summary}</p>
                                    </TooltipContent>
                                  </Tooltip>
                                )
                              })}
                            </div>
                            {user.reasons[0] && (
                              <p className="mt-1.5 line-clamp-2 break-words text-[11px] leading-snug text-muted-foreground">
                                {user.reasons.map((r) => r.summary).join("；")}
                              </p>
                            )}
                          </TableCell>

                          <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[11px] tabular-nums">
                            <p className="text-foreground">
                              {user.unique_ips} IP · {user.unique_subnets} 网段
                            </p>
                            <p className="mt-0.5 text-muted-foreground">
                              {user.unique_client_families} 类端 · {user.unique_uas} UA · {user.unique_keys} Key
                            </p>
                          </TableCell>

                          <TableCell className="align-top whitespace-normal overflow-hidden font-mono text-[11px] tabular-nums">
                            <p className="font-medium text-foreground">
                              {user.requests.toLocaleString()} 次 · {money(user.actual_cost, { precise: true })}
                            </p>
                            <p className="mt-0.5 text-muted-foreground">
                              24h 活 {user.max_active_hours_24h}h · 峰 {user.peak_10m_requests}/10m
                            </p>
                          </TableCell>

                          <TableCell
                            className="align-top whitespace-normal overflow-hidden text-right"
                            onClick={(e) => e.stopPropagation()}
                          >
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-7 gap-1 px-2 text-xs"
                              onClick={() => openUserDetail(user.user_id)}
                            >
                              <Eye className="size-3.5" />
                              详情
                            </Button>
                          </TableCell>
                        </TableRow>
                      )
                    })}
                  </TableBody>
                </Table>
              </div>
            )}

            {result.total_pages > 1 && (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t bg-muted/15 px-4 py-2 text-xs text-muted-foreground">
                <span className="tabular-nums">
                  第 {result.page} / {result.total_pages} 页（本页 {result.items.length} 位，匹配总计{" "}
                  {result.total.toLocaleString()} 位）
                </span>
                <AnomalyPagination
                  page={result.page}
                  totalPages={result.total_pages}
                  disabled={busy}
                  onPageChange={handlePageChange}
                />
              </div>
            )}
          </section>
        </>
      )}

      {/* 居中大弹窗：用户异常详情取证窗口 */}
      <UsageAuditAnomalyDetailDialog
        open={detailOpen}
        onOpenChange={setDetailOpen}
        instanceId={id}
        generation={generation}
        credGen={cred_gen}
        windowRange={result?.window ?? windowRange}
        initialUserId={detailUserId}
        snapshot={result?.snapshot}
        configOverride={currentConfigOverride}
        onJumpToLogs={onJumpToLogs}
        onComposeMail={onComposeMail}
        onAuthRequired={onAuthRequired}
        onSnapshotExpired={() => {
          setSpec((prev) =>
            prev
              ? {
                  ...prev,
                  snapshot: undefined,
                  silent: true,
                  seq: prev.seq + 1,
                }
              : prev,
          )
        }}
      />
    </div>
  )
}

function AnomalyPagination({
  page,
  totalPages,
  disabled,
  onPageChange,
}: {
  page: number
  totalPages: number
  disabled: boolean
  onPageChange: (nextPage: number) => void
}) {
  const safeTotal = Math.max(totalPages, 1)
  return (
    <div className="inline-flex items-center gap-1">
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-7"
        aria-label="第一页"
        disabled={disabled || page <= 1}
        onClick={() => onPageChange(1)}
      >
        <ChevronsLeft className="size-3.5" />
      </Button>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-7"
        aria-label="上一页"
        disabled={disabled || page <= 1}
        onClick={() => onPageChange(page - 1)}
      >
        <ChevronLeft className="size-3.5" />
      </Button>
      <span className="px-1.5 font-mono text-xs tabular-nums">
        {page} / {safeTotal}
      </span>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-7"
        aria-label="下一页"
        disabled={disabled || page >= safeTotal}
        onClick={() => onPageChange(page + 1)}
      >
        <ChevronRight className="size-3.5" />
      </Button>
      <Button
        type="button"
        size="icon"
        variant="outline"
        className="size-7"
        aria-label="最后一页"
        disabled={disabled || page >= safeTotal}
        onClick={() => onPageChange(safeTotal)}
      >
        <ChevronsRight className="size-3.5" />
      </Button>
    </div>
  )
}
