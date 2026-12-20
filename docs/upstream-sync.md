# 上游同步账本（`bejix/upstream-ops` → `weandy/upstream-ops`）

本文件用于记录 fork 仓库 `weandy/upstream-ops` 对上游 `bejix/upstream-ops` 各版本提交的审核结论与移植状态。

## 同步与防冲突规范

1. **严禁直接执行 `git merge upstream/main`**（上游 `v0.0.12` 的 `modeleval` 等大模块与本仓库自研的 `intelligence`、SQLite 读写分池、网关原子结算存在架构重叠或行为回退风险）。
2. **只读拉取上游引用**（隔离 tag 命名空间，避免与本仓库 tag 冲突）：
   ```powershell
   git fetch --no-tags upstream +refs/heads/main:refs/remotes/upstream/main
   git fetch --no-tags upstream refs/tags/v0.0.12:refs/upstream-tags/v0.0.12
   ```
3. **精准移植方式**：
   - 独立无冲突小提交：`git cherry-pick -x <UPSTREAM_SHA>`；
   - 混合提交或高冲突模块：手工适配 + 完整单测 + 保留我方增强逻辑（如 `rt.Usage.Settle`、SQLite 读写分池、Pelican `allow-scripts` 沙箱、主动测活 TPS 质量闸门）。
4. **Commit Trailer 规范**：所有源自上游的移植提交需在 commit message 末尾注明：
   ```text
   Upstream-Repo: bejix/upstream-ops
   Upstream-Commit: <FULL_SHA>
   Upstream-Version: <VERSION>
   Port-Mode: adapted | cherry-pick
   Port-Scope: <SCOPE>
   ```
5. **账本维护权**：仅由集成阶段在合入 `main` 时集中更新本文件，避免多分支并行修改产生冲突。

## 已审核上游基线

| 区间 | 上游版本 | 审核提交 | 状态 |
| :--- | :---: | :--- | :--- |
| 分叉基线 | `v0.0.10` | `821e613779a72bcf426577e0f37920315f25b77f` | 已合入 |
| 第一批审核 | `v0.0.11` | `f7915814f399d13332e2670628322fa3fa6d4056` | 已评估 |
| 第二批审核 | `v0.0.12` | `89c2e15603ac8db5f67258ab2c1b9985389e0412` | 已评估 |

## 逐项同步跟踪表

状态枚举：`待评估` / `待移植` / `进行中` / `已移植` / `已适配` / `已由本地实现覆盖` / `暂缓` / `放弃`

| 上游提交 | 版本 | 功能 / 修复项 | 状态 | Fork 提交 | 说明 |
| :--- | :---: | :--- | :---: | :--- | :--- |
| `add78c6` | `v0.0.11` | Docker 多架构原生交叉编译 | 已由本地实现覆盖 | — | 本地 `Dockerfile` 已支持 `$BUILDPLATFORM` + `GOOS/GOARCH` |
| `add78c6` | `v0.0.11` | `parseVersion` 支持 1~4 段版本号 | 已适配 | `56ca8e0` | Phase 1：仅移植版本比较逻辑，保留本仓库发布地址 |
| `d17f6f7` | `v0.0.11` | 渠道分组展示上游模型目录（含 `v0.0.12` Sub2API 广场） | 待移植 | — | 排入 Phase 7 独立移植 |
| `27c1b64` | `v0.0.11` | 网关路由密钥精准绑定与分渠道锁 | 待移植 | — | 排入 Phase 7 独立移植 |
| `89c2e15` | `v0.0.12` | 修复 Anthropic 缓存命中导致输入 token 重复扣减 | 已适配 | `97e07a0` | Phase 1：仅移植按协议拆桶，保留我方原子结算 `Settle` |
| `89c2e15` | `v0.0.12` | 修复 Responses 上游流式转 Chat 文本重复 | 已适配 | `97e07a0` | Phase 1：引入 `textSent` 守卫 |
| `89c2e15` | `v0.0.12` | 修复 `reasoning_effort=none` 转 Anthropic 误开 thinking | 已适配 | `97e07a0` | Phase 1：跳过 `none` 且按 `max_tokens` 裁剪预算 |
| `89c2e15` | `v0.0.12` | 修复上游 2xx 空流或 200 JSON 错误体误判成功 | 已适配 | `97e07a0` | Phase 1：严格 SSE 识别与空流失败，保留我方增量统计 |
| `89c2e15` | `v0.0.12` | 题面 SHA-256 完整性防漂移锁 | 已适配 | `1c00e98` | Phase 0：新增 `prompt_integrity_test.go` 锁定内置题面 |
| `89c2e15` | `v0.0.12` | 费用预估与请求级用量账本 | 已适配 | `c812139` | Phase 2：原生融入 `intelligence`，联动三口径费用 |
| `89c2e15` | `v0.0.12` | 单次/每日美元预算硬熔断 | 已适配 | `7b135d9` | Phase 3：升级为整数微美元原子条件预留与结算，新增费用与预算面板 |
| `89c2e15` | `v0.0.12` | 一渠道多模型监测能力 | 已适配 | `43f0b38` | Phase 4：原生扩展 `ProbeConnection` 共享连接 + 一站多模型批量创建 |
| `89c2e15` | `v0.0.12` | Pelican 人工复核打分闭环 | 待移植 | — | 排入 Phase 5 轻量双状态适配 |
| `89c2e15` | `v0.0.12` | 序列状态翻转告警 / 可选 Cron / 永久错误停用 | 待移植 | — | 排入 Phase 6，复用现有 `robfig/cron/v3` |
| `89c2e15` | `v0.0.12` | `models.dev` 官方参考计费源 | 待移植 | — | 排入 Phase 7 独立移植 |
| `89c2e15` | `v0.0.12` | Gemini `/v1beta` 四协议互转与统一推理层 | 暂缓 | — | 按实际网关需求评估 |
| `89c2e15` | `v0.0.12` | 进程内直调真实网关测试（`Invoker`） | 暂缓 | — | 未来按需作为 `ProbeTarget` 可选 `gateway_key` 来源 |
| `89c2e15` | `v0.0.12` | 上游整套 `backend/modeleval` 模块 | 放弃 | — | 与我方 `intelligence` 重叠，改以核心亮点原生吸收 |
