package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-resty/resty/v2"
)

func newNotifyHTTP() *resty.Client {
	return resty.New().SetTimeout(30 * time.Second).
		SetResponseBodyLimit(64 << 10).
		SetRedirectPolicy(resty.RedirectPolicyFunc(func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}))
}

func containsControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

func parseNotifyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if containsControl(raw) || err != nil || u.Hostname() == "" ||
		(u.Scheme != "http" && u.Scheme != "https") || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("expected a valid http/https URL")
	}
	if strings.Contains(u.Hostname(), ":") || strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(u.Hostname())
		if err != nil || !ip.Is6() || !strings.HasPrefix(u.Host, "[") {
			return nil, errors.New("invalid IPv6 URL host")
		}
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil {
		return nil, errors.New("invalid URL query")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("invalid URL port")
		}
	}
	return u, nil
}

// HTTP transport errors include the full endpoint in *url.Error.
func notifyHTTPError(provider string, resp *resty.Response, err error) error {
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		err = requestErr.Err
	}
	// Even the inner error can contain proxy URLs or redirect destinations.
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s request: %w", provider, context.Canceled)
	}
	if isNotifyTimeout(err) {
		return fmt.Errorf("%s request: %w", provider, context.DeadlineExceeded)
	}
	if errors.Is(err, resty.ErrResponseBodyTooLarge) {
		return notifyStatusError(provider, resp, "response body too large")
	}
	if resp != nil && resp.RawResponse != nil {
		return notifyStatusError(provider, resp, "invalid HTTP response")
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return fmt.Errorf("%s DNS lookup failed", provider)
	}
	return fmt.Errorf("%s request failed", provider)
}

func isNotifyTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

func notifyStatusError(provider string, resp *resty.Response, detail string) error {
	if detail == "" {
		return fmt.Errorf("%s returned HTTP %d", provider, resp.StatusCode())
	}
	return fmt.Errorf("%s returned HTTP %d: %s", provider, resp.StatusCode(), detail)
}

func notifyResponseDetail(detail string, secrets ...string) string {
	var forms []string
	for _, secret := range secrets {
		if secret != "" {
			forms = append(forms, secret, url.QueryEscape(secret), url.PathEscape(secret))
		}
	}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	replacements := make([]string, 0, 2*len(forms))
	for _, form := range forms {
		replacements = append(replacements, form, "[redacted]")
	}
	detail = strings.NewReplacer(replacements...).Replace(detail)
	detail = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, detail))
	for i := range detail {
		if i >= 240 {
			return detail[:i] + "…"
		}
	}
	return detail
}

// Paths and query values in notification URLs can carry credentials.
func notifyURLSecrets(u *url.URL) []string {
	secrets := []string{u.String(), u.Path}
	secrets = append(secrets, strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })...)
	for _, values := range u.Query() {
		secrets = append(secrets, values...)
	}
	if u.User != nil {
		password, _ := u.User.Password()
		secrets = append(secrets, u.User.Username(), password)
	}
	return secrets
}

func notifyCodeResponse(provider string, resp *resty.Response, secrets ...string) error {
	var result struct {
		Code    *int   `json:"errcode"`
		Message string `json:"errmsg"`
	}
	if err := json.Unmarshal(resp.Body(), &result); err != nil || result.Code == nil {
		if !resp.IsSuccess() {
			return notifyStatusError(provider, resp, "")
		}
		return fmt.Errorf("%s returned an invalid response", provider)
	}
	if *result.Code != 0 || !resp.IsSuccess() {
		detail := notifyResponseDetail(result.Message, secrets...)
		return notifyStatusError(provider, resp, fmt.Sprintf("errcode %d %s", *result.Code, detail))
	}
	return nil
}

func validNotifyMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}
