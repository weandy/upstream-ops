# 外部上游提示词缓存探测设计

> 默认执行 1 个首轮和 3 个复用轮，按需追加冷对照。结果使用 `detail_json.schema_version = 2`，顶层支持 `normal`、`suspected`、`abnormal`、`unobservable`、`unsupported`、`error`。
> **参考基线**：`upstream-ops` `v0.6.2`（`8717130`）、`Wei-Shaw/sub2api`（`e0685ff`）、`QuantumNous/new-api`（`6e40d9a`）、OpenAI / Anthropic 官方 Prompt Caching 规范。

---

## 1. 目标与模块边界

- **路径 A（本期，归属 `backend/intelligence`）**：面向任意外部上游（及自有站关联通道），以低成本主动探测验证**上游提示词缓存率、复用轮命中情况和首次响应耗时**。不读取业务统计接口，不触碰 `backend/siteops/` 数据。
- **路径 B（二期，归属 `backend/siteops`）**：基于自有站本地已同步 30 天 `site_ops_usage_audit_logs`，按上游 `account_id` 零成本被动聚合真实业务缓存率与切号损耗；未来可通过 `(channel/target, group, model)` 只读联动（并在 B 侧剔除专用探测凭证的合成流量）。
- **硬性约束（对齐 `AGENTS.md`）**：
  - 不修改现有流式结束标记判断（`[DONE]`、`stop`/`end_turn`、`response.completed`、`message_stop`）与 `2 MiB` 捕获上限；
  - 不破坏既有 60 格可用率条语义与其他 5 个检测插件行为；
  - 设 `SupportsEmbed = false`，不侵入公开嵌入页 `/embed`，待大样本校准后再开放白名单公开摘要。

---

## 2. 源于 `sub2api` / `new-api` 源码的关键协议约束

1. **长可缓存前缀统一放在「第一条固定 `user` 消息」**：
   - 在自建 Sub2API 的 Responses 对照中，将长前缀放入 `instructions` 的样本 `0/3` 命中。`sub2api` 的 Codex 适配器和 `new-api` 的渠道前置配置也可能改写顶层系统词。
   - **Responses** 将长前缀放在 `input[0]` 的固定 `user` 回合。每个消息对象显式设置 `type: "message"`。请求发送简短的非空 `instructions`，避免 Codex 适配器在空值时注入长默认提示词。 [OpenAI Responses API](https://developers.openai.com/api/reference/resources/responses/methods/create)
   - **Chat**：长前缀放 `messages` 首条固定 `user`（极短 `system` 仅含输出规则）。
   - **Anthropic**：首条 `user` 拆为两块：`content[0]` 为静态长前缀并显式挂 `cache_control: {"type":"ephemeral"}`，`content[1]` 为第 0 轮短指令；极短 `system` 不挂 `cache_control`。热轮保持整条 `user_0` 字节不变——同时锁死 `sub2api` OAuth `computeClaudeCodeFingerprint` 的 UTF-16 下标 `4/7/20`，且即便上游开启 `rewriteMessageCacheControlIfEnabled` 重排断点，也在 Anthropic 20-block 回溯窗口内命中冷轮前缀。
2. **会话黏性信号与静态 `ExtraHeaders` 清理**：
   - **Anthropic（`sticky`）**：`metadata.user_id` 默认用兼容面最广的旧式 `user_<64hex>_account__session_<uuid>`（同时覆盖老版 `sub2api` 正则、新版 `sub2api` 与 `new-api` 默认规则 `claude cli trace`）；同步发送 `X-Claude-Code-Session-Id: <uuid>`；不默认伪造 `User-Agent: claude-cli/...`（沿用目标已有 UA 配置）。
   - **OpenAI Chat / Responses（`sticky`）**：同一次探测的首轮和复用轮把同一个裸 UUIDv4 用于请求体 `prompt_cache_key` 和请求头 `session_id`。每轮发送新 `user` 回合时丢弃旧 `x-codex-turn-state`。Responses 显式发 `store: false`。
   - **`bare` 模式**：不发任何显式会话头、`metadata.user_id`、`prompt_cache_key`，仅保留固定前缀的对话结构与 Anthropic 块级断点，用于排查上游在无显式键时的号池轮询行为。
   - **头冲突清理**：每次构造请求必须深拷贝 `ExtraHeaders`，按小写键清理/覆写所有会话类头（`session_id`、`session-id`、`x-session-id`、`x-session-affinity`、`conversation_id`、`x-conversation-id`、`x-claude-code-session-id`、`x-codex-turn-state`、`x-grok-conv-id`），并将被覆写的冲突头名记入 `detail_json.compat_notes`。
3. **Chat 精准 400/422 降级（仅限冷写首轮）**：
   - 仅当首轮返回 HTTP 400/422 且错误信息/参数名明确指向 `prompt_cache_key`、`stream_options` 或 `max_tokens`（要求 `max_completion_tokens`）时，移除/切换该字段重试 1 次并在 `compat_notes` 记录，后续轮次沿用生效配置；若移除 `stream_options` 后仍无 `usage`，直接标 `unobservable` 并短路省去热轮。

---

## 3. 语料、轮次和冷对照

### 3.1 语料与门槛
- **防串缓存**：每次运行生成 128-bit 加密随机 `run_nonce`（32 位 hex）置于长前缀最前；若触发冷对照轮，为其生成全新 `control_nonce` 与全新 `control_session_uuid`（避开 `sub2api` Anthropic→Responses 兼容桥按会话键自动续链 `previous_response_id` 造成污染）。
- **内置语料**使用确定性的英文技术规范文本。`auto` 根据协议和模型选择档位。
  - `openai_responses` 选 `4800` 档，`expected_min_threshold` 取 `1024`。
  - 其余协议匹配 `haiku-4-5`、`haiku-4.5`、`opus-4-6`、`opus-4.6`、`opus-4-7` 或 `opus-4.7` 时选 `4800` 档，门槛为 `4096`。匹配其他 `opus-4` 或 `claude-opus` 时选 `2600` 档，门槛为 `2048`。其余模型选 `1500` 档，门槛为 `1024`。
  - 可显式选择 `1500`、`2600` 或 `4800`。手动档位只选择语料，`expected_min_threshold` 仍由协议和模型决定。
- **固定共同前缀与短回复**
  - 首轮 `cold` 用 `[user_0(长前缀 + "Reply ONLY: OK_0")]`。
  - 复用轮 `warm` 用 `[user_0, assistant("OK_0"), user("Verification step <k>. Reply ONLY: OK_<k>")]`，其中 `k = 1..warm_rounds`。
  - 冷对照 `control` 用 `[user_0'(全新长前缀 + "Reply ONLY: OK_0"), assistant("OK_0"), user("Verification step ctrl. Reply ONLY: OK_CTRL")]`，沿用复用轮的对话形状，使用独立前缀和独立会话。
  - 默认输出上限为 64 Token。已保存的 `max_tokens` 支持 `0`（默认）或 `16..256`，并继续应用到请求。探测省略思考预算，并要求短回复。

### 3.2 轮次编排与 `control_round` 策略
- **默认配置**：`warm_rounds = 3`（可配 `1..4`），`control_round = "auto"`（可选 `auto` / `always` / `off`），`round_interval_ms = 1500`（可配 `500..10000`）。
- **`control_round` 触发规则**：
  - `always`：每次均在热读后追加 1 轮冷对照；
  - `auto`（默认）：常规定时运行跑 `1 冷 + 3 热`；当满足任一条件时自动追加 1 轮冷对照：① 手动触发（`Manual == true`）；② 首冷轮即出现异常高缓存读（`cold0_hit_ratio >= 0.30`）；③ 热轮出现计量自相矛盾（如 Anthropic 热轮 `input_tokens == 0 && cache_creation == 0 && cache_read > 0` 或任意轮归一化计数冲突）；
  - `off`：不执行冷对照。
- **连接复用与超时/429 处理**：
  - 单次 `Run` 内通过 `llmclient` 作用域会话复用同一个 `http.Transport`，运行结束 `defer CloseIdleConnections()`，消除逐轮 TCP+TLS 握手对冷热 TTFT 的污染；
  - 总超时 `DefaultTimeoutSec = 120`（`TimeoutRange: [30, 300]`），单轮超时受总剩余时间与单轮上限（45s）约束；
  - 冷写失败直接中止判 `error`；热轮遇 `0 < RetryAfterSec <= 10` 且余时充足时按原请求等待重试 1 次；重试仍失败或遇其他网络/5xx/截断错误立刻中止，保存已完成轮次明细并判 `error`（透传 `ErrorClass` 与 `RetryAfterSec`）；
  - **同步修复 [backoff.go](../../backend/intelligence/backoff.go)**：应用 `[0.9, 1.1]` 抖动后确保退避时间不短于 `min(retryAfter, hardCap)`。

### 3.3 实测校准

- `sub2api v0.2.27` 的 Responses 探测始终使用同一账号。该账号同模型近 72 小时的生产样本中，请求命中率为 97.4%，Token 缓存率为 93.7%。在控制 User-Agent、Codex 请求头、思考预算及会话形状后，前缀长度仍影响探测命中。
- 约 1.4K–1.5K Token 的首个复用轮 `0/10` 命中，所有复用轮 `10/31` 命中。约 2.2K–3.0K Token 的所有复用轮 `5/9` 命中。约 4.8K–9.6K Token 的首个复用轮 `11/14` 命中，两档首个复用轮的双侧 Fisher 精确检验 `p ≈ 0.00015`。长档汇总记录为 `33/42`，按所附分布合计为 `32/42`，因此档位比较采用首个复用轮的计数。
- 内置长语料在该路径首轮实测 `4829` Token，命中复用轮常见 `4736/4853`，约 97.6%。三轮中有两次同等命中、一次零读取时，整体缓存率约 65.1%。若单轮命中概率约 80%–85% 且各轮独立，三轮恰好漏一次的概率 `3p²(1 − p)` 约为 33%–38%。这说明三轮全中的要求对单轮漏命中敏感。副本缓存差异可以解释该现象，判定依据是实际收到的逐轮计数。

---

## 4. 用量解析、缓存率和结果判定

### 4.1 缓存读写字段

- OpenAI Chat 从 `usage.prompt_tokens_details.cached_tokens` 读缓存，Responses 从 `usage.input_tokens_details.cached_tokens` 读取，流式 Responses 同样识别 `response.usage`。Chat 流式请求通过 `stream_options.include_usage` 请求用量。兼容中转的扁平读写别名，包括 `cache_read_input_tokens`、`prompt_cache_hit_tokens`、`cached_creation_tokens`。
- Anthropic 的 `input_tokens`、`cache_read_input_tokens` 和 `cache_creation_input_tokens` 分别表示未缓存输入、读取和写入。全量输入是三项之和。`cache_creation.ephemeral_5m_input_tokens` 与 `ephemeral_1h_input_tokens` 可补足写入总量，已有总量时只保留分桶明细。起始帧和后续累计用量帧都参与解析。
- `CacheReadFieldPresent` 和 `CacheWriteFieldPresent` 分开记录数值字段。有效字段返回 `0` 时为 `true`，省略、`null`、空详情和无效数值为 `false`。任一有效写入分桶也算返回写入字段。`UsageReported` 独立记录是否解析到用量，空 `usage` 对象也会置为 `true`。
- SSE 同一轮的字段存在性跨帧保留。Anthropic 后续帧省略计数或填充零值时保留此前的正计数。OpenAI Chat 与 Responses 的标准输入用量已包含缓存读写。SSE 容错读取只接受直接属于 `usage` 的对象。
- Anthropic 兼容中转有时把缓存并入 `input_tokens`。如果按互斥桶合计超过首轮输入的 `1.75` 倍且 `input_tokens >= cache_read_tokens`，该轮按 OpenAI 的包含口径试算，详情记 `usage_semantic = "inclusive_detected"`。缓存读写之和超过归一化输入或写入分桶之和超过总写入时记录 `usage_conflict`。

### 4.2 缓存率和耗时

- 对已完成且用量有效的首轮和冷对照取 `B = max(cache_read_tokens)`。复用轮净读取是 `max(0, cache_read_tokens - B)`。单轮 `hit_ratio` 为净读取除以归一化输入，`hit` 要求净读取为正且比例至少 `0.50`。
- 列表读取 `metrics.warm_token_hit_rate`。它等于 **各复用轮已观测净读取之和 ÷ 各复用轮有效的归一化总输入之和**。首轮和冷对照只参与基线。部分轮未返回读取字段时，这些轮次的已报告输入仍计入分母，分子只纳入已观测净读取。通过 `warm_rounds_cache_read_reported` 提示字段覆盖情况。
- 只有 `warm_token_hit_rate_available = true` 才可在列表显示数值。它要求所有计划复用轮具有可用输入，且各复用轮均返回读取字段或至少一轮有净读取，整次状态为 `normal` 或 `suspected`。例如三轮输入各 `1820`，仅一轮报告净读取 `1600`，缓存率约 `29%`，读取字段覆盖 `1/3`。全轮显式零是可展示的 `0%`。
- `metrics.hit_round_token_hit_rate` 是 `hit = true` 的复用轮净读取之和除以这些轮的归一化输入之和。它表示已命中轮复用了多少输入。无命中轮或状态超出 `normal`、`suspected` 时返回 `null`。
- `sticky_hit_rate` 为 `warm_rounds_hit / warm_rounds_completed`。字段缺失的轮次没有已确认命中，也会隔开 `sticky_flaps` 的相邻轮比较。`cache_available` 表示整次存在可采信的复用净读取。正向写入仍由 `cold_write_confirmed` 和各轮写入用量提供。
- 逐轮 `first_token_ms` 从请求发起计至首个输出或思考增量。首轮 `cold_ttft_ms` 和命中复用轮的 `warm_ttft_median_ms` 仅使用可观测的实时流，`ttft_speedup_ratio` 为前者除以后者。JSON 和一次性到达的 SSE 由 `stream_buffered` 标识，耗时缺失用 `0`。顶层运行的 `first_token_ms` 取 `cold_ttft_ms`。
- `estimated_cost_usd` 按默认模型价格估算已采集用量。价格或必要的用量缺失时可为 `null`。

### 4.3 状态与原因码

`status` 是运行结果和历史记录的顶层字段。`reason_code` 在 `detail_json` 内。行次即判定优先级，后续条件使用前序判定留下的结果。

| 状态 | 原因码 | 判定 |
| --- | --- | --- |
| `unsupported` | `unsupported_protocol` | 上游明确拒绝当前协议的缓存能力或缓存参数。 |
| `error` | `upstream_error` | 请求失败、超时、限流重试后失败或响应截断。 |
| `abnormal` | `usage_conflict` | 用量无法按协议归一化。 |
| `abnormal` | `control_invalidated` | 使用独立前缀和会话的冷对照报告至少 30% 缓存读取。 |
| `abnormal` | `echo_replay` | 有冷对照、多轮复用无净读取，且收到过前序轮次的回显。 |
| `abnormal` | `cache_count_mismatch` | Anthropic 新尾句只报告读取，或首轮与所有复用轮报告全量读取且输入计数相同。 |
| `unobservable` | `no_usage` | 首轮、已执行冷对照或所有复用轮缺少可用输入。 |
| `unobservable` | `threshold_unmet` | 首轮输入低于探测门槛，整次读写计数均为零。 |
| `unobservable` | `no_cache_field` | 复用轮均缺少读取字段，且没有正向写入。 |
| `unobservable` | `incomplete_cache_field` | 仅部分复用轮返回读取字段，且没有净读取或正向写入。 |
| `abnormal` | `echo_mismatch` | 可用于继续判定的用量伴随回显不一致。 |
| `normal` | `healthy_with_single_miss` | 仅适用于 Responses。至少三轮且完成全部计划复用轮，每轮都有可用输入和读取字段。恰有一轮净读取为零，其余每轮净读取占比至少 `0.90`，并且未记录异常。 |
| `suspected` | `degraded_sticky` | 观察到正向净读取，命中轮未覆盖全部复用轮，或缓存率低于 `0.65`。部分轮缺字段时说明缺失轮数。 |
| `suspected` | `no_read_after_write` | 已观测到写入，部分或全部复用轮缺读取字段，且无净读取。 |
| `unobservable` | `no_usage` | 各复用轮均返回读取字段，无净读取，但个别轮缺少可用输入。 |
| `suspected` | `zero_hit` | 各复用轮都返回读取字段，净读取均为零。 |
| `normal` | `healthy` | 各复用轮都达到命中条件，缓存率至少 `0.65`，回显和对照验证通过。 |

Responses 的单轮漏命中规则用 `2/3` 或 `3/4` 提供重复证据。`0.90` 为实测约 97%–98% 的命中轮留出余量，并要求每个命中轮都达到该强度。`0/3`、`1/3`、读取字段缺失或单轮低比例正读取的样本仍按常规异常规则判定。`healthy_with_single_miss` 的 `summary` 形如「命中轮复用 98%（2/3 轮命中）」，`root_cause_hint` 给出全部复用轮的缓存率和零净读取轮。

`abnormal` 的摘要统一为「缓存数据可疑」。`anomalies` 与逐轮计数、`echo_ok` 保留判定证据。`prior_cache_hit_seen` 与 `prior_cache_field_seen` 只补充解释。历史命中时，`zero_hit` 提示此前曾观测到读取。历史曾返回读取字段时，`no_cache_field` 提示本次字段缺失。

当目标自身的 User-Agent 为空且额外请求头没有显式覆盖 `User-Agent` 时，`default_user_agent_used` 为 `true`。请求优先继承全局 `upstream.userAgent`，其常规默认值为 `upstream-ops/0.1`。客户端拿到空值时使用 `upstream-ops-probe/1.0`。额外请求头按去除首尾空格、忽略大小写后的键判断，显式空值也算覆盖。已完成复用轮但无净读取的 `suspected` 或 `unobservable` 结果，在采用默认 UA 时会在 `root_cause_hint` 显示实际生效的名称。

## 5. 配置、历史和告警

- 每目标的 `params_json` 继续保存 `control_round`（`auto`、`always`、`off`）与 `session_mode`（`sticky`、`bare`）。前端在高级参数中编辑。`warm_rounds` 默认 3，`round_interval_ms` 默认 1500，`prefix_tokens_mode` 默认 `auto`。参数元数据只发布这五项。旧配置中的 `expect_cache` 可解析，判定使用本次探测数据。旧 `max_tokens` 继续应用。
- 历史查询匹配目标、模型和协议，扫描原始样本。V2 以 `metrics.cache_available` 识别命中，以任一轮 `cache_read_field_present` 识别曾返回字段。V1 的 `cache_available` 可能只有写入证据，查询要求有正常回显的复用轮出现正净读取，并排除已标记的计数、回显或对照矛盾。V1 正读取计数可证明当时曾返回字段，旧零值无法还原字段是否存在。
- 定时告警默认关闭，启用后至少连续 3 次定时异常才触发。`suspected` 与 `abnormal` 共用缓存异常序列，现有更高的配置阈值继续生效。`error` 使用独立报错序列并参与退避。`unobservable`、`unsupported` 中断序列并保留已有告警冷却，定时 `normal` 清理冷却。手动样本参与解释性历史查询，告警评估跳过手动样本。
- 「缓存率」读取 `warm_token_hit_rate`，「命中轮复用」读取 `hit_round_token_hit_rate`，命中稳定度用命中轮数和完成轮数表示。历史详情显示字段覆盖、首次响应耗时和逐轮证据。`healthy_with_single_miss` 使用 `normal` 样式，`suspected` 标黄，`abnormal` 展示「缓存数据可疑」，`unobservable` 和 `unsupported` 用灰色。

## 6. 前端数据契约

API 运行结果及历史记录的 `detail_json` 是 JSON 字符串。解码后的 V2 字段如下，所有键均返回。计数、毫秒和比值均为 JSON 数字，数组空值返回 `[]`，未使用的文本字段返回空字符串。

```ts
type PromptCacheStatus =
  | "normal" | "suspected" | "abnormal" | "unobservable" | "unsupported" | "error"

type PromptCacheReasonCode =
  | "healthy" | "healthy_with_single_miss" | "zero_hit" | "degraded_sticky" | "no_read_after_write"
  | "no_cache_field" | "incomplete_cache_field" | "no_usage" | "threshold_unmet"
  | "usage_conflict" | "control_invalidated" | "echo_replay" | "cache_count_mismatch"
  | "echo_mismatch" | "unsupported_protocol" | "upstream_error"

interface PromptCacheRunDetail {
  schema_version: 2
  trigger: "scheduled" | "manual"
  reason_code: PromptCacheReasonCode
  verdict: PromptCacheReasonCode
  root_cause_hint: string
  session_mode: "sticky" | "bare"
  control_mode: "auto" | "always" | "off"
  control_triggered_reason: "" | "always" | "manual" | "cold_read_high" | "usage_conflict"
  protocol: "openai_chat" | "openai_responses" | "anthropic"
  usage_semantic: "inclusive" | "exclusive" | "inclusive_detected"
  prefix_tokens_mode: "auto" | "1500" | "2600" | "4800"
  expected_min_threshold: number
  prior_cache_hit_seen: boolean
  prior_cache_field_seen: boolean
  default_user_agent_used: boolean
  compat_notes: string[]
  anomalies: string[]
  metrics: PromptCacheMetrics
  rounds: PromptCacheRoundDetail[]
}

interface PromptCacheMetrics {
  cache_available: boolean
  cold_write_confirmed: boolean
  warm_rounds_planned: number
  warm_rounds_completed: number
  warm_rounds_hit: number
  warm_rounds_cache_read_reported: number
  sticky_hit_rate: number
  sticky_flaps: number
  warm_token_hit_rate: number
  warm_token_hit_rate_available: boolean
  hit_round_token_hit_rate: number | null
  cold_baseline_read_tokens: number
  cold_ttft_ms: number
  warm_ttft_median_ms: number
  ttft_speedup_ratio: number
  total_input_tokens: number
  total_cache_read_tokens: number
  total_cache_creation_tokens: number
  total_output_tokens: number
  estimated_cost_usd: number | null
}

interface PromptCacheRoundDetail {
  index: number
  kind: "cold" | "warm" | "control"
  http_status: number
  stream_buffered: boolean
  first_token_ms: number
  latency_ms: number
  finish_reason: string
  echo_ok: boolean
  usage_reported: boolean
  cache_read_field_present: boolean
  cache_write_field_present: boolean
  raw_input_tokens: number
  normalized_total_input: number
  cache_read_tokens: number
  net_cache_read_tokens: number
  cache_creation_tokens: number
  cache_creation_5m_tokens: number
  cache_creation_1h_tokens: number
  output_tokens: number
  hit_ratio: number
  hit: boolean
  error_class: "ok" | "timeout" | "rate_limit" | "auth" | "config" | "upstream" | "network" | "truncated"
  error_message: string
}
```

- `index` 从 0 起，`http_status = 0` 表示未收到 HTTP 状态。`net_cache_read_tokens`、`hit_ratio`、`hit` 用于复用轮。`cache_read_field_present = false` 或 `cache_write_field_present = false` 时，数值零表示该项缺少观测。OpenAI 可只返回读取字段。
- `anomalies` 可包含 `echo_mismatch`、`usage_conflict`、`cache_read_only_with_new_input`、`cold_read_high`、`anthropic_inclusive_detected`、`control_read_high`、`echo_replay`、`fully_cached_fresh_suffix`。`compat_notes` 可包含 `removed_header:<小写头名>`、`chat_drop_prompt_cache_key`、`chat_disable_stream_options`、`chat_use_max_completion_tokens`。
- V2 用 `reason_code`，并通过 `verdict` 返回同值供现有客户端读取。`schema_version < 2` 或版本缺失时，前端读取旧 `verdict` 和原有计数。`hit_round_token_hit_rate` 是 V2 的增量字段，较早的 V2 记录和 V1 记录可能缺失。缺失或为 `null` 时表示无可展示值。旧 `verdict` 还包含 `no_cache_hit`、`zero_unverified_baseline`、`fake_hit_suspected`。旧记录可能带有 `has_verified_baseline`，该键只存在于原历史内容。历史 JSON 原样保留。

## 7. 公开实现核验

### 已采用的做法

| 来源 | 实现中采用的证据与方法 |
| --- | --- |
| DeeDee Pulse、API Ranking、LinkyMonitor | DeeDee Pulse 在实测列区分数值零与缺数据，也单列日志读取占比。API Ranking 公开逐轮输入、读写和耗时。LinkyMonitor 描述固定请求并记录用量与历史。对应本插件的字段覆盖、分轮证据和解释性历史。 [DeeDee Pulse 实测页](https://pulse.deedee.tech/sites) · [API Ranking 实测](https://apiranking.com/benchmark) · [LinkyMonitor 缓存排查](https://linkymonitor.ai/prompt-cache-mingzhong) |
| api-bench | Responses 请求把 `prompt_cache_key` 用作 `session_id`，Anthropic 用缓存断点。两个脚本分别统计请求命中和 Token 占比。这里采用同会话键、分开计量，缓存率对复用轮输入加权。 [Responses 脚本](https://github.com/Okkmass/api-bench/blob/main/responses_bench.py) · [Messages 脚本](https://github.com/Okkmass/api-bench/blob/main/messages_bench.py) |
| sub2api、new-api | sub2api 部分 DTO 用 `omitempty` 序列化数值，另有用指针保留显式零的形态。new-api 的兼容用量暴露 `cached_creation_tokens` 等字段。这些可用响应形态进入解析测试，缺读取字段的轮次单独计数。 [sub2api DTO](https://github.com/Wei-Shaw/sub2api/blob/main/backend/internal/pkg/apicompat/types.go) · [new-api DTO](https://github.com/QuantumNous/new-api/blob/main/relaykit/dto/openai_response.go) |
| OpenAI、Anthropic 和 llmcache-probe | 协议文档定义前缀匹配、各自计数口径和流式用量。llmcache-probe 对照实验记录输入和缓存计数，指出耗时波动和对照被重复测试热化的问题。插件使用独立冷对照、正常回显与净读取验证，耗时用于解释。 [OpenAI Prompt Caching](https://developers.openai.com/api/docs/guides/prompt-caching) · [Anthropic Prompt Caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching) · [Anthropic SSE](https://platform.claude.com/docs/en/build-with-claude/streaming) · [llmcache-probe 方法](https://github.com/daidong/llmcache-probe/blob/main/docs/blog_deepseek_context_cache.md) |

### 本期边界

- RelayPulse 的轻量真实调用主要验证可用性，Check-CX 公开分支通过 CLI 会话恢复节省开销，llmonitor 从自托管推理进程采集计数。它们的可用率、CLI 会话或进程账本各有独立的数据来源。本插件的输入只来自目标 API 主动探测。 [RelayPulse](https://github.com/prehisle/relay-pulse) · [Check-CX 公开分支](https://github.com/YPYT1/check-Claude_codex_fox_win) · [llmonitor](https://github.com/eedyg/llmonitor)
- llm-api-purity-check 的双轮长前缀和用量对照可作为交叉参考，模拟 Coding Agent 客户端的探针属于另一种测试条件。插件使用目标配置或全局默认的 User-Agent。支付对账、生产日志占比、并发压测、TTL 扫描和供应商专用诊断各有自己的使用条件。 [llm-api-purity-check](https://github.com/yiios/llm-api-purity-check/blob/main/README_CN.md) · [OpenAI 缓存诊断](https://developers.openai.com/api/docs/guides/prompt-caching/diagnostics)
- 流结束标记和 `2 MiB` 捕获上限继续使用仓库约定。`prompt_cache_key` 用于提供路由信号，冷对照同时更换长前缀和会话键。 [OpenAI Prompt Caching](https://developers.openai.com/api/docs/guides/prompt-caching)
