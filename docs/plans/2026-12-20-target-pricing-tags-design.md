# 监测目标价格倍率、自动汇率同步、标签与备注展示设计

> 日期：2026-12-20
> 适用模块：`backend/storage`、`backend/intelligence`、`backend/api`、`frontend`

## 一、背景与目标

在 `upstream-ops` 智能监测管理台中，同时维护了 `1:1` 人民币充值中转站（如 `doufuapi`）与按美元实盘汇率充值中转站（如 `A6API`，`/api/status` 公开暴露 `payment_fx_rate_cny_per_usd`）。此前目标卡片无法直观比较各渠道真实价格成本、无法打标签筛选，且已有 `notes` 备注字段未在列表卡片展示。

本次设计实现 3 项核心能力：
1. **价格倍率与自动汇率同步**：录入站内倍率 + 充值汇率（支持默认自动同步 `<base_url>/api/status` 的最新汇率，无接口默认 `1`，随时支持手动指定覆盖），卡片上极简只显示最终换算出的等效倍率（如 `0.134x` / `0.17x` / `0.201x`）。
2. **多标签分类与筛选**：支持为监测目标维护多个标签胶囊，在列表页展示并支持按标签快速筛选。
3. **已有备注直接展示**：将 `ProbeTarget.Notes` 直接展示在列表卡片上（单行截断 + 悬停查看全文）。

## 二、安全边界

- 价格倍率、充值汇率、标签与备注**仅在管理台接口返回**，严禁泄露至公开嵌入页 `/embed`、`/embed/*` 与 `/api/public/status`。
- 汇率自动探测请求（`<base_url>/api/status`）复用目标网络配置（含代理开关）与短超时（`8s`），限制最大响应体体积（`256 KiB`），失败时保留上次有效汇率而不覆盖清零。

## 三、数据模型与后端设计

### 1. 数据表字段（`probe_targets`）
在 `storage.ProbeTarget` 新增以下向后兼容列（`AutoMigrate` 自动添加）：
- `PriceMultiplier float64`（`gorm:"not null;default:0" json:"price_multiplier,omitempty"`）：站内标价倍率（`0` 表示未配置）。
- `RechargeRate float64`（`gorm:"not null;default:1" json:"recharge_rate,omitempty"`）：当前生效的充值汇率（`<= 0` 时逻辑上按 `1` 兜底）。
- `RechargeRateMode string`（`gorm:"size:16;not null;default:'auto'" json:"recharge_rate_mode,omitempty"`）：`auto`（自动同步，默认）或 `manual`（手动指定）。
- `RechargeRateSyncedAt *time.Time`（`json:"recharge_rate_synced_at,omitempty"`）：最近一次成功从 `/api/status` 自动同步的时间。
- `TagsJSON string`（`gorm:"type:text;not null;default:''" json:"-"`）：数据库持久化 JSON 数组；对外 API 统一暴露 `Tags []string`（`gorm:"-" json:"tags,omitempty"`），读写自动规范化（去首尾空白、去重、最多 8 个、单个不超过 32 字符）。
- 已有 `Notes string` 原样保留。

### 2. 自动汇率探测与定时同步
- 新增探测函数 `FetchRechargeRate(ctx, baseURL, proxyURL)`：
  - 请求 `<base_url>/api/status`（免鉴权）；
  - 解析 JSON 中 `data` 或顶层对象，按优先级读取正浮点值：
    1. `payment_fx_rate_cny_per_usd`（兼容字符串或数字，如 `"6.7038"`）；
    2. `price`（标准 New-API 每 `$1` 充值单价，仅当 `> 0` 且 `< 100` 时采用）；
  - 若 404 或非 JSON / 无有效字段，返回 `found=false`（不报错，保持默认 `1` 或原值）。
- 触发时机：
  1. **创建 / 更新目标时**：若 `recharge_rate_mode == "auto"` 且 `base_url` 非空，保存前/后快速尝试同步一次（超时控制短，失败不影响保存，默认回退 `1` 或保留已有值）；
  2. **手动探测接口**：新增 `POST /api/intelligence/targets/detect-recharge-rate`（传入 `base_url`、`proxy_enabled` 或 `target_id`），供编辑弹窗一键“立即拉取最新汇率”实时预览；
  3. **后台定时同步**：在 `intelligence.Service` 运行循环中定期（每 6 小时）为启用中且 `recharge_rate_mode == "auto"` 的目标静默刷新汇率，按 `base_url` 去重避免重复请求同一上游。

### 3. 有效对比倍率公式
- 仅当 `price_multiplier > 0` 时计算有效倍率：`effective_multiplier = price_multiplier * (recharge_rate > 0 ? recharge_rate : 1)`。
- 格式化展示遵循简洁原则：保留最多 3 位有效小数并去掉末尾无意义零（如 `0.134x`、`0.17x`、`0.201x`）。

## 四、前端界面设计

1. **目标编辑弹窗（`target-form-dialog.tsx`）**：
   - 增加「价格与标签」区块：
     - **站内倍率**数字输入（如 `0.17`、`0.02`、`0.03`）；
     - **充值汇率**输入 + 模式切换（`自动同步` / `手动指定`）+ 一键「拉取最新汇率」按钮；只要用户手动修改汇率数字即自动切为 `手动指定`，点「自动同步」立即调用探测接口拉最新值（无接口则显示 `1`，即 1:1 充值）；
     - 右侧实时预览换算后的最终倍率（如 `对比官方：0.134x`）；
     - **标签输入**：支持回车/逗号添加胶囊标签，点击 `×` 移除；
     - 保留现有 **备注（`notes`）** 输入框。
2. **智能监测列表页（`intelligence-page.tsx`）**：
   - **极简倍率角标**：目标标题旁仅展示 1 个干净的倍率徽章（如 `0.134x`），悬停 tooltip 显示明细（`站内 0.02 × 汇率 6.7038（自动同步）`）；未配置倍率时不展示；
   - **标签胶囊 & 筛选**：卡片展示目标标签胶囊，顶部筛选栏支持按标签一键筛选，并支持按价格倍率（从低到高）排序；
   - **备注透出**：目标若填写了 `notes`，在卡片左侧元信息下方以单行轻灰文本展示（带 `title` 悬停看全文）。

## 五、测试与上线验收计划

- **后端单测**：覆盖 `/api/status` 汇率解析（A6API 字符串字段 `payment_fx_rate_cny_per_usd`、标准 `price` 字段、404 回退、手动模式不被定时同步覆盖）、`Tags` 规范化持久化、管理台 API 读写、公开 `/embed` 不泄露价格/标签/备注。
- **前端测试与校验**：倍率格式化与计算单测、`npm run lint`、`npx tsc --noEmit`、`npm run build` 全通。
- **线上部署验收**：推送 `main` → 等待 `:edge` 镜像发布 → 更新 `VMISS-TRI` → 为 `#11/#12/#13/#14` 填入对应倍率与标签，实查 A6API 自动同步出 `6.7038` 并展示 `0.134x` / `0.201x`、`doufuapi` 展示 `0.17x`。
