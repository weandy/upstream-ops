package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/storage"
)

// Dispatcher 把单条事件 fan-out 到所有启用的通知渠道，并按 Policy 做去抖。
type Dispatcher struct {
	repo     *storage.Notifications
	cipher   *crypto.Cipher
	log      *slog.Logger
	mu       sync.RWMutex
	policy   Policy
	proxy    config.ProxyConfig
	cooldown CooldownStore
}

// NewDispatcher 用 *storage.Notifications 作为 CooldownStore 的具体实现，
// 跨重启的冷却记录持久化在 notification_cooldowns 表里。
//
// 如果上层需要注入 stub（比如单测），可以用 NewDispatcherWithCooldown。
func NewDispatcher(repo *storage.Notifications, cipher *crypto.Cipher, log *slog.Logger, policy Policy) *Dispatcher {
	return NewDispatcherWithCooldown(repo, cipher, log, policy, repo)
}

func NewDispatcherWithCooldown(repo *storage.Notifications, cipher *crypto.Cipher, log *slog.Logger, policy Policy, cooldown CooldownStore) *Dispatcher {
	if policy.SendMaxAttempts <= 0 {
		policy.SendMaxAttempts = 1
	}
	return &Dispatcher{
		repo:     repo,
		cipher:   cipher,
		log:      log,
		policy:   policy,
		cooldown: cooldown,
	}
}

// Policy 返回当前策略，便于调用方做条件分支（如是否走批量路径）。
func (d *Dispatcher) Policy() Policy {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.policy
}

func (d *Dispatcher) UpdatePolicy(policy Policy) {
	if policy.SendMaxAttempts <= 0 {
		policy.SendMaxAttempts = 1
	}
	d.mu.Lock()
	d.policy = policy
	d.mu.Unlock()
}

func (d *Dispatcher) UpdateProxyConfig(cfg config.ProxyConfig) {
	d.mu.Lock()
	d.proxy = cfg
	d.mu.Unlock()
}

func (d *Dispatcher) proxyURL() (string, error) {
	d.mu.RLock()
	cfg := d.proxy
	d.mu.RUnlock()
	return cfg.ActiveURL()
}

// Send 把消息发送到一个具体的渠道（用于"测试发送"按钮）。
// 不走 Policy 过滤 / 不走重试——测试场景要求快速反馈，失败立刻显示出来。
func (d *Dispatcher) Send(ctx context.Context, ch *storage.NotificationChannel, msg Message) error {
	if ch == nil {
		return errors.New("notification channel is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if emptyNotification(msg) {
		return errors.New("notification message is empty")
	}
	msg = d.withNotificationPrefix(msg)
	n, err := d.buildNotifier(ch)
	if err == nil {
		err = n.Send(ctx, msg)
	}
	d.logResult(ch.ID, msg, err)
	return err
}

// ListEnabledChannels 列出全部启用的通知渠道（供 siteops 专用直投按显式订阅筛选）。
func (d *Dispatcher) ListEnabledChannels() ([]storage.NotificationChannel, error) {
	if d == nil || d.repo == nil {
		return nil, errors.New("notification repository is not configured")
	}
	return d.repo.ListEnabledChannels()
}

// SendDirect 向单个已启用通知渠道直接发送一条消息（供 siteops 告警/日报专用）。
// 不走 fanout、不写 notification_logs 与 notification_cooldowns，也不做阻塞重试。
func (d *Dispatcher) SendDirect(ctx context.Context, channelID uint, subject, body string) error {
	if d == nil || d.repo == nil {
		return errors.New("notification repository is not configured")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ch, err := d.repo.FindChannel(channelID)
	if err != nil {
		return fmt.Errorf("find notification channel %d: %w", channelID, err)
	}
	if !ch.Enabled {
		return fmt.Errorf("notification channel %d (%s) is disabled", ch.ID, ch.Name)
	}
	msg := Message{Subject: subject, Body: body}
	if emptyNotification(msg) {
		return errors.New("notification message is empty")
	}
	n, err := d.buildNotifier(ch)
	if err != nil {
		return err
	}
	if err := n.Send(ctx, d.withNotificationPrefix(msg)); err != nil {
		return fmt.Errorf("send via %s: %w", ch.Name, err)
	}
	return nil
}

// Dispatch 按事件类型广播到所有启用的通知渠道，返回累计错误（部分失败也会写日志）。
//
// 订阅过滤：渠道配置 Subscriptions 非空时，必须有任意一条订阅命中 msg 才发送；
// 空订阅列表（""/null/[]）视为"订阅一切"，向后兼容已有通知渠道。
//
// 去抖：balance_low 同渠道在 BalanceLowCooldown 内不重复推送，状态在数据库里持久化。
// 失败：按 SendMaxAttempts 进行指数退避重试。
func (d *Dispatcher) Dispatch(ctx context.Context, msg Message) error {
	if emptyNotification(msg) {
		return nil
	}
	return d.fanout(ctx, msg)
}

// DispatchRateNotificationBatch 将一轮全渠道扫描的变化按通知渠道订阅过滤后，各发送一条汇总消息。
func (d *Dispatcher) DispatchRateNotificationBatch(ctx context.Context, batch RateNotificationBatch) error {
	if batch.Empty() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	channels, err := d.ListEnabledChannels()
	if err != nil || len(channels) == 0 {
		return err
	}
	var errs []error
	minChangePct := d.Policy().MinChangePct
	for i := range channels {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		ch := channels[i]
		subs, err := ParseSubscriptions(ch.Subscriptions)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid subscriptions for notification channel %d: %w", ch.ID, err))
			continue
		}
		filtered := filterRateNotificationBatch(batch, subs, minChangePct)
		if filtered.Empty() {
			continue
		}
		if err := d.sendOne(ctx, &ch, BuildRateNotificationBatchMessage(filtered)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func filterRateNotificationBatch(batch RateNotificationBatch, subs []Subscription, minChangePct float64) RateNotificationBatch {
	filter := func(items []ChannelRateChange, event storage.NotificationEvent, applyThreshold bool) []ChannelRateChange {
		out := make([]ChannelRateChange, 0, len(items))
		for _, item := range items {
			if applyThreshold && !item.Change.ChangePctAbove(minChangePct) {
				continue
			}
			if len(subs) > 0 && !matchesRateBatchSubscription(subs, event, item) {
				continue
			}
			out = append(out, item)
		}
		return out
	}
	return RateNotificationBatch{
		Changed: filter(batch.Changed, storage.EventRateChanged, true),
		Added:   filter(batch.Added, storage.EventRateAdded, false),
		Removed: filter(batch.Removed, storage.EventRateRemoved, false),
	}
}

func matchesRateBatchSubscription(subs []Subscription, event storage.NotificationEvent, item ChannelRateChange) bool {
	msg := Message{Event: event, ChannelID: item.ChannelID, ModelName: item.Change.GroupName}
	if AnyMatch(subs, msg) {
		return true
	}
	if event == storage.EventRateAdded || event == storage.EventRateRemoved {
		msg.Event = storage.EventRateStructureChanged
		return AnyMatch(subs, msg)
	}
	return false
}

// suppress 判断是否要按 cooldown 跳过本次发送。
func (d *Dispatcher) suppress(msg Message) bool {
	policy := d.Policy()
	if msg.ChannelID == 0 {
		return false
	}

	cooldown := time.Duration(0)
	switch msg.Event {
	case storage.EventBalanceLow:
		cooldown = policy.BalanceLowCooldown
	case storage.EventSubscriptionDailyLow, storage.EventSubscriptionWeeklyLow, storage.EventSubscriptionMonthlyLow, storage.EventSubscriptionExpiring:
		cooldown = policy.SubscriptionAlertCooldown
	case storage.EventProbeDown, storage.EventIntelligenceSuspected, storage.EventIntelligenceError:
		cooldown = policy.IntelligenceAlertCooldown
	default:
		return false
	}
	if cooldown <= 0 || d.cooldown == nil {
		return false
	}
	ok, err := d.cooldown.TryClaimCooldown(msg.ChannelID, msg.Event, cooldown)
	if err != nil {
		if d.log != nil {
			d.log.Warn("cooldown lookup failed, sending anyway",
				"err", err, "channel_id", msg.ChannelID, "event", msg.Event)
		}
		return false
	}
	if !ok && d.log != nil {
		d.log.Debug("notification suppressed by cooldown",
			"event", msg.Event,
			"channel_id", msg.ChannelID,
			"cooldown", cooldown,
		)
	}
	return !ok
}

// fanout 找到匹配渠道后才占用事件冷却窗口。
func (d *Dispatcher) fanout(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	channels, err := d.ListEnabledChannels()
	if err != nil {
		return err
	}
	if len(channels) == 0 {
		return nil
	}
	var errs []error
	claimed := false
	for i := range channels {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		ch := channels[i]
		subs, err := ParseSubscriptions(ch.Subscriptions)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid subscriptions for notification channel %d: %w", ch.ID, err))
			continue
		}
		if len(subs) > 0 && !AnyMatch(subs, msg) {
			continue
		}
		if !claimed {
			if d.suppress(msg) {
				break
			}
			claimed = true
		}
		if err := d.sendOne(ctx, &ch, msg); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sendOne 给单个通知渠道发送一条消息，包含"解密配置 → 构造 Notifier → 重试发送 → 写日志"。
func (d *Dispatcher) sendOne(ctx context.Context, ch *storage.NotificationChannel, msg Message) error {
	msg = d.withNotificationPrefix(msg)
	n, err := d.buildNotifier(ch)
	if err != nil {
		d.logResult(ch.ID, msg, err)
		return err
	}
	sendErr := d.sendWithRetry(ctx, ch.Name, n, msg)
	d.logResult(ch.ID, msg, sendErr)
	if sendErr != nil {
		return fmt.Errorf("send via %s: %w", ch.Name, sendErr)
	}
	return nil
}

func (d *Dispatcher) buildNotifier(ch *storage.NotificationChannel) (Notifier, error) {
	if d == nil || d.cipher == nil {
		return nil, errors.New("notification cipher is not configured")
	}
	cfgJSON, err := d.cipher.Decrypt(ch.ConfigCipher)
	if err != nil {
		return nil, fmt.Errorf("decrypt %s: %w", ch.Name, err)
	}
	n, err := Build(ch, cfgJSON)
	if err != nil {
		return nil, fmt.Errorf("build %s: %w", ch.Name, err)
	}
	if err := d.applyProxy(ch, n); err != nil {
		return nil, fmt.Errorf("proxy %s: %w", ch.Name, err)
	}
	return n, nil
}

func (d *Dispatcher) applyProxy(ch *storage.NotificationChannel, n Notifier) error {
	if ch == nil || !ch.ProxyEnabled {
		return nil
	}
	proxyURL, err := d.proxyURL()
	if err != nil {
		return err
	}
	if proxyURL == "" {
		return nil
	}
	setter, ok := n.(ProxySetter)
	if !ok {
		return nil
	}
	setter.SetProxy(proxyURL)
	return nil
}

func (d *Dispatcher) withNotificationPrefix(msg Message) Message {
	prefix := d.Policy().NotificationPrefix
	if prefix == "" || strings.TrimSpace(msg.Subject) == "" {
		return msg
	}
	msg.Subject = prefix + msg.Subject
	return msg
}

func emptyNotification(msg Message) bool {
	return strings.TrimSpace(msg.Subject) == "" && strings.TrimSpace(msg.Body) == "" &&
		msg.Event == "" && len(msg.Extra) == 0
}

// sendWithRetry 指数退避重试发送。
//
// 重试策略：
//   - 最多 SendMaxAttempts 次（含首发）
//   - 退避 = 2^(attempt-1) * 1s，上限 30s（即 1s / 2s / 4s / 8s / 16s / 30s ...）
//   - ctx 被取消时立即返回，不再等待
//
// 注意：所有错误都会重试，包括 "Telegram 401 unauthorized" 这类永久错误。
// 单用户场景下，简单胜过复杂；如果反复重试相同 401，反正最多 SendMaxAttempts 次就停了。
func (d *Dispatcher) sendWithRetry(ctx context.Context, channelName string, n Notifier, msg Message) error {
	maxAttempts := d.Policy().SendMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := n.Send(ctx, msg)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt == maxAttempts {
			break
		}
		delay := backoffDelay(attempt)
		if d.log != nil {
			d.log.Warn("notify send failed, will retry",
				"channel", channelName,
				"attempt", attempt,
				"max_attempts", maxAttempts,
				"retry_in", delay,
				"err", err,
			)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return lastErr
}

// backoffDelay 指数退避：第 1 次重试等 1s，第 2 次等 2s，第 3 次等 4s …
// 上限 30s 避免重试链拉得过长。
func backoffDelay(attempt int) time.Duration {
	const maxDelay = 30 * time.Second
	if attempt >= 6 {
		return maxDelay
	}
	return time.Duration(1<<uint(max(attempt-1, 0))) * time.Second
}

func (d *Dispatcher) logResult(channelID uint, msg Message, sendErr error) {
	if d == nil || d.repo == nil {
		return
	}
	log := &storage.NotificationLog{
		ChannelID:         channelID,
		UpstreamChannelID: msg.ChannelID,
		Event:             msg.Event,
		Subject:           msg.Subject,
		Body:              msg.Body,
		Success:           sendErr == nil,
	}
	if sendErr != nil {
		log.ErrorMessage = sendErr.Error()
	}
	if err := d.repo.AppendLog(log); err != nil && d.log != nil {
		d.log.Warn("append notification log", "err", err)
	}
}
