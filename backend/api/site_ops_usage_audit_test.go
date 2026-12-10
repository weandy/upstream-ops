package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/auth"
	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/ipgeo"
	"github.com/bejix/upstream-ops/backend/runtimeconfig"
	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const usageAuditTestBody = `{"generation":1,"cred_gen":1,"window":{"from":"2026-11-24T00:00:00Z","to":"2026-11-24T01:00:00Z"}}`

func usageAuditHTTP(id uint, body string) *http.Request {
	return usageAuditHTTPRoute(id, "/query", body)
}

func usageAuditHTTPRoute(id uint, suffix, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("http://localhost:8418/api/site-ops/instances/%d/analytics/usage-audit%s", id, suffix), strings.NewReader(body))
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
	r.POST("/api/site-ops/instances/:id/analytics/usage-audit/query", func(*gin.Context) {})
	out := auditRequest(t, r, usageAuditHTTP(1, usageAuditTestBody), 500, "SITE_OPS_INTERNAL_ERROR")
	if out.Body.String() != `{"code":"SITE_OPS_INTERNAL_ERROR","error":"site-ops internal error"}` {
		t.Fatal("unexpected panic response", out.Body.String())
	}
}

func TestSiteOpsUsageAuditStrictInput(t *testing.T) {
	r, _, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	for _, extra := range []string{
		`"unknown":true`, `"page":0`, `"page_size":201`, `"filters":{"user_ids":[10000000000000000000]}`,
		`"filters":{"group_id":-1}`, `"filters":{"billing_type":2}`, `"filters":{"ip":"1.2.3.256"}`,
		`"filters":{"ip":"fe80::1%eth0"}`, `"filters":{"ip":"192.0.2.0/33"}`, `"filters":{"client_family":"unknown"}`,
		`"filters":{"user_ids":[1.0]}`, `"filters":{"user_ids":["1e2"]}`, `"filters":{"ua_exact":"curl","ua_exclude":true}`,
	} {
		body := strings.TrimSuffix(usageAuditTestBody, "}") + "," + extra + "}"
		auditRequest(t, r, usageAuditHTTP(1, body), 400, "SITE_OPS_INVALID_INPUT")
	}
	for _, body := range []string{"null", "{}", usageAuditTestBody + " {}", usageAuditTestBody + " trailing", strings.Repeat(" ", 64<<10) + usageAuditTestBody} {
		auditRequest(t, r, usageAuditHTTP(1, body), 400, "SITE_OPS_INVALID_INPUT")
	}
	req := usageAuditHTTP(1, usageAuditTestBody)
	req.URL.RawQuery = "ip=192.0.2.1"
	auditRequest(t, r, req, 400, "SITE_OPS_INVALID_INPUT")
	for _, route := range []string{"", "/sync/status", "/sync/ensure", "/users/search", "/filter-options", "/query", "/breakdown"} {
		req := usageAuditHTTPRoute(1, route, usageAuditTestBody)
		req.RemoteAddr = "192.0.2.1:40500"
		auditRequest(t, r, req, 403, "SITE_OPS_AUTH_REQUIRED")
	}
	auditRequest(t, r, usageAuditHTTPRoute(1, "", usageAuditTestBody), 410, "SITE_OPS_USAGE_AUDIT_MOVED")
}

func TestSiteOpsUsageAuditCachedRoutes(t *testing.T) {
	r, svc, db := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Error("local query performed outbound I/O")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	inst := createUsageAuditHTTPInstance(t, svc, upstream)
	scope := siteops.UsageAuditEpoch{Generation: inst.Generation, CredGen: inst.CredGen}
	utc := time.Now().UTC()
	day := utc.In(time.FixedZone("Shanghai", 8*60*60)).Format(time.DateOnly)
	window := siteops.UsageAuditWindow{From: utc.Add(-time.Hour), To: utc}
	req := siteops.UsageAuditStatusRequest{UsageAuditEpoch: scope, Window: window}
	request := func(route string, body any, status int, code string) []byte {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := auditRequest(t, r, usageAuditHTTPRoute(inst.ID, route, string(raw)), status, code)
		return res.Body.Bytes()
	}
	request("/sync/ensure", siteops.UsageAuditEnsureRequest{UsageAuditStatusRequest: req}, 202, "")
	store := storage.NewSiteOpsStore(db)
	ctx := context.Background()
	now := time.Now().UTC()
	lease, err := store.LeaseUsageAudit(ctx, inst.ID, "fixture", now, now.Add(time.Minute))
	if err != nil || lease == nil {
		t.Fatal(lease, err)
	}
	const rawUA = "  Tool; multi (unicode 中) / v1  "
	const rawIP = "  2001:0DB8::A  "
	const user = int64(9007199254740993)
	taken := now.Add(-time.Minute)
	// Make the covered window stay within one Shanghai day, independent of the wall clock.
	window.From = taken.Add(-time.Second)
	window.To = taken.Add(time.Second)
	req.Window = window
	day = taken.In(time.FixedZone("Shanghai", 8*60*60)).Format(time.DateOnly)
	err = store.CommitUsageAudit(ctx, *lease, storage.UsageAuditCommit{Now: now, Status: storage.AuditIdle, Next: now.Add(time.Minute),
		Day:   &storage.SiteOpsUsageAuditDay{SourceDate: day, Phase: storage.AuditDayVerified, CoveredFromNS: window.From.UnixNano(), CoveredToNS: window.To.UnixNano(), VerifiedAt: &now},
		Logs:  []storage.SiteOpsUsageAuditLog{{UpstreamLogID: user + 1, UserID: user, CreatedAtNS: taken.UnixNano(), UARaw: []byte(rawUA), IPRaw: []byte(rawIP), IPFamily: 6, IPKey: "20010db800000000000000000000000a", UAHash: []byte("digest"), ClientFamily: "other"}},
		Users: []storage.SiteOpsUsageAuditUser{{UserID: user, Email: []byte(" Person@EXAMPLE.COM "), EmailFold: []byte(" person@example.com "), State: storage.AuditUserActive}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request("/sync/ensure", siteops.UsageAuditEnsureRequest{UsageAuditStatusRequest: req}, 200, "")
	request("/sync/ensure", siteops.UsageAuditEnsureRequest{UsageAuditStatusRequest: req, Recheck: true}, 202, "")
	query := siteops.UsageAuditQueryRequest{UsageAuditStatusRequest: req}
	raw := request("/query", query, 200, "")
	for _, part := range []string{
		`"id":"9007199254740994"`, `"user_id":"9007199254740993"`, `"ua_raw":"` + rawUA + `"`, `"ip_raw":"` + rawIP + `"`,
		`"data_revision":"1"`, `"complete":true`, `"email":" Person@EXAMPLE.COM "`,
	} {
		if !strings.Contains(string(raw), part) {
			t.Fatalf("missing %s in %s", part, raw)
		}
	}
	var envelope struct{ Data struct{ Snapshot string } }
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Data.Snapshot == "" {
		t.Fatal(err)
	}
	request("/breakdown", siteops.UsageAuditBreakdownRequest{UsageAuditEpoch: scope, Snapshot: envelope.Data.Snapshot, Dimension: "user"}, 200, "")
	query.Snapshot = envelope.Data.Snapshot
	query.Filters.Model = "changed"
	request("/query", query, 409, "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED")
	auditRequest(t, r, usageAuditHTTPRoute(inst.ID, "/users/search", `{"generation":1,"cred_gen":1,"user_ids":[9007199254740993,"9007199254740993"]}`), 200, "")
}

func TestSiteOpsUsageAuditInitialSyncRunsInBackground(t *testing.T) {
	at := time.Now().UTC().Add(-time.Hour)
	date := at.In(time.FixedZone("Shanghai", 8*60*60)).Format(time.DateOnly)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/v1/admin/usage":
			q := req.URL.Query()
			items := []siteops.UsageAuditRecord{}
			if q.Get("start_date") == date && q.Get("end_date") == date && q.Get("page") == "1" {
				items = append(items, siteops.UsageAuditRecord{ID: 101, UserID: 7, CreatedAt: at, UserAgent: "  Agent/5.0  ", IPAddress: "192.0.2.17"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(items)})
		case "/api/v1/admin/users":
			fmt.Fprint(w, `{"items":[{"id":7,"email":"  Name@Example.COM  ","status":"active"}],"has_more":false}`)
		case "/api/v1/admin/users/7":
			fmt.Fprint(w, `{"id":7,"email":"  Name@Example.COM  ","status":"active"}`)
		default:
			fmt.Fprint(w, "{}")
		}
	}))
	t.Cleanup(upstream.Close)
	r, svc, _ := setupUsageAuditHTTP(t, config.SiteOpsConfig{PerInstanceMaxConcurrency: 1})
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	inst := createUsageAuditHTTPInstance(t, svc, upstream)
	statusIn := siteops.UsageAuditStatusRequest{UsageAuditEpoch: siteops.UsageAuditEpoch{Generation: inst.Generation, CredGen: inst.CredGen},
		Window: siteops.UsageAuditWindow{From: at.Add(-time.Second), To: at.Add(time.Second)}}
	statusBody, err := json.Marshal(statusIn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		res := auditRequest(t, r, usageAuditHTTPRoute(inst.ID, "/sync/status", string(statusBody)), 200, "")
		var out struct{ Data siteops.UsageAuditStatus }
		if err = json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Data.Complete && out.Data.Directory.State == "ready" {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("background ingestion did not complete", out.Data)
		}
	}
	res := auditRequest(t, r, usageAuditHTTP(inst.ID, string(statusBody)), 200, "")
	for _, want := range []string{`"id":"101"`, `"ua_raw":"  Agent/5.0  "`, `"email":"  Name@Example.COM  "`} {
		if !strings.Contains(res.Body.String(), want) {
			t.Fatal(res.Body.String())
		}
	}
}

type gatewayUsageTestLocator struct {
	ipgeo.NopLocator
	calls int
}

func (l *gatewayUsageTestLocator) LookupAddr(addr netip.Addr) (ipgeo.Location, bool) {
	l.calls++
	return ipgeo.Location{Label: addr.String()}, true
}

func TestGatewayUsageIPMetaIsFlatAndDeduplicated(t *testing.T) {
	_, _, db := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	repo := storage.NewGatewayUsageLogs(db)
	for _, address := range []string{"192.0.2.7", "::ffff:192.0.2.7", "192.0.2.7, 192.0.2.8", ""} {
		if err := repo.Create(&storage.GatewayUsageLog{IPAddress: address}); err != nil {
			t.Fatal(err)
		}
	}
	locator := &gatewayUsageTestLocator{}
	router := gin.New()
	router.GET("/api/gateway/usage", func(c *gin.Context) {
		listGatewayUsage(c, &Deps{GatewayUsage: repo, IPGeo: locator})
	})
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/gateway/usage", nil))
	var body struct {
		storage.GatewayUsagePage
		IPMeta map[string]ipgeo.Location `json:"ip_meta"`
	}
	err := json.Unmarshal(res.Body.Bytes(), &body)
	if res.Code != http.StatusOK || err != nil || body.Total != 4 || len(body.Items) != 4 || len(body.IPMeta) != 1 ||
		body.IPMeta["192.0.2.7"].Label != "192.0.2.7" || locator.calls != 1 {
		t.Fatalf("unexpected gateway page: %+v lookups=%d status=%d err=%v", body, locator.calls, res.Code, err)
	}
}
