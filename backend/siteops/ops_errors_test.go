package siteops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/storage"
)

func TestParseOpsErrorsPageAndDetail(t *testing.T) {
	listPayload := []byte(`{
		"code": 0,
		"message": "success",
		"data": {
			"items": [
				{
					"id": 8842,
					"created_at": "2026-12-14T14:20:00Z",
					"phase": "upstream",
					"type": "upstream_error",
					"error_owner": "provider",
					"error_source": "upstream_http",
					"severity": "error",
					"status_code": 503,
					"platform": "openai",
					"model": "gpt-6.2-sol",
					"requested_model": "gpt-6.2-sol",
					"upstream_model": "gpt-6.2-sol",
					"resolved": false,
					"request_id": "req_abc123",
					"message": "overloaded_error: upstream temporarily busy",
					"user_id": 22,
					"user_email": "alice@example.com",
					"api_key_id": 49,
					"api_key_name": "main-key",
					"account_id": 12,
					"account_name": "codex-03",
					"group_id": 3,
					"group_name": "codex-pro",
					"stream": true
				}
			],
			"total": 1,
			"page": 1,
			"page_size": 20,
			"pages": 1
		}
	}`)
	page, err := ParseOpsErrorsPage(listPayload)
	if err != nil {
		t.Fatalf("ParseOpsErrorsPage failed: %v", err)
	}
	if page.Total != 1 || page.Page != 1 || page.PageSize != 20 || len(page.Items) != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	item := page.Items[0]
	if item.ID != 8842 || item.StatusCode != 503 || item.AccountName != "codex-03" || item.GroupName != "codex-pro" || item.UserEmail != "alice@example.com" {
		t.Fatalf("unexpected item: %+v", item)
	}

	detailPayload := []byte(`{
		"code": 0,
		"message": "success",
		"data": {
			"id": 8842,
			"created_at": "2026-12-14T14:20:00Z",
			"phase": "upstream",
			"type": "upstream_error",
			"status_code": 503,
			"upstream_status_code": 503,
			"platform": "openai",
			"model": "gpt-6.2-sol",
			"account_id": 12,
			"account_name": "codex-03",
			"message": "overloaded_error",
			"error_body": "{\"error\":{\"type\":\"overloaded_error\"}}",
			"upstream_error_message": "server overloaded",
			"upstream_error_detail": "{\"detail\":\"retry later\"}",
			"upstream_errors": "[{\"status\":503,\"account_id\":12}]",
			"auth_latency_ms": 4,
			"routing_latency_ms": 9,
			"upstream_latency_ms": 1420,
			"response_latency_ms": 1440,
			"time_to_first_token_ms": 0
		}
	}`)
	detail, err := ParseOpsErrorDetail(detailPayload)
	if err != nil {
		t.Fatalf("ParseOpsErrorDetail failed: %v", err)
	}
	if detail.ID != 8842 || detail.UpstreamStatusCode == nil || *detail.UpstreamStatusCode != 503 ||
		detail.UpstreamLatencyMs == nil || *detail.UpstreamLatencyMs != 1420 ||
		!strings.Contains(detail.ErrorBody, "overloaded_error") {
		t.Fatalf("unexpected detail: %+v", detail)
	}
}

func TestClientFetchOpsErrorsAndDetail(t *testing.T) {
	var seenPath, seenQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/8842") {
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":8842,"status_code":503,"message":"boom","error_body":"raw-body"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"id":8842,"status_code":503,"account_id":12,"account_name":"acc-12","message":"boom"}],"total":1,"page":2,"page_size":50,"pages":1}}`))
	}))
	defer srv.Close()

	siteCfg := config.SiteOpsConfig{AllowLoopback: true}
	c := NewClient(siteCfg, config.ProxyConfig{}, config.UpstreamConfig{}, nil, nil)
	target := TargetEndpoint{InstanceID: 1, BaseURL: srv.URL, APIKey: "sk-admin", Generation: 1, CredGen: 1}

	gid := int64(3)
	aid := int64(12)
	page, _, err := c.FetchOpsErrors(context.Background(), target, OpsErrorsQuery{
		Scope:       OpsErrorScopeUpstream,
		TimeRange:   "today",
		View:        "errors",
		Platform:    "openai",
		GroupID:     &gid,
		AccountID:   &aid,
		StatusCodes: "503, 502",
		Resolved:    "false",
		Query:       "overloaded",
		Page:        2,
		PageSize:    50,
	})
	if err != nil {
		t.Fatalf("FetchOpsErrors failed: %v", err)
	}
	if seenPath != "/api/v1/admin/ops/upstream-errors" {
		t.Fatalf("path = %q", seenPath)
	}
	for _, want := range []string{"start_time=", "end_time=", "view=errors", "platform=openai", "group_id=3", "account_id=12", "status_codes=503%2C502", "resolved=false", "q=overloaded", "page=2", "page_size=50"} {
		if !strings.Contains(seenQuery, want) {
			t.Fatalf("query = %q, want %q", seenQuery, want)
		}
	}
	if page.Total != 1 || page.Scope != OpsErrorScopeUpstream {
		t.Fatalf("unexpected page: %+v", page)
	}

	// request scope 走 /request-errors
	_, _, err = c.FetchOpsErrors(context.Background(), target, OpsErrorsQuery{Scope: OpsErrorScopeRequest, TimeRange: "6h"})
	if err != nil {
		t.Fatalf("request scope failed: %v", err)
	}
	if seenPath != "/api/v1/admin/ops/request-errors" || !strings.Contains(seenQuery, "time_range=6h") {
		t.Fatalf("request scope path=%q query=%q", seenPath, seenQuery)
	}

	// 非法 status_codes 被拦截
	if _, _, err := c.FetchOpsErrors(context.Background(), target, OpsErrorsQuery{StatusCodes: "503;drop"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid status_codes, got %v", err)
	}

	// 单条详情
	detail, _, err := c.FetchOpsErrorDetail(context.Background(), target, OpsErrorScopeUpstream, 8842)
	if err != nil {
		t.Fatalf("FetchOpsErrorDetail failed: %v", err)
	}
	if seenPath != "/api/v1/admin/ops/upstream-errors/8842" || detail.ID != 8842 {
		t.Fatalf("detail path=%q detail=%+v", seenPath, detail)
	}
}

func TestBuildUpstreamErrorAttributionAndAlertFormat(t *testing.T) {
	acc12, acc8 := int64(12), int64(8)
	items := []OpsErrorItem{
		{ID: 1, StatusCode: 503, AccountID: &acc12, AccountName: "codex-03", Model: "gpt-6.2-sol", Message: "overloaded_error: busy"},
		{ID: 2, StatusCode: 503, AccountID: &acc12, AccountName: "codex-03", Model: "gpt-6.2-sol", Message: "overloaded_error: busy"},
		{ID: 3, StatusCode: 503, AccountID: &acc12, AccountName: "codex-03", Model: "gpt-6.2-sol", Message: "overloaded_error: busy"},
		{ID: 4, StatusCode: 503, AccountID: &acc8, AccountName: "pool-a", Model: "gpt-6.2-sol", Message: "overloaded_error: busy"},
		{ID: 5, StatusCode: 502, AccountID: &acc8, AccountName: "pool-a", Model: "claude-sonnet-4", Message: "bad gateway"},
		{ID: 6, StatusCode: 502, AccountID: &acc8, AccountName: "pool-a", Model: "claude-sonnet-4", Message: "bad gateway"},
	}
	attr := BuildUpstreamErrorAttribution(items)
	if attr == nil || attr.SampleCount != 6 {
		t.Fatalf("unexpected attribution: %+v", attr)
	}
	if len(attr.TopStatuses) != 2 || attr.TopStatuses[0].Label != "503" || attr.TopStatuses[0].Count != 4 {
		t.Fatalf("unexpected top statuses: %+v", attr.TopStatuses)
	}
	if len(attr.TopAccounts) != 2 || attr.TopAccounts[0].Count != 3 || !strings.Contains(attr.TopAccounts[0].Label, "codex-03") {
		t.Fatalf("unexpected top accounts: %+v", attr.TopAccounts)
	}
	for _, want := range []string{"503×4", "502×2", "codex-03(#12)×3", "pool-a(#8)×3", "overloaded_error: busy"} {
		if !strings.Contains(attr.SummaryLine, want) {
			t.Fatalf("SummaryLine = %q, want %q", attr.SummaryLine, want)
		}
	}

	// 验证告警文案自动展示归因行
	detailRaw, _ := json.Marshal(map[string]any{
		"req_total_1h":               1000,
		"upstream_error_rate_pct_1h": 6.5,
		"attribution_summary":        attr.SummaryLine,
	})
	tr := EventTransition{
		Kind:              DeliveryKindAlert,
		NewlyTransitioned: true,
		Event: storage.SiteOpsEvent{
			InstanceID:      1,
			Severity:        SeverityWarning,
			RuleKey:         RuleSLADegraded,
			ResourceKey:     "site",
			Title:           "站点 1h SLA 降级或上游错误率偏高",
			Summary:         "上游错误率=6.50%（阈值 5.00%），1h 有效样本 1000",
			DetailJSON:      string(detailRaw),
			ConsecutiveHits: 2,
			FiredAt:         time.Date(2026, 12, 14, 14, 20, 0, 0, time.UTC),
		},
	}
	_, body := FormatTransitionMessage(storage.SiteOpsInstance{ID: 1, Name: "主站"}, tr)
	if !strings.Contains(body, "归因："+attr.SummaryLine) {
		t.Fatalf("expected attribution line in alert body, got:\n%s", body)
	}
}

func TestEnrichSLADegradedTransitionsWithUpstreamErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"id":1,"status_code":503,"account_id":12,"account_name":"codex-03","model":"gpt-6.2-sol","message":"overloaded_error"}],"total":1,"page":1,"page_size":30,"pages":1}}`))
	}))
	defer srv.Close()

	cipher, err := crypto.NewCipher("ops-errors-test-secret-32-bytes!!")
	if err != nil {
		t.Fatal(err)
	}
	keyCipher, err := cipher.Encrypt("sk-admin")
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(config.SiteOpsConfig{AllowLoopback: true}, config.ProxyConfig{}, config.UpstreamConfig{}, nil, nil)
	poller := &Poller{
		deps: PollerDeps{
			Client:    client,
			Validator: NewOutboundGuard(true, nil, nil),
			Cipher:    cipher,
		},
	}
	worker := &instanceWorker{
		poller: poller,
		instance: storage.SiteOpsInstance{
			ID:           1,
			Name:         "主站",
			BaseURL:      srv.URL,
			APIKeyCipher: keyCipher,
			Generation:   1,
			CredGen:      1,
		},
	}

	transitions := []EventTransition{
		{
			Kind:              DeliveryKindAlert,
			NewlyTransitioned: true,
			Event: storage.SiteOpsEvent{
				InstanceID:      1,
				RuleKey:         RuleSLADegraded,
				ResourceKey:     "site",
				Severity:        SeverityWarning,
				Title:           "站点 1h SLA 降级或上游错误率偏高",
				Summary:         "上游错误率=6.50%（阈值 5.00%），1h 有效样本 200",
				DetailJSON:      `{"req_total_1h":200}`,
				ConsecutiveHits: 2,
				FiredAt:         time.Now().UTC(),
			},
		},
	}
	worker.enrichSLADegradedTransitions(context.Background(), transitions)
	_, body := FormatTransitionMessage(worker.instance, transitions[0])
	for _, want := range []string{"归因：", "503×1", "codex-03(#12)×1", "overloaded_error"} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in enriched alert body, got:\n%s", want, body)
		}
	}
}

