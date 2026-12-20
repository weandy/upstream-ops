import { useRef, type KeyboardEvent } from "react"
import { X } from "lucide-react"
import { cn } from "@/lib/utils"

interface TagsInputProps {
  id: string
  tags: string[]
  normalizeTags: (tags: string[]) => string[]
  maxLength: number
  input: string
  onChange: (tags: string[], input: string) => void
  disabled?: boolean
}

/**
 * TagsInput 标签输入：回车、半角 "," 或全角 "，" 把当前文本确认为 chip；
 * 输入框为空时按 Backspace 删除最后一个 chip；chip 上的 × 可用键盘聚焦后回车删除。
 * 超长的 chip 标红提示，真正的限制在提交时统一校验。
 */
export function TagsInput({
  id,
  tags,
  input,
  onChange,
  disabled,
  normalizeTags,
  maxLength,
}: TagsInputProps) {
  const inputRef = useRef<HTMLInputElement>(null)

  function handleInputChange(value: string) {
    // 逗号来自键盘、输入法或粘贴都走这里：最后一个逗号之前的内容确认为 chip，其余留在输入框
    const parts = value.split(/[,，]/)
    if (parts.length === 1) {
      onChange(tags, value)
      return
    }
    const rest = parts.pop() ?? ""
    onChange(normalizeTags([...tags, ...parts]), rest)
  }

  function handleKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    // 输入法组字过程中的回车 / 退格交给输入法处理（Safari 确认候选词时 isComposing 已为 false，靠 keyCode 229 识别）
    if (e.nativeEvent.isComposing || e.keyCode === 229) return
    if (e.key === "Enter") {
      // 避免在标签框里回车直接提交整个表单
      e.preventDefault()
      if (input.trim()) onChange(normalizeTags([...tags, input]), "")
      return
    }
    if (e.key === "Backspace" && input === "" && tags.length > 0) {
      e.preventDefault()
      onChange(tags.slice(0, -1), input)
    }
  }

  function removeTag(index: number) {
    onChange(
      tags.filter((_, i) => i !== index),
      input,
    )
    inputRef.current?.focus()
  }

  return (
    <div
      className={cn(
        "flex min-h-9 w-full flex-wrap items-center gap-1.5 rounded-md border border-input bg-transparent px-2 py-1.5 shadow-xs transition-[color,box-shadow] dark:bg-input/30",
        "focus-within:border-ring focus-within:ring-[3px] focus-within:ring-ring/50",
        disabled && "cursor-not-allowed opacity-50",
      )}
      onClick={(e) => {
        if (e.target === e.currentTarget) inputRef.current?.focus()
      }}
    >
      {tags.map((tag, index) => {
        const tooLong = Array.from(tag).length > maxLength
        return (
          <span
            key={tag}
            className={cn(
              "inline-flex max-w-full items-center gap-0.5 rounded-full bg-muted py-0.5 pr-0.5 pl-1.5 text-xs text-foreground ring-1 ring-inset",
              tooLong ? "text-destructive ring-destructive/50" : "ring-border",
            )}
            title={tooLong ? `超过 ${maxLength} 个字符：${tag}` : tag}
          >
            {/* 允许折行而不是 truncate：nowrap 会把弹窗撑宽 */}
            <span className="min-w-0 wrap-anywhere">{tag}</span>
            <button
              type="button"
              onClick={() => removeTag(index)}
              disabled={disabled}
              aria-label={`移除标签 ${tag}`}
              className="inline-flex shrink-0 items-center justify-center rounded-sm p-0.5 text-muted-foreground outline-none hover:bg-background hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 disabled:pointer-events-none"
            >
              <X className="size-3" />
            </button>
          </span>
        )
      })}
      <input
        ref={inputRef}
        id={id}
        value={input}
        onChange={(e) => handleInputChange(e.target.value)}
        onKeyDown={handleKeyDown}
        placeholder={tags.length === 0 ? "输入后按回车添加" : ""}
        disabled={disabled}
        autoComplete="off"
        className="h-6 min-w-24 flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed md:text-sm"
      />
    </div>
  )
}
