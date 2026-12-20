import { parse, parseFragment, serialize, type DefaultTreeAdapterMap } from "parse5"

// srcDoc 不携带原始 HTTP 响应头。用离线解析器处理 HTML，避免在管理台加载原始资源。
const policy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'; sandbox allow-scripts"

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
  const meta = parseFragment(`<meta http-equiv="Content-Security-Policy" content="${policy}">`)
  head.childNodes.unshift(...meta.childNodes)
  return serialize(doc)
}
