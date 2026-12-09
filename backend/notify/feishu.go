package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/go-resty/resty/v2"
)

func init() {
	Register(storage.NotifyFeishu, func(raw string) (Notifier, error) { return newFeishu(raw) })
}

type feishuConfig struct {
	WebhookURL string `json:"webhook_url"`
	Secret     string `json:"secret,omitempty"`
}

type feishu struct {
	cfg  feishuConfig
	http *resty.Client
}

func newFeishu(raw string) (*feishu, error) {
	var cfg feishuConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	u, err := parseNotifyURL(cfg.WebhookURL)
	if err != nil {
		return nil, fmt.Errorf("feishu webhook_url: %w", err)
	}
	if containsControl(cfg.Secret) {
		return nil, errors.New("invalid feishu secret")
	}
	cfg.WebhookURL = u.String()
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	return &feishu{cfg: cfg, http: newNotifyHTTP()}, nil
}

func (f *feishu) Type() storage.NotificationChannelType { return storage.NotifyFeishu }

func (f *feishu) SetProxy(proxyURL string) {
	if proxyURL != "" {
		f.http.SetProxy(proxyURL)
	}
}

func (f *feishu) Send(ctx context.Context, msg Message) error {
	endpoint, _ := parseNotifyURL(f.cfg.WebhookURL)
	secrets := append(notifyURLSecrets(endpoint), f.cfg.Secret)
	body := map[string]any{
		"msg_type": "text",
		"content": map[string]string{
			"text": msg.Subject + "\n" + msg.Body,
		},
	}
	if f.cfg.Secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		sign := feishuSignature(ts, f.cfg.Secret)
		body["timestamp"] = ts
		body["sign"] = sign
		secrets = append(secrets, sign)
	}
	resp, err := f.http.R().
		SetContext(ctx).
		SetBody(body).
		Post(f.cfg.WebhookURL)
	if err != nil {
		return notifyHTTPError("feishu", resp, err)
	}
	var result struct {
		Code          *int   `json:"code"`
		Message       string `json:"msg"`
		StatusCode    *int   `json:"StatusCode"`
		StatusMessage string `json:"StatusMessage"`
	}
	if err := json.Unmarshal(resp.Body(), &result); err != nil || result.Code == nil && result.StatusCode == nil {
		if !resp.IsSuccess() {
			return notifyStatusError("feishu", resp, "")
		}
		return errors.New("feishu returned an invalid response")
	}
	if result.Code != nil && *result.Code != 0 {
		return notifyStatusError("feishu", resp, fmt.Sprintf("code %d %s", *result.Code, notifyResponseDetail(result.Message, secrets...)))
	}
	if result.StatusCode != nil && *result.StatusCode != 0 {
		return notifyStatusError("feishu", resp, fmt.Sprintf("StatusCode %d %s", *result.StatusCode, notifyResponseDetail(result.StatusMessage, secrets...)))
	}
	if !resp.IsSuccess() {
		return notifyStatusError("feishu", resp, "")
	}
	return nil
}

func feishuSignature(timestamp, secret string) string {
	mac := hmac.New(sha256.New, []byte(timestamp+"\n"+secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
