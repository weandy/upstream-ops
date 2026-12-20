package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
)

type RechargeRateResult struct {
	Found        bool    `json:"found"`
	Rate         float64 `json:"rate"`
	SourceField  string  `json:"source_field"`
	RawUpdatedAt string  `json:"raw_updated_at"`
}

func validateTargetBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return errors.New("请填写有效的 HTTP 或 HTTPS 基础地址，不能包含凭据、查询参数或片段")
	}
	if addr, err := netip.ParseAddr(u.Hostname()); err == nil {
		addr = addr.Unmap()
		if addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
			return errors.New("不支持此目标地址")
		}
	}
	return nil
}

// FetchRechargeRate 只读取公开状态，禁止重定向，且不加载目标的密钥或自定义请求头。
func FetchRechargeRate(ctx context.Context, baseURL, proxyURL string) (RechargeRateResult, error) {
	var empty RechargeRateResult
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if err := validateTargetBaseURL(baseURL); err != nil {
		return empty, err
	}
	client, err := llmclient.New().HTTPClient(proxyURL, 8*time.Second)
	if err != nil {
		return empty, errors.New("代理配置无效")
	}
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/status", nil)
	if err != nil {
		return empty, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return empty, errors.New("无法连接上游状态接口")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, nil
	}
	const limit = 256 << 10
	if resp.ContentLength > limit {
		return empty, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return empty, err
	}
	var root map[string]any
	if json.Unmarshal(body, &root) != nil {
		return empty, nil
	}
	data, _ := root["data"].(map[string]any)
	for _, field := range []string{"payment_fx_rate_cny_per_usd", "price"} {
		for _, obj := range []map[string]any{data, root} {
			rate, err := strconv.ParseFloat(statusScalar(obj[field]), 64)
			if err != nil || !(rate > 0) || math.IsInf(rate, 0) || (field == "price" && rate >= 100) {
				continue
			}
			updatedAt := statusScalar(obj["payment_fx_rate_updated_at"])
			if updatedAt == "" {
				updatedAt = statusScalar(obj["updated_at"])
			}
			return RechargeRateResult{Found: true, Rate: rate, SourceField: field, RawUpdatedAt: updatedAt}, nil
		}
	}
	return empty, nil
}

func statusScalar(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (s *Service) DetectRechargeRate(ctx context.Context, targetID uint, baseURL string, proxyEnabled bool) (RechargeRateResult, error) {
	if targetID != 0 {
		target, err := s.GetTarget(targetID)
		if err != nil {
			return RechargeRateResult{}, err
		}
		baseURL, err = s.targetBaseURL(target)
		if err != nil {
			return RechargeRateResult{}, err
		}
		proxyEnabled = target.ProxyEnabled
	}
	proxyURL, err := s.currentProxyURL(proxyEnabled)
	if err != nil {
		return RechargeRateResult{}, err
	}
	return FetchRechargeRate(ctx, baseURL, proxyURL)
}

func (s *Service) refreshTargetRate(target *storage.ProbeTarget) {
	if target.RechargeRateMode != storage.RechargeRateAuto {
		return
	}
	baseURL, err := s.targetBaseURL(target)
	if err != nil {
		return
	}
	result, err := s.DetectRechargeRate(context.Background(), 0, baseURL, target.ProxyEnabled)
	if err == nil && result.Found {
		now := time.Now().UTC()
		target.RechargeRate = result.Rate
		target.RechargeRateSyncedAt = &now
	}
}

func (s *Service) runRechargeRateSync(ctx context.Context) {
	defer s.jobWG.Done()
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.syncRechargeRates(ctx)
		}
	}
}

func (s *Service) syncRechargeRates(ctx context.Context) {
	targets, err := s.Targets.ListAutoRechargeTargets()
	if err != nil {
		return
	}
	targets, err = s.resolveEffectiveTargets(targets)
	if err != nil {
		return
	}
	rates := make(map[string]RechargeRateResult)
	for _, target := range targets {
		if ctx.Err() != nil {
			return
		}
		baseURL, err := s.targetBaseURL(&target)
		if err != nil {
			continue
		}
		result, cached := rates[baseURL]
		if !cached {
			result, _ = s.DetectRechargeRate(ctx, 0, baseURL, target.ProxyEnabled)
			rates[baseURL] = result
		}
		if result.Found && result.Rate != target.RechargeRate {
			_ = s.Targets.SyncRechargeRate(target, result.Rate, time.Now().UTC())
		}
	}
}
