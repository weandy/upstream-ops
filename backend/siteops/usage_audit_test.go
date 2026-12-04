package siteops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
)

type usageAuditTestClient struct {
	siteOpsTestClient
	read func(context.Context, TargetEndpoint, UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error)
}

func (c *usageAuditTestClient) FetchUsageLogsPage(ctx context.Context, target TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
	return c.read(ctx, target, q)
}

func usageAuditFixturePage(firstID, count int, pages int64) UsageAuditPage {
	page := UsageAuditPage{Items: make([]UsageAuditRecord, count), Pages: ptr(pages), Total: ptr(pages * 20)}
	for i := range page.Items {
		id := firstID + i
		page.Items[i] = UsageAuditRecord{
			ID: int64(id), UserID: 1, APIKeyID: 3, IPAddress: "192.0.2.1",
			UserAgent: "Codex_CLI/1.1.0", ClientFamily: "codex_cli", TotalTokens: 10, ActualCost: 0.25,
			CreatedAt: testSiteOpsStartTime.Add(time.Duration(-id) * time.Second),
		}
	}
	return page
}

func newUsageAuditService(t *testing.T, client *usageAuditTestClient) (*Service, Store, *InstanceView, UsageAuditRequest) {
	t.Helper()
	svc, store, _ := newTestSiteOpsService(t, client, nil)
	inst := addTestSiteOpsInstance(t, svc, context.Background())
	return svc, store, inst, UsageAuditRequest{Generation: inst.Generation, CredGen: inst.CredGen, PageSize: ptr(20)}
}

func scanAuditTest(ctx context.Context, svc *Service, id uint, req UsageAuditRequest) (*UsageAuditResponse, error) {
	var result *UsageAuditResponse
	err := svc.ScanUsageAudit(ctx, id, req, func(out *UsageAuditResponse) error {
		result = out
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func TestUsageAuditNormalize(t *testing.T) {
	now := time.Date(2026, 11, 30, 16, 30, 0, 0, time.UTC)
	req := UsageAuditRequest{Generation: 1, CredGen: 1}
	q, err := normalizeUsageAudit(req, now)
	if err != nil || q.Range.StartDate != "2026-12-01" || q.Range.EndDate != "2026-12-01" ||
		q.Page != 1 || q.PageSize != 200 || q.scanPages != 2 || q.limit != 200 {
		t.Fatalf("site defaults: %+v, %v", q, err)
	}
	req.UserID, req.APIKeyID = ptr(int64(11)), ptr(int64(17))
	req.IP = "::ffff:192.0.2.173/120"
	req.Model = " 模型测试 "
	q, err = normalizeUsageAudit(req, now)
	if err != nil || q.Range.StartDate != "2026-11-25" || q.scanPages != 3 || q.ip.String() != "192.0.2.0/24" || q.Model != "模型测试" {
		t.Fatalf("key defaults or IP normalization: %+v, %v", q, err)
	}
	req.IP = "::ffff:192.0.2.173"
	q, err = normalizeUsageAudit(req, now)
	if err != nil || q.ip.String() != "192.0.2.173/32" {
		t.Fatalf("IP normalization: %+v, %v", q, err)
	}
	req.StartDate, req.EndDate = "2026-12-01", "2026-12-31"
	if _, err := normalizeUsageAudit(req, now); err != nil {
		t.Fatal(err)
	}
	req.EndDate = "2027-01-01"
	if _, err := normalizeUsageAudit(req, now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("accepted 32 days: %v", err)
	}
}

func TestUsageAuditClientProjectionAndNoCache(t *testing.T) {
	const chain = "  192.0.2.8, 2001:db8::47  "
	const fragment = "Bearer fixture-pattern-without-redaction"
	ua := "openai-python/1.4 " + strings.Repeat("段", 570) + " Codex_CLI_RS/0.44.0 " + fragment
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/admin/usage" || r.Header.Get("x-api-key") != "fixture" ||
			r.Header.Get("If-None-Match") != "" {
			t.Error("unexpected upstream route, credential, or cache header")
		}
		query := r.URL.Query()
		want := map[string]string{
			"timezone": "Asia/Shanghai", "exact_total": "false", "sort_by": "created_at", "sort_order": "desc",
			"page": "2", "page_size": "20", "start_date": "2026-11-24", "end_date": "2026-11-25",
			"user_id": "1", "api_key_id": "3", "group_id": "2", "model": "one & two", "billing_type": "0",
		}
		if len(query) != len(want) {
			t.Error("unexpected upstream filter count", len(query))
		}
		for key, value := range want {
			if query.Get(key) != value {
				t.Errorf("query %s = %q, want %q", key, query.Get(key), value)
			}
		}
		w.Header().Set("ETag", "\"audit-test\"")
		first := map[string]any{
			"id": 1, "created_at": testSiteOpsStartTime, "user_id": 1, "api_key_id": 3,
			"ip_address": chain, "user_agent": " \t" + ua + "\n", "model": " model " + fragment + " ",
			"upstream_model": " upstream " + fragment + " ", "inbound_endpoint": " /v1/ " + fragment + " ",
			"input_tokens": 2, "output_tokens": 3, "cache_creation_tokens": 5, "cache_read_tokens": 7, "actual_cost": 2.5,
			"user":    map[string]string{"password_hash": "nested-password"},
			"api_key": map[string]string{"key": "nested-token"},
			"account": map[string]string{"credentials": "nested-credentials"},
			"group":   map[string]int{"id": 2}, "subscription": map[string]int{"id": 3},
			"session_id": "correlation-session", "request_id": "correlation-request",
		}
		second := map[string]any{
			"id": 2, "created_at": testSiteOpsStartTime, "user_id": 1, "api_key_id": 3, "ip_address": "::ffff:192.0.2.17",
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
			"items": []any{first, second}, "page": 2, "page_size": 20, "pages": 2, "total": 22,
		}}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := NewClient(config.SiteOpsConfig{AllowLoopback: true}, config.ProxyConfig{}, config.UpstreamConfig{}, nil, nil)
	target := TargetEndpoint{InstanceID: 1, Generation: 1, CredGen: 1, BaseURL: server.URL, APIKey: "fixture"}
	q := UsageAuditPageQuery{
		UserID: ptr(int64(1)), APIKeyID: ptr(int64(3)), GroupID: ptr(int64(2)), BillingType: ptr(0), Model: "one & two",
		Range: AnalyticsDateRange{StartDate: "2026-11-24", EndDate: "2026-11-25"}, Page: 2, PageSize: 20,
	}
	for i := 0; i < 2; i++ {
		p, meta, err := client.FetchUsageLogsPage(context.Background(), target, q)
		if err != nil || len(p.Items) != 2 || meta.ETag != "" {
			t.Fatalf("fetch page: %d records, %+v, %v", len(p.Items), meta, err)
		}
		record := p.Items[0]
		if record.UserAgent != ua || record.IPAddress != chain || !record.IPAmbiguous || record.ClientFamily != "codex_cli" ||
			record.ClientVersion != "0.44.0" || record.TotalTokens != 17 || record.ActualCost != 2.5 ||
			record.Model != "model "+fragment || record.UpstreamModel != "upstream "+fragment || record.InboundEndpoint != "/v1/ "+fragment {
			t.Fatalf("projection changed requested fields: %+v", record)
		}
		if second := p.Items[1]; second.IPAddress != "192.0.2.17" || second.IPAmbiguous || second.ClientFamily != "missing" {
			t.Fatalf("single IPv4 or missing UA: %+v", second)
		}
		encoded, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"nested-", "correlation-", "[redacted]", "\"account\":", "\"group\":", "\"subscription\":"} {
			if strings.Contains(string(encoded), forbidden) {
				t.Errorf("projection unexpectedly includes %q", forbidden)
			}
		}
	}
	client.mu.Lock()
	cacheCount, flightCount, privateCount := len(client.cache), len(client.flights), len(client.privateRequests)
	client.mu.Unlock()
	if requests.Load() != 2 || cacheCount != 0 || flightCount != 0 || privateCount != 0 {
		t.Fatal("unexpected reuse or lingering client state")
	}
}

func TestUsageAuditClientClassification(t *testing.T) {
	for _, tc := range []struct{ ua, family, version string }{
		{"Mozilla/5.0 Chrome/120.0 anthropic-python/0.4 claude-code/2.1.3", "claude_code", "2.1.3"},
		{"Mozilla/5.0 Cursor/0.45", "cursor", "0.45"},
		{"Mozilla/5.0 CherryStudio/1.5", "cherry_studio", "1.5"},
		{"Cline/3.2", "cline", "3.2"},
		{"Mozilla/5.0 Roo-Cline/3.2", "roo_code", "3.2"},
		{"opencode/0.7", "opencode", "0.7"},
		{"aider/0.8", "aider", "0.8"},
		{"LobeChat/1.5", "lobechat", "1.5"},
		{"Chatbox/2.5", "chatbox", "2.5"},
		{"ChatGPT-Next-Web/1.0", "nextchat", "1.0"},
		{"Anthropic-Python/0.22", "anthropic_sdk", "0.22"},
		{"OpenAI-Node/5.1", "openai_sdk", "5.1"},
		{"curl/8.8.0", "curl", "8.8.0"},
		{"python-requests/2.32", "python_http", "2.32"},
		{"Go-http-client/2.0", "go_http", "2.0"},
		{"node-fetch/3.3", "node_http", "3.3"},
		{"Mozilla/5.0 Chrome/120.0.1.5", "browser", "120.0.1.5"},
		{"CustomClient version 12", "other", ""},
		{"", "missing", ""},
	} {
		family, version := classifyUsageAuditClient(tc.ua)
		if family != tc.family || version != tc.version || !knownUsageAuditClient(family) {
			t.Errorf("UA %q: %s/%s, want %s/%s", tc.ua, family, version, tc.family, tc.version)
		}
	}
}

func TestUsageAuditAggregationAndCoverage(t *testing.T) {
	client := &usageAuditTestClient{read: func(_ context.Context, _ TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
		if q.Page == 1 {
			p := usageAuditFixturePage(1, 20, 2)
			p.Items[0].UserAgent, p.Items[0].ClientFamily = "Mozilla/5.0", "browser"
			p.Items[1].IPAddress, p.Items[1].IPAmbiguous = "192.0.2.1, 2001:db8::47", true
			p.Items[2].IPAddress = "192.0.2.2"
			p.Items[3].UserID, p.Items[3].APIKeyID = 2, 5
			p.Items[4].IPAddress, p.Items[4].UserAgent, p.Items[4].ClientFamily = "", "", "missing"
			return p, UpstreamFetchMeta{}, nil
		}
		return usageAuditFixturePage(20, 5, 2), UpstreamFetchMeta{}, nil
	}}
	ctx := context.Background()
	svc, store, inst, req := newUsageAuditService(t, client)
	req.Limit = ptr(20)
	data, err := scanAuditTest(ctx, svc, inst.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if data.ScannedPages != 2 || data.ScannedRecords != 24 || data.MatchedRecords != 24 || len(data.Records) != 20 ||
		!data.RecordsTruncated || data.ScanTruncated || data.NextPage != nil || data.StopReason != "exhausted" ||
		data.UpstreamTotal != nil || data.UpstreamTotalExact ||
		!data.CoveredFrom.Equal(testSiteOpsStartTime.Add(-24*time.Second)) || !data.CoveredTo.Equal(testSiteOpsStartTime.Add(-time.Second)) {
		t.Fatalf("coverage or truncation: %+v", data)
	}
	if data.Summary.TotalTokens != 240 || data.Summary.ActualCost != 6 ||
		data.Summary.AmbiguousIPRecords != 1 || data.Summary.UniqueIPs != 2 || data.Summary.MissingIPRecords != 1 ||
		data.Summary.MissingUARecords != 1 || len(data.IPBuckets) != 2 || data.IPBuckets[0].Requests != 21 {
		t.Fatalf("wrong telemetry summary or IP buckets: %+v %+v", data.Summary, data.IPBuckets)
	}
	if len(data.Clues) != 4 || data.Clues[0].Kind != "multi_ip_key" || data.Clues[1].Kind != "multi_client_family_key" ||
		data.Clues[2].Kind != "shared_ip_users" || data.Clues[2].IPAddresses[0] != "192.0.2.1" || data.Clues[3].Kind != "missing_telemetry" {
		t.Fatalf("wrong clues: %+v", data.Clues)
	}
	req.IP, req.UA = "::ffff:192.0.2.0/120", "CODEX_CLI"
	filtered, err := scanAuditTest(ctx, svc, inst.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if filtered.ScannedRecords != 24 || filtered.MatchedRecords != 21 || filtered.IPBuckets[0].Requests != 20 ||
		!filtered.RecordsTruncated || filtered.Summary.TotalTokens != 210 || filtered.Summary.AmbiguousIPRecords != 0 ||
		!filtered.CoveredFrom.Equal(*data.CoveredFrom) || !filtered.CoveredTo.Equal(*data.CoveredTo) {
		t.Fatalf("filter, aggregate or coverage: %+v", filtered)
	}
	svc.analytics.mu.Lock()
	cached := len(svc.analytics.entries)
	svc.analytics.mu.Unlock()
	if cached != 0 {
		t.Fatalf("audit inserted %d entries into analytics cache", cached)
	}
	snapshots, err := store.ListSnapshotsSince(ctx, inst.ID, time.Time{}, 0)
	if err != nil || len(snapshots) != 0 {
		t.Fatalf("wrote poller snapshots: %d, %v", len(snapshots), err)
	}
}

func TestUsageAuditScanLimitsAndExactUA(t *testing.T) {
	client := &usageAuditTestClient{read: func(_ context.Context, _ TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
		p := usageAuditFixturePage((q.Page-1)*q.PageSize+1, q.PageSize, int64(q.Page+1))
		p.Total = ptr(int64(q.Page*q.PageSize + 1))
		return p, UpstreamFetchMeta{}, nil
	}}
	ctx := context.Background()
	svc, _, inst, req := newUsageAuditService(t, client)
	req.UAExact = "codex_cli/1.1.0"
	out, err := scanAuditTest(ctx, svc, inst.ID, req)
	if err != nil || out.MatchedRecords != 0 || out.ScannedRecords != 40 || out.NextPage == nil || *out.NextPage != 3 ||
		out.StopReason != "scan_limit" || !out.ScanTruncated || !out.HasMore || out.UpstreamTotal != nil {
		t.Fatalf("empty sample continuation: %+v, %v", out, err)
	}
	req.Page = ptr(50)
	out, err = scanAuditTest(ctx, svc, inst.ID, req)
	if err != nil || out.StopReason != "page_limit" || out.ScannedPages != 1 || out.HasMore || out.NextPage != nil || !out.ScanTruncated {
		t.Fatalf("page cap: %+v, %v", out, err)
	}
	req.Page, req.UserID, req.UAExact = ptr(1), ptr(int64(1)), "Codex_CLI/1.1.0"
	out, err = scanAuditTest(ctx, svc, inst.ID, req)
	if err != nil || out.MatchedRecords != 60 || !out.UpstreamTotalExact || out.UpstreamTotal == nil || *out.UpstreamTotal != 61 {
		t.Fatalf("scope total or exact UA: %+v, %v", out, err)
	}
}

func TestUsageAuditInstanceAndPolicyFences(t *testing.T) {
	change := map[string]func(*Service, uint) error{
		"rename": func(s *Service, id uint) error {
			_, err := s.UpdateInstance(context.Background(), id, UpdateInstanceInput{Name: ptr("Portal renamed")})
			return err
		},
		"rotate key": func(s *Service, id uint) error {
			_, err := s.UpdateInstance(context.Background(), id, UpdateInstanceInput{APIKey: ptr("rotated-fixture")})
			return err
		},
		"disable": func(s *Service, id uint) error {
			_, err := s.UpdateInstance(context.Background(), id, UpdateInstanceInput{Enabled: ptr(false)})
			return err
		},
		"delete": func(s *Service, id uint) error { return s.DeleteInstance(context.Background(), id) },
		"reload": func(s *Service, _ uint) error {
			s.ApplyRuntimeConfig(true, s.CurrentConfig(), config.ProxyConfig{}, config.UpstreamConfig{})
			return nil
		},
		"stop": func(s *Service, _ uint) error { s.Stop(); return nil },
	}
	for name, mutate := range change {
		t.Run(name, func(t *testing.T) {
			second := make(chan struct{})
			client := &usageAuditTestClient{read: func(ctx context.Context, _ TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
				if q.Page == 1 {
					return usageAuditFixturePage(1, 20, 3), UpstreamFetchMeta{}, nil
				}
				close(second)
				<-ctx.Done()
				return UsageAuditPage{}, UpstreamFetchMeta{}, ctx.Err()
			}}
			svc, _, inst, req := newUsageAuditService(t, client)
			done := make(chan error, 1)
			go func() {
				done <- svc.ScanUsageAudit(context.Background(), inst.ID, req, func(*UsageAuditResponse) error {
					return fmt.Errorf("prepared a response after the scan was invalidated")
				})
			}()
			select {
			case <-second:
			case <-time.After(3 * time.Second):
				t.Fatal("did not reach second page")
			}
			if err := mutate(svc, inst.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, ErrGenerationMismatch) {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("in-flight page did not cancel")
			}
		})
	}
}

func TestUsageAuditFinalCheckDuringPreparation(t *testing.T) {
	client := &usageAuditTestClient{read: func(context.Context, TargetEndpoint, UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
		return usageAuditFixturePage(1, 1, 1), UpstreamFetchMeta{}, nil
	}}
	svc, _, inst, req := newUsageAuditService(t, client)
	err := svc.ScanUsageAudit(context.Background(), inst.ID, req, func(*UsageAuditResponse) error {
		_, err := svc.UpdateInstance(context.Background(), inst.ID, UpdateInstanceInput{APIKey: ptr("new-fixture")})
		return err
	})
	if !errors.Is(err, ErrGenerationMismatch) {
		t.Fatalf("final check: %v", err)
	}
}
