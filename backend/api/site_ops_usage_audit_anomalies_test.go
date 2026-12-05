package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/auth"
	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/runtimeconfig"
	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

func anomalyResponse[T any](t *testing.T, res *httptest.ResponseRecorder) T {
	t.Helper()
	var out struct{ Data T }
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Data
}

func TestSiteOpsUsageAuditAnomalyConfigHTTP(t *testing.T) {
	local, svc, db := setupUsageAuditHTTP(t, config.SiteOpsConfig{AllowUnauthenticatedLocalOnly: true})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("configuration made an upstream request")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	inst := createUsageAuditHTTPInstance(t, svc, upstream)
	call := func(h http.Handler, method, path, body, token string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		req := usageAuditHTTPRoute(inst.ID, "/anomalies"+path, body)
		req.Method = method
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return auditRequest(t, h, req, status, code)
	}
	readDefault := call(local, "POST", "/config/get", "{}", "", 200, "")
	defaults := anomalyResponse[siteops.UsageAuditAnomalyConfigResult](t, readDefault)
	if defaults.Preset != "standard" || defaults.UpdatedAt != nil || defaults.InstanceID != siteops.UsageAuditID(inst.ID) ||
		defaults.Generation != inst.Generation || defaults.CredGen != inst.CredGen || defaults.Thresholds != defaults.Presets["standard"] ||
		len(defaults.Presets) != 3 || defaults.Presets["relaxed"].ActiveHours24h != 24 || defaults.Presets["strict"].ActiveHours24h != 20 {
		t.Fatalf("invalid default config %+v", defaults)
	}
	call(local, "POST", "/config/get", "null", "", 400, "SITE_OPS_INVALID_INPUT")
	call(local, "POST", "/config/get", `{"generation":1}`, "", 400, "SITE_OPS_INVALID_INPUT")
	putStrict := `{"generation":1,"preset":"strict"}`
	call(local, "PUT", "/config", putStrict, "", 403, "SITE_OPS_AUTH_REQUIRED")
	external := usageAuditHTTPRoute(inst.ID, "/anomalies/config/get", "{}")
	external.RemoteAddr = "192.0.2.1:40500"
	auditRequest(t, local, external, 403, "SITE_OPS_AUTH_REQUIRED")

	authSvc, err := auth.New("test-admin", "fixture-password", "usage-audit-config-auth-fixture", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := authSvc.Login("test-admin", "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	svc.ApplyRuntimeConfig(true, svc.CurrentConfig(), config.ProxyConfig{}, config.UpstreamConfig{})
	runtime := runtimeconfig.New("", "", nil, nil, nil, nil, authSvc, nil, config.ProxyConfig{}, config.UpstreamConfig{}, config.GatewayConfig{}, nil)
	admin := gin.New()
	Register(admin, &Deps{DB: db, SiteOps: svc, Runtime: runtime})
	call(admin, "PUT", "/config", putStrict, "", 401, "")
	call(admin, "POST", "/config/get", "{}", "", 401, "")
	call(admin, "PUT", "/config", `{"generation":2,"preset":"strict"}`, token, 409, "SITE_OPS_GENERATION_MISMATCH")
	before := anomalyResponse[siteops.UsageAuditAnomalyAnalyzeResult](t, call(admin, "POST", "/analyze", usageAuditTestBody, token, 200, ""))
	saved := anomalyResponse[siteops.UsageAuditAnomalyConfigResult](t, call(admin, "PUT", "/config", putStrict, token, 200, ""))
	if saved.Preset != "strict" || saved.Thresholds != defaults.Presets["strict"] || saved.UpdatedAt == nil {
		t.Fatalf("invalid saved config %+v", saved)
	}
	read := anomalyResponse[siteops.UsageAuditAnomalyConfigResult](t, call(admin, "POST", "/config/get", "{}", token, 200, ""))
	if !reflect.DeepEqual(read, saved) {
		t.Fatalf("saved config did not round-trip %+v %+v", read, saved)
	}
	call(admin, "POST", "/analyze", strings.TrimSuffix(usageAuditTestBody, "}")+`,"snapshot":"`+before.Snapshot+`"}`, token, 409, "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED")
	after := anomalyResponse[siteops.UsageAuditAnomalyAnalyzeResult](t, call(admin, "POST", "/analyze", usageAuditTestBody, token, 200, ""))
	if after.EffectiveConfig != saved.UsageAuditAnomalyConfig {
		t.Fatal("analysis did not use the persisted preset")
	}

	thresholdsJSON, err := json.Marshal(defaults.Presets["standard"])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(thresholdsJSON, &fields); err != nil {
		t.Fatal(err)
	}
	call(admin, "PUT", "/config", `{"generation":1,"preset":"relaxed","thresholds":`+string(thresholdsJSON)+`}`, token, 400, "SITE_OPS_INVALID_INPUT")
	call(admin, "PUT", "/config", `{"generation":1,"preset":"custom"}`, token, 400, "SITE_OPS_INVALID_INPUT")
	call(admin, "PUT", "/config", `{"generation":1,"preset":"other"}`, token, 400, "SITE_OPS_INVALID_INPUT")
	sendCustom := func(status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"generation": 1, "preset": "custom", "thresholds": fields})
		if err != nil {
			t.Fatal(err)
		}
		return call(admin, "PUT", "/config", string(body), token, status, code)
	}
	for field, bounds := range map[string][2]int{
		"min_user_requests": {1, 1_000_000}, "concurrent_ip_subnets": {2, 256}, "concurrent_windows": {1, 144},
		"wide_ip_subnets": {2, 100_000}, "multi_client_families": {2, 19}, "multi_ua_count": {2, 100_000},
		"shared_ip_users": {2, 100_000}, "active_hours_24h": {1, 24}, "peak_10m_requests": {2, 1_000_000},
		"script_or_ambiguous_pct": {1, 100}, "script_min_requests": {1, 1_000_000}, "subscription_boost": {0, 30},
	} {
		prev := fields[field]
		for _, badValue := range []any{bounds[0] - 1, bounds[1] + 1, 1.5, nil} {
			fields[field] = badValue
			sendCustom(400, "SITE_OPS_INVALID_INPUT")
		}
		delete(fields, field)
		sendCustom(400, "SITE_OPS_INVALID_INPUT")
		fields[field] = prev
	}
	fields["unknown"] = 1
	sendCustom(400, "SITE_OPS_INVALID_INPUT")
	delete(fields, "unknown")
	fields["subscription_boost"] = 0
	fields["script_or_ambiguous_pct"] = 100
	custom := anomalyResponse[siteops.UsageAuditAnomalyConfigResult](t, sendCustom(200, ""))
	if custom.Preset != "custom" || custom.Thresholds.SubscriptionBoost != 0 || custom.Thresholds.ScriptOrAmbiguousPct != 100 ||
		custom.UpdatedAt == nil || !reflect.DeepEqual(custom.Presets, defaults.Presets) {
		t.Fatalf("invalid custom result %+v", custom)
	}
	if latest := anomalyResponse[siteops.UsageAuditAnomalyConfigResult](t, call(admin, "POST", "/config/get", "{}", token, 200, "")); !reflect.DeepEqual(latest, custom) {
		t.Fatalf("persisted config differs %+v", latest)
	}
}

func TestSiteOpsUsageAuditAnomalyEvidenceHTTP(t *testing.T) {
	r, svc, db := setupUsageAuditHTTP(t, config.SiteOpsConfig{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("anomaly route made an upstream request")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	inst := createUsageAuditHTTPInstance(t, svc, upstream)
	now := time.Now().UTC()
	window := siteops.UsageAuditWindow{From: now.Add(-time.Hour), To: now}
	store := storage.NewSiteOpsStore(db)
	ctx := context.Background()
	lease, err := store.LeaseUsageAudit(ctx, inst.ID, "anomaly-fixture", now, now.Add(time.Minute))
	if err != nil || lease == nil {
		t.Fatal(lease, err)
	}
	const user = siteops.UsageAuditID(9007199254740993)
	const ua = "  curl/8.0 \"中\"\u0000  "
	const ip = "  2001:0DB8::A  "
	const email = "  Person@EXAMPLE.COM  "
	log := storage.SiteOpsUsageAuditLog{
		UpstreamLogID: int64(user), UserID: int64(user), APIKeyID: int64(user) + 5, CreatedAtNS: now.Add(-time.Minute).UnixNano(),
		IPRaw: []byte(ip), IPFamily: 6, IPKey: "20010db800000000000000000000000a",
		UARaw: []byte(ua), UAHash: []byte("fixture-digest"), ClientFamily: "curl", TotalTokens: 10, ActualCost: 1.5,
	}
	err = store.CommitUsageAudit(ctx, *lease, storage.UsageAuditCommit{
		Now: now, Status: storage.AuditIdle, Next: now.Add(time.Minute), Logs: []storage.SiteOpsUsageAuditLog{log},
		Users: []storage.SiteOpsUsageAuditUser{{UserID: int64(user), State: storage.AuditUserActive, Email: []byte(email)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(route string, body any, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return auditRequest(t, r, usageAuditHTTPRoute(inst.ID, "/anomalies"+route, string(raw)), status, code)
	}
	cfg := anomalyResponse[siteops.UsageAuditAnomalyConfigResult](t, call("/config/get", struct{}{}, 200, ""))
	thresholds := cfg.Thresholds
	thresholds.MinUserRequests, thresholds.ScriptMinRequests = 1, 1
	arg := siteops.UsageAuditAnomalyRequest{
		UsageAuditStatusRequest: siteops.UsageAuditStatusRequest{UsageAuditEpoch: cfg.UsageAuditEpoch, Window: window},
		ConfigOverride:          &siteops.UsageAuditAnomalyConfigInput{Preset: "custom", Thresholds: &thresholds},
	}
	list := anomalyResponse[siteops.UsageAuditAnomalyAnalyzeResult](t, call("/analyze", siteops.UsageAuditAnomalyAnalyzeRequest{
		UsageAuditAnomalyRequest: arg,
	}, 200, ""))
	if list.Snapshot == "" || list.Total != 1 || list.Items[0].Email != email || list.Items[0].UserID != user || list.Coverage.Complete {
		t.Fatalf("invalid analyze payload %+v", list)
	}
	arg.Snapshot, arg.ConfigOverride = list.Snapshot, nil
	detail := siteops.UsageAuditAnomalyDetailRequest{UsageAuditAnomalyRequest: arg, UserID: user}
	res := call("/user-detail", detail, 200, "")
	var rawDetail struct {
		Data struct {
			UserID          string `json:"user_id"`
			Email           string
			EvidenceSamples []json.RawMessage            `json:"evidence_samples"`
			TopIPs          []siteops.UsageAuditIPBucket `json:"top_ips"`
			TopUAs          []siteops.UsageAuditUABucket `json:"top_uas"`
		}
	}
	if err := json.Unmarshal(res.Body.Bytes(), &rawDetail); err != nil {
		t.Fatal(err)
	}
	out := rawDetail.Data
	if len(out.EvidenceSamples) != 1 || out.UserID != "9007199254740993" || out.Email != email || out.TopIPs[0].IPRaw != ip || out.TopUAs[0].UARaw != ua ||
		strings.Contains(res.Body.String(), "audit-api-fixture") {
		t.Fatalf("unexpected anomaly evidence %s", res.Body)
	}
	var evidence struct {
		ID       string `json:"id"`
		APIKeyID string `json:"api_key_id"`
		UserID   string `json:"user_id"`
		UARaw    string `json:"ua_raw"`
		IPRaw    string `json:"ip_raw"`
	}
	if err := json.Unmarshal(out.EvidenceSamples[0], &evidence); err != nil || evidence.ID != "9007199254740993" ||
		evidence.UserID != evidence.ID || evidence.APIKeyID != "9007199254740998" || evidence.UARaw != ua || evidence.IPRaw != ip {
		t.Fatalf("raw sample changed %+v, %v", evidence, err)
	}
	detail.UserID++
	call("/user-detail", detail, 404, "SITE_OPS_USAGE_AUDIT_USER_NOT_FOUND")
	call("/analyze", siteops.UsageAuditAnomalyAnalyzeRequest{UsageAuditAnomalyRequest: arg,
		Filters: siteops.UsageAuditAnomalyFilters{Severities: []string{"unknown"}}}, 400, "SITE_OPS_INVALID_INPUT")
	call("/analyze", siteops.UsageAuditAnomalyAnalyzeRequest{UsageAuditAnomalyRequest: arg,
		Filters: siteops.UsageAuditAnomalyFilters{RuleKinds: []string{"unknown"}}}, 400, "SITE_OPS_INVALID_INPUT")
	changed := arg
	changed.ConfigOverride = &siteops.UsageAuditAnomalyConfigInput{Preset: "standard"}
	call("/analyze", siteops.UsageAuditAnomalyAnalyzeRequest{UsageAuditAnomalyRequest: changed}, 409, "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED")
	detail.UserID = user
	if err := db.Model(&storage.SiteOpsUsageAuditSync{}).Where("instance_id = ?", inst.ID).UpdateColumn("cache_id", "rotated-anomaly-test-cache").Error; err != nil {
		t.Fatal(err)
	}
	call("/user-detail", detail, 409, "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED")
	arg.Snapshot = ""
	next := anomalyResponse[siteops.UsageAuditAnomalyAnalyzeResult](t, call("/analyze", siteops.UsageAuditAnomalyAnalyzeRequest{
		UsageAuditAnomalyRequest: arg,
	}, 200, ""))
	detail.Snapshot = next.Snapshot
	svc.SetUsageAuditRetention(0)
	call("/user-detail", detail, 409, "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED")
}
