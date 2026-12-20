import { parse, parseFragment, serialize, type DefaultTreeAdapterMap } from "parse5"

// srcDoc 不携带原始 HTTP 响应头。用离线解析器处理 HTML，避免在管理台加载原始资源。
// 注意：<meta> CSP 规范不支持 sandbox 指令（沙箱权限已由外层 <iframe sandbox="allow-scripts"> 强制生效）。
const policy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"

// 防御 iframe 初始 0x0 布局下模型脚本计算 ratio=0/0 将 viewBox 覆盖为 "0 NaN ..." 导致画面缩放异常，
// 并在容器首次获得有效尺寸后补发一次 resize。
const viewBoxGuardScript = `<script>(function(){var p=typeof SVGElement!=="undefined"&&SVGElement.prototype;if(p&&p.setAttribute){var orig=p.setAttribute;p.setAttribute=function(name,value){if(typeof name==="string"&&name.toLowerCase()==="viewbox"){var parts=String(value).trim().split(/[\\s,]+/).map(Number);if(parts.length!==4||parts.some(function(n){return !isFinite(n);})||parts[2]<=0||parts[3]<=0){return;}}return orig.call(this,name,value);};}var fire=function(){if(window.innerWidth>0&&window.innerHeight>0){window.dispatchEvent(new Event("resize"));}};window.addEventListener("load",function(){requestAnimationFrame(fire);});if(typeof ResizeObserver==="function"){var ro=new ResizeObserver(fire);window.addEventListener("DOMContentLoaded",function(){if(document.documentElement)ro.observe(document.documentElement);});}})();</script>`

export function pelicanDocument(html: string): string {
  const doc = parse(html)
  const pending: DefaultTreeAdapterMap["parentNode"][] = [doc]
  let head: DefaultTreeAdapterMap["element"] | undefined
  while (pending.length) {
    const parent = pending.pop()!
    parent.childNodes = parent.childNodes.filter((node) => {
      if (!("tagName" in node)) return true
      if (node.tagName === "meta" && node.attrs.some((attr) => attr.name === "http-equiv")) {
        return false
      }
      if (node.tagName === "head" && parent.nodeName === "html" && "parentNode" in parent && parent.parentNode === doc) {
        head = node
      }
      pending.push("content" in node ? node.content : node)
      return true
    })
  }
  if (!head) throw new Error("缺少画面文档头")
  const injected = parseFragment(`<meta http-equiv="Content-Security-Policy" content="${policy}">${viewBoxGuardScript}`)
  head.childNodes.unshift(...injected.childNodes)
  return serialize(doc)
}
