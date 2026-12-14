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

func TestSiteOpsOpsErrorsHTTPRoutes(t *testing.T) {
	var mode atomic.Value
	mode.Store("ok")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if mode.Load().(string) == "disabled" {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":503,"message":"ops monitoring is disabled"}`))
			return
		}
		switch r.URL.Path {
		case "/api/v1/admin/ops/upstream-errors":
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"id":701,"created_at":"2026-12-14T14:20:00Z","phase":"upstream","type":"upstream_error","status_code":503,"platform":"openai","model":"gpt-6.2-sol","account_id":12,"account_name":"codex-03","group_id":2,"group_name":"pro","message":"overloaded_error"}],"total":1,"page":1,"page_size":20,"pages":1}}`))
		case "/api/v1/admin/ops/upstream-errors/701":
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":701,"status_code":503,"upstream_status_code":503,"account_id":12,"account_name":"codex-03","message":"overloaded_error","error_body":"{\"error\":\"overloaded\"}","upstream_latency_ms":980}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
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
	base := fmt.Sprintf("/api/site-ops/instances/%d/ops-errors", inst.ID)

	do := func(path string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, base+path, nil)
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("GET %s = %d, want %d, body=%s", path, w.Code, want, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("missing no-store header on %s", path)
		}
		return w.Body.String()
	}

	// 非法参数拦截
	do("?page=0", http.StatusBadRequest)
	do("?page_size=200", http.StatusBadRequest)
	do("?status_codes=abc", http.StatusBadRequest)
	do("/0", http.StatusBadRequest)

	// 正常列表
	listBody := do("?scope=upstream&time_range=1h&status_codes=503", http.StatusOK)
	var listResp struct {
		Data siteops.OpsErrorsPage `json:"data"`
	}
	if err := json.Unmarshal([]byte(listBody), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listResp.Data.Total != 1 || len(listResp.Data.Items) != 1 || listResp.Data.Items[0].AccountName != "codex-03" {
		t.Fatalf("unexpected list response: %+v", listResp.Data)
	}

	// 正常单条详情
	detailBody := do("/701?scope=upstream", http.StatusOK)
	if !strings.Contains(detailBody, "overloaded") || !strings.Contains(detailBody, "980") {
		t.Fatalf("unexpected detail body: %s", detailBody)
	}

	// 上游未开启运维监控返回 503
	mode.Store("disabled")
	do("?scope=upstream", http.StatusServiceUnavailable)
}
