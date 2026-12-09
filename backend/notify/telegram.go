package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/go-resty/resty/v2"
)

func init() {
	Register(storage.NotifyTelegram, func(raw string) (Notifier, error) { return newTelegram(raw) })
}

type telegramConfig struct {
	BotToken string `json:"bot_token"`
	ChatID   string `json:"chat_id"`
}

type telegram struct {
	cfg  telegramConfig
	http *resty.Client
}

var telegramTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_:-]+$`)

func newTelegram(raw string) (*telegram, error) {
	var cfg telegramConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	if containsControl(cfg.BotToken) || containsControl(cfg.ChatID) {
		return nil, errors.New("telegram bot_token or chat_id contains control characters")
	}
	cfg.BotToken = strings.TrimSpace(cfg.BotToken)
	cfg.ChatID = strings.TrimSpace(cfg.ChatID)
	if !telegramTokenPattern.MatchString(cfg.BotToken) || cfg.ChatID == "" ||
		strings.ContainsFunc(cfg.ChatID, func(r rune) bool { return r <= ' ' }) {
		return nil, errors.New("telegram requires a valid bot_token and chat_id")
	}
	return &telegram{cfg: cfg, http: newNotifyHTTP()}, nil
}

func (t *telegram) Type() storage.NotificationChannelType { return storage.NotifyTelegram }

func (t *telegram) SetProxy(proxyURL string) {
	if proxyURL != "" {
		t.http.SetProxy(proxyURL)
	}
}

func (t *telegram) Send(ctx context.Context, msg Message) error {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", t.cfg.BotToken)
	text := html.EscapeString(msg.Body)
	if msg.Subject != "" {
		text = "<b>" + html.EscapeString(msg.Subject) + "</b>\n" + text
	}
	resp, err := t.http.R().
		SetContext(ctx).
		SetBody(map[string]any{
			"chat_id":    t.cfg.ChatID,
			"text":       text,
			"parse_mode": "HTML",
		}).
		Post(url)
	if err != nil {
		return notifyHTTPError("telegram", resp, err)
	}
	var result struct {
		OK          *bool  `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(resp.Body(), &result); err != nil || result.OK == nil {
		if !resp.IsSuccess() {
			return notifyStatusError("telegram", resp, "")
		}
		return errors.New("telegram returned an invalid response")
	}
	if !*result.OK || !resp.IsSuccess() {
		detail := notifyResponseDetail(result.Description, t.cfg.BotToken, url)
		if detail == "" {
			detail = "ok=false"
		}
		return notifyStatusError("telegram", resp, detail)
	}
	return nil
}
