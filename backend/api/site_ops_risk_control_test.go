package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/siteops"
)

func TestSiteOpsRiskControlHTTPRoutes(t *testing.T) {
	var outbound atomic.Int32
	var upstreamScenario atomic.Value
	upstreamScenario.Store("ok")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outbound.Add(1)
		scenario := upstreamScenario.Load().(string)
		switch scenario {
		case "403":
			w.WriteHeader(http.StatusForbidden)
			return
		case "404":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"route not found"}`)
			return
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
			return
		case "422":
			w.WriteHeader(http.StatusUnprocessableEntity)
			fmt.Fprint(w, `{"message":"invalid threshold value"}`)
			return
		}

		switch r.URL.Path {
		case "/api/v1/admin/risk-control/status":
			fmt.Fprint(w, `{"code":0,"data":{"engine":"openai","enabled":true,"risk_control_enabled":true,"mode":"pre_block","worker_count":4,"max_workers":8,"active_workers":0,"idle_workers":4,"queue_size":1024,"queue_length":5,"queue_usage_percent":0.49,"flagged_hash_count":3,"api_key_statuses":[],"pre_block_api_key_loads":[]}}`)
		case "/api/v1/admin/risk-control/config":
			if r.Method == http.MethodPut {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				fmt.Fprintf(w, `{"code":0,"data":{"enabled":true,"mode":%q,"engine":"openai","base_url":"https://api.openai.com","model":"omni-moderation-latest","timeout_ms":3000,"sample_rate":100,"all_groups":true,"group_ids":[],"thresholds":{"violence":0.65},"blocked_keywords":[],"model_filter":{"type":"all","models":[]},"api_key_masks":[],"api_key_statuses":[]}}`, body["mode"])
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"enabled":true,"mode":"observe","engine":"openai","base_url":"https://api.openai.com","model":"omni-moderation-latest","timeout_ms":3000,"sample_rate":100,"all_groups":true,"group_ids":[],"thresholds":{"violence":0.65},"blocked_keywords":[],"model_filter":{"type":"all","models":[]},"api_key_masks":[],"api_key_statuses":[]}}`)
		case "/api/v1/admin/risk-control/api-keys/test":
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"index":0,"key_hash":"h1","masked":"sk-***","status":"ok","configured":true}],"audit_result":{"flagged":false,"highest_category":"harassment","highest_score":0.01,"composite_score":0.01,"category_scores":{"harassment":0.01},"thresholds":{"harassment":0.98}},"image_count":0}}`)
		case "/api/v1/admin/risk-control/logs":
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"id":9,"request_id":"req-9","user_id":12,"user_email":"alice@portal.example.com","endpoint":"/v1/messages","action":"block","flagged":true,"highest_category":"violence","highest_score":0.9,"input_hash":"hash-9","violation_count":3,"auto_banned":true,"user_status":"disabled","created_at":"2026-07-02T12:00:00Z"}],"total":1,"page":1,"page_size":20,"pages":1}}`)
		case "/api/v1/admin/risk-control/users/12/unban":
			fmt.Fprint(w, `{"code":0,"data":{"user_id":12,"status":"active"}}`)
		case "/api/v1/admin/risk-control/hashes":
			var req siteops.RiskControlDeleteHashInput
			_ = json.NewDecoder(r.Body).Decode(&req)
			fmt.Fprintf(w, `{"code":0,"data":{"input_hash":%q,"deleted":true}}`, req.InputHash)
		case "/api/v1/admin/risk-control/hashes/all":
			fmt.Fprint(w, `{"code":0,"data":{"deleted":3}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"route not found"}`)
		}
	}))
	defer upstream.Close()

	router, svc := setupSiteOpsTestRouter(t, false, config.SiteOpsConfig{AllowLoopback: true})
	inst, err := svc.CreateInstance(context.Background(), siteops.CreateInstanceInput{
		Name:    "Portal",
		BaseURL: upstream.URL,
		APIKey:  "fixture-admin-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/site-ops/instances/%d/risk-control", inst.ID)

	do := func(method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, base+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d, body=%s", method, path, w.Code, want, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" {
			t.Fatalf("%s %s missing no-store headers: Cache-Control=%q Pragma=%q", method, path, w.Header().Get("Cache-Control"), w.Header().Get("Pragma"))
		}
		if !json.Valid(w.Body.Bytes()) {
			t.Fatalf("%s %s returned non-JSON body: %s", method, path, w.Body.String())
		}
		return w.Body.String()
	}

	// 1. 本地校验拦截非法参数，不发往上游
	before := outbound.Load()
	do("GET", "/logs?page=0", "", http.StatusBadRequest)
	do("GET", "/logs?page_size=101", "", http.StatusBadRequest)
	do("GET", "/logs?group_id=%2B2", "", http.StatusBadRequest)
	do("GET", "/logs?result=unknown", "", http.StatusBadRequest)
	do("GET", "/logs?from=bad-date", "", http.StatusBadRequest)
	do("POST", "/users/0/unban", "", http.StatusBadRequest)
	do("DELETE", "/hashes", `{"input_hash":"  "}`, http.StatusBadRequest)
	do("PUT", "/config", `{"mode":"invalid","sample_rate":200}`, http.StatusBadRequest)
	if outbound.Load() != before {
		t.Fatal("invalid risk-control requests made outbound calls")
	}

	// 2. 全部 8 个接口端到端打通
	statusBody := do("GET", "/status", "", http.StatusOK)
	if !strings.Contains(statusBody, `"flagged_hash_count":3`) {
		t.Fatal(statusBody)
	}
	cfgBody := do("GET", "/config", "", http.StatusOK)
	if !strings.Contains(cfgBody, `"mode":"observe"`) {
		t.Fatal(cfgBody)
	}
	putBody := do("PUT", "/config", `{"mode":"pre_block"}`, http.StatusOK)
	if !strings.Contains(putBody, `"mode":"pre_block"`) {
		t.Fatal(putBody)
	}
	testBody := do("POST", "/api-keys/test", `{"prompt":"check me"}`, http.StatusOK)
	if !strings.Contains(testBody, `"highest_category":"harassment"`) {
		t.Fatal(testBody)
	}
	logsBody := do("GET", "/logs?page=1&page_size=20&result=hit&group_id=1", "", http.StatusOK)
	if !strings.Contains(logsBody, `"input_hash":"hash-9"`) || !strings.Contains(logsBody, `"auto_banned":true`) {
		t.Fatal(logsBody)
	}
	unbanBody := do("POST", "/users/12/unban", "", http.StatusOK)
	if !strings.Contains(unbanBody, `"status":"active"`) {
		t.Fatal(unbanBody)
	}
	delHashBody := do("DELETE", "/hashes", `{"input_hash":"hash-9"}`, http.StatusOK)
	if !strings.Contains(delHashBody, `"deleted":true`) {
		t.Fatal(delHashBody)
	}
	clearBody := do("DELETE", "/hashes/all", "", http.StatusOK)
	if !strings.Contains(clearBody, `"deleted":3`) {
		t.Fatal(clearBody)
	}

	// 3. 上游异常状态码精准映射
	upstreamScenario.Store("403")
	if b := do("GET", "/status", "", http.StatusForbidden); !strings.Contains(b, siteops.ErrCodeForbidden) {
		t.Fatal(b)
	}
	upstreamScenario.Store("404")
	if b := do("GET", "/status", "", http.StatusNotImplemented); !strings.Contains(b, siteops.ErrCodeUnsupportedRoute) {
		t.Fatal(b)
	}
	upstreamScenario.Store("401")
	if b := do("GET", "/status", "", http.StatusBadGateway); !strings.Contains(b, siteops.ErrCodeUnauthorized) {
		t.Fatal(b)
	}
	upstreamScenario.Store("422")
	if b := do("PUT", "/config", `{"mode":"observe"}`, http.StatusBadGateway); !strings.Contains(b, `"upstream_status":422`) || !strings.Contains(b, "invalid threshold value") {
		t.Fatal(b)
	}

	// 4. 禁用实例返回 409 SITE_OPS_INSTANCE_DISABLED
	enabledFalse := false
	if _, err := svc.UpdateInstance(context.Background(), inst.ID, siteops.UpdateInstanceInput{Enabled: &enabledFalse}); err != nil {
		t.Fatal(err)
	}
	if b := do("GET", "/status", "", http.StatusConflict); !strings.Contains(b, siteops.ErrCodeInstanceDisabled) {
		t.Fatal(b)
	}
}
