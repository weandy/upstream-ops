import { useState, type FormEvent } from "react"
import { Wallet } from "lucide-react"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader,
  DialogTitle, DialogTrigger,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Progress } from "@/components/ui/progress"
import { apiFetch } from "@/lib/api"
import type { DetectorMeta, TargetOverview } from "@/lib/api-types"
import type { BudgetSettings, CostAmounts, CostEstimate, CostSummary } from "@/lib/intelligence-cost-types"
import type { QueryState } from "@/lib/queries"

type Props = { overviews: TargetOverview[]; detectors: DetectorMeta[] }
type BudgetPanelProps = Props & {
  costs: QueryState<CostSummary>
  budget: QueryState<BudgetSettings>
}

const money = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 2, maximumFractionDigits: 6 })
const selectClass = "h-9 w-full min-w-0 rounded-md border bg-background px-2 text-sm"

function CostRow({ label, amounts }: { label: string; amounts: CostAmounts }) {
  return (
    <tr className="border-t tabular-nums">
      <th scope="row" className="py-2 text-left font-medium">{label}</th>
      <td>{amounts.calls}</td>
      <td>${money.format(amounts.reference_cost_usd)}</td>
      <td className="font-semibold">${money.format(amounts.charged_cost_usd)}</td>
      <td>¥{money.format(amounts.cash_cost_cny)}</td>
    </tr>
  )
}

function EstimatePicker({ overviews, detectors }: Props) {
  const [estimate, setEstimate] = useState<CostEstimate | null>(null)
  const [pending, setPending] = useState(false)
  const options = overviews.flatMap(({ target, detector_configs }) =>
    (detector_configs ?? []).filter((cfg) => cfg.enabled && cfg.model_name).map((cfg) => ({
      id: cfg.id,
      target: target.id,
      key: cfg.detector_key,
      name: [target.name, detectors.find((d) => d.key === cfg.detector_key)?.name ?? cfg.detector_key, cfg.model_name].join(" · "),
    })),
  )
  if (!options.length) return null

  async function preview(id: string) {
    setEstimate(null)
    const option = options.find((item) => item.id === Number(id))
    if (!option) return
    setPending(true)
    try {
      const result = await apiFetch<CostEstimate>(`/intelligence/targets/${option.target}/estimate`, {
        method: "POST",
        body: JSON.stringify({ detector_key: option.key }),
      })
      setEstimate(result)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "费用预览失败")
    } finally {
      setPending(false)
    }
  }

  return (
    <div className="min-w-0 space-y-2 text-sm">
      <select aria-label="单次费用预览" className={selectClass} defaultValue="" disabled={pending}
        onChange={(event) => void preview(event.target.value)}>
        <option value="">选择目标和插件，预览单次费用</option>
        {options.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select>
      {pending && <p>正在估算费用…</p>}
      {estimate && (
        <p className="text-xs leading-5 text-muted-foreground" aria-live="polite">
          {estimate.unpriced_calls ? "该模型尚未定价" : (
            <>
              {estimate.from_history ? "依据最近上报用量" : "依据题面和输出上限"}，预计 {estimate.calls} 次请求。<br />
              官方参考 ${money.format(estimate.reference_cost_usd)} · 站内计费 ${money.format(estimate.charged_cost_usd)} · 现金成本 ¥{money.format(estimate.cash_cost_cny)}
            </>
          )}
        </p>
      )}
    </div>
  )
}

function BudgetContent({ costs, budget, ...props }: BudgetPanelProps) {
  const [saving, setSaving] = useState(false)
  const summary = costs.data
  const settings = budget.data
  if (costs.error || budget.error) {
    return (
      <div className="space-y-2 text-sm">
        <p role="alert">{costs.error || budget.error}</p>
        <Button variant="outline" onClick={() => { costs.refetch(); budget.refetch() }}>重试</Button>
      </div>
    )
  }
  if (!summary || !settings) return <p className="text-sm">正在读取费用与预算…</p>
  const used = settings.spent_usd + settings.reserved_usd
  const limit = settings.daily_limit_usd
  const percent = limit > 0 ? used / limit * 100 : 0

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    setSaving(true)
    try {
      const result = await apiFetch<BudgetSettings>("/intelligence/budget/settings", {
        method: "PUT",
        body: JSON.stringify({
          mode: form.get("mode"),
          timezone: form.get("timezone"),
          daily_limit_usd: Number(form.get("daily")),
          run_limit_usd: Number(form.get("run")),
        }),
      })
      budget.setData(result)
      budget.refetch()
      costs.refetch()
      toast.success("预算设置已保存")
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "保存预算设置失败")
    } finally {
      setSaving(false)
    }
  }

  return (
    <>
      <div className="min-w-0 overflow-x-auto">
        <table className="w-full whitespace-nowrap text-right text-xs sm:text-sm [&_td]:pl-3">
          <thead className="text-muted-foreground [&_th]:pb-2 [&_th]:font-normal">
            <tr><th className="text-left">周期</th><th>请求</th><th>官方参考</th><th>站内计费</th><th>现金成本</th></tr>
          </thead>
          <tbody>
            <CostRow label="今日" amounts={summary.today} />
            <CostRow label="近 7 天" amounts={summary.period} />
          </tbody>
        </table>
      </div>
      {summary.unpriced_models.length > 0 && (
        <p className="break-all text-xs text-amber-700 dark:text-amber-400">
          以下模型尚未定价，费用合计未计入其开销：{summary.unpriced_models.join("、")}
        </p>
      )}
      <div className="space-y-2 text-xs">
        <div className="flex flex-wrap justify-between gap-1">
          <span>今日预算占用 · 含预留 ${money.format(settings.reserved_usd)}</span>
          <span className="tabular-nums">${money.format(used)} / {limit > 0 ? `$${money.format(limit)}（${percent.toFixed(1)}%）` : "不限额"}</span>
        </div>
        <Progress aria-label="今日预算占用" value={Math.min(100, percent)} />
      </div>
      <EstimatePicker {...props} />
      <form onSubmit={save} className="space-y-4 border-t pt-4">
        <fieldset disabled={saving} className="grid min-w-0 grid-cols-1 gap-3 text-sm sm:grid-cols-2 [&_label]:space-y-1.5">
          <label><span>预算模式</span>
            <select className={selectClass} name="mode" defaultValue={settings.mode}>
              <option value="off">关闭</option>
              <option value="observe">仅观测</option>
              <option value="enforce">严格熔断</option>
            </select>
          </label>
          <label><span>结算时区</span>
            <Input name="timezone" defaultValue={settings.timezone} placeholder="Asia/Shanghai" required />
          </label>
          <label><span>每日限额（美元）</span>
            <Input type="number" name="daily" min="0" step="0.000001" defaultValue={settings.daily_limit_usd} required />
          </label>
          <label><span>单次限额（美元）</span>
            <Input type="number" name="run" min="0" step="0.000001" defaultValue={settings.run_limit_usd} required />
          </label>
        </fieldset>
        <DialogFooter className="items-center sm:justify-between">
          <p className="text-xs text-muted-foreground">填 0 表示不限额。单次限额涵盖同一任务的所有请求。</p>
          <Button type="submit" disabled={saving}>{saving ? "保存中…" : "保存设置"}</Button>
        </DialogFooter>
      </form>
    </>
  )
}

export function BudgetPanel(props: BudgetPanelProps) {
  return (
    <Dialog onOpenChange={(open) => {
      if (open) {
        props.costs.refetch()
        props.budget.refetch()
      }
    }}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="gap-1.5"><Wallet className="size-3.5" />费用与预算</Button>
      </DialogTrigger>
      <DialogContent className="grid-cols-1 sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>费用与预算</DialogTitle>
          <DialogDescription>按站内计费美元预留额度，响应后按用量结算。现金成本以人民币计。</DialogDescription>
        </DialogHeader>
        <BudgetContent {...props} />
      </DialogContent>
    </Dialog>
  )
}
