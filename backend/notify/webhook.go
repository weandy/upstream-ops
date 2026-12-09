package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/go-resty/resty/v2"
	"golang.org/x/net/http/httpguts"
)

func init() {
	Register(storage.NotifyWebhook, func(raw string) (Notifier, error) { return newWebhook(raw) })
}

type webhookConfig struct {
	URL     string            `json:"url"`
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type webhook struct {
	cfg  webhookConfig
	http *resty.Client
}

func newWebhook(raw string) (*webhook, error) {
	var cfg webhookConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	u, err := parseNotifyURL(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("webhook url: %w", err)
	}
	cfg.URL = u.String()
	cfg.Method = strings.ToUpper(strings.TrimSpace(cfg.Method))
	if cfg.Method == "" {
		cfg.Method = http.MethodPost
	}
	if !validNotifyMethod(cfg.Method) {
		return nil, errors.New("unsupported webhook method")
	}
	headers := make(map[string]string, len(cfg.Headers))
	for key, value := range cfg.Headers {
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, errors.New("invalid webhook header")
		}
		key = textproto.CanonicalMIMEHeaderKey(key)
		if _, exists := headers[key]; exists {
			return nil, errors.New("duplicate webhook header")
		}
		headers[key] = value
	}
	cfg.Headers = headers
	return &webhook{cfg: cfg, http: newNotifyHTTP()}, nil
}

func (w *webhook) Type() storage.NotificationChannelType { return storage.NotifyWebhook }

func (w *webhook) SetProxy(proxyURL string) {
	if proxyURL != "" {
		w.http.SetProxy(proxyURL)
	}
}

func (w *webhook) Send(ctx context.Context, msg Message) error {
	req := w.http.R().SetContext(ctx)
	if w.cfg.Method != http.MethodGet && w.cfg.Method != http.MethodHead {
		req.SetHeader("Content-Type", "application/json").SetBody(map[string]any{
			"event":   msg.Event,
			"subject": msg.Subject,
			"body":    msg.Body,
			"extra":   msg.Extra,
		})
	}
	for k, v := range w.cfg.Headers {
		req.SetHeader(k, v)
	}
	resp, err := req.Execute(w.cfg.Method, w.cfg.URL)
	if err != nil {
		return notifyHTTPError("webhook", resp, err)
	}
	if !resp.IsSuccess() {
		u, _ := parseNotifyURL(w.cfg.URL)
		secrets := notifyURLSecrets(u)
		for _, value := range w.cfg.Headers {
			secrets = append(secrets, value)
			if _, credential, ok := strings.Cut(value, " "); ok {
				secrets = append(secrets, credential)
			}
		}
		return notifyStatusError("webhook", resp, notifyResponseDetail(string(resp.Body()), secrets...))
	}
	return nil
}
