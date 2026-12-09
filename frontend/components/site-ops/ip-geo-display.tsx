import { MapPin, Server } from "lucide-react"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { IPLocation, IPLocationKind } from "@/lib/api-types"
import { cn } from "@/lib/utils"

const SPECIAL_KIND_LABELS: Record<Exclude<IPLocationKind, "public">, string> = {
  loopback: "本地回环",
  private: "内网",
  reserved: "保留地址",
}

const SPECIAL_KIND_DESCRIPTIONS: Record<Exclude<IPLocationKind, "public">, string> = {
  loopback: "回环地址（仅本机内部通信）",
  private: "私有内网地址（局域网 / 反代内网）",
  reserved: "保留或特殊用途 IP 段",
}

const CLOUD_IDC_PATTERNS: ReadonlyArray<RegExp> = [
  /阿里|alibaba|aliyun/i,
  /腾讯|tencent/i,
  /华为|huawei/i,
  /\baws\b|amazon/i,
  /google|\bgcp\b/i,
  /cloudflare/i,
  /oracle/i,
  /digitalocean/i,
  /microsoft|azure/i,
  /vultr/i,
  /linode|akamai/i,
  /\bovh\b/i,
  /hetzner/i,
  /\bidc\b|机房|数据中心|云主机|云服务器|datacenter|hosting|choopa|dmit|bandwagon|ucloud|volcengine|byteplus|fastly/i,
]

type ISPCategory = "telecom" | "unicom" | "mobile" | "cloud" | "other"

function classifyISP(isp?: string | null): ISPCategory {
  const raw = (isp ?? "").trim()
  if (!raw) return "other"
  if (CLOUD_IDC_PATTERNS.some((re) => re.test(raw))) return "cloud"
  if (/电信|chinanet|telecom|\bctcc\b/i.test(raw)) return "telecom"
  if (/联通|unicom|\bcucc\b|\bcnc\b/i.test(raw)) return "unicom"
  if (/移动|cmcc|china\s*mobile|mobile/i.test(raw)) return "mobile"
  return "other"
}

const ISP_BADGE_STYLES: Record<ISPCategory, string> = {
  telecom:
    "border-blue-500/35 bg-blue-500/12 text-blue-700 dark:border-blue-400/35 dark:bg-blue-400/15 dark:text-blue-300",
  unicom:
    "border-orange-500/35 bg-orange-500/12 text-orange-700 dark:border-orange-400/35 dark:bg-orange-400/15 dark:text-orange-300",
  mobile:
    "border-teal-500/35 bg-teal-500/12 text-teal-700 dark:border-teal-400/35 dark:bg-teal-400/15 dark:text-teal-300",
  cloud:
    "border-violet-500/45 bg-violet-500/14 text-violet-700 dark:border-violet-400/45 dark:bg-violet-400/18 dark:text-violet-300 font-medium",
  other:
    "border-slate-300/80 bg-slate-100/85 text-slate-700 dark:border-slate-700 dark:bg-slate-800/75 dark:text-slate-300",
}

const SPECIAL_BADGE_STYLE =
  "border-slate-300/85 bg-slate-100/90 text-slate-700 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-300"

const REGION_BADGE_STYLE =
  "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:border-sky-400/30 dark:bg-sky-400/15 dark:text-sky-300"

function isSpecialKind(kind?: IPLocationKind): kind is Exclude<IPLocationKind, "public"> {
  return kind === "loopback" || kind === "private" || kind === "reserved"
}

/** 从 ip_meta 字典中解析归属地信息：优先匹配归一化 ip，回退匹配原始 ip_raw.trim()。 */
export function resolveIPMeta(
  ipMeta?: Record<string, IPLocation> | null,
  ip?: string | null,
  ipRaw?: string | null,
): IPLocation | undefined {
  if (!ipMeta) return undefined
  const primary = ip?.trim()
  if (primary && ipMeta[primary]) return ipMeta[primary]
  const fallback = ipRaw?.trim()
  if (fallback) {
    if (ipMeta[fallback]) return ipMeta[fallback]
    if (/^::ffff:/i.test(fallback)) {
      const unmapped = fallback.slice(7)
      if (ipMeta[unmapped]) return ipMeta[unmapped]
    }
  }
  return undefined
}

/** 构建去重后的地区文本（如「中国·广东·深圳」）。 */
export function formatIPGeoRegion(loc?: IPLocation | null): string {
  if (!loc) return ""
  if (isSpecialKind(loc.kind)) {
    return loc.label?.trim() || SPECIAL_KIND_LABELS[loc.kind]
  }
  const parts: string[] = []
  for (const piece of [loc.country, loc.province, loc.city]) {
    const trimmed = (piece ?? "").trim()
    if (!trimmed || trimmed === "0") continue
    if (parts[parts.length - 1] !== trimmed) {
      parts.push(trimmed)
    }
  }
  if (parts.length > 0) return parts.join("·")
  return (loc.label ?? "").trim()
}

/** 紧凑展示用地区短标签（国内优先省·市，海外保留国家·城市）。 */
function formatCompactRegion(loc: IPLocation): string {
  if (isSpecialKind(loc.kind)) {
    return loc.label?.trim() || SPECIAL_KIND_LABELS[loc.kind]
  }
  const country = (loc.country ?? "").trim()
  const province = (loc.province ?? "").trim()
  const city = (loc.city ?? "").trim()
  if (country === "中国" && (province || city)) {
    const parts: string[] = []
    if (province && province !== "0") parts.push(province)
    if (city && city !== "0" && city !== province) parts.push(city)
    if (parts.length > 0) return parts.join("·")
  }
  return formatIPGeoRegion(loc)
}

/** 生成纯文本归属地描述，供取证导出与 Tooltip 使用（如「中国·广东·深圳 / 电信」或「本地回环」）。 */
export function formatIPGeoText(loc?: IPLocation | null): string {
  if (!loc) return ""
  if (isSpecialKind(loc.kind)) {
    return loc.label?.trim() || SPECIAL_KIND_LABELS[loc.kind]
  }
  const region = formatIPGeoRegion(loc)
  const isp = (loc.isp ?? "").trim()
  if (region && isp) {
    // 防止 label 已经把 isp 拼在末尾时重复
    if (region.endsWith(isp) || region.includes(`/ ${isp}`)) return region
    return `${region} / ${isp}`
  }
  if (region) return region
  if (isp) return isp
  return (loc.label ?? "").trim()
}

export interface IPGeoDisplayProps {
  location?: IPLocation | null
  variant?: "stacked" | "inline" | "compact"
  className?: string
}

function GeoTooltipBody({ location }: { location: IPLocation }) {
  if (isSpecialKind(location.kind)) {
    const label = location.label?.trim() || SPECIAL_KIND_LABELS[location.kind]
    return (
      <div className="space-y-0.5 text-xs">
        <div className="font-semibold">{label}</div>
        <div className="opacity-85">{SPECIAL_KIND_DESCRIPTIONS[location.kind]}</div>
      </div>
    )
  }

  const rows: Array<{ label: string; value: string }> = [
    { label: "国家", value: (location.country ?? "").trim() },
    { label: "省份", value: (location.province ?? "").trim() },
    { label: "城市", value: (location.city ?? "").trim() },
    { label: "运营商", value: (location.isp ?? "").trim() },
  ].filter((r) => Boolean(r.value) && r.value !== "0")

  if (rows.length === 0) {
    return <div className="text-xs">{location.label || "未知归属地"}</div>
  }

  return (
    <div className="space-y-0.5 text-xs">
      {rows.map((r) => (
        <div key={r.label} className="flex items-center justify-between gap-3">
          <span className="opacity-75">{r.label}</span>
          <span className="font-medium">{r.value}</span>
        </div>
      ))}
    </div>
  )
}

export function IPGeoDisplay({ location, variant = "stacked", className }: IPGeoDisplayProps) {
  if (!location) return null

  const special = isSpecialKind(location.kind)
  const region = formatIPGeoRegion(location)
  const compactRegion = formatCompactRegion(location)
  const isp = special ? "" : (location.isp ?? "").trim()

  if (!region && !isp) return null

  const ispCategory = classifyISP(isp)
  const isCloud = ispCategory === "cloud"

  if (special) {
    const label = region || SPECIAL_KIND_LABELS[location.kind as Exclude<IPLocationKind, "public">]
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <span
            className={cn(
              "inline-flex max-w-full cursor-default items-center rounded-full border px-2 py-0.5 text-xs leading-tight font-medium whitespace-nowrap",
              SPECIAL_BADGE_STYLE,
              className,
            )}
          >
            <span className="truncate">{label}</span>
          </span>
        </TooltipTrigger>
        <TooltipContent side="top" className="max-w-xs">
          <GeoTooltipBody location={location} />
        </TooltipContent>
      </Tooltip>
    )
  }

  if (variant === "compact") {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <span
            className={cn(
              "inline-flex max-w-full cursor-default items-center gap-1 rounded-full border px-1.5 py-0.5 text-xs leading-tight whitespace-nowrap",
              isp ? ISP_BADGE_STYLES[ispCategory] : REGION_BADGE_STYLE,
              className,
            )}
          >
            {isCloud && <Server className="size-3 shrink-0" />}
            {compactRegion && <span className="truncate">{compactRegion}</span>}
            {compactRegion && isp && <span className="opacity-55">·</span>}
            {isp && <span className="max-w-[7rem] truncate">{isp}</span>}
          </span>
        </TooltipTrigger>
        <TooltipContent side="top" className="max-w-xs">
          <GeoTooltipBody location={location} />
        </TooltipContent>
      </Tooltip>
    )
  }

  if (variant === "inline") {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <span className={cn("inline-flex max-w-full cursor-default flex-wrap items-center gap-1 text-xs", className)}>
            {region && (
              <span
                className={cn(
                  "inline-flex max-w-full items-center gap-1 rounded-md border px-1.5 py-0.5 text-xs leading-tight",
                  REGION_BADGE_STYLE,
                )}
              >
                <MapPin className="size-3 shrink-0 opacity-80" />
                <span className="truncate">{region}</span>
              </span>
            )}
            {isp && (
              <span
                className={cn(
                  "inline-flex max-w-full items-center gap-1 rounded-md border px-1.5 py-0.5 text-xs leading-tight",
                  ISP_BADGE_STYLES[ispCategory],
                )}
              >
                {isCloud && <Server className="size-3 shrink-0" />}
                <span className="truncate">{isp}</span>
              </span>
            )}
          </span>
        </TooltipTrigger>
        <TooltipContent side="top" className="max-w-xs">
          <GeoTooltipBody location={location} />
        </TooltipContent>
      </Tooltip>
    )
  }

  // variant === "stacked"
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <div className={cn("flex min-w-0 cursor-default flex-col items-start gap-1 text-xs", className)}>
          {region && (
            <span className="inline-flex max-w-full items-center gap-1 text-xs leading-snug text-sky-700 dark:text-sky-300">
              <MapPin className="size-3 shrink-0 opacity-80" />
              <span className="truncate">{region}</span>
            </span>
          )}
          {isp && (
            <span
              className={cn(
                "inline-flex max-w-full items-center gap-1 rounded-md border px-1.5 py-0.5 text-xs leading-tight",
                ISP_BADGE_STYLES[ispCategory],
              )}
            >
              {isCloud && <Server className="size-3 shrink-0" />}
              <span className="truncate">{isp}</span>
            </span>
          )}
        </div>
      </TooltipTrigger>
      <TooltipContent side="top" className="max-w-xs">
        <GeoTooltipBody location={location} />
      </TooltipContent>
    </Tooltip>
  )
}
