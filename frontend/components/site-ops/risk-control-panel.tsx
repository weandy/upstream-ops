import { useCallback, useEffect, useRef, useState } from "react"
import {
  Activity,
  Check,
  Copy,
  Eye,
  FileSearch,
  Hash,
  KeyRound,
  Loader2,
  RefreshCw,
  Search,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Trash2,
  UserCheck,
} from "lucide-react"
import { toast } from "sonner"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { useConfirm } from "@/components/ui/confirm-dialog"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { copyText } from "@/lib/clipboard"
import { decimal, formatBeijingTime, formatDurationMS } from "@/lib/format"
import {
  clearSiteOpsRiskControlHashes,
  deleteSiteOpsRiskControlHash,
  fetchSiteOpsRiskControlConfig,
  fetchSiteOpsRiskControlLogs,
  fetchSiteOpsRiskControlStatus,
  isSiteOpsAuthRequiredError,
  unbanSiteOpsRiskControlUser,
} from "@/lib/site-ops-api"
import type {
  SiteOpsInstanceView,
  SiteOpsRiskControlConfig,
  SiteOpsRiskControlLog,
  SiteOpsRiskControlLogsResponse,
  SiteOpsRiskControlStatus,
} from "@/lib/site-ops-types"
import {
  RiskControlConfigSection,
  extractRiskControlErrorMessage,
} from "./risk-control-config-section"

const selectClass =
  "h-9 rounded-md border border-input bg-background px-2.5 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"

interface LogFilters {
  result: string
  endpoint: string
  group_id: string
  search: string
  from: string
  to: string
}

const emptyFilters: LogFilters = {
  result: "",
  endpoint: "",
  group_id: "",
  search: "",
  from: "",
  to: "",
}

function actionBadge(row: SiteOpsRiskControlLog) {
  if (row.action === "error") {
    return (
      <Badge variant="outline" className="border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300">
        异常 ({row.action})
      </Badge>
    )
  }
  if (row.action === "block" || row.action === "hash_block" || row.action === "keyword_block" || row.action === "cyber_policy") {
    return <Badge variant="destructive">阻断 ({row.action})</Badge>
  }
  if (row.flagged) {
    return (
      <Badge variant="outline" className="border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300">
        命中记录 ({row.action || "hit"})
      </Badge>
    )
  }
  return (
    <Badge variant="outline" className="border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300">
      放行 ({row.action || "allow"})
    </Badge>
  )
}

function modeBadge(status: SiteOpsRiskControlStatus) {
  if (!status.enabled || !status.risk_control_enabled || status.mode === "off") {
    return <Badge variant="outline">已关闭 ({status.mode || "off"})</Badge>
  }
  if (status.mode === "pre_block") {
    return <Badge className="bg-emerald-600 text-white hover:bg-emerald-600">前置阻断 (pre_block)</Badge>
  }
  return (
    <Badge variant="outline" className="border-sky-500/40 bg-sky-500/10 text-sky-700 dark:text-sky-300">
      观察审计 ({status.mode || "observe"})
    </Badge>
  )
}

function canUnbanLogRow(row: SiteOpsRiskControlLog): boolean {
  if (!row.user_id || row.user_id <= 0) return false
  return row.user_status === "disabled" || row.user_status === "banned" || row.auto_banned
}

export function RiskControlPanel({
  instance,
  onAuthRequired,
}: {
  instance: SiteOpsInstanceView
  onAuthRequired: () => void
}) {
  const { confirm, dialog: confirmDialog } = useConfirm()
  const [subTab, setSubTab] = useState<"logs" | "config">("logs")

  const [statusData, setStatusData] = useState<SiteOpsRiskControlStatus | null>(null)
  const [statusLoading, setStatusLoading] = useState(false)
  const [statusError, setStatusError] = useState("")

  const [draftFilters, setDraftFilters] = useState<LogFilters>(emptyFilters)
  const [appliedFilters, setAppliedFilters] = useState<LogFilters>(emptyFilters)
  const [page, setPage] = useState(1)
  const pageSize = 20
  const [logsData, setLogsData] = useState<SiteOpsRiskControlLogsResponse | null>(null)
  const [logsLoading, setLogsLoading] = useState(false)
  const [logsError, setLogsError] = useState("")

  const [configData, setConfigData] = useState<SiteOpsRiskControlConfig | null>(null)
  const [configLoading, setConfigLoading] = useState(false)
  const [configError, setConfigError] = useState("")

  const [manualUnbanID, setManualUnbanID] = useState("")
  const [manualHash, setManualHash] = useState("")
  const [acting, setActing] = useState(false)
  const [unbanningUserId, setUnbanningUserId] = useState<number | null>(null)
  const [detailRow, setDetailRow] = useState<SiteOpsRiskControlLog | null>(null)
  const [copiedHash, setCopiedHash] = useState(false)
  const [copiedExcerptId, setCopiedExcerptId] = useState<number | null>(null)
  const copyExcerptTimer = useRef<number | undefined>(undefined)

  const statusSeq = useRef(0)
  const logsSeq = useRef(0)
  const configSeq = useRef(0)
  const statusAbort = useRef<AbortController | null>(null)
  const logsAbort = useRef<AbortController | null>(null)
  const configAbort = useRef<AbortController | null>(null)

  const loadStatus = useCallback(async () => {
    statusAbort.current?.abort()
    const controller = new AbortController()
    statusAbort.current = controller
    const seq = ++statusSeq.current
    setStatusLoading(true)
    try {
      const data = await fetchSiteOpsRiskControlStatus(instance.id, { signal: controller.signal })
      if (seq !== statusSeq.current) return
      setStatusData(data)
      setStatusError("")
    } catch (err) {
      if (seq !== statusSeq.current || (err as Error)?.name === "AbortError") return
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      setStatusError(extractRiskControlErrorMessage(err, "获取风控运行状态失败"))
    } finally {
      if (seq === statusSeq.current) setStatusLoading(false)
    }
  }, [instance.id, onAuthRequired])

  const loadLogs = useCallback(async (targetPage: number, filters: LogFilters) => {
    const trimmedGroup = filters.group_id.trim()
    let parsedGroupId: number | undefined
    if (trimmedGroup) {
      if (!/^\d+$/.test(trimmedGroup) || Number(trimmedGroup) <= 0) {
        setLogsError("分组 ID 必须为正整数。")
        return
      }
      parsedGroupId = Number(trimmedGroup)
    }
    logsAbort.current?.abort()
    const controller = new AbortController()
    logsAbort.current = controller
    const seq = ++logsSeq.current
    setLogsLoading(true)
    try {
      const data = await fetchSiteOpsRiskControlLogs(
        instance.id,
        {
          page: targetPage,
          page_size: pageSize,
          result: filters.result || undefined,
          endpoint: filters.endpoint || undefined,
          group_id: parsedGroupId,
          search: filters.search.trim() || undefined,
          from: filters.from || undefined,
          to: filters.to || undefined,
        },
        { signal: controller.signal },
      )
      if (seq !== logsSeq.current) return
      setLogsData(data)
      setLogsError("")
    } catch (err) {
      if (seq !== logsSeq.current || (err as Error)?.name === "AbortError") return
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      setLogsError(extractRiskControlErrorMessage(err, "读取风控审计日志失败"))
    } finally {
      if (seq === logsSeq.current) setLogsLoading(false)
    }
  }, [instance.id, onAuthRequired])

  const loadConfig = useCallback(async () => {
    configAbort.current?.abort()
    const controller = new AbortController()
    configAbort.current = controller
    const seq = ++configSeq.current
    setConfigLoading(true)
    try {
      const data = await fetchSiteOpsRiskControlConfig(instance.id, { signal: controller.signal })
      if (seq !== configSeq.current) return
      setConfigData(data)
      setConfigError("")
    } catch (err) {
      if (seq !== configSeq.current || (err as Error)?.name === "AbortError") return
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      setConfigError(extractRiskControlErrorMessage(err, "获取风控配置失败"))
    } finally {
      if (seq === configSeq.current) setConfigLoading(false)
    }
  }, [instance.id, onAuthRequired])

  useEffect(() => {
    let mounted = true
    queueMicrotask(() => {
      if (!mounted) return
      void loadStatus()
      void loadLogs(1, emptyFilters)
    })
    return () => {
      mounted = false
      statusAbort.current?.abort()
      logsAbort.current?.abort()
      configAbort.current?.abort()
    }
  }, [loadLogs, loadStatus])

  function switchSubTab(next: "logs" | "config") {
    setSubTab(next)
    if (next === "config" && !configData && !configLoading) {
      void loadConfig()
    }
  }

  function applySearch() {
    setPage(1)
    setAppliedFilters(draftFilters)
    void loadLogs(1, draftFilters)
  }

  function resetFilters() {
    setDraftFilters(emptyFilters)
    setAppliedFilters(emptyFilters)
    setPage(1)
    void loadLogs(1, emptyFilters)
  }

  function changePage(nextPage: number) {
    setPage(nextPage)
    void loadLogs(nextPage, appliedFilters)
  }

  async function executeUnban(userId: number, emailLabel?: string) {
    if (!instance.enabled || acting || unbanningUserId !== null) return
    const ok = await confirm({
      title: `解封用户 #${userId}`,
      description: emailLabel
        ? `确认解除站点「${instance.name}」用户 ${emailLabel} (#${userId}) 的风控封禁状态？`
        : `确认解除站点「${instance.name}」用户 #${userId} 的风控封禁状态？`,
      confirmLabel: "确认解封",
    })
    if (!ok) return

    setUnbanningUserId(userId)
    setActing(true)
    try {
      const res = await unbanSiteOpsRiskControlUser(instance.id, userId)
      setLogsData((prev) =>
        prev
          ? {
              ...prev,
              items: prev.items.map((item) =>
                item.user_id === userId ? { ...item, user_status: res.status || "active" } : item,
              ),
            }
          : prev,
      )
      setDetailRow((prev) =>
        prev && prev.user_id === userId ? { ...prev, user_status: res.status || "active" } : prev,
      )
      if (manualUnbanID.trim() === String(userId)) {
        setManualUnbanID("")
      }
      toast.success(`用户 #${userId} 已解封（当前状态：${res.status || "active"}）`)
      void loadStatus()
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      toast.error(extractRiskControlErrorMessage(err, `解封用户 #${userId} 失败`))
    } finally {
      setUnbanningUserId(null)
      setActing(false)
    }
  }

  async function executeDeleteHash(rawHash: string) {
    const hash = rawHash.trim()
    if (!hash || !instance.enabled || acting) return
    const ok = await confirm({
      title: "删除拦截哈希记录",
      description: `确认从站点「${instance.name}」的高危哈希拦截库移除 ${hash} ？移除后相同输入将不再触发前置哈希秒封。`,
      confirmLabel: "确认删除",
      destructive: true,
    })
    if (!ok) return

    setActing(true)
    try {
      const res = await deleteSiteOpsRiskControlHash(instance.id, hash)
      if (manualHash.trim() === hash) {
        setManualHash("")
      }
      toast.success(res.deleted ? "已删除该拦截哈希" : "上游风控库中未找到该哈希")
      void loadStatus()
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      toast.error(extractRiskControlErrorMessage(err, "删除拦截哈希失败"))
    } finally {
      setActing(false)
    }
  }

  async function executeClearAllHashes() {
    if (!instance.enabled || acting) return
    const count = statusData?.flagged_hash_count ?? 0
    const ok = await confirm({
      title: "清空全部拦截哈希",
      description: `确认清空站点「${instance.name}」当前全部 ${count} 条前置高危哈希缓存？此操作不可撤销。`,
      confirmLabel: "清空全部哈希",
      destructive: true,
    })
    if (!ok) return

    setActing(true)
    try {
      const res = await clearSiteOpsRiskControlHashes(instance.id)
      toast.success(`已清空拦截哈希，共移除 ${res.deleted} 条`)
      void loadStatus()
    } catch (err) {
      if (isSiteOpsAuthRequiredError(err)) {
        onAuthRequired()
        return
      }
      toast.error(extractRiskControlErrorMessage(err, "清空拦截哈希失败"))
    } finally {
      setActing(false)
    }
  }

  function handleCopyHash(hash: string) {
    void copyText(hash)
      .then(() => {
        setCopiedHash(true)
        window.setTimeout(() => setCopiedHash(false), 1500)
        toast.success("已复制输入哈希")
      })
      .catch(() => {
        toast.error("复制失败")
      })
  }

  function handleCopyExcerpt(row: SiteOpsRiskControlLog) {
    void copyText(row.input_excerpt)
      .then(() => {
        setCopiedExcerptId(row.id)
        window.clearTimeout(copyExcerptTimer.current)
        copyExcerptTimer.current = window.setTimeout(() => setCopiedExcerptId(null), 1500)
        toast.success("已复制内容摘录")
      })
      .catch(() => {
        toast.error("复制失败")
      })
  }

  const parsedManualUser = /^\d+$/.test(manualUnbanID.trim()) && Number(manualUnbanID.trim()) > 0
    ? Number(manualUnbanID.trim())
    : null

  return (
    <div className="space-y-4">
      {!instance.enabled && (
        <div role="alert" className="flex items-center gap-2.5 rounded-xl border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-xs text-amber-800 dark:text-amber-200">
          <ShieldAlert className="size-4 shrink-0" />
          <span>当前站点实例已禁用，请先在上方实例栏编辑启用后再执行风控中心读写操作。</span>
        </div>
      )}

      {statusError && (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-destructive/35 bg-destructive/10 px-4 py-3 text-xs text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300">
          <span className="inline-flex items-center gap-2">
            <ShieldAlert className="size-4 shrink-0" />
            {statusError}
          </span>
          <Button size="sm" variant="outline" className="h-7 bg-background/80 text-xs text-foreground" onClick={() => { void loadStatus() }} disabled={statusLoading}>
            重试
          </Button>
        </div>
      )}

      {/* 1. 运行态概览卡片 */}
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card className="gap-0 rounded-xl shadow-xs transition-colors hover:border-border/80">
          <CardHeader className="px-4 pt-3.5 pb-1.5">
            <CardTitle className="flex items-center justify-between text-xs font-medium text-muted-foreground">
              <span>风控运行模式</span>
              <span className="flex size-7 items-center justify-center rounded-lg bg-primary/10 text-primary">
                <ShieldCheck className="size-3.5" />
              </span>
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-1.5 px-4 pb-3.5">
            {statusData ? (
              <>
                <div className="flex flex-wrap items-center gap-1.5">
                  {modeBadge(statusData)}
                  {statusData.engine && (
                    <Badge variant="outline" className="font-mono text-xs">
                      {statusData.engine}
                    </Badge>
                  )}
                </div>
                <p className="text-xs text-muted-foreground tabular-nums">
                  工作协程：{statusData.active_workers} 活跃 / {statusData.worker_count} 配额（上限 {statusData.max_workers}）
                </p>
              </>
            ) : (
              <p className="text-xs text-muted-foreground">{statusLoading ? "读取中…" : "—"}</p>
            )}
          </CardContent>
        </Card>

        <Card className="gap-0 rounded-xl shadow-xs transition-colors hover:border-border/80">
          <CardHeader className="px-4 pt-3.5 pb-1.5">
            <CardTitle className="flex items-center justify-between text-xs font-medium text-muted-foreground">
              <span>异步审计队列</span>
              <span
                className={`flex size-7 items-center justify-center rounded-lg ${
                  (statusData?.queue_usage_percent ?? 0) >= 80
                    ? "bg-amber-500/10 text-amber-600 dark:text-amber-400"
                    : "bg-primary/10 text-primary"
                }`}
              >
                <Activity className="size-3.5" />
              </span>
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-1.5 px-4 pb-3.5">
            {statusData ? (
              <>
                <div className="text-xl font-semibold tracking-tight tabular-nums">
                  {statusData.queue_length}{" "}
                  <span className="text-xs font-normal text-muted-foreground">
                    / {statusData.queue_size} ({decimal(statusData.queue_usage_percent, 1)}%)
                  </span>
                </div>
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className={`h-full rounded-full transition-all ${
                      statusData.queue_usage_percent >= 85
                        ? "bg-destructive"
                        : statusData.queue_usage_percent >= 60
                          ? "bg-amber-500"
                          : "bg-primary"
                    }`}
                    style={{
                      width: `${Math.min(100, Math.max(statusData.queue_usage_percent > 0 ? 3 : 0, statusData.queue_usage_percent))}%`,
                    }}
                  />
                </div>
                <p className="text-xs text-muted-foreground tabular-nums">
                  已处理 {statusData.processed} · 丢弃 {statusData.dropped} · 异常 {statusData.errors}
                </p>
              </>
            ) : (
              <p className="text-xs text-muted-foreground">{statusLoading ? "读取中…" : "—"}</p>
            )}
          </CardContent>
        </Card>

        <Card className="gap-0 rounded-xl shadow-xs transition-colors hover:border-border/80">
          <CardHeader className="px-4 pt-3.5 pb-1.5">
            <CardTitle className="flex items-center justify-between text-xs font-medium text-muted-foreground">
              <span>前置阻断与审计 Key 池</span>
              <span className="flex size-7 items-center justify-center rounded-lg bg-emerald-500/10 text-emerald-600 dark:text-emerald-400">
                <KeyRound className="size-3.5" />
              </span>
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-1.5 px-4 pb-3.5">
            {statusData ? (
              <>
                <div className="text-xl font-semibold tracking-tight tabular-nums">
                  拦截 {statusData.pre_block_blocked}{" "}
                  <span className="text-xs font-normal text-muted-foreground">
                    / {statusData.pre_block_checked}
                  </span>
                </div>
                <p className="text-xs text-muted-foreground tabular-nums">
                  均值 {formatDurationMS(statusData.pre_block_avg_latency_ms)} · 可用 Key {statusData.pre_block_api_key_available_count}
                </p>
              </>
            ) : (
              <p className="text-xs text-muted-foreground">{statusLoading ? "读取中…" : "—"}</p>
            )}
          </CardContent>
        </Card>

        <Card className="gap-0 rounded-xl shadow-xs transition-colors hover:border-border/80">
          <CardHeader className="px-4 pt-3.5 pb-1.5">
            <CardTitle className="flex items-center justify-between text-xs font-medium text-muted-foreground">
              <span>已标记拦截哈希库</span>
              <span
                className={`flex size-7 items-center justify-center rounded-lg ${
                  (statusData?.flagged_hash_count ?? 0) > 0
                    ? "bg-amber-500/10 text-amber-600 dark:text-amber-400"
                    : "bg-muted text-muted-foreground"
                }`}
              >
                <Hash className="size-3.5" />
              </span>
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-1.5 px-4 pb-3.5">
            {statusData ? (
              <>
                <div className="text-xl font-semibold tracking-tight tabular-nums">
                  {statusData.flagged_hash_count} 条
                </div>
                <p className="text-xs text-muted-foreground tabular-nums">
                  {statusData.last_cleanup_at
                    ? `上次清理：${formatBeijingTime(statusData.last_cleanup_at)}`
                    : `放行 ${statusData.pre_block_allowed} · 前置异常 ${statusData.pre_block_errors}`}
                </p>
              </>
            ) : (
              <p className="text-xs text-muted-foreground">{statusLoading ? "读取中…" : "—"}</p>
            )}
          </CardContent>
        </Card>
      </div>

      {/* 2. 在线快捷处置工具栏 */}
      <Card className="gap-0 rounded-xl shadow-xs">
        <CardContent className="flex flex-wrap items-center gap-3 px-4 py-3">
          <div className="flex flex-wrap items-center gap-1.5">
            <Input
              className="h-8 w-36 text-xs"
              placeholder="输入用户 ID 解封"
              value={manualUnbanID}
              onChange={(e) => setManualUnbanID(e.target.value)}
              disabled={!instance.enabled || acting}
            />
            <Button
              size="sm"
              variant="outline"
              className="h-8 gap-1.5 text-xs"
              disabled={!instance.enabled || acting || !parsedManualUser}
              onClick={() => {
                if (parsedManualUser) void executeUnban(parsedManualUser)
              }}
            >
              <UserCheck className="size-3.5" />
              解封用户
            </Button>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <Input
              className="h-8 w-52 font-mono text-xs"
              placeholder="输入待删 input_hash"
              value={manualHash}
              onChange={(e) => setManualHash(e.target.value)}
              disabled={!instance.enabled || acting}
            />
            <Button
              size="sm"
              variant="outline"
              className="h-8 gap-1.5 text-xs"
              disabled={!instance.enabled || acting || !manualHash.trim()}
              onClick={() => { void executeDeleteHash(manualHash) }}
            >
              <Hash className="size-3.5" />
              删除哈希
            </Button>
          </div>

          <div className="flex flex-wrap items-center gap-2 sm:ml-auto">
            <Button
              size="sm"
              variant="destructive"
              className="h-8 gap-1.5 text-xs"
              disabled={!instance.enabled || acting}
              onClick={() => { void executeClearAllHashes() }}
            >
              <Trash2 className="size-3.5" />
              清空全部哈希 ({statusData?.flagged_hash_count ?? 0})
            </Button>
            <Button
              size="sm"
              variant="outline"
              className="h-8 gap-1.5 text-xs"
              disabled={!instance.enabled || statusLoading || logsLoading}
              onClick={() => {
                void loadStatus()
                void loadLogs(page, appliedFilters)
                if (subTab === "config") void loadConfig()
              }}
            >
              <RefreshCw className={`size-3.5 ${statusLoading || logsLoading ? "animate-spin" : ""}`} />
              刷新
            </Button>
          </div>
        </CardContent>
      </Card>

      {/* 3. 二级页签：审计日志与解封 / 策略配置与 Key 测试 */}
      <Tabs value={subTab} onValueChange={(v) => switchSubTab(v as "logs" | "config")} className="space-y-3.5">
        <TabsList className="h-auto w-fit flex-wrap justify-start gap-0.5 rounded-lg border bg-muted/50 p-0.5">
          <TabsTrigger value="logs" className="flex-none gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs">
            <FileSearch className="size-3.5" />
            审计日志与在线解封
          </TabsTrigger>
          <TabsTrigger value="config" className="flex-none gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium data-[state=active]:bg-background data-[state=active]:shadow-xs">
            <SlidersHorizontal className="size-3.5" />
            策略配置与 Key 试测
          </TabsTrigger>
        </TabsList>

        <TabsContent value="logs" className="mt-0 space-y-3.5">
          {/* 筛选栏 */}
          <Card className="gap-0 rounded-xl shadow-xs">
            <CardContent className="flex flex-wrap items-end gap-2.5 px-4 py-3.5">
              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">结果</span>
                <select
                  className={selectClass}
                  value={draftFilters.result}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, result: e.target.value }))}
                >
                  <option value="">全部结果</option>
                  <option value="hit">命中 (hit)</option>
                  <option value="blocked">已拦截 (blocked)</option>
                  <option value="pass">放行 (pass)</option>
                  <option value="error">异常 (error)</option>
                </select>
              </label>

              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">接口端点</span>
                <select
                  className={selectClass}
                  value={draftFilters.endpoint}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, endpoint: e.target.value }))}
                >
                  <option value="">全部端点</option>
                  <option value="/v1/messages">/v1/messages</option>
                  <option value="/v1/responses">/v1/responses</option>
                  <option value="/v1/chat/completions">/v1/chat/completions</option>
                  <option value="/v1/images/generations">/v1/images/generations</option>
                </select>
              </label>

              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">分组 ID</span>
                <Input
                  className="h-9 w-24 text-xs"
                  placeholder="可选"
                  value={draftFilters.group_id}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, group_id: e.target.value }))}
                />
              </label>

              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">起始日期</span>
                <Input
                  type="date"
                  className="h-9 text-xs"
                  value={draftFilters.from}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, from: e.target.value }))}
                />
              </label>

              <label className="grid gap-1 text-xs">
                <span className="text-muted-foreground">截止日期</span>
                <Input
                  type="date"
                  className="h-9 text-xs"
                  value={draftFilters.to}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, to: e.target.value }))}
                />
              </label>

              <label className="grid min-w-44 flex-1 gap-1 text-xs">
                <span className="text-muted-foreground">搜索用户邮箱 / 请求 ID / 关键词</span>
                <Input
                  className="h-9 text-xs"
                  placeholder="回车搜索…"
                  value={draftFilters.search}
                  onChange={(e) => setDraftFilters((prev) => ({ ...prev, search: e.target.value }))}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault()
                      applySearch()
                    }
                  }}
                />
              </label>

              <div className="flex items-center gap-1.5">
                <Button size="sm" className="h-9 gap-1.5 text-xs" disabled={!instance.enabled || logsLoading} onClick={applySearch}>
                  <Search className="size-3.5" />
                  查询
                </Button>
                <Button size="sm" variant="outline" className="h-9 text-xs" disabled={!instance.enabled || logsLoading} onClick={resetFilters}>
                  重置
                </Button>
              </div>
            </CardContent>
          </Card>

          {logsError && (
            <div role="alert" className="flex items-center gap-2 rounded-xl border border-destructive/35 bg-destructive/10 px-3.5 py-2.5 text-xs text-destructive dark:border-red-500/40 dark:bg-red-500/15 dark:text-red-300">
              <ShieldAlert className="size-4 shrink-0" />
              <span>{logsError}</span>
            </div>
          )}

          <Card className="gap-0 overflow-hidden rounded-xl shadow-xs">
            <CardContent className="p-0">
              <Table>
                <TableHeader>
                  <TableRow className="bg-muted/30">
                    <TableHead className="text-xs">时间</TableHead>
                    <TableHead className="text-xs">用户与状态</TableHead>
                    <TableHead className="text-xs">端点 / 模型 / 分组</TableHead>
                    <TableHead className="text-xs">判定结论</TableHead>
                    <TableHead className="text-xs">最高风险 / 关键词</TableHead>
                    <TableHead className="text-xs">内容摘录</TableHead>
                    <TableHead className="text-right text-xs">操作</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {logsLoading && !logsData ? (
                    <TableRow>
                      <TableCell colSpan={7} className="h-24 text-center text-xs text-muted-foreground">
                        <span className="inline-flex items-center gap-2">
                          <Loader2 className="size-4 animate-spin text-primary" />
                          正在加载风控审计日志…
                        </span>
                      </TableCell>
                    </TableRow>
                  ) : !logsData || logsData.items.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={7} className="h-24 text-center text-xs text-muted-foreground">
                        当前筛选条件下暂无风控审计日志。
                      </TableCell>
                    </TableRow>
                  ) : (
                    logsData.items.map((row) => (
                      <TableRow key={row.id} className="hover:bg-muted/35">
                        <TableCell className="whitespace-nowrap text-xs text-muted-foreground tabular-nums">
                          {formatBeijingTime(row.created_at)}
                        </TableCell>
                        <TableCell className="max-w-52 text-[13px]">
                          <div className="truncate font-medium" title={row.user_email || ""}>
                            {row.user_email || (row.user_id ? `User #${row.user_id}` : "—")}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                            {row.user_id != null && <span className="tabular-nums">#{row.user_id}</span>}
                            {row.user_status === "disabled" || row.user_status === "banned" ? (
                              <Badge variant="destructive" className="h-4.5 px-1.5 text-[11px]">
                                已封禁 ({row.user_status})
                              </Badge>
                            ) : row.user_status ? (
                              <Badge variant="outline" className="h-4.5 px-1.5 text-[11px]">
                                {row.user_status}
                              </Badge>
                            ) : null}
                            {row.auto_banned && (
                              <Badge variant="outline" className="h-4.5 border-amber-500/40 px-1.5 text-[11px] text-amber-700 dark:text-amber-300">
                                自动封号
                              </Badge>
                            )}
                            {row.violation_count > 0 && (
                              <span className="tabular-nums">累计 {row.violation_count} 次</span>
                            )}
                          </div>
                        </TableCell>
                        <TableCell className="max-w-44 text-[13px]">
                          <div className="truncate font-mono">{row.endpoint || "—"}</div>
                          <div className="truncate text-xs text-muted-foreground">
                            {row.provider || "—"} / {row.model || "—"}
                            {row.group_name ? ` · ${row.group_name}` : ""}
                          </div>
                        </TableCell>
                        <TableCell className="whitespace-nowrap text-xs">
                          {actionBadge(row)}
                          {row.error && (
                            <p className="mt-1 max-w-40 truncate text-[11px] text-destructive" title={row.error}>
                              {row.error}
                            </p>
                          )}
                        </TableCell>
                        <TableCell className="text-xs tabular-nums">
                          {row.highest_category ? (
                            <div>
                              <span className="font-medium">{row.highest_category}</span>
                              <span className="ml-1 text-muted-foreground">({decimal(row.highest_score, 3)})</span>
                            </div>
                          ) : (
                            <span className="text-muted-foreground">—</span>
                          )}
                          {row.matched_keyword && (
                            <div className="text-[11px] text-amber-700 dark:text-amber-300">
                              词：{row.matched_keyword}
                            </div>
                          )}
                        </TableCell>
                        <TableCell className="max-w-56 text-xs text-muted-foreground">
                          <div className="max-w-56">
                            <button
                              type="button"
                              className="block w-full text-left hover:text-foreground hover:underline"
                              title={row.input_excerpt || undefined}
                              onClick={() => setDetailRow(row)}
                            >
                              <span className="line-clamp-2 break-words wrap-anywhere whitespace-normal">
                                {row.input_excerpt || "（无摘录，点击查看详情）"}
                              </span>
                            </button>
                          </div>
                        </TableCell>
                        <TableCell className="whitespace-nowrap text-right">
                          <div className="inline-flex items-center gap-1">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-7 px-2 text-xs"
                              onClick={() => setDetailRow(row)}
                            >
                              <Eye className="size-3.5" />
                              详情
                            </Button>
                            {canUnbanLogRow(row) && row.user_id && (
                              <Button
                                size="sm"
                                variant="outline"
                                className="h-7 border-emerald-500/40 bg-emerald-500/10 px-2 text-xs text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300"
                                disabled={!instance.enabled || acting || unbanningUserId === row.user_id}
                                onClick={() => { void executeUnban(row.user_id!, row.user_email) }}
                              >
                                <UserCheck className="size-3.5" />
                                {unbanningUserId === row.user_id ? "解封中…" : "解封"}
                              </Button>
                            )}
                            {row.input_hash && (
                              <Button
                                size="sm"
                                variant="ghost"
                                className="h-7 px-2 text-xs text-destructive hover:text-destructive"
                                disabled={!instance.enabled || acting}
                                onClick={() => { void executeDeleteHash(row.input_hash!) }}
                              >
                                <Trash2 className="size-3.5" />
                                删哈希
                              </Button>
                            )}
                          </div>
                        </TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </CardContent>
          </Card>

          {logsData && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
              <span className="tabular-nums">
                共 {logsData.total} 条 · 第 {logsData.page} / {Math.max(1, logsData.pages || 1)} 页
              </span>
              <div className="flex items-center gap-1.5">
                <Button
                  size="sm"
                  variant="outline"
                  className="h-8 text-xs"
                  disabled={!instance.enabled || logsLoading || page <= 1}
                  onClick={() => changePage(page - 1)}
                >
                  上一页
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  className="h-8 text-xs"
                  disabled={!instance.enabled || logsLoading || page >= Math.max(1, logsData.pages || 1)}
                  onClick={() => changePage(page + 1)}
                >
                  下一页
                </Button>
              </div>
            </div>
          )}
        </TabsContent>

        <TabsContent value="config" className="mt-0">
          <RiskControlConfigSection
            instanceId={instance.id}
            config={configData}
            loading={configLoading}
            error={configError}
            disabled={!instance.enabled}
            onReload={() => { void loadConfig() }}
            onUpdated={(next) => {
              setConfigData(next)
              setConfigError("")
              void loadStatus()
            }}
            onAuthRequired={onAuthRequired}
          />
        </TabsContent>
      </Tabs>

      {/* 日志详情 Dialog */}
      <Dialog open={detailRow !== null} onOpenChange={(open) => { if (!open) setDetailRow(null) }}>
        <DialogContent className="max-h-[85vh] max-w-2xl overflow-y-auto">
          <DialogHeader className="border-b pb-3.5">
            <div className="flex items-start gap-2.5">
              <div className="flex size-8 shrink-0 items-center justify-center rounded-lg border bg-primary/10 text-primary">
                <FileSearch className="size-4" />
              </div>
              <div>
                <DialogTitle>审计日志详情 #{detailRow?.id}</DialogTitle>
                <DialogDescription className="mt-0.5 font-mono text-xs">
                  请求 ID：{detailRow?.request_id || "—"} · {formatBeijingTime(detailRow?.created_at)}
                </DialogDescription>
              </div>
            </div>
          </DialogHeader>
          {detailRow && (
            <div className="space-y-4 text-xs">
              <div className="grid gap-2 rounded-xl border bg-muted/20 p-3.5 sm:grid-cols-2">
                <div><span className="text-muted-foreground">用户：</span>{detailRow.user_email || "—"} {detailRow.user_id ? `(#${detailRow.user_id})` : ""}</div>
                <div><span className="text-muted-foreground">API Key：</span>{detailRow.api_key_name || (detailRow.api_key_id ? `#${detailRow.api_key_id}` : "—")}</div>
                <div><span className="text-muted-foreground">分组：</span>{detailRow.group_name || (detailRow.group_id ? `#${detailRow.group_id}` : "—")}</div>
                <div><span className="text-muted-foreground">端点 / 模型：</span><span className="font-mono">{detailRow.endpoint || "—"}</span> · {detailRow.model || "—"}</div>
                <div><span className="text-muted-foreground">上游延迟：</span>{formatDurationMS(detailRow.upstream_latency_ms)} · 队列延迟：{formatDurationMS(detailRow.queue_delay_ms)}</div>
                <div><span className="text-muted-foreground">违规次数：</span>{detailRow.violation_count} · 邮件告警：{detailRow.email_sent ? "已发送" : "未发送"}</div>
              </div>

              {detailRow.input_hash && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border bg-card p-3">
                  <div className="min-w-0 flex-1">
                    <span className="text-muted-foreground">输入哈希：</span>
                    <code className="break-all font-mono">{detailRow.input_hash}</code>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={() => handleCopyHash(detailRow.input_hash!)}>
                      {copiedHash ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                      复制
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 px-2 text-xs text-destructive"
                      disabled={!instance.enabled || acting}
                      onClick={() => { void executeDeleteHash(detailRow.input_hash!) }}
                    >
                      删除哈希
                    </Button>
                  </div>
                </div>
              )}

              <div>
                <div className="mb-1.5 flex items-center justify-between gap-2">
                  <p className="font-medium text-muted-foreground">内容摘录</p>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-7 px-2 text-xs"
                    aria-label="复制内容摘录"
                    disabled={!detailRow.input_excerpt}
                    onClick={() => handleCopyExcerpt(detailRow)}
                  >
                    {copiedExcerptId === detailRow.id ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                    复制
                  </Button>
                </div>
                <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-xl border bg-muted/25 p-3.5 font-mono text-xs leading-relaxed">
                  {detailRow.input_excerpt || "（无内容摘录）"}
                </pre>
              </div>

              {detailRow.error && (
                <div>
                  <p className="mb-1 font-medium text-destructive">上游审计错误</p>
                  <p className="break-all rounded-xl border border-destructive/40 bg-destructive/10 p-3 text-destructive">
                    {detailRow.error}
                  </p>
                </div>
              )}

              {Object.keys(detailRow.category_scores ?? {}).length > 0 && (
                <div>
                  <p className="mb-1.5 font-medium text-muted-foreground">各类别得分与阈值快照</p>
                  <div className="grid gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
                    {Object.entries(detailRow.category_scores)
                      .sort((a, b) => b[1] - a[1])
                      .map(([cat, score]) => {
                        const th = detailRow.threshold_snapshot?.[cat]
                        const hit = th !== undefined && score >= th
                        return (
                          <div key={cat} className={`rounded-lg border px-2.5 py-1.5 tabular-nums ${hit ? "border-destructive/50 bg-destructive/10 text-destructive" : "bg-muted/20 text-muted-foreground"}`}>
                            <div className="truncate font-medium">{cat}</div>
                            <div>{decimal(score, 4)} {th !== undefined ? `/ 阈值 ${decimal(th, 2)}` : ""}</div>
                          </div>
                        )
                      })}
                  </div>
                </div>
              )}

              {canUnbanLogRow(detailRow) && detailRow.user_id && (
                <div className="flex justify-end border-t pt-3">
                  <Button
                    size="sm"
                    disabled={!instance.enabled || acting || unbanningUserId === detailRow.user_id}
                    onClick={() => { void executeUnban(detailRow.user_id!, detailRow.user_email) }}
                  >
                    <UserCheck className="size-3.5" />
                    解封该用户 (#{detailRow.user_id})
                  </Button>
                </div>
              )}
            </div>
          )}
        </DialogContent>
      </Dialog>

      {confirmDialog}
    </div>
  )
}
