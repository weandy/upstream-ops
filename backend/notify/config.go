package notify

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/bejix/upstream-ops/backend/storage"
)

// MergeConfig merges known fields from an edit and validates the resulting configuration.
// Existing configuration is applicable only when the channel type is unchanged.
func MergeConfig(kind storage.NotificationChannelType, existing, patch string) (string, error) {
	if kind == storage.NotifyEmail {
		return MergeEmailConfig(existing, patch)
	}
	switch kind {
	case storage.NotifyTelegram, storage.NotifyWebhook, storage.NotifyWecom, storage.NotifyDingTalk, storage.NotifyFeishu, storage.NotifyServerChan3:
	default:
		return "", errors.New("unsupported notification channel type")
	}
	old, fields, err := configFields(existing, patch, "bot_token", "sendkey", "url", "webhook_url", "secret")
	if err != nil {
		return "", err
	}
	switch kind {
	case storage.NotifyWebhook:
		if configTargetChanged(old["url"], fields["url"], false) && len(fields["headers"]) == 0 {
			delete(old, "headers")
		}
	case storage.NotifyDingTalk, storage.NotifyFeishu:
		if configTargetChanged(old["webhook_url"], fields["webhook_url"], false) && len(fields["secret"]) == 0 {
			delete(old, "secret")
		}
	case storage.NotifyServerChan3:
		if configTargetChanged(old["uid"], fields["uid"], true) && len(fields["sendkey"]) == 0 {
			delete(old, "sendkey")
		}
	}
	for key, value := range fields {
		old[key] = value
	}
	merged, err := json.Marshal(old)
	if err != nil {
		return "", err
	}
	n, err := Build(&storage.NotificationChannel{Type: kind}, string(merged))
	if err != nil {
		return "", err
	}
	normalized, err := json.Marshal(notifierConfig(n))
	return string(normalized), err
}

func configFields(existing, patch string, preserveBlank ...string) (old, fields map[string]json.RawMessage, err error) {
	// Legacy invalid configuration can be repaired by replacing it.
	old, _ = decodeConfigFields(existing)
	if old == nil {
		old = make(map[string]json.RawMessage)
	}
	fields, err = decodeConfigFields(patch)
	if err != nil {
		return nil, nil, err
	}
	for key, value := range fields {
		if string(value) == "null" || slices.Contains(preserveBlank, key) && blankConfigValue(value) {
			delete(fields, key)
		}
	}
	return old, fields, nil
}

func decodeConfigFields(raw string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil || fields == nil {
		return nil, errors.New("notification config must be a JSON object")
	}
	out := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		key = strings.ToLower(key)
		if _, exists := out[key]; exists {
			return nil, errors.New("duplicate notification config field")
		}
		out[key] = value
	}
	return out, nil
}

func blankConfigValue(raw json.RawMessage) bool {
	var value string
	return json.Unmarshal(raw, &value) == nil && !containsControl(value) && strings.TrimSpace(value) == ""
}

func configTargetChanged(saved, patch json.RawMessage, ignoreCase bool) bool {
	if len(patch) == 0 {
		return false
	}
	var previous, next string
	_ = json.Unmarshal(saved, &previous)
	_ = json.Unmarshal(patch, &next)
	previous, next = strings.TrimSpace(previous), strings.TrimSpace(next)
	if ignoreCase {
		return !strings.EqualFold(previous, next)
	}
	return previous != next
}

func notifierConfig(n Notifier) any {
	switch n := n.(type) {
	case *telegram:
		return n.cfg
	case *wecom:
		return n.cfg
	case *dingTalk:
		return n.cfg
	case *feishu:
		return n.cfg
	case *webhook:
		return n.cfg
	case *serverChan3:
		return n.cfg
	}
	return nil
}

// ConfigPreview exposes only fields explicitly supported by the editor.
func ConfigPreview(kind storage.NotificationChannelType, raw string) (any, error) {
	if kind == storage.NotifyEmail {
		return ParseEmailConfigPreview(raw)
	}
	n, err := Build(&storage.NotificationChannel{Type: kind}, raw)
	if err != nil {
		return nil, err
	}
	switch cfg := notifierConfig(n).(type) {
	case telegramConfig:
		return map[string]any{"chat_id": cfg.ChatID, "has_bot_token": cfg.BotToken != ""}, nil
	case wecomConfig:
		return botWebhookPreview(cfg.WebhookURL, ""), nil
	case dingTalkConfig:
		return botWebhookPreview(cfg.WebhookURL, cfg.Secret), nil
	case feishuConfig:
		return botWebhookPreview(cfg.WebhookURL, cfg.Secret), nil
	case webhookConfig:
		u, _ := parseNotifyURL(cfg.URL)
		keys := make([]string, 0, len(cfg.Headers))
		for key := range cfg.Headers {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		return map[string]any{
			"has_url": cfg.URL != "", "url_host": u.Host, "method": cfg.Method,
			"has_headers": len(keys) != 0, "header_keys": keys,
		}, nil
	case serverChan3Config:
		return map[string]any{"uid": cfg.UID, "has_sendkey": cfg.SendKey != ""}, nil
	}
	return nil, errors.New("unsupported notification channel type")
}

func botWebhookPreview(raw, secret string) map[string]any {
	u, _ := parseNotifyURL(raw)
	return map[string]any{
		"has_webhook_url": raw != "", "webhook_host": u.Host, "has_secret": secret != "",
	}
}
