# 监测目标价格倍率、自动汇率同步与标签备注展示实施计划

**目标**：为 `upstream-ops` 智能监测目标补齐站内倍率、自动同步/手动覆盖充值汇率、多标签分类筛选，并在管理台列表卡片极简展示等效对比官方倍率、标签胶囊与已有备注（严格不泄露到公开 `/embed` 页面）。

**架构**：后端扩展 `ProbeTarget` 字段并新增免鉴权 `/api/status` 汇率探测与 6 小时定时刷新机制；前端在目标编辑弹窗增加价格/汇率/标签配置与一键拉取预览，在列表页展示极简倍率角标、标签筛选、倍率排序与备注文本。

**技术栈**：Go (Gin + GORM + SQLite/MySQL/PostgreSQL)、React + TypeScript + Tailwind + Vite。

---

### Task 1：后端数据模型、自动汇率探测、定时同步与 API

**涉及文件**：
- 修改：`backend/storage/intelligence_models.go`、`backend/storage/intelligence.go`
- 新增：`backend/intelligence/recharge_rate.go`、`backend/intelligence/recharge_rate_test.go`
- 修改：`backend/intelligence/service.go`、`backend/intelligence/runner.go`、`backend/api/intelligence.go`
- 测试：`backend/storage/intelligence_test.go`、`backend/api/intelligence_test.go`、`backend/embed/handler_test.go`

**实施步骤**：
1. 在 `storage.ProbeTarget` 新增 `PriceMultiplier float64`、`RechargeRate float64`、`RechargeRateMode string`（`auto` / `manual`）、`RechargeRateSyncedAt *time.Time`、`TagsJSON string`（`json:"-"`）和内存投影字段 `Tags []string`（`gorm:"-" json:"tags,omitempty"`），通过 GORM `AfterFind` / `BeforeSave` 或显式辅助方法保持 `Tags` 与 `TagsJSON` 双向同步，规范化去重、去空、最多 8 个、单个最多 32 rune。
2. 新建 `backend/intelligence/recharge_rate.go` 实现 `FetchRechargeRate(ctx, baseURL, proxyURL)`：
   - 发起 `GET <base_url>/api/status`（超时 `8s`，限制响应体 `256 KiB`，复用代理客户端配置）；
   - 兼容 JSON 顶层或 `data` 对象，按优先级解析 `payment_fx_rate_cny_per_usd`（支持字符串与数字）→ `price`（有效区间 `> 0 && < 100`）；
   - 遇到 404 / 非 JSON / 无字段时返回 `Found: false`（不报错，调用方默认使用 `1` 或保留旧值）。
3. 在 `CreateTarget` / `UpdateTarget` 中支持写入上述字段：
   - `recharge_rate_mode` 校验仅允许空/`auto`/`manual`（空默认 `auto`）；
   - 当模式为 `auto` 且 `base_url` 非空时，保存时尝试调用 `FetchRechargeRate` 自动同步（短超时不阻塞失败保存：成功则写入最新汇率与 `RechargeRateSyncedAt`；未探测到则未设过时置 `1`，已有旧有效值则保留）；
   - 当模式为 `manual` 时严格保留用户输入的 `recharge_rate`（`<= 0` 时返回校验错误或默认 `1`）。
4. 新增管理台接口 `POST /api/intelligence/targets/detect-recharge-rate`（接收 `{base_url, proxy_enabled, target_id}`，返回 `{found, rate, source_field, raw_updated_at}`）供前端一键拉取实时汇率预览。
5. 在 `intelligence.Service` 后台循环加入每 6 小时的低开销自动汇率同步（仅对 `enabled=true && recharge_rate_mode='auto'` 的目标，按 `base_url` 去重请求，仅在探测成功且数值变化时更新 DB）。
6. 确认公开嵌入接口（`backend/embed`）不序列化 `price_multiplier` / `recharge_rate` / `tags` / `notes`，并补单测断言防泄露。

### Task 2：前端类型、倍率计算工具、编辑弹窗与列表卡片展示

**涉及文件**：
- 新增：`frontend/lib/target-pricing.ts`、`frontend/lib/target-pricing.test.ts`
- 修改：`frontend/lib/api-types.ts`、`frontend/components/intelligence/target-form-dialog.tsx`、`frontend/app/intelligence-page.tsx`

**实施步骤**：
1. 新建 `frontend/lib/target-pricing.ts`：
   - `effectiveMultiplier(priceMultiplier, rechargeRate)`：`priceMultiplier > 0` 时返回 `priceMultiplier * (rechargeRate > 0 ? rechargeRate : 1)`，否则返回 `null`；
   - `formatMultiplierBadge(value)`：格式化为最多 3 位小数去末尾零并带 `x`（如 `0.134x`、`0.17x`、`0.201x`、`1x`）；
   - `formatPricingTooltip(target)`：生成清晰中文明细（如 `站内 0.02 × 汇率 6.7038（自动同步）= ¥0.1341 / $1 官方`）；
   - 编写对应单测 `frontend/lib/target-pricing.test.ts`。
2. 更新 `frontend/lib/api-types.ts` 中的 `ProbeTarget` 与 `ProbeTargetInput`，加入 `price_multiplier`、`recharge_rate`、`recharge_rate_mode`、`recharge_rate_synced_at`、`tags`。
3. 更新 `frontend/components/intelligence/target-form-dialog.tsx`：
   - 在表单加入「价格倍率与标签」区块：
     - 站内倍率数字输入；
     - 充值汇率输入 + 自动同步/手动指定切换 + 「拉取最新汇率」按钮（调用 `POST /api/intelligence/targets/detect-recharge-rate`，无接口时友好提示并回落 `1`）；手动改写汇率数字自动切为手动模式；
     - 实时预览等效倍率（如 `对比官方：0.134x`）；
     - 标签输入（回车或逗号添加胶囊，点击移除，支持展示当前已有标签）；
     - 保留现有 `notes` 备注输入框。
4. 更新 `frontend/app/intelligence-page.tsx`：
   - 卡片标题旁展示极简等效倍率徽章（仅 `0.134x` / `0.17x`，带悬停详情 tooltip）；
   - 卡片左侧展示目标标签胶囊（点击可切换筛选），并将 `target.notes` 以单行轻灰文本透出（悬停显示全文）；
   - 顶部工具栏补充标签筛选胶囊与「按倍率排序」切换（未配倍率的排在后面）。

### Task 3：全量验证、推送与线上部署

1. 后端：`go test ./...`、`go build ./...` 全部通过；
2. 前端：`npm run lint`、`npx tsc --noEmit`、`npx --yes tsx --test "lib/*.test.ts"`、`npm run build` 全部通过；
3. 提交设计文档与代码至 `E:\ai\jz` 的 `main` 分支并推送 `origin/main`；
4. 待 GitHub Actions 构建发布 `:edge` 镜像后更新 `VMISS-TRI` 并通过官方 API 为 `#11/#12/#13/#14` 配置对应倍率与标签完成验收。
