import {
  Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle,
} from "@/components/ui/sheet"
import { Button } from "@/components/ui/button"
import { money } from "@/lib/format"
import type {
  SiteOpsAnalyticsSubscriptionDetailResponse,
  SiteOpsAnalyticsUserDetailResponse,
} from "@/lib/site-ops-types"
import { analyticsTime } from "./analytics-lights-bar"
import { PageControls, subDisplayEmail } from "./analytics-subscriptions-table"

export function AnalyticsDetailSheet({
  id, kind, data, busy, error, onClose, onKeyPage, onRefresh,
}: {
  id: number
  kind: "user" | "subscription"
  data?: SiteOpsAnalyticsUserDetailResponse | SiteOpsAnalyticsSubscriptionDetailResponse
  busy: boolean
  error?: string
  onClose: () => void
  onKeyPage: (page: number) => void
  onRefresh?: () => void
}) {
  const user = data && "user" in data ? data : undefined
  const sub = data && "subscription" in data ? data : undefined
  return (
    <Sheet open onOpenChange={(open) => { if (!open) onClose() }}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>{kind === "subscription" ? "订阅" : "客户"}详情 #{id}</SheetTitle>
          <SheetDescription className="break-all">
            {sub ? subDisplayEmail(sub.subscription) : user?.user.email ?? user?.user.email_masked ?? ""}
          </SheetDescription>
        </SheetHeader>
        <div className="flex items-center gap-2 px-4">
          <Button size="sm" variant="outline" disabled={busy || !onRefresh} onClick={onRefresh}>刷新详情</Button>
          {busy && <p role="status" className="text-sm">正在读取…</p>}
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        </div>
        {user && (
          <div className="space-y-4 px-4 pb-4 text-sm">
            <div className="grid grid-cols-3 gap-2 rounded-md border p-3 tabular-nums">
              <span>累计 {money(user.user.all_time?.actual_usd)}</span>
              <span>近 7 日 {money(user.user.last_7d?.actual_usd)}</span>
              <span>近 30 日 {money(user.last_30d?.actual_usd)}</span>
            </div>
            <section className="space-y-2">
              <h3 className="font-medium">API Key 用量</h3>
              {(user.api_keys.items ?? []).map((key) => (
                <div key={key.api_key_id} className="flex flex-wrap items-center justify-between gap-1 rounded-md border p-2">
                  <span>{key.name || "#" + key.api_key_id}</span>
                  <span className="tabular-nums">今日 {money(key.today_actual_usd)} · 累计 {money(key.upstream_total_actual_usd)}</span>
                </div>
              ))}
              <PageControls page={user.api_keys} disabled={busy} onPage={onKeyPage} />
            </section>
          </div>
        )}
        {sub && (
          <div className="space-y-3 px-4 pb-4 text-sm">
            <section className="space-y-2 rounded-md border p-3">
              <h3 className="font-medium">滚动窗口</h3>
              {([["日", sub.subscription.daily_window], ["周", sub.subscription.weekly_window],
                ["月", sub.subscription.monthly_window]] as const).map(([label, window]) => (
                <p key={label} className="tabular-nums">
                  {label} {money(window.used_usd)} / {money(window.limit_usd)} · 重置 {analyticsTime(window.resets_at)}
                </p>
              ))}
            </section>
            {([["当前订阅周期", sub.current_sub_cycle], ["连续订阅期", sub.continuous_term]] as const).map(([label, layer]) => (
              <section key={label} className="space-y-2 rounded-md border p-3">
                <h3 className="font-medium">{label}</h3>
                {layer ? (
                  <>
                    <p>{analyticsTime(layer.start_at)} 至 {analyticsTime(layer.end_at)}</p>
                    <p className="tabular-nums">消耗 {money(layer.usage?.actual_usd)} · 预测 {money(layer.projected_end_usd)}</p>
                  </>
                ) : <p className="text-muted-foreground">暂无数据</p>}
              </section>
            ))}
          </div>
        )}
      </SheetContent>
    </Sheet>
  )
}
