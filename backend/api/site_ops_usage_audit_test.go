package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/auth"
	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/runtimeconfig"
	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const usageAuditTestBody = `{"generation":1,"cred_gen":1,"page_size":20}`

func usageAuditHTTP(id uint, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("http://localhost:8418/api/site-ops/instances/%d/analytics/usage-audit", id), strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:40100"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:3010")
	return req
}

func auditRequest(t *testing.T, h http.Handler, req *http.Request, status int, code string) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != status || res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("Pragma") != "no-cache" {
		t.Fatalf("wanted %d/no-store/no-cache: got %d %+v %s", status, res.Code, res.Header(), res.Body)
	}
	var body struct {
		Code string
		Data json.RawMessage
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Code != code || (status >= 400 && len(body.Data) != 0) {
		t.Fatalf("wanted code %q and no data on errors: %s, %v", code, res.Body, err)
	}
	return res
}

func setupUsageAuditHTTP(t *testing.T, siteCfg config.SiteOpsConfig) (*gin.Engine, *siteops.Service, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := storage.Open(storage.DBConfig{Driver: storage.DBDriverSQLite, Path: filepath.Join(t.TempDir(), "usage-audit.db")})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sql.Close() })
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher("usage-audit-fixture-encryption")
	if err != nil {
		t.Fatal(err)
	}
	siteCfg.AllowLoopback = true
	svc, _ := siteops.NewDefaultService(db, cipher, siteCfg, config.ProxyConfig{}, config.UpstreamConfig{}, false, nil)
	t.Cleanup(svc.Stop)
	r := gin.New()
	Register(r, &Deps{DB: db, Cipher: cipher, SiteOps: svc})
	return r, svc, db
}

func createUsageAuditHTTPInstance(t *testing.T, svc *siteops.Service, server *httptest.Server) *siteops.InstanceView {
	t.Helper()
	inst, err := svc.CreateInstance(context.Background(), siteops.CreateInstanceInput{
		Name: "Portal", BaseURL: server.URL, KeyKind: siteops.KeyKindFull, APIKey: "audit-api-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestSiteOpsUsageAuditLocalAccessAndPreAuthHeaders(t *testing.T) {
	r, svc, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	tests := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"non-loopback", func(r *http.Request) { r.RemoteAddr = "192.0.2.1:40500" }},
		{"non-local host", func(r *http.Request) { r.Host = "portal.example.com" }},
		{"invalid port", func(r *http.Request) { r.Host = "localhost:65536" }},
		{"cross-site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin, CROSS-SITE") }},
		{"plain text", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		{"two types", func(r *http.Request) { r.Header.Add("Content-Type", "application/json") }},
		{"external origin", func(r *http.Request) { r.Header.Set("Origin", "http://portal.example.com:3010") }},
		{"invalid origin scheme", func(r *http.Request) { r.Header.Set("Origin", "https://localhost:3010") }},
		{"origin has path", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:3010/") }},
		{"empty origin", func(r *http.Request) { r.Header.Set("Origin", "") }},
		{"two origins", func(r *http.Request) { r.Header.Add("Origin", "http://localhost:8418") }},
	}
	for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Anything", "Forwarded",
		"X-Real-IP", "X-Client-IP", "CF-Connecting-IP", "True-Client-IP", "Via"} {
		tests = append(tests, struct {
			name   string
			mutate func(*http.Request)
		}{name, func(r *http.Request) { r.Header.Set(name, "") }})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := usageAuditHTTP(1, usageAuditTestBody)
			tc.mutate(req)
			auditRequest(t, r, req, 403, "SITE_OPS_AUTH_REQUIRED")
		})
	}

	// Cross-port origin is allowed. A missing instance proves the route passed the guard.
	auditRequest(t, r, usageAuditHTTP(1, usageAuditTestBody), 404, "SITE_OPS_INSTANCE_NOT_FOUND")
	ipv6 := usageAuditHTTP(1, usageAuditTestBody)
	ipv6.Host, ipv6.RemoteAddr = "[::1]:8418", "[::1]:40100"
	ipv6.Header.Del("Origin")
	auditRequest(t, r, ipv6, 404, "SITE_OPS_INSTANCE_NOT_FOUND")

	authSvc, err := auth.New("test-admin", "fixture-password", "usage-audit-auth-fixture", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	runtime := runtimeconfig.New("", "", nil, nil, nil, nil, authSvc, nil, config.ProxyConfig{}, config.UpstreamConfig{}, config.GatewayConfig{}, nil)
	withAuth := gin.New()
	Register(withAuth, &Deps{SiteOps: svc, Runtime: runtime})
	auditRequest(t, withAuth, usageAuditHTTP(1, usageAuditTestBody), 401, "")
	token, _, err := authSvc.Login("test-admin", "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	req := usageAuditHTTP(1, usageAuditTestBody)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Forwarded-For", "192.0.2.10")
	req.RemoteAddr, req.Host = "192.0.2.1:40300", "portal.example.com"
	auditRequest(t, withAuth, req, 404, "SITE_OPS_INSTANCE_NOT_FOUND")
	svc.ApplyRuntimeConfig(true, svc.CurrentConfig(), config.ProxyConfig{}, config.UpstreamConfig{})
	auditRequest(t, r, usageAuditHTTP(1, usageAuditTestBody), 401, "")
}

func TestSiteOpsUsageAuditPanicBeforeAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(usageAuditResponseGuard)
	r.Use(func(*gin.Context) { panic("private panic details") })
	r.POST("/api/site-ops/instances/:id/analytics/usage-audit", func(*gin.Context) {})
	out := auditRequest(t, r, usageAuditHTTP(1, usageAuditTestBody), 500, "SITE_OPS_INTERNAL_ERROR")
	if out.Body.String() != `{"code":"SITE_OPS_INTERNAL_ERROR","error":"site-ops internal error"}` {
		t.Fatal("unexpected panic response", out.Body.String())
	}
}

func TestSiteOpsUsageAuditStrictInput(t *testing.T) {
	r, _, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	for _, fields := range []string{
		`"missing_field":true`,
		`"api_key_id":1`,
		`"user_id":9007199254740992`,
		`"group_id":-1`,
		`"billing_type":2`,
		`"start_date":"2026-11-24"`,
		`"start_date":"2026-11-24","end_date":"2026-12-01"`,
		`"start_date":"2026-11-25","end_date":"2026-11-24"`,
		`"start_date":"2026-11-1","end_date":"2026-11-2"`,
		`"ua":"prefix","ua_exact":"exact"`,
		`"ip":"1.2.3.256"`,
		`"ip":"fe80::1%eth0"`,
		`"ip":"fe80::1%eth0/64"`,
		`"ip":"192.0.2.0/33"`,
		`"client_family":"unknown"`,
		`"page":0`,
		`"page":51`,
		`"page_size":201`,
		`"scan_pages":6`,
		`"limit":19`,
	} {
		t.Run(fields, func(t *testing.T) {
			auditRequest(t, r, usageAuditHTTP(1, `{"generation":1,"cred_gen":1,`+fields+`}`), 400, "SITE_OPS_INVALID_INPUT")
		})
	}
	for _, body := range []string{"null", "{}", usageAuditTestBody + " {}", usageAuditTestBody + " trailing", strings.Repeat(" ", 16<<10) + usageAuditTestBody} {
		auditRequest(t, r, usageAuditHTTP(1, body), 400, "SITE_OPS_INVALID_INPUT")
	}
	req := usageAuditHTTP(1, usageAuditTestBody)
	req.URL.RawQuery = "ip=192.0.2.1"
	auditRequest(t, r, req, 400, "SITE_OPS_INVALID_INPUT")
}

func writeUsageAuditPage(w http.ResponseWriter, n, page int) {
	items := make([]map[string]any, n)
	for i := range items {
		items[i] = map[string]any{
			"id": (page-1)*20 + i + 1, "created_at": "2026-11-24T01:00:00Z",
			"user_id": 1, "api_key_id": 3, "user_agent": "Codex_CLI/0.9", "ip_address": "192.0.2.1",
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
		"items": items, "pages": 2, "total": 21, "page": page, "page_size": 20,
	}})
}

func TestSiteOpsUsageAuditPageFailures(t *testing.T) {
	for _, tc := range []struct {
		name, code, reason         string
		page, upstream, httpStatus int
	}{
		{"first 429", "SITE_OPS_RATE_LIMITED", "", 1, 429, 429},
		{"second 429", "", "rate_limited", 2, 429, 200},
		{"first timeout", "SITE_OPS_UPSTREAM_TIMEOUT", "", 1, 0, 504},
		{"second timeout", "", "timeout", 2, 0, 200},
		{"second 403", "SITE_OPS_FORBIDDEN", "", 2, 403, 403},
		{"second 401", "SITE_OPS_UNAUTHORIZED", "", 2, 401, 502},
		{"invalid second response", "SITE_OPS_UPSTREAM_ERROR", "", 2, 200, 502},
		{"missing route", "SITE_OPS_UNSUPPORTED_ROUTE", "", 1, 404, 501},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var outbound atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				outbound.Add(1)
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if page != tc.page {
					writeUsageAuditPage(w, 20, page)
					return
				}
				switch tc.upstream {
				case 0:
					<-r.Context().Done()
				case 200:
					fmt.Fprint(w, `{"code":0,"data":{"items":[{}]}}`)
				default:
					w.Header().Set("Retry-After", "8")
					w.WriteHeader(tc.upstream)
				}
			}))
			defer upstream.Close()
			r, svc, db := setupUsageAuditHTTP(t, config.SiteOpsConfig{RequestTimeoutSeconds: 1})
			inst := createUsageAuditHTTPInstance(t, svc, upstream)
			rec := auditRequest(t, r, usageAuditHTTP(inst.ID, usageAuditTestBody), tc.httpStatus, tc.code)
			if outbound.Load() != int32(tc.page) {
				t.Fatalf("expected %d outbound calls, got %d", tc.page, outbound.Load())
			}
			if tc.reason != "" {
				var result struct{ Data siteops.UsageAuditResponse }
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				data := result.Data
				if data.StopReason != tc.reason || !data.HasMore || !data.ScanTruncated || data.RecordsTruncated ||
					data.NextPage == nil || *data.NextPage != 2 || data.ScannedPages != 1 || len(data.Records) != 20 ||
					(data.BackoffUntil != nil) != (tc.upstream == 429) {
					t.Fatalf("invalid partial scan: %+v", data)
				}
			}
			if tc.upstream == 429 {
				var row storage.SiteOpsInstance
				if err := db.First(&row, inst.ID).Error; err != nil || row.BackoffUntil == nil || !row.BackoffUntil.After(time.Now()) {
					t.Fatalf("did not persist shared backoff: %v, %v", row.BackoffUntil, err)
				}
				auditRequest(t, r, usageAuditHTTP(inst.ID, usageAuditTestBody), 429, "SITE_OPS_RATE_LIMITED")
				if outbound.Load() != int32(tc.page) {
					t.Fatal("scan ignored shared backoff")
				}
			}
			var count int64
			if err := db.Model(&storage.SiteOpsAnalyticsSnapshot{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("audit wrote analytics snapshots: %d, %v", count, err)
			}
		})
	}
}

func TestSiteOpsUsageAuditSameInstanceSlot(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", blocked), func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				writeUsageAuditPage(w, 1, 1)
			}))
			defer upstream.Close()
			r, svc, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
			inst := createUsageAuditHTTPInstance(t, svc, upstream)
			first := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				r.ServeHTTP(first, usageAuditHTTP(inst.ID, usageAuditTestBody))
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("first scan did not start")
			}
			second := httptest.NewRecorder()
			secondDone := make(chan struct{})
			go func() {
				defer close(secondDone)
				r.ServeHTTP(second, usageAuditHTTP(inst.ID, usageAuditTestBody))
			}()
			if blocked {
				select {
				case <-secondDone:
				case <-time.After(3 * time.Second):
					t.Fatal("audit slot did not time out")
				}
				if second.Code != 429 || second.Header().Get("Retry-After") != "1" ||
					!strings.Contains(second.Body.String(), "SITE_OPS_USAGE_AUDIT_BUSY") || calls.Load() != 1 {
					t.Errorf("expected busy without another upstream request: %d, %s", second.Code, second.Body)
				}
			} else {
				select {
				case <-secondDone:
					t.Error("second scan skipped the wait")
				case <-time.After(75 * time.Millisecond):
				}
			}
			close(release)
			for _, finished := range []chan struct{}{done, secondDone} {
				select {
				case <-finished:
				case <-time.After(2 * time.Second):
					t.Fatal("scan did not resume")
				}
			}
			if first.Code != 200 || (!blocked && (second.Code != 200 || calls.Load() != 2)) {
				t.Fatalf("expected wake with completed result: %d, %d, %d calls", first.Code, second.Code, calls.Load())
			}
		})
	}
}

func TestSiteOpsUsageAuditCancelsInFlightOnPolicyChange(t *testing.T) {
	secondPage := make(chan struct{})
	pageCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			writeUsageAuditPage(w, 20, 1)
			return
		}
		close(secondPage)
		<-r.Context().Done()
		close(pageCanceled)
	}))
	defer server.Close()
	r, svc, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	inst := createUsageAuditHTTPInstance(t, svc, server)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeHTTP(rec, usageAuditHTTP(inst.ID, usageAuditTestBody))
	}()
	select {
	case <-secondPage:
	case <-time.After(3 * time.Second):
		t.Fatal("second page was not requested")
	}
	svc.ApplyRuntimeConfig(false, svc.CurrentConfig(), config.ProxyConfig{}, config.UpstreamConfig{})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("scan did not stop")
	}
	select {
	case <-pageCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not receive cancellation")
	}
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "SITE_OPS_GENERATION_MISMATCH") ||
		strings.Contains(rec.Body.String(), "\"data\"") {
		t.Fatalf("expected stale page to be discarded: %d %s", rec.Code, rec.Body)
	}
}

func TestSiteOpsUsageAuditRoundBudgetPreservesCompletePage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			writeUsageAuditPage(w, 20, 1)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	r, svc, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{BatchTimeoutSeconds: 1})
	inst := createUsageAuditHTTPInstance(t, svc, server)
	rec := auditRequest(t, r, usageAuditHTTP(inst.ID, usageAuditTestBody), 200, "")
	var result struct{ Data siteops.UsageAuditResponse }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Data.StopReason != "timeout" || result.Data.ScannedRecords != 20 || result.Data.NextPage == nil ||
		*result.Data.NextPage != 2 || !result.Data.HasMore {
		t.Fatalf("whole-round timeout lost the complete page: %+v", result.Data)
	}
}
