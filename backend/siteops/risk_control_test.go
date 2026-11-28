package siteops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
)

func TestClientRiskControlEndpoints(t *testing.T) {
	ctx := context.Background()
	var deletedHashBody string
	var updatedMode string
	var logsQuery string
	var testedPrompt string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != testAdminKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("If-None-Match") != "" {
			t.Errorf("risk-control request unexpectedly sent If-None-Match")
		}
		switch r.URL.Path {
		case adminPath + "/risk-control/status":
			fmt.Fprint(w, `{"code":0,"message":"success","data":{"engine":"typesafe","enabled":true,"risk_control_enabled":true,"mode":"pre_block","worker_count":4,"max_workers":8,"active_workers":1,"idle_workers":3,"queue_size":32768,"queue_length":12,"queue_usage_percent":0.04,"enqueued":100,"dropped":0,"processed":99,"errors":1,"pre_block_active":0,"pre_block_checked":50,"pre_block_allowed":48,"pre_block_blocked":2,"pre_block_errors":0,"pre_block_avg_latency_ms":120.5,"pre_block_api_key_active":0,"pre_block_api_key_available_count":2,"pre_block_api_key_total_calls":50,"pre_block_api_key_loads":[],"api_key_statuses":[{"index":0,"key_hash":"h1","masked":"sk-1***","status":"ok","last_error":"bad sk-secret-999","configured":true}],"flagged_hash_count":7}}`)
		case adminPath + "/risk-control/config":
			if r.Method == http.MethodPut {
				if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
					t.Errorf("PUT /config missing json content-type: %q", r.Header.Get("Content-Type"))
				}
				var payload UpdateRiskControlConfigInput
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatalf("decode PUT /config body: %v", err)
				}
				if payload.Mode != nil {
					updatedMode = *payload.Mode
				}
				fmt.Fprintf(w, `{"code":0,"data":{"enabled":true,"mode":%q,"engine":"typesafe","timeout_ms":3000,"sample_rate":100,"all_groups":true,"group_ids":[],"thresholds":{"sexual":0.65},"blocked_keywords":["spam"],"model_filter":{"type":"all","models":[]},"api_key_masks":["sk-***"],"api_key_statuses":[{"index":0,"key_hash":"h1","masked":"sk-***","status":"error","last_error":"api_key=sk-raw-leak"}]}}`, updatedMode)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"enabled":true,"mode":"observe","engine":"openai","timeout_ms":3000,"sample_rate":100,"all_groups":true,"group_ids":[],"thresholds":{"sexual":0.65},"blocked_keywords":[],"model_filter":{"type":"all","models":[]},"api_key_masks":[],"api_key_statuses":[]}}`)
		case adminPath + "/risk-control/api-keys/test":
			if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				t.Errorf("unexpected test request %s %q", r.Method, r.Header.Get("Content-Type"))
			}
			var payload RiskControlAPIKeyTestInput
			_ = json.NewDecoder(r.Body).Decode(&payload)
			testedPrompt = payload.Prompt
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"index":0,"key_hash":"h1","masked":"sk-***","status":"ok","last_error":"","configured":true}],"audit_result":{"flagged":true,"highest_category":"violence","highest_score":0.91,"composite_score":0.91,"category_scores":{"violence":0.91},"thresholds":{"violence":0.65}},"image_count":0}}`)
		case adminPath + "/risk-control/logs":
			logsQuery = r.URL.RawQuery
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"id":101,"request_id":"req-1","user_id":42,"user_email":"user@portal.example.com","endpoint":"/v1/messages","model":"claude-3-7-sonnet","action":"block","flagged":true,"highest_category":"violence","highest_score":0.95,"input_excerpt":"sample prompt","input_hash":"hash-abc","error":"Bearer sk-leak-12345","violation_count":3,"auto_banned":true,"user_status":"disabled","created_at":"2026-07-01T10:00:00Z"}],"total":1,"page":2,"page_size":10,"pages":1}}`)
		case adminPath + "/risk-control/users/42/unban":
			if r.Method != http.MethodPost {
				t.Errorf("expected POST for unban, got %s", r.Method)
			}
			fmt.Fprint(w, `{"code":0,"data":{"user_id":42,"status":"active"}}`)
		case adminPath + "/risk-control/hashes":
			if r.Method != http.MethodDelete || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				t.Errorf("expected DELETE + json content-type, got %s %q", r.Method, r.Header.Get("Content-Type"))
			}
			b, _ := io.ReadAll(r.Body)
			deletedHashBody = strings.TrimSpace(string(b))
			fmt.Fprint(w, `{"code":0,"data":{"input_hash":"hash-abc","deleted":true}}`)
		case adminPath + "/risk-control/hashes/all":
			if r.Method != http.MethodDelete {
				t.Errorf("expected DELETE for hashes/all, got %s", r.Method)
			}
			fmt.Fprint(w, `{"code":0,"data":{"deleted":7}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"route not found"}`)
		}
	}))
	defer srv.Close()

	c, inst := testClient(srv.URL, config.SiteOpsConfig{})

	st, _, err := c.FetchRiskControlRuntimeStatus(ctx, inst)
	if err != nil {
		t.Fatalf("FetchRiskControlRuntimeStatus: %v", err)
	}
	if !st.Enabled || st.Engine != "typesafe" || st.Mode != "pre_block" || st.FlaggedHashCount != 7 {
		t.Fatalf("unexpected status: %+v", st)
	}
	if strings.Contains(st.APIKeyStatuses[0].LastError, "sk-secret-999") {
		t.Fatalf("status leaked secret in last_error: %q", st.APIKeyStatuses[0].LastError)
	}

	cfg, _, err := c.FetchRiskControlConfig(ctx, inst)
	if err != nil || cfg.Mode != "observe" {
		t.Fatalf("FetchRiskControlConfig: %+v, %v", cfg, err)
	}

	mode := "pre_block"
	updatedCfg, _, err := c.UpdateRiskControlConfig(ctx, inst, UpdateRiskControlConfigInput{Mode: &mode})
	if err != nil || updatedMode != "pre_block" || updatedCfg.Mode != "pre_block" {
		t.Fatalf("UpdateRiskControlConfig: updatedMode=%q err=%v cfg=%+v", updatedMode, err, updatedCfg)
	}
	if strings.Contains(updatedCfg.APIKeyStatuses[0].LastError, "sk-raw-leak") {
		t.Fatalf("config leaked api_key in last_error: %q", updatedCfg.APIKeyStatuses[0].LastError)
	}

	testRes, _, err := c.TestRiskControlAPIKeys(ctx, inst, RiskControlAPIKeyTestInput{Prompt: "hello audit"})
	if err != nil || testedPrompt != "hello audit" || testRes.AuditResult == nil || !testRes.AuditResult.Flagged {
		t.Fatalf("TestRiskControlAPIKeys: prompt=%q err=%v res=%+v", testedPrompt, err, testRes)
	}

	gid := int64(5)
	logs, _, err := c.FetchRiskControlLogs(ctx, inst, RiskControlLogsQuery{
		Page:     2,
		PageSize: 10,
		Result:   "hit",
		GroupID:  &gid,
		Endpoint: "/v1/messages",
		Search:   "user@portal.example.com",
		From:     "2026-07-01",
		To:       "2026-07-02",
	})
	if err != nil || logs.Total != 1 || len(logs.Items) != 1 || logs.Items[0].ID != 101 {
		t.Fatalf("FetchRiskControlLogs: err=%v logs=%+v", err, logs)
	}
	if !strings.Contains(logsQuery, "page=2") || !strings.Contains(logsQuery, "group_id=5") || !strings.Contains(logsQuery, "result=hit") {
		t.Fatalf("unexpected logs query: %q", logsQuery)
	}
	if strings.Contains(logs.Items[0].Error, "sk-leak-12345") {
		t.Fatalf("logs leaked bearer token: %q", logs.Items[0].Error)
	}

	unban, _, err := c.UnbanRiskControlUser(ctx, inst, 42)
	if err != nil || unban.UserID != 42 || unban.Status != "active" {
		t.Fatalf("UnbanRiskControlUser: %+v, %v", unban, err)
	}

	delHash, _, err := c.DeleteRiskControlHash(ctx, inst, "hash-abc")
	if err != nil || !delHash.Deleted || deletedHashBody != `{"input_hash":"hash-abc"}` {
		t.Fatalf("DeleteRiskControlHash: body=%q res=%+v err=%v", deletedHashBody, delHash, err)
	}

	cleared, _, err := c.ClearRiskControlHashes(ctx, inst)
	if err != nil || cleared.Deleted != 7 {
		t.Fatalf("ClearRiskControlHashes: %+v, %v", cleared, err)
	}

	parsedStatus, err := ParseRiskControlStatus([]byte(`{"enabled":true,"mode":"off","engine":"typesafe"}`))
	if err != nil || parsedStatus.Mode != "off" || parsedStatus.Engine != "typesafe" {
		t.Fatalf("ParseRiskControlStatus off/typesafe: %+v, %v", parsedStatus, err)
	}
}

func TestServiceRiskControlErrorsValidationAndCacheInvalidation(t *testing.T) {
	ctx := context.Background()
	var mode atomic.Value
	mode.Store("forbidden")
	var statusCalls atomic.Int32
	var usersCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case adminPath + "/risk-control/status":
			statusCalls.Add(1)
			fmt.Fprint(w, `{"enabled":true,"risk_control_enabled":true,"mode":"pre_block","engine":"typesafe"}`)
		case adminPath + "/backups":
			fmt.Fprint(w, "[]")
		case adminPath + "/channel-monitor-v2/snapshot":
			fmt.Fprint(w, `{"channels":[]}`)
		case adminPath + "/users":
			usersCalls.Add(1)
			fmt.Fprint(w, `{"items":[{"id":42,"email":"u@portal.example.com","status":"disabled"}],"total":1}`)
		case adminPath + "/dashboard/users-usage":
			fmt.Fprint(w, `{"stats":{}}`)
		case adminPath + "/ops/user-concurrency":
			fmt.Fprint(w, `{"enabled":true,"user":{}}`)
		case adminPath + "/groups/all":
			fmt.Fprint(w, "[]")
		case adminPath + "/usage/stats":
			fmt.Fprint(w, `{"total_requests":1}`)
		case adminPath + "/risk-control/logs":
			switch mode.Load().(string) {
			case "forbidden":
				w.WriteHeader(http.StatusForbidden)
			case "unsupported":
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"route not found"}`)
			case "upstream422":
				w.WriteHeader(http.StatusUnprocessableEntity)
				fmt.Fprint(w, `{"message":"bad filter sk-leak-secret and test-fixture-key"}`)
			case "rate429":
				w.Header().Set("Retry-After", "45")
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				fmt.Fprint(w, `{"items":[],"total":0,"page":1,"page_size":20,"pages":0}`)
			}
		case adminPath + "/risk-control/users/42/unban":
			fmt.Fprint(w, `{"user_id":42,"status":"active"}`)
		case adminPath + "/risk-control/hashes":
			fmt.Fprint(w, `{"input_hash":"abc","deleted":true}`)
		case adminPath + "/risk-control/hashes/all":
			fmt.Fprint(w, `{"deleted":2}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"404 page not found"}`)
		}
	}))
	defer srv.Close()

	client := NewClient(config.SiteOpsConfig{AllowLoopback: true, PerInstanceMaxConcurrency: 4}, config.ProxyConfig{}, config.UpstreamConfig{}, NewOutboundGuard(true, nil, nil), nil)
	svc, _, _ := newTestSiteOpsService(t, client, nil)
	svc.deps.Validator = client.guard
	client.analytics = svc.analytics

	inst, err := svc.CreateInstance(ctx, CreateInstanceInput{
		Name:    "LocalRisk",
		BaseURL: srv.URL,
		APIKey:  "test-fixture-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ListRiskControlLogs(ctx, inst.ID, RiskControlLogsQuery{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("want ErrForbidden, got %v", err)
	}
	mode.Store("unsupported")
	if _, err := svc.ListRiskControlLogs(ctx, inst.ID, RiskControlLogsQuery{}); !errors.Is(err, ErrUnsupportedRoute) {
		t.Fatalf("want ErrUnsupportedRoute, got %v", err)
	}
	mode.Store("upstream422")
	_, err = svc.ListRiskControlLogs(ctx, inst.ID, RiskControlLogsQuery{})
	var upErr *RiskControlUpstreamError
	if !errors.As(err, &upErr) || upErr.HTTPStatus != 422 {
		t.Fatalf("want RiskControlUpstreamError 422, got %v", err)
	}
	if strings.Contains(upErr.Message, "sk-leak-secret") || strings.Contains(upErr.Message, "test-fixture-key") {
		t.Fatalf("upstream error leaked key: %q", upErr.Message)
	}
	mode.Store("ok")

	// 填充 L1/L2 运营分析状态灯与用户页缓存
	if _, err := svc.GetAnalyticsLights(ctx, inst.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetAnalyticsUsers(ctx, inst.ID, AnalyticsUsersQuery{Page: 1, TopN: 1}); err != nil {
		t.Fatal(err)
	}
	beforeStatus := statusCalls.Load()
	beforeUsers := usersCalls.Load()

	// 执行解封应精准使 risk_control.status 与 users.page 缓存失效
	if _, err := svc.UnbanRiskControlUser(ctx, inst.ID, 42); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetAnalyticsLights(ctx, inst.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetAnalyticsUsers(ctx, inst.ID, AnalyticsUsersQuery{Page: 1, TopN: 1}); err != nil {
		t.Fatal(err)
	}
	if statusCalls.Load() <= beforeStatus || usersCalls.Load() <= beforeUsers {
		t.Fatalf("expected cache invalidation after unban: status %d->%d, users %d->%d",
			beforeStatus, statusCalls.Load(), beforeUsers, usersCalls.Load())
	}

	// 删除/清空哈希也应使 status 缓存失效
	beforeStatus = statusCalls.Load()
	if _, err := svc.DeleteRiskControlHash(ctx, inst.ID, "abc"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetAnalyticsLights(ctx, inst.ID, false); err != nil {
		t.Fatal(err)
	}
	if statusCalls.Load() <= beforeStatus {
		t.Fatal("expected status cache invalidation after DeleteRiskControlHash")
	}
	beforeStatus = statusCalls.Load()
	if _, err := svc.ClearRiskControlHashes(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetAnalyticsLights(ctx, inst.ID, false); err != nil {
		t.Fatal(err)
	}
	if statusCalls.Load() <= beforeStatus {
		t.Fatal("expected status cache invalidation after ClearRiskControlHashes")
	}

	// 参数校验不应触发上游请求
	badMode := "invalid"
	if _, err := svc.UpdateRiskControlConfig(ctx, inst.ID, UpdateRiskControlConfigInput{Mode: &badMode}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("want ErrInvalidInput for mode, got %v", err)
	}
	if _, err := svc.DeleteRiskControlHash(ctx, inst.ID, "   "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("want ErrInvalidInput for empty hash, got %v", err)
	}

	// 429 应同步写退避
	mode.Store("rate429")
	if _, err := svc.ListRiskControlLogs(ctx, inst.ID, RiskControlLogsQuery{}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
	mode.Store("ok")
	if _, err := svc.ListRiskControlLogs(ctx, inst.ID, RiskControlLogsQuery{}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected active backoff to block immediate follow-up, got %v", err)
	}
	client.ResetInstanceState(inst.ID)

	// 禁用实例应返回 ErrRiskControlInstanceDisabled
	enabledFalse := false
	if _, err := svc.UpdateInstance(ctx, inst.ID, UpdateInstanceInput{Enabled: &enabledFalse}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetRiskControlStatus(ctx, inst.ID); !errors.Is(err, ErrRiskControlInstanceDisabled) {
		t.Fatalf("want ErrRiskControlInstanceDisabled, got %v", err)
	}
	_ = time.Second
}
