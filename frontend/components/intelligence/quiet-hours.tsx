import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { formatIntervalHuman } from "@/components/intelligence/shared"
import type { QuietHoursConfig, QuietHoursOverride, SystemIntelligenceConfig } from "@/lib/api-types"

const detectors: Record<string, string> = {
  liveness: "测活",
  speed: "测速",
  candy: "Candy 智力题",
  pelican: "画鹈鹕",
  prompt_cache: "提示词缓存",
  lmfpd: "数字指纹",
  custom_prompt: "自定义智力题",
}

const clockPattern = /^([01]\d|2[0-3]):[0-5]\d$/

function windowError(start?: string, end?: string) {
  if (!clockPattern.test(start ?? "") || !clockPattern.test(end ?? "")) {
    return "低谷时间须为 HH:MM（00:00 至 23:59）"
  }
  if (start === end) return "低谷开始与结束时间不能相同"
}

function validMultiplier(value: number) {
  return value === 0 || (Number.isFinite(value) && value >= 1)
}

export function validateSchedule({ quietHours: q, jitterPct }: SystemIntelligenceConfig) {
  if (!Number.isInteger(jitterPct) || jitterPct < 0 || jitterPct > 30) {
    return "随机抖动须为 0 至 30 的整数"
  }
  if (!q?.enabled) return
  try {
    new Intl.DateTimeFormat("zh-CN", { timeZone: q.timezone })
  } catch {
    return "请填写有效的时区，例如 Asia/Shanghai 或 UTC"
  }
  if (![q.livenessMultiplier, q.speedMultiplier, q.heavyMultiplier].every(v => v >= 1 && Number.isFinite(v))) {
    return "测活、测速和重型默认倍率须大于或等于 1"
  }
  for (const [key, multiplier] of Object.entries(q.detectorMultipliers ?? {})) {
    if (!key || key !== key.trim().toLowerCase() || !validMultiplier(multiplier)) {
      return "检测器名称须为非空小写标识，覆盖倍率须为 0 或大于等于 1"
    }
  }
  return windowError(q.start, q.end)
}

export function validateOverride(q: QuietHoursOverride) {
  if (q.multiplier !== undefined && !validMultiplier(q.multiplier)) {
    return "低谷倍率须为 0 或大于等于 1"
  }
  if (q.start !== undefined || q.end !== undefined) {
    if (q.multiplier === undefined) return "自定义低谷窗口须同时指定倍率"
    return windowError(q.start, q.end)
  }
}

function defaultMultiplier(q: QuietHoursConfig, detector: string) {
  if (detector === "liveness") return q.livenessMultiplier
  if (detector === "speed") return q.speedMultiplier
  return q.heavyMultiplier
}

function WindowFields({ start, end, onChange }: {
  start: string
  end: string
  onChange: (patch: Partial<Pick<QuietHoursConfig, "start" | "end">>) => void
}) {
  return (
    <>
      <label className="grid min-w-0 gap-1.5 text-xs">
        低谷开始
        <Input type="time" className="h-8" value={start} onChange={e => onChange({ start: e.target.value })} />
      </label>
      <label className="grid min-w-0 gap-1.5 text-xs">
        低谷结束{end && end < start ? "（次日）" : ""}
        <Input type="time" className="h-8" value={end} onChange={e => onChange({ end: e.target.value })} />
      </label>
    </>
  )
}

const fallbackQuietHours: QuietHoursConfig = {
  enabled: false,
  timezone: "Asia/Shanghai",
  start: "01:00",
  end: "09:00",
  livenessMultiplier: 1,
  speedMultiplier: 2,
  heavyMultiplier: 2,
}

export function GlobalQuietHours({ value, onChange }: {
  value: SystemIntelligenceConfig
  onChange: (next: SystemIntelligenceConfig) => void
}) {
  const q = value.quietHours ?? fallbackQuietHours
  const overrides = q.detectorMultipliers ?? {}
  function update(patch: Partial<QuietHoursConfig>) {
    onChange({ ...value, quietHours: { ...q, ...patch } })
  }

  return (
    <div className="mt-5 space-y-4 border-t pt-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-1">
          <label htmlFor="intel-quiet" className="flex items-center gap-2 text-sm font-medium">
            低谷调度
            <Switch id="intel-quiet" checked={q.enabled} onCheckedChange={enabled => update({ enabled })} />
          </label>
          <p className="text-xs text-muted-foreground">总开关同时控制所有目标的自定义低谷策略。窗口外按原周期执行。</p>
        </div>
        <label className="flex items-center gap-2 text-xs">
          随机抖动（%）
          <Input type="number" min={0} max={30} step={1} className="h-8 w-20"
            value={Number.isFinite(value.jitterPct) ? value.jitterPct : ""}
            onChange={e => onChange({ ...value, jitterPct: e.target.valueAsNumber })} />
        </label>
      </div>
      <p className="text-xs text-muted-foreground">
        抖动范围为 0 至 30%，独立于低谷开关，仅作用于重型检测与测速。测活按计划准点执行，避免趋势漏格。
      </p>
      {q.enabled && (
        <>
          <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
            <label className="col-span-2 grid gap-1.5 text-xs md:col-span-1">
              时区
              <Input className="h-8" placeholder="Asia/Shanghai" value={q.timezone}
                onChange={e => update({ timezone: e.target.value })} />
            </label>
            <WindowFields start={q.start} end={q.end} onChange={update} />
            {(["liveness", "speed", "heavy"] as const).map(key => (
              <label key={key} className="grid gap-1.5 text-xs">
                {detectors[key] ?? "重型默认"}倍率
                <Input type="number" min={1} step="any" className="h-8"
                  value={Number.isFinite(defaultMultiplier(q, key)) ? defaultMultiplier(q, key) : ""}
                  onChange={e => update({ [key + "Multiplier"]: e.target.valueAsNumber })} />
              </label>
            ))}
          </div>
          <div className="space-y-2">
            <p className="text-xs text-muted-foreground">
              检测器覆盖优先于默认倍率。留空沿用默认，0 暂停，1 保持原周期，大于 1 按倍率延长间隔。结束时间早于开始时间时跨午夜。
            </p>
            <div className="grid grid-cols-2 gap-3 md:grid-cols-4 xl:grid-cols-7">
              {Object.keys({ ...detectors, ...overrides }).map(key => (
                <label key={key} className="grid min-w-0 gap-1.5 text-xs">
                  {detectors[key] ?? key}
                  <Input type="number" min={0} step="any" className="h-8"
                    value={Number.isFinite(overrides[key]) ? overrides[key] : ""}
                    placeholder={`默认 ${defaultMultiplier(q, key)} 倍`}
                    onChange={e => {
                      const next = { ...overrides }
                      if (e.target.value === "") delete next[key]
                      else next[key] = e.target.valueAsNumber
                      update({ detectorMultipliers: next })
                    }} />
                </label>
              ))}
            </div>
          </div>
        </>
      )}
    </div>
  )
}

export function DetectorQuietHours({ detector, global, value, interval, onChange }: {
  detector: string
  global: QuietHoursConfig
  value: QuietHoursOverride
  interval: number
  onChange: (next: QuietHoursOverride) => void
}) {
  const custom = value.multiplier !== undefined
  const ownWindow = value.start !== undefined
  const inherited = global.detectorMultipliers?.[detector] ?? defaultMultiplier(global, detector)
  const multiplier = value.multiplier ?? inherited
  const start = value.start ?? global.start
  const end = value.end ?? global.end
  const label = detector === "speed" ? "测速低谷" : detector === "liveness" ? "测活低谷" : "低谷调度"
  const base = Math.max(60, interval)
  const quiet = multiplier === 0 ? "暂停" : formatIntervalHuman(Math.round(base * multiplier))

  return (
    <div className="space-y-2 rounded-lg border border-border/70 bg-muted/25 p-2.5">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="font-medium">{label}</span>
        <Select value={custom ? "custom" : "inherit"}
          onValueChange={mode => onChange(mode === "custom" ? { multiplier: inherited } : {})}>
          <SelectTrigger aria-label={label} size="sm" className="h-7 text-xs"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="inherit">继承全局</SelectItem>
            <SelectItem value="custom">自定义</SelectItem>
          </SelectContent>
        </Select>
        <span className="text-muted-foreground">
          {detector === "speed" && interval === 0 ? "自动测速已关闭"
            : !global.enabled ? "全局低谷已关闭"
            : validateOverride(value) ?? `高峰 ${formatIntervalHuman(base)} · 低谷 ${quiet}（${start} 至 ${end < start ? "次日 " : ""}${end}，${global.timezone}）`}
        </span>
      </div>
      {custom && (
        <>
          <div className="grid grid-cols-2 items-end gap-2 sm:grid-cols-4">
            <label className="grid gap-1.5 text-xs">
              低谷倍率
              <Input type="number" min={0} step="any" className="h-8 text-xs"
                value={Number.isFinite(value.multiplier) ? value.multiplier : ""}
                onChange={e => onChange({ ...value, multiplier: e.target.valueAsNumber })} />
            </label>
            <label className="flex h-8 items-center gap-2 text-xs">
              <Switch checked={ownWindow} onCheckedChange={checked => onChange(checked
                ? { ...value, start: global.start, end: global.end }
                : { multiplier: value.multiplier })} />
              独立窗口
            </label>
            {ownWindow && <WindowFields start={start} end={end} onChange={patch => onChange({ ...value, ...patch })} />}
          </div>
          <p className="text-xs text-muted-foreground">0 暂停，1 保持原周期，大于 1 延长间隔。独立窗口沿用全局时区。</p>
        </>
      )}
    </div>
  )
}
