import { useState } from "react"
import {
  Activity,
  CalendarClock,
  Check,
  Copy,
  KeyRound,
  Layers,
  Loader2,
  Radar,
  RefreshCw,
  User,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { copyText } from "@/lib/clipboard"
import { decimal, money } from "@/lib/format"
import type { UsageAuditLookup } from "@/lib/site-ops-analytics"
import type {
  SiteOpsAnalyticsRollingWindowView,
  SiteOpsAnalyticsSubscriptionDetailResponse,
  SiteOpsAnalyticsUserDetailResponse,
  SiteOpsInstanceView,
} from "@/lib/site-ops-types"
import { analyticsTime } from "./analytics-lights-bar"
import { PageControls, subDisplayEmail } from "./analytics-subscriptions-table"
import { AnalyticsUsageAudit } from "./analytics-usage-audit"

function WindowRow({ label, window }: { label: string; window: SiteOpsAnalyticsRollingWindowView }) {
  const used = window.used_usd ?? 0
  const limit = window.limit_usd
  const pct =
    window.percentage ??
    (limit != null && limit > 0 ? Math.min(100, (used / limit) * 100) : null)
  const barCls =
    pct != null && pct >= 90
      ? "bg-destructive"
      : pct != null && pct >= 70
        ? "bg-amber-500"
        : "bg-emerald-500"

  return (
    <div className="space-y-1.5 rounded-lg border bg-muted/20 p-3">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <span className="font-medium text-foreground">{label}滚动限额</span>
        <span className="font-mono tabular-nums">
          <strong className="text-foreground">{money(window.used_usd)}</strong>
          <span className="text-muted-foreground"> / {limit != null ? money(limit) : "不限额"}</span>
          {pct != null && <span className="ml-1.5 text-muted-foreground">({decimal(pct, 0)}%)</span>}
        </span>
      </div>
      {pct != null && (
        <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
          <div className={`h-full rounded-full ${barCls}`} style={{ width: `${Math.min(100, Math.max(0, pct))}%` }} />
        </div>
      )}
      <p className="text-[11px] text-muted-foreground">下次重置：{analyticsTime(window.resets_at)}</p>
    </div>
  )
}

export function AnalyticsDetailSheet({
  id,
  kind,
  data,
  busy,
  error,
  onClose,
  onKeyPage,
  onRefresh,
  auditInstance,
  auditUserLabel,
  onAuditSiteLookup,
  onAuditError,
}: {
  id: number
  kind: "user" | "subscription"
  data?: SiteOpsAnalyticsUserDetailResponse | SiteOpsAnalyticsSubscriptionDetailResponse
  busy: boolean
  error?: string
  onClose: () => void
  onKeyPage: (page: number) => void
  onRefresh?: () => void
  auditInstance: SiteOpsInstanceView
  auditUserLabel: (id: number) => string
  onAuditSiteLookup: (filter: UsageAuditLookup) => void
  onAuditError: (error: unknown) => void
}) {
  const user = data && "user" in data ? data : undefined
  const sub = data && "subscription" in data ? data : undefined
  const [tab, setTab] = useState("overview")
  const [auditKey, setAuditKey] = useState<number>()
  const [copiedEmail, setCopiedEmail] = useState(false)

  const displayEmail = sub
    ? subDisplayEmail(sub.subscription)
    : user?.user.email || user?.user.email_masked || ""

  async function handleCopyEmail() {
    if (!displayEmail) return
    try {
      await copyText(displayEmail)
      setCopiedEmail(true)
      window.setTimeout(() => setCopiedEmail(false), 1400)
    } catch {
      // ignore clipboard errors
    }
  }

  const overview = (
    <div className="space-y-4 px-5 pb-6 pt-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="outline" className="h-8 text-xs" disabled={busy || !onRefresh} onClick={onRefresh}>
          <RefreshCw className={`size-3.5 ${busy ? "animate-spin" : ""}`} />
          刷新详情
        </Button>
        {busy && (
          <span role="status" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <Loader2 className="size-3.5 animate-spin" />
            正在读取最新数据…
          </span>
        )}
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>

      {user && (
        <div className="space-y-4">
          {/* 3 格消耗 KPI */}
          <div className="grid grid-cols-3 gap-2.5">
            <div className="rounded-xl border bg-card px-3 py-2.5">
              <p className="text-[11px] text-muted-foreground">累计消耗</p>
              <p className="mt-1 text-base font-bold tabular-nums">{money(user.user.all_time?.actual_usd)}</p>
            </div>
            <div className="rounded-xl border bg-card px-3 py-2.5">
              <p className="text-[11px] text-muted-foreground">近 7 日消耗</p>
              <p className="mt-1 text-base font-bold tabular-nums">{money(user.user.last_7d?.actual_usd)}</p>
            </div>
            <div className="rounded-xl border bg-card px-3 py-2.5">
              <p className="text-[11px] text-muted-foreground">近 30 日消耗</p>
              <p className="mt-1 text-base font-bold tabular-nums">{money(user.last_30d?.actual_usd)}</p>
            </div>
          </div>

          {/* 名下订阅简要 */}
          {!!user.subscriptions?.length && (
            <section className="space-y-2">
              <div className="flex items-center gap-1.5">
                <Layers className="size-3.5 text-muted-foreground" />
                <h3 className="text-xs font-semibold">名下订阅（{user.subscriptions.length}）</h3>
              </div>
              <div className="space-y-1.5">
                {user.subscriptions.map((s) => (
                  <div
                    key={s.subscription_id}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-lg border bg-muted/20 px-3 py-2 text-xs"
                  >
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-medium">{s.group_name || `分组 #${s.group_id}`}</span>
                      <Badge variant="outline" className="h-4.5 px-1.5 text-[10px]">
                        {s.status}
                      </Badge>
                    </div>
                    <span className="text-muted-foreground tabular-nums">
                      到期 {analyticsTime(s.expires_at)}
                    </span>
                  </div>
                ))}
              </div>
            </section>
          )}

          {/* API Key 列表 */}
          <section className="space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <KeyRound className="size-3.5 text-muted-foreground" />
                <h3 className="text-xs font-semibold">API Key 用量与排查</h3>
              </div>
              <span className="text-[11px] text-muted-foreground tabular-nums">
                本页 {(user.api_keys.items ?? []).length} 枚
              </span>
            </div>

            {!(user.api_keys.items ?? []).length ? (
              <p className="rounded-lg border border-dashed py-6 text-center text-xs text-muted-foreground">
                暂无 API Key 记录。
              </p>
            ) : (
              <div className="space-y-2">
                {(user.api_keys.items ?? []).map((key) => (
                  <div
                    key={key.api_key_id}
                    className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border bg-card p-3 transition-colors hover:border-foreground/20"
                  >
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="truncate font-mono text-xs font-semibold">
                          {key.name || `Key #${key.api_key_id}`}
                        </span>
                        <Badge variant="secondary" className="h-4.5 px-1.5 font-mono text-[10px]">
                          #{key.api_key_id}
                        </Badge>
                        {key.status && (
                          <Badge
                            variant="outline"
                            className={`h-4.5 px-1.5 text-[10px] ${
                              key.status === "active"
                                ? "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                                : "text-muted-foreground"
                            }`}
                          >
                            {key.status}
                          </Badge>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground tabular-nums">
                        <span>今日 <strong className="text-foreground">{money(key.today_actual_usd)}</strong></span>
                        <span>累计 <strong className="text-foreground">{money(key.upstream_total_actual_usd)}</strong></span>
                        {key.group_name && <span>分组 {key.group_name}</span>}
                        {key.last_used_at && <span>最近使用 {analyticsTime(key.last_used_at)}</span>}
                      </div>
                    </div>

                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 shrink-0 gap-1 px-2.5 text-xs"
                      onClick={() => {
                        setAuditKey(key.api_key_id)
                        setTab("usage")
                      }}
                    >
                      <Radar className="size-3.5" />
                      查调用
                    </Button>
                  </div>
                ))}
              </div>
            )}
            <PageControls page={user.api_keys} disabled={busy} onPage={onKeyPage} />
          </section>
        </div>
      )}

      {sub && (
        <div className="space-y-4">
          <section className="space-y-2">
            <div className="flex items-center gap-1.5">
              <Activity className="size-3.5 text-muted-foreground" />
              <h3 className="text-xs font-semibold">滚动限额窗口</h3>
            </div>
            <div className="space-y-2">
              <WindowRow label="日" window={sub.subscription.daily_window} />
              <WindowRow label="周" window={sub.subscription.weekly_window} />
              <WindowRow label="月" window={sub.subscription.monthly_window} />
            </div>
          </section>

          {(
            [
              ["当前订阅周期", sub.current_sub_cycle],
              ["连续订阅期", sub.continuous_term],
            ] as const
          ).map(([label, layer]) => (
            <section key={label} className="space-y-2 rounded-xl border bg-card p-3.5">
              <div className="flex items-center gap-1.5">
                <CalendarClock className="size-3.5 text-muted-foreground" />
                <h3 className="text-xs font-semibold">{label}</h3>
              </div>
              {layer ? (
                <div className="space-y-2 text-xs">
                  <p className="font-mono text-muted-foreground">
                    {analyticsTime(layer.start_at)} 至 {analyticsTime(layer.end_at)}
                  </p>
                  <div className="grid grid-cols-2 gap-2 tabular-nums">
                    <div className="rounded-lg border bg-muted/20 px-2.5 py-2">
                      <p className="text-[11px] text-muted-foreground">本期已消耗</p>
                      <p className="mt-0.5 text-sm font-bold">{money(layer.usage?.actual_usd)}</p>
                    </div>
                    <div className="rounded-lg border bg-muted/20 px-2.5 py-2">
                      <p className="text-[11px] text-muted-foreground">期末预测消耗</p>
                      <p className="mt-0.5 text-sm font-bold">{money(layer.projected_end_usd)}</p>
                    </div>
                  </div>
                </div>
              ) : (
                <p className="text-xs text-muted-foreground">暂无该周期数据</p>
              )}
            </section>
          ))}
        </div>
      )}
    </div>
  )

  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <SheetContent
        className={`flex w-full flex-col gap-0 overflow-hidden p-0 transition-[max-width] duration-200 ${
          tab === "usage" ? "sm:max-w-4xl" : "sm:max-w-xl"
        }`}
      >
        <SheetHeader className="border-b bg-muted/25 px-5 py-4">
          <div className="flex items-start gap-3 pr-6">
            <div className="flex size-9 shrink-0 items-center justify-center rounded-xl border bg-background text-primary">
              {kind === "subscription" ? <Layers className="size-4" /> : <User className="size-4" />}
            </div>
            <div className="min-w-0 flex-1 space-y-1">
              <SheetTitle className="flex flex-wrap items-center gap-2 text-base">
                <span>{kind === "subscription" ? "订阅详情" : "客户详情"}</span>
                <Badge variant="secondary" className="font-mono text-xs">
                  #{id}
                </Badge>
              </SheetTitle>
              <SheetDescription className="flex items-center gap-1.5 break-all font-mono text-xs">
                <span>{displayEmail || "正在加载客户信息…"}</span>
                {displayEmail && (
                  <button
                    type="button"
                    aria-label="复制邮箱"
                    onClick={() => {
                      void handleCopyEmail()
                    }}
                    className="inline-flex rounded p-0.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                  >
                    {copiedEmail ? <Check className="size-3 text-emerald-600" /> : <Copy className="size-3" />}
                  </button>
                )}
              </SheetDescription>
            </div>
          </div>
        </SheetHeader>

        <div className="flex-1 overflow-y-auto">
          {kind === "user" ? (
            <Tabs
              value={tab}
              onValueChange={(next) => {
                if (next === "overview") setAuditKey(undefined)
                setTab(next)
              }}
              className="gap-0"
            >
              <div className="border-b bg-background/95 px-5 py-2.5 sticky top-0 z-10 backdrop-blur-xs">
                <TabsList>
                  <TabsTrigger value="overview" className="gap-1.5 text-xs">
                    <KeyRound className="size-3.5" />
                    概览与 API Key
                  </TabsTrigger>
                  <TabsTrigger value="usage" className="gap-1.5 text-xs">
                    <Radar className="size-3.5" />
                    调用排查（UA / IP）
                  </TabsTrigger>
                </TabsList>
              </div>
              <TabsContent value="overview" className="mt-0">
                {overview}
              </TabsContent>
              <TabsContent value="usage" className="mt-0 px-5 pb-6 pt-4">
                {tab === "usage" && (
                  <AnalyticsUsageAudit
                    key={auditKey ?? 0}
                    instance={auditInstance}
                    lockedUserId={id}
                    seed={auditKey === undefined ? undefined : { apiKeyId: auditKey }}
                    autoRun={auditKey !== undefined}
                    userLabel={auditUserLabel}
                    onSiteLookup={onAuditSiteLookup}
                    onError={onAuditError}
                  />
                )}
              </TabsContent>
            </Tabs>
          ) : (
            overview
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}
