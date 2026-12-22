import { useState } from "react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { formatIntervalHuman } from "@/components/intelligence/shared"
import type { QuietHoursConfig, QuietHoursOverride, QuietHoursRule, SystemIntelligenceConfig } from "@/lib/api-types"

const detectors: Record<string, string> = {
  liveness: "测活",
  speed: "测速",
  candy: "Candy 智力题",
  pelican: "画鹈鹕",
  prompt_cache: "提示词缓存",
  lmfpd: "数字指纹",
  custom_prompt: "自定义智力题",
}

const same: QuietHoursRule = { mode: "same" }
const balancedHours: Record<string, number> = { speed: 2, candy: 1, pelican: 4, prompt_cache: 2 }
const presets = {
  balanced: "均衡省钱（推荐）",
  silent: "夜间静默（仅保测活）",
  same: "全部保持不变",
}

function presetRules(preset: string) {
  const rules: QuietHoursConfig["rules"] = {}
  for (const key of Object.keys(detectors)) {
    if (preset === "silent" && key !== "liveness") {
      rules[key] = { mode: "pause" }
    } else if (preset === "balanced" && balancedHours[key]) {
      rules[key] = { mode: "interval", intervalSeconds: balancedHours[key] * 3600 }
    } else {
      rules[key] = same
    }
  }
  return rules
}

const clockPattern = /^([01]\d|2[0-3]):[0-5]\d$/
const maxIntervalSeconds = 9_223_372_036

function windowError(start: string, end: string) {
  if (!clockPattern.test(start) || !clockPattern.test(end)) return "低谷时间须为 HH:MM（00:00 至 23:59）"
  if (start === end) return "低谷开始与结束时间不能相同"
}

function intervalError(seconds?: number) {
  if (seconds === undefined || !Number.isFinite(seconds) || !Number.isInteger(seconds) ||
    seconds < 60 || seconds > maxIntervalSeconds) {
    return "低谷周期至少为 1 分钟，换算后须为有效的整数秒"
  }
}

export function validateSchedule({ quietHours: q, jitterPct }: SystemIntelligenceConfig) {
  if (!Number.isInteger(jitterPct) || jitterPct < 0 || jitterPct > 30) {
    return "随机抖动须为 0 至 30 的整数"
  }
  if (!q?.enabled) return
  const error = windowError(q.start, q.end)
  if (error) return error
  if (!q.timezone?.trim() || q.timezone === "Local") return "请填写有效的时区，例如 Asia/Shanghai 或 UTC"
  try {
    new Intl.DateTimeFormat("zh-CN", { timeZone: q.timezone })
  } catch {
    return "请填写有效的时区，例如 Asia/Shanghai 或 UTC"
  }
  for (const [key, rule] of Object.entries(q.rules ?? {})) {
    if (!["same", "pause", "interval"].includes(rule.mode)) return "请选择有效的低谷行为"
    if (rule.mode === "interval") {
      const problem = intervalError(rule.intervalSeconds)
      if (problem) return `「${detectors[key]}」${problem}`
    }
  }
}

export function validateOverride(q: QuietHoursOverride) {
  if (q.mode && !["inherit", "same", "pause", "interval"].includes(q.mode)) return "请选择有效的低谷行为"
  if (q.mode === "interval") return intervalError(q.interval_seconds)
}

function clockMinutes(value: string) {
  const [hours, minutes] = value.split(":").map(Number)
  return hours * 60 + minutes
}

function Rhythm({ start, end }: Pick<QuietHoursConfig, "start" | "end">) {
  const error = windowError(start, end)
  if (error) return <p className="text-xs text-destructive">{error}</p>
  const from = clockMinutes(start)
  const to = clockMinutes(end)
  const duration = (to - from + 1440) % 1440
  const spans = from < to ? [[from, to]] : [[0, to], [from, 1440]]
  return (
    <div className="space-y-1.5 text-xs tabular-nums">
      <div className="flex flex-wrap justify-between gap-2">
        <span className="font-medium">24 小时运行节奏</span>
        <div className="flex gap-4 text-muted-foreground">
          <span className="flex items-center gap-1.5">
            <span className="size-2 rounded-sm bg-sky-400" />高峰 {formatIntervalHuman((1440 - duration) * 60)}
          </span>
          <span className="flex items-center gap-1.5">
            <span className="size-2 rounded-sm bg-indigo-600" />低谷 {formatIntervalHuman(duration * 60)}
          </span>
        </div>
      </div>
      <div className="relative flex h-4 overflow-hidden rounded bg-sky-400" aria-hidden="true">
        {spans.map(([a, b]) => (
          <span key={a} className="absolute inset-y-0 bg-indigo-600"
            style={{ left: `${a / 1440 * 100}%`, width: `${(b - a) / 1440 * 100}%` }} />
        ))}
        {Array.from({ length: 24 }, (_, hour) => (
          <span key={hour} className="relative flex-1 border-r-2 border-background last:border-0" />
        ))}
      </div>
      <div className="flex justify-between font-mono text-[11px] text-muted-foreground">
        {["00:00", "06:00", "12:00", "18:00", "24:00"].map(time => <span key={time}>{time}</span>)}
      </div>
    </div>
  )
}

function IntervalInput({ label, seconds, onChange }: {
  label: string
  seconds?: number
  onChange: (seconds: number) => void
}) {
  const [unit, setUnit] = useState(seconds && seconds % 3600 === 0 ? 3600 : 60)
  const count = Number.isFinite(seconds) ? Number(seconds) / unit : NaN
  function update(value: number, scale: number) {
    const raw = value * scale
    const rounded = Math.round(raw)
    // 消除小数换算为整数秒时的浮点误差，保留真正的不足一秒输入供校验。
    onChange(Math.abs(raw - rounded) <= Number.EPSILON * raw ? rounded : raw)
  }
  return (
    <div className="flex items-center gap-1.5 text-xs">
      每
      <Input type="number" min={60 / unit} max={maxIntervalSeconds / unit} step="any"
        className="h-8 w-20 tabular-nums" aria-label={`${label}周期`} aria-invalid={!!intervalError(seconds)}
        value={Number.isFinite(count) ? count : ""}
        onChange={e => update(e.target.valueAsNumber, unit)} />
      <Select value={String(unit)} onValueChange={value => {
        const next = Number(value)
        setUnit(next)
        update(count, next)
      }}>
        <SelectTrigger size="sm" aria-label={`${label}单位`} className="text-xs"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="60">分钟</SelectItem>
          <SelectItem value="3600">小时</SelectItem>
        </SelectContent>
      </Select>
    </div>
  )
}

function RuleEditor({ label, mode, seconds, allowInherit, defaultSeconds, onChange }: {
  label: string
  mode: QuietHoursRule["mode"] | "inherit"
  seconds?: number
  allowInherit?: boolean
  defaultSeconds: number
  onChange: (rule: QuietHoursRule | undefined) => void
}) {
  return (
    <>
      <Select value={mode} onValueChange={action => {
        if (action === "inherit") onChange(undefined)
        else if (action === "interval") onChange({ mode: "interval", intervalSeconds: defaultSeconds })
        else if (action === "same" || action === "pause") onChange({ mode: action })
      }}>
        <SelectTrigger aria-label={label} size="sm" className="w-32 text-xs"><SelectValue /></SelectTrigger>
        <SelectContent>
          {allowInherit && <SelectItem value="inherit">跟随全局</SelectItem>}
          <SelectItem value="same">保持不变</SelectItem>
          <SelectItem value="interval">{allowInherit ? "自定义周期" : "改为固定周期"}</SelectItem>
          <SelectItem value="pause">低谷暂停</SelectItem>
        </SelectContent>
      </Select>
      {mode === "interval" && (
        <IntervalInput label={label} seconds={seconds}
          onChange={intervalSeconds => onChange({ mode: "interval", intervalSeconds })} />
      )}
    </>
  )
}

function RuleBadge({ rule }: { rule: QuietHoursRule }) {
  if (rule.mode === "pause") {
    return <Badge className="bg-amber-500/15 text-amber-700 dark:text-amber-300">低谷暂停</Badge>
  }
  if (rule.mode === "interval") {
    return <Badge className="bg-indigo-500/10 text-indigo-700 dark:text-indigo-300">
      {intervalError(rule.intervalSeconds) ? "待填写" : `每 ${formatIntervalHuman(Number(rule.intervalSeconds))}`}
    </Badge>
  }
  return <Badge variant="secondary">保持不变</Badge>
}

const fallbackQuietHours: QuietHoursConfig = {
  enabled: false,
  timezone: "Asia/Shanghai",
  start: "01:00",
  end: "09:00",
  rules: {},
}

export function GlobalQuietHours({ value, onChange }: {
  value: SystemIntelligenceConfig
  onChange: (next: SystemIntelligenceConfig) => void
}) {
  const [presetTick, setPresetTick] = useState(0)
  const q = value.quietHours ?? fallbackQuietHours
  const rules = q.rules ?? {}
  function update(patch: Partial<QuietHoursConfig>) {
    onChange({ ...value, quietHours: { ...q, ...patch } })
  }

  return (
    <div className="mt-5 space-y-4 border-t pt-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <label htmlFor="intel-quiet" className="flex items-center gap-2 text-sm font-medium">
          低谷调度
          <Switch id="intel-quiet" checked={q.enabled} onCheckedChange={enabled => update({ enabled })} />
        </label>
        <label className="flex items-center gap-2 text-xs">
          随机抖动（%）
          <Input type="number" min={0} max={30} step={1} className="h-8 w-20"
            value={Number.isFinite(value.jitterPct) ? value.jitterPct : ""}
            onChange={e => onChange({ ...value, jitterPct: e.target.valueAsNumber })} />
        </label>
      </div>
      <p className="text-xs text-muted-foreground">
        抖动范围为 0 至 30%，独立于低谷开关，仅作用于重型检测与测速。测活按计划准点执行。
      </p>
      {q.enabled && (
        <>
          <div className="flex flex-wrap items-end gap-3 text-xs">
            <label className="grid gap-1.5">
              低谷时段
              <Input aria-label="低谷开始" type="time" className="h-8" value={q.start}
                onChange={e => update({ start: e.target.value })} />
            </label>
            <span className="leading-8">至{q.end && q.end < q.start ? " 次日" : ""}</span>
            <Input aria-label="低谷结束" type="time" className="h-8 w-auto" value={q.end}
              onChange={e => update({ end: e.target.value })} />
            <label className="grid min-w-40 flex-1 gap-1.5">
              时区
              <Input className="h-8" placeholder="Asia/Shanghai" value={q.timezone}
                onChange={e => update({ timezone: e.target.value })} />
            </label>
          </div>
          <Rhythm start={q.start} end={q.end} />
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-sm font-medium">各检测器低谷默认行为</span>
              <div className="flex flex-wrap gap-1.5">
                {Object.entries(presets).map(([key, name]) => {
                  const template = presetRules(key)
                  const selected = Object.entries(template).every(([id, rule]) => {
                    const current = rules[id] ?? same
                    if (current.mode !== rule.mode) return false
                    return rule.mode !== "interval" || current.intervalSeconds === rule.intervalSeconds
                  })
                  return (
                    <Button type="button" size="sm" key={key} aria-pressed={selected}
                      variant={selected ? "secondary" : "outline"} className="rounded-full text-xs"
                      onClick={() => {
                        setPresetTick(n => n + 1)
                        update({ rules: template })
                      }}>{name}</Button>
                  )
                })}
              </div>
            </div>
            <p className="text-xs text-muted-foreground">所有目标共用此时段。固定周期短于平时周期时，按平时周期执行。</p>
            <div className="divide-y rounded-lg border px-3">
              {Object.entries(detectors).map(([key, name]) => {
                const rule = rules[key] ?? same
                return (
                  <div key={key} className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs">
                    <div className="flex items-center gap-2">
                      <span className="w-24 font-medium">{name}</span>
                      <RuleBadge rule={rule} />
                    </div>
                    <div className="flex flex-wrap items-center gap-2 sm:w-[21rem]">
                      <RuleEditor key={`${key}-${presetTick}`} label={`${name}低谷`} mode={rule.mode} seconds={rule.intervalSeconds}
                        defaultSeconds={(balancedHours[key] ?? 1) * 3600}
                        onChange={next => update({ rules: { ...rules, [key]: next ?? same } })} />
                    </div>
                  </div>
                )
              })}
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
  const label = detector === "speed" ? "测速低谷" : detector === "liveness" ? "测活低谷" : "低谷调度"
  const inherited = global.rules?.[detector] ?? same
  const mode = value.mode || "inherit"
  const effective = mode === "inherit" ? inherited : { mode, intervalSeconds: value.interval_seconds }
  const base = Number.isFinite(interval) ? Math.max(60, interval) : 60
  const quiet = effective.mode === "interval" ? Math.max(base, effective.intervalSeconds ?? 0) : base
  const summary = effective.mode === "pause" ? `暂停（${global.end} 恢复）` : `每 ${formatIntervalHuman(quiet)}`
  return (
    <div className="flex flex-wrap items-center gap-2 py-2 text-xs">
      <span className="font-medium">{label}</span>
      <RuleEditor label={`${detectors[detector]}低谷`} mode={mode} seconds={value.interval_seconds}
        allowInherit defaultSeconds={Math.max(base, inherited.intervalSeconds ?? base)}
        onChange={rule => onChange(rule ? { mode: rule.mode, interval_seconds: rule.intervalSeconds } : {})} />
      <span className="ml-auto text-muted-foreground">
        {detector === "speed" && interval === 0 ? "自动测速已关闭"
          : !global.enabled ? "全局低谷已关闭"
          : !Number.isFinite(interval) || interval <= 0 ? "请填写有效的平时周期"
          : validateOverride(value) ?? `生效：平时 每 ${formatIntervalHuman(base)} · 低谷 ${summary}`}
      </span>
    </div>
  )
}
