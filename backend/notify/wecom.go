package notify

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/go-resty/resty/v2"
)

func init() {
	Register(storage.NotifyWecom, func(raw string) (Notifier, error) { return newWecom(raw) })
}

type wecomConfig struct {
	WebhookURL string `json:"webhook_url"`
}

type wecom struct {
	cfg  wecomConfig
	http *resty.Client
}

func newWecom(raw string) (*wecom, error) {
	var cfg wecomConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	u, err := parseNotifyURL(cfg.WebhookURL)
	if err != nil {
		return nil, fmt.Errorf("wecom webhook_url: %w", err)
	}
	cfg.WebhookURL = u.String()
	return &wecom{cfg: cfg, http: newNotifyHTTP()}, nil
}

func (w *wecom) Type() storage.NotificationChannelType { return storage.NotifyWecom }

func (w *wecom) SetProxy(proxyURL string) {
	if proxyURL != "" {
		w.http.SetProxy(proxyURL)
	}
}

func (w *wecom) Send(ctx context.Context, msg Message) error {
	resp, err := w.http.R().
		SetContext(ctx).
		SetBody(map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"content": "**" + msg.Subject + "**\n" + msg.Body,
			},
		}).
		Post(w.cfg.WebhookURL)
	if err != nil {
		return notifyHTTPError("wecom", resp, err)
	}
	u, _ := parseNotifyURL(w.cfg.WebhookURL)
	return notifyCodeResponse("wecom", resp, notifyURLSecrets(u)...)
}
