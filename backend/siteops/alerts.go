package siteops

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/notify"
	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	defaultAlertMaxAttempts = 5
	defaultDueDeliveryLimit = 50
)

var defaultRetryBackoffs = []time.Duration{
	30 * time.Second,
	60 * time.Second,
	120 * time.Second,
	300 * time.Second,
}

// AlertDispatcher 负责将站点运维事件跃迁与日报按显式订阅零广播直投至目标通知渠道，
// 并将冷却占位与按目的地失败退避持久化，支持进程重启后仅补发未成功渠道。
type AlertDispatcher struct {
	store       EventStore
	notifier    DirectNotifier
	Now         func() time.Time
	MaxAttempts int
	Backoffs    []time.Duration
}

func NewAlertDispatcher(store EventStore, notifier DirectNotifier) *AlertDispatcher {
	return &AlertDispatcher{
		store:       store,
		notifier:    notifier,
		Now:         func() time.Time { return time.Now().UTC() },
		MaxAttempts: defaultAlertMaxAttempts,
		Backoffs:    append([]time.Duration(nil), defaultRetryBackoffs...),
	}
}

func (d *AlertDispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *AlertDispatcher) maxAttempts() int {
	if d.MaxAttempts > 0 {
		return d.MaxAttempts
	}
	return defaultAlertMaxAttempts
}

func (d *AlertDispatcher) backoffForAttempt(attempt int) time.Duration {
	steps := d.Backoffs
	if len(steps) == 0 {
		steps = defaultRetryBackoffs
	}
	if attempt <= 1 {
		return steps[0]
	}
	idx := attempt - 1
	if idx >= len(steps) {
		idx = len(steps) - 1
	}
	return steps[idx]
}

// matchesTransitionChannel 严格执行 Default Deny 订阅判定：
// - alert 要求渠道显式订阅该 rule_key（或 "*"）；
// - recovery 要求渠道显式订阅 "recovery" 或对应 rule_key（或 "*"）；
// - 未开启、空配置或非法 JSON 渠道一律返回 false（零广播）。
func matchesTransitionChannel(subJSON string, instanceID uint, tr EventTransition) bool {
	if tr.Kind == DeliveryKindRecovery {
		return notify.MatchesSiteOpsChannel(subJSON, instanceID, DeliveryKindRecovery) ||
			notify.MatchesSiteOpsChannel(subJSON, instanceID, tr.Event.RuleKey)
	}
	return notify.MatchesSiteOpsChannel(subJSON, instanceID, tr.Event.RuleKey)
}

func severityLabelZH(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case SeverityCritical:
		return "严重"
	case SeverityWarning:
		return "警告"
	case SeverityInfo:
		return "提示"
	default:
		return "警告"
	}
}

func ruleLabelZH(ruleKey string) string {
	switch strings.TrimSpace(ruleKey) {
	case RuleSiteOffline:
		return "站点探活不可达"
	case RuleAuthInvalid:
		return "管理员密钥失效"
	case RuleInfraDown:
		return "数据库或 Redis 异常"
	case RuleGroupPoolExhausted:
		return "分组可用号池耗尽"
	case RuleSLADegraded:
		return "站点 SLA 明显下降"
	case RuleConcurrencySaturated:
		return "并发接近饱和"
	case RuleHighSwitchSpike:
		return "账号切换频次异常升高"
	case RuleResourcePressure:
		return "宿主资源压力偏高"
	case RuleJobOrCacheUnhealthy:
		return "后台任务或缓存异常"
	case RuleAccountErrorNew:
		return "账号进入异常状态"
	case RuleAccountRateLimitWave:
		return "账号集中触发限流"
	case RulePoolCannotSustainReset:
		return "号池预计撑不到重置"
	default:
		clean := SanitizeErrorText(ruleKey, 64)
		if clean == "" {
			return "站点运维事件"
		}
		return clean
	}
}

func ruleAdviceZH(ruleKey string) string {
	switch strings.TrimSpace(ruleKey) {
	case RuleSiteOffline:
		return "检查站点服务进程、反向代理与网络连通性。"
	case RuleAuthInvalid:
		return "核对并轮换该实例的管理员 API Key 权限。"
	case RuleInfraDown:
		return "检查数据库与 Redis 连通性、连接池及宿主磁盘状态。"
	case RuleGroupPoolExhausted:
		return "尽快补充该分组可用账号或暂时分流该分组流量。"
	case RuleSLADegraded:
		return "排查上游 5xx/超时集中来源，必要时摘除异常账号或代理。"
	case RuleConcurrencySaturated:
		return "检查高并发分组负载与限流策略，必要时扩容号池或错峰调度。"
	case RuleHighSwitchSpike:
		return "排查是否出现频繁报错切号或集中触发上游限流。"
	case RuleResourcePressure:
		return "检查宿主 CPU、内存与队列积压情况，评估扩容或降载。"
	case RuleJobOrCacheUnhealthy:
		return "检查站点后台任务心跳与认证缓存同步队列日志。"
	case RuleAccountErrorNew:
		return "查看异常账号具体报错，及时修复凭据或临时隔离。"
	case RuleAccountRateLimitWave:
		return "检查大流量客户端或探测并发，适当分散出口代理与请求频率。"
	case RulePoolCannotSustainReset:
		return "提前补充号池额度或调低高耗分组的流量占比。"
	default:
		return "请前往站点运维面板查看最新快照与明细日志。"
	}
}

func formatResourceLabelZH(resourceKey string) string {
	clean := strings.TrimSpace(SanitizeErrorText(resourceKey, 80))
	if clean == "" || clean == "site" {
		return "整站"
	}
	if clean == "auth_cache" {
		return "认证缓存"
	}
	if clean == "db" || clean == "database" {
		return "数据库"
	}
	if clean == "redis" {
		return "Redis"
	}
	if clean == "infra" {
		return "基础设施（DB/Redis）"
	}
	if strings.HasPrefix(clean, "group:") {
		id := strings.TrimSpace(strings.TrimPrefix(clean, "group:"))
		if id != "" {
			return "分组 #" + id
		}
		return "分组"
	}
	if strings.HasPrefix(clean, "account:") {
		id := strings.TrimSpace(strings.TrimPrefix(clean, "account:"))
		if id != "" {
			return "账号 #" + id
		}
		return "账号"
	}
	if strings.HasPrefix(clean, "job:") {
		name := strings.TrimSpace(strings.TrimPrefix(clean, "job:"))
		if name != "" {
			return "后台任务 " + name
		}
		return "后台任务"
	}
	return clean
}

// FormatTransitionMessage 生成告警/恢复通知标题与正文（保留业务信息，仅剥离密钥与凭据）。
func FormatTransitionMessage(inst storage.SiteOpsInstance, tr EventTransition) (subject, body string) {
	siteName := SanitizeErrorText(inst.Name, 80)
	if siteName == "" {
		siteName = fmt.Sprintf("实例 #%d", inst.ID)
	}
	ruleLabel := ruleLabelZH(tr.Event.RuleKey)
	title := SanitizeErrorText(tr.Event.Title, 160)
	if title == "" {
		title = ruleLabel
	}
	summary := SanitizeErrorText(tr.Event.Summary, 400)
	resourceLabel := formatResourceLabelZH(tr.Event.ResourceKey)
	sevLabel := severityLabelZH(tr.Event.Severity)

	if tr.Kind == DeliveryKindRecovery {
		subject = fmt.Sprintf("[站点恢复] %s · %s", siteName, title)
	} else {
		subject = fmt.Sprintf("[站点告警·%s] %s · %s", sevLabel, siteName, title)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "站点：%s（实例 #%d）\n", siteName, inst.ID)
	fmt.Fprintf(&b, "类型：%s\n", ruleLabel)
	fmt.Fprintf(&b, "对象：%s\n", resourceLabel)
	if tr.Kind == DeliveryKindRecovery {
		b.WriteString("状态：已恢复\n")
		if summary != "" {
			fmt.Fprintf(&b, "详情：%s\n", summary)
		}
		if tr.Event.ResolvedAt != nil {
			fmt.Fprintf(&b, "恢复时间：%s\n", tr.Event.ResolvedAt.In(locUTC8).Format("2006-01-02 15:04:05 (UTC+8)"))
		}
	} else {
		fmt.Fprintf(&b, "状态：告警中（级别：%s，连续命中 %d 次）\n", sevLabel, tr.Event.ConsecutiveHits)
		if summary != "" {
			fmt.Fprintf(&b, "详情：%s\n", summary)
		}
		if attrLine := extractAttributionSummary(tr.Event.DetailJSON); attrLine != "" {
			fmt.Fprintf(&b, "归因：%s\n", attrLine)
		}
		if !tr.Event.FiredAt.IsZero() {
			fmt.Fprintf(&b, "触发时间：%s\n", tr.Event.FiredAt.In(locUTC8).Format("2006-01-02 15:04:05 (UTC+8)"))
		}
		fmt.Fprintf(&b, "建议：%s\n", ruleAdviceZH(tr.Event.RuleKey))
	}
	return subject, strings.TrimSpace(b.String())
}

// DispatchTransitions 将状态机产出的新状态跃迁派发至显式订阅渠道。
func (d *AlertDispatcher) DispatchTransitions(
	ctx context.Context,
	inst storage.SiteOpsInstance,
	cfg AlertConfig,
	transitions []EventTransition,
) ([]storage.SiteOpsAlertDelivery, error) {
	if len(transitions) == 0 || d.store == nil || d.notifier == nil {
		return nil, nil
	}
	hasNew := false
	for _, tr := range transitions {
		if tr.NewlyTransitioned {
			hasNew = true
			break
		}
	}
	if !hasNew {
		return nil, nil
	}

	channels, err := d.notifier.ListEnabledChannels()
	if err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return nil, nil
	}

	now := d.now()
	var results []storage.SiteOpsAlertDelivery

	for _, tr := range transitions {
		if !tr.NewlyTransitioned {
			continue
		}
		subject, body := FormatTransitionMessage(inst, tr)
		cooldownKey := fmt.Sprintf("%s:%s", tr.Event.RuleKey, tr.Event.ResourceKey)

		for _, ch := range channels {
			if !ch.Enabled {
				continue
			}
			if !matchesTransitionChannel(ch.SiteOpsSubscriptions, inst.ID, tr) {
				continue
			}

			if tr.Kind == DeliveryKindAlert {
				activeCooldown, err := d.store.HasActiveCooldown(ctx, inst.ID, ch.ID, cooldownKey, now)
				if err != nil {
					return results, err
				}
				if activeCooldown {
					skipped := storage.SiteOpsAlertDelivery{
						EventID:         tr.Event.ID,
						InstanceID:      inst.ID,
						NotifyChannelID: ch.ID,
						DeliveryKind:    DeliveryKindAlert,
						CooldownKey:     cooldownKey,
						Status:          DeliveryStatusSkippedCooldown,
						Attempts:        0,
						Subject:         subject,
						Body:            body,
						CreatedAt:       now,
						UpdatedAt:       now,
					}
					if err := d.store.CreateDelivery(ctx, &skipped); err != nil {
						return results, err
					}
					results = append(results, skipped)
					continue
				}

				var cooldownUntil *time.Time
				if cfg.CooldownMinutes > 0 {
					cu := now.Add(time.Duration(cfg.CooldownMinutes) * time.Minute)
					cooldownUntil = &cu
				}
				nextAt := now
				rec := storage.SiteOpsAlertDelivery{
					EventID:         tr.Event.ID,
					InstanceID:      inst.ID,
					NotifyChannelID: ch.ID,
					DeliveryKind:    DeliveryKindAlert,
					CooldownKey:     cooldownKey,
					CooldownUntil:   cooldownUntil,
					Status:          DeliveryStatusPending,
					Attempts:        0,
					NextRetryAt:     &nextAt,
					Subject:         subject,
					Body:            body,
					CreatedAt:       now,
					UpdatedAt:       now,
				}
				if err := d.store.CreateDelivery(ctx, &rec); err != nil {
					return results, err
				}
				if err := d.attemptDelivery(ctx, &rec, now); err != nil {
					return results, err
				}
				results = append(results, rec)
				continue
			}

			// 恢复通知不受告警冷却阻塞，直接按独立投递记录发送与退避重试。
			nextAt := now
			rec := storage.SiteOpsAlertDelivery{
				EventID:         tr.Event.ID,
				InstanceID:      inst.ID,
				NotifyChannelID: ch.ID,
				DeliveryKind:    DeliveryKindRecovery,
				CooldownKey:     cooldownKey,
				Status:          DeliveryStatusPending,
				Attempts:        0,
				NextRetryAt:     &nextAt,
				Subject:         subject,
				Body:            body,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			if err := d.store.CreateDelivery(ctx, &rec); err != nil {
				return results, err
			}
			if err := d.attemptDelivery(ctx, &rec, now); err != nil {
				return results, err
			}
			results = append(results, rec)
		}
	}

	return results, nil
}

// ProcessDueDeliveries 扫描并补发到期的 pending/failed 投递记录，绝不触碰已 sent 的渠道。
func (d *AlertDispatcher) ProcessDueDeliveries(ctx context.Context, limit int) (int, error) {
	if d.store == nil || d.notifier == nil {
		return 0, nil
	}
	if limit <= 0 {
		limit = defaultDueDeliveryLimit
	}
	now := d.now()
	due, err := d.store.ListDueDeliveries(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	processed := 0
	maxAtt := d.maxAttempts()
	for i := range due {
		rec := due[i]
		if rec.Status == DeliveryStatusSent || rec.Status == DeliveryStatusSkippedCooldown {
			continue
		}
		if rec.Attempts >= maxAtt {
			rec.NextRetryAt = nil
			rec.UpdatedAt = now
			if err := d.store.UpdateDelivery(ctx, &rec); err != nil {
				return processed, err
			}
			continue
		}
		if err := d.attemptDelivery(ctx, &rec, now); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

// DispatchDailyReport 向显式订阅 daily_report 的渠道直投 24h 运维日报并落库投递状态。
func (d *AlertDispatcher) DispatchDailyReport(
	ctx context.Context,
	inst storage.SiteOpsInstance,
	preview DailyReportPreview,
) (int, []storage.SiteOpsAlertDelivery, error) {
	if d.store == nil || d.notifier == nil {
		return 0, nil, nil
	}
	channels, err := d.notifier.ListEnabledChannels()
	if err != nil {
		return 0, nil, err
	}
	now := d.now()
	matched := 0
	var deliveries []storage.SiteOpsAlertDelivery

	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		if !notify.MatchesSiteOpsChannel(ch.SiteOpsSubscriptions, inst.ID, DeliveryKindDailyReport) {
			continue
		}
		matched++
		nextAt := now
		rec := storage.SiteOpsAlertDelivery{
			EventID:         0,
			InstanceID:      inst.ID,
			NotifyChannelID: ch.ID,
			DeliveryKind:    DeliveryKindDailyReport,
			CooldownKey:     "daily_report:" + preview.DateUTC8,
			Status:          DeliveryStatusPending,
			Attempts:        0,
			NextRetryAt:     &nextAt,
			Subject:         preview.Subject,
			Body:            preview.Body,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err := d.store.CreateDelivery(ctx, &rec); err != nil {
			return matched, deliveries, err
		}
		if err := d.attemptDelivery(ctx, &rec, now); err != nil {
			return matched, deliveries, err
		}
		deliveries = append(deliveries, rec)
	}
	return matched, deliveries, nil
}

func (d *AlertDispatcher) attemptDelivery(ctx context.Context, rec *storage.SiteOpsAlertDelivery, now time.Time) error {
	sendErr := d.notifier.SendDirect(ctx, rec.NotifyChannelID, rec.Subject, rec.Body)
	rec.Attempts++
	rec.UpdatedAt = now
	if sendErr == nil {
		rec.Status = DeliveryStatusSent
		sentAt := now
		rec.SentAt = &sentAt
		rec.NextRetryAt = nil
		rec.LastError = ""
	} else {
		rec.Status = DeliveryStatusFailed
		rec.LastError = SanitizeErrorText(sendErr.Error(), 240)
		if rec.Attempts < d.maxAttempts() {
			next := now.Add(d.backoffForAttempt(rec.Attempts))
			rec.NextRetryAt = &next
		} else {
			rec.NextRetryAt = nil
		}
	}
	return d.store.UpdateDelivery(ctx, rec)
}
