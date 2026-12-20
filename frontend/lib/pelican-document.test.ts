import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import test from "node:test"

const { pelicanDocument }: typeof import("./pelican-document") = await import(
  new URL("./pelican-document.ts", import.meta.url).href
)

test("管理台在所有内容前设置唯一的离线策略并注入 viewBox 守护且保留内联动画", () => {
  const animation = `<script>requestAnimationFrame(() => document.querySelector("path").setAttribute("d","M1 2"))</script>`
  for (const input of [
    `<html><head><META content="script-src *" HTTP-EQUIV='Content-Security-Policy'></head>
     <body><meta http-equiv=content-security-policy content="default-src *"><svg><path/></svg>${animation}</body></html>`,
    `${animation}<meta content="x > y" http-equiv="content-security-pol&#105;cy"><svg><path/></svg>`,
  ]) {
    const doc = pelicanDocument(input)
    assert.match(doc, /^<html><head><meta http-equiv="Content-Security-Policy"/)
    assert.equal(doc.match(/content-security-policy/gi)?.length, 1)
    assert.ok(doc.includes("default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"))
    assert.doesNotMatch(doc, /sandbox allow-scripts/)
    assert.ok(doc.includes("SVGElement.prototype"))
    assert.ok(doc.indexOf("SVGElement.prototype") < doc.indexOf(animation))
    assert.ok(doc.includes(animation))
    assert.doesNotMatch(doc, /allow-same-origin|script-src \*|default-src \*/)
  }
})

test("两种预览 iframe 仅允许脚本", () => {
  const source = readFileSync(new URL("../components/intelligence/shared.tsx", import.meta.url), "utf8")
  const frames = source.match(/<iframe[\s\S]*?\/>/g) ?? []
  assert.equal(frames.length, 2)
  for (const frame of frames) {
    assert.match(frame, /sandbox="allow-scripts"/)
    assert.match(frame, /srcDoc=\{doc\}/)
    assert.doesNotMatch(frame, /allow-same-origin|allow-top-navigation|allow-popups|allow-forms|allow-modals/)
  }
})
