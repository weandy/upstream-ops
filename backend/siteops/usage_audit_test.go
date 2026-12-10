package siteops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/ipgeo"
	"github.com/bejix/upstream-ops/backend/storage"
)

type auditFixture struct {
	svc   *Service
	store *storage.SiteOpsStore
	inst  *InstanceView
	ctx   context.Context
	now   time.Time
}

func newAuditFixture(t *testing.T) *auditFixture {
	t.Helper()
	db, err := storage.Open(storage.DBConfig{Path: filepath.Join(t.TempDir(), "cache.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err = storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher("audit-fixture-material")
	if err != nil {
		t.Fatal(err)
	}
	f := &auditFixture{ctx: context.Background(), now: time.Now().UTC().Add(time.Second), store: storage.NewSiteOpsStore(db)}
	f.svc = NewService(ServiceDeps{Store: NewStorageStore(f.store), Cipher: cipher, Validator: siteOpsTestValidator{}, Now: func() time.Time { return f.now }})
	f.inst = addTestSiteOpsInstance(t, f.svc, f.ctx)
	return f
}

func (f *auditFixture) epoch() storage.UsageAuditEpoch {
	return storage.UsageAuditEpoch{InstanceID: f.inst.ID, Generation: f.inst.Generation, CredGen: f.inst.CredGen}
}

func (f *auditFixture) state(t *testing.T, first, last string) storage.UsageAuditStateView {
	t.Helper()
	view, err := f.store.UsageAuditState(f.ctx, f.epoch(), first, last)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func (f *auditFixture) commit(t *testing.T, c storage.UsageAuditCommit) {
	t.Helper()
	lease, err := f.store.LeaseUsageAudit(f.ctx, f.inst.ID, "fixture", f.now, f.now.Add(time.Minute))
	if err != nil || lease == nil {
		t.Fatal(lease, err)
	}
	c.Now, c.Next, c.Status = f.now, f.now, storage.AuditIdle
	if err = f.store.CommitUsageAudit(f.ctx, *lease, c); err != nil {
		t.Fatal(err)
	}
}

func TestUsageAuditFullMatchSnapshotAndRawFilters(t *testing.T) {
	f := newAuditFixture(t)
	start := auditLocalDay(f.now).AddDate(0, 0, -1).UTC()
	window := UsageAuditWindow{start, start.Add(2 * time.Hour)}
	req := UsageAuditQueryRequest{UsageAuditStatusRequest: UsageAuditStatusRequest{UsageAuditEpoch: UsageAuditEpoch{f.inst.Generation, f.inst.CredGen}, Window: window}}
	req.PageSize = ptr(1)
	id := int64(9007199254740993)
	rawUA := "  Codex_CLI/0.9; (中)  "
	rawIP := "  2001:0DB8::A  "
	chain := "198.51.100.2, 2001:db8::1"
	row := UsageAuditRecord{ID: id, UserID: id, APIKeyID: id + 10, CreatedAt: start.Add(time.Hour), UserAgent: rawUA, IPAddress: rawIP}
	rows := []storage.SiteOpsUsageAuditLog{usageAuditStorageLog(row)}
	for i := int64(1); i <= 22; i++ {
		item := row
		item.ID -= i
		item.IPAddress, item.UserAgent = fmt.Sprintf("192.0.2.%d", i), fmt.Sprintf("Client/%d", i)
		if i == 1 {
			item.IPAddress = chain
		}
		rows = append(rows, usageAuditStorageLog(item))
	}
	f.commit(t, storage.UsageAuditCommit{Logs: rows, Users: []storage.SiteOpsUsageAuditUser{usageAuditStorageUser(usageAuditUserRecord{ID: id, Email: "  User@EXAMPLE.COM  ", State: "active"}, f.now)},
		Day: &storage.SiteOpsUsageAuditDay{SourceDate: start.In(usageAuditLocation).Format(time.DateOnly), Phase: storage.AuditDayVerified, VerifiedAt: &f.now, CoveredFromNS: start.UnixNano(), CoveredToNS: window.To.UnixNano()}})
	result, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || result.Total != 23 || len(result.Items) != 1 || result.Items[0].ID != UsageAuditID(id) || result.Items[0].UARaw != rawUA || result.Items[0].IPRaw != rawIP ||
		result.Summary.AmbiguousIPRecords != 1 || result.Summary.UniqueIPs != 22 || result.UABuckets.Total != 23 || len(result.UABuckets.Items) != 20 ||
		result.UserBuckets.Items[0].Email != "  User@EXAMPLE.COM  " || !result.Coverage.Complete {
		t.Fatalf("unexpected query %+v %v", result, err)
	}
	row.ID++
	row.CreatedAt = row.CreatedAt.Add(time.Second)
	f.commit(t, storage.UsageAuditCommit{Logs: []storage.SiteOpsUsageAuditLog{usageAuditStorageLog(row), rows[0]}, Users: []storage.SiteOpsUsageAuditUser{usageAuditStorageUser(usageAuditUserRecord{ID: id, Email: "updated@example.com", State: "active"}, f.now)}})
	req.Snapshot, req.Page = result.Snapshot, ptr(2)
	result2, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || result2.Total != 23 || result2.DataRevision != result.DataRevision || result2.Items[0].ID != UsageAuditID(id-1) ||
		result2.UserBuckets.Items[0].Email != result.UserBuckets.Items[0].Email {
		t.Fatalf("snapshot moved %+v %v", result2, err)
	}
	breakdown := UsageAuditBreakdownRequest{UsageAuditEpoch: req.UsageAuditEpoch, Snapshot: req.Snapshot, Dimension: "ua", UsageAuditPageRequest: UsageAuditPageRequest{Page: ptr(3), PageSize: ptr(10)}}
	got, err := f.svc.BreakdownUsageAudit(f.ctx, f.inst.ID, breakdown)
	if p, ok := got.(UsageAuditPageData[UsageAuditUABucket]); err != nil || !ok || p.Total != 23 || len(p.Items) != 3 {
		t.Fatal(got, err)
	}
	req.Filters.IP = "2001:db8::/32"
	if _, err = f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req); !errors.Is(err, ErrUsageAuditSnapshot) {
		t.Fatal(err)
	}
	req.Snapshot, req.Page, req.PageSize = "", nil, nil
	for _, tc := range []struct {
		filter UsageAuditFilters
		count  int
	}{
		{UsageAuditFilters{IP: "2001:db8::/32"}, 2}, {UsageAuditFilters{IP: "::ffff:192.0.2.0/120"}, 21},
		{UsageAuditFilters{IP: "192.0.2.22"}, 1}, {UsageAuditFilters{IPRawExact: &chain}, 1},
		{UsageAuditFilters{UAExact: &rawUA}, 2}, {UsageAuditFilters{UAExact: ptr(strings.TrimSpace(rawUA))}, 0},
		{UsageAuditFilters{UA: ptr("中)")}, 2}, {UsageAuditFilters{UA: ptr("codex_cli")}, 0},
		{UsageAuditFilters{UA: ptr("中)"), UAExclude: true}, 22}, {UsageAuditFilters{UA: ptr("codex_cli"), UAExclude: true}, 24},
	} {
		req.Filters = tc.filter
		result, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
		if err != nil || result.Total != tc.count {
			t.Fatalf("%+v: total=%d want=%d err=%v", tc.filter, result.Total, tc.count, err)
		}
	}
	req.Filters = UsageAuditFilters{UA: ptr("中)"), UAExact: &rawUA, UAExclude: true}
	if _, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("combining exact and exclude returned %v", err)
	}
}

func TestUsageAuditFilterOptions(t *testing.T) {
	f := newAuditFixture(t)
	f.svc.SetUsageAuditRetention(1)
	window := UsageAuditWindow{From: f.now.Add(-48 * time.Hour), To: f.now.Add(-time.Hour)}
	const chain = "198.51.100.2, 2001:db8::1"
	var logs []storage.SiteOpsUsageAuditLog
	for idx, row := range []struct {
		hours                         time.Duration
		model, upstream, path, ip, ua string
	}{
		{2, "z-model", "z-upstream", "/v1/z", "192.0.2.1", "Client/2"},
		{3, "a-model", "a-upstream", "/v1/a", chain, "  Client/中  "},
		{4, "a-model", "a-upstream", "/v1/a", chain, "  Client/中  "},
		{5, "z-model", "z-upstream", "/v1/z", "192.0.2.1", ""},
		{25, "expired", "expired", "/expired", "192.0.2.5", "expired"},
		{1, "outside", "outside", "/outside", "192.0.2.6", "outside"},
	} {
		logs = append(logs, usageAuditStorageLog(UsageAuditRecord{
			ID: int64(idx + 1), UserID: 10, APIKeyID: 20, CreatedAt: f.now.Add(-row.hours * time.Hour),
			Model: row.model, UpstreamModel: row.upstream, InboundEndpoint: row.path, IPAddress: row.ip, UserAgent: row.ua,
		}))
	}
	f.commit(t, storage.UsageAuditCommit{Logs: logs})
	epoch := UsageAuditEpoch{f.inst.Generation, f.inst.CredGen}
	query := UsageAuditQueryRequest{
		UsageAuditStatusRequest: UsageAuditStatusRequest{UsageAuditEpoch: epoch, Window: window},
		UsageAuditPageRequest:   UsageAuditPageRequest{PageSize: ptr(1)}, Scope: "detail",
	}
	query.Filters = UsageAuditFilters{UA: ptr("Client"), UAExclude: true}
	page, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, query)
	if err != nil || len(page.Items) != 1 || page.Total != 1 || page.Items[0].UARaw != "" {
		t.Fatalf("exclusion should include missing UA: %+v, %v", page, err)
	}
	for _, tc := range []struct {
		field, query string
		limit        *int
		items        []string
		total        int64
	}{
		{"model", "", ptr(1), []string{"a-model"}, 2},
		{"upstream_model", "", nil, []string{"a-upstream", "z-upstream"}, 2},
		{"inbound_endpoint", "v1", nil, []string{"/v1/a", "/v1/z"}, 2},
		{"ip", "2001", nil, []string{chain}, 1},
		{"ua", "  Client/中  ", nil, []string{"  Client/中  "}, 1},
		{"ua", "client/中", nil, []string{}, 0},
	} {
		req := UsageAuditFilterOptionsRequest{UsageAuditEpoch: epoch, Window: window, Field: tc.field, Query: tc.query, Limit: tc.limit}
		got, err := f.svc.UsageAuditFilterOptions(f.ctx, f.inst.ID, req)
		if err != nil || got.Items == nil || !slices.Equal(got.Items, tc.items) || got.Total != tc.total || got.Truncated != (tc.total > int64(len(tc.items))) {
			t.Errorf("%s query %q: %+v, %v", tc.field, tc.query, got, err)
		}
	}
	for _, bad := range []struct {
		field, query string
		limit        *int
	}{
		{"user_id", "", nil}, {"ua", strings.Repeat("中", 201), nil}, {"ua", "", ptr(0)}, {"ua", "", ptr(201)},
	} {
		req := UsageAuditFilterOptionsRequest{UsageAuditEpoch: epoch, Window: window, Field: bad.field, Query: bad.query, Limit: bad.limit}
		if _, err := f.svc.UsageAuditFilterOptions(f.ctx, f.inst.ID, req); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("invalid options request returned %v", err)
		}
	}
}

func TestUsageAuditMissingTelemetryUnionAndCoverage(t *testing.T) {
	for _, tc := range []struct {
		complete bool
		extra    int
		want     bool
	}{
		{false, 0, false}, {true, 0, true}, {true, 1, false}, {true, 2, false},
	} {
		a := auditAggregation{clients: make(map[string]UsageAuditClientBucket), uas: make(map[string]UsageAuditUABucket)}
		a.add(storage.SiteOpsUsageAuditLog{})
		a.add(storage.SiteOpsUsageAuditLog{UARaw: []byte("ua")})
		a.add(storage.SiteOpsUsageAuditLog{IPRaw: []byte("chain"), IPAmbiguous: true, UARaw: []byte("ua")})
		for i := 0; i < tc.extra; i++ {
			a.add(storage.SiteOpsUsageAuditLog{IPRaw: []byte("ip"), UARaw: []byte("ua")})
		}
		r := a.rank(tc.complete, nil)
		if (len(r.clues) > 0) != tc.want || a.summary.MissingTelemetryRecords != 2 || a.summary.MissingIPRecords != 2 ||
			a.summary.MissingUARecords != 1 || a.summary.AmbiguousIPRecords != 1 {
			t.Fatal(tc, a.summary, r.clues)
		}
	}
}

type auditUpstreamFixture struct {
	rows      map[string][]UsageAuditRecord
	calls     []UsageAuditPageQuery
	userCalls []int64
	listCalls int
	err       error
}

func (f *auditUpstreamFixture) FetchUsageLogsPage(_ context.Context, _ TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
	f.calls = append(f.calls, q)
	if f.err != nil {
		return UsageAuditPage{}, UpstreamFetchMeta{RetryAfter: ptr(10 * time.Second)}, f.err
	}
	source := f.rows[q.Range.StartDate]
	values := slices.Clone(source)
	if q.Descending {
		slices.Reverse(values)
	}
	i := min(len(values), (q.Page-1)*q.PageSize)
	values = values[i:min(len(values), i+q.PageSize)]
	if values == nil {
		values = []UsageAuditRecord{}
	}
	return UsageAuditPage{Items: values, Total: ptr(int64(len(source)))}, UpstreamFetchMeta{}, nil
}
func (f *auditUpstreamFixture) FetchUsageAuditUsers(context.Context, TargetEndpoint, int) (MailDirectoryPage[usageAuditUserRecord], UpstreamFetchMeta, error) {
	f.listCalls++
	return MailDirectoryPage[usageAuditUserRecord]{Items: []usageAuditUserRecord{{ID: 8, Email: " Case@EXAMPLE.COM ", State: "active"}}, HasMore: ptr(false)}, UpstreamFetchMeta{}, nil
}
func (f *auditUpstreamFixture) FetchUsageAuditUser(_ context.Context, _ TargetEndpoint, id int64) (usageAuditUserRecord, UpstreamFetchMeta, error) {
	f.userCalls = append(f.userCalls, id)
	if id == 9 {
		return usageAuditUserRecord{}, UpstreamFetchMeta{}, errAuditUserMissing
	}
	return usageAuditUserRecord{ID: id, Email: " User+Tag@Example.Com ", State: "active"}, UpstreamFetchMeta{}, nil
}

func TestUsageAuditWorkerDriftBackoffDirectoryAndMidnight(t *testing.T) {
	f := newAuditFixture(t)
	f.now = auditLocalDay(f.now).AddDate(0, 0, 1).Add(-time.Second)
	day := auditLocalDay(f.now)
	date := day.Format(time.DateOnly)
	up := &auditUpstreamFixture{rows: map[string][]UsageAuditRecord{}}
	for i := int64(1); i <= 125; i++ {
		up.rows[date] = append(up.rows[date], UsageAuditRecord{ID: 2 * i, UserID: 7 + i%3, CreatedAt: day.Add(time.Hour), IPAddress: "2001:db8::2", UserAgent: " Codex/1.0 "})
	}
	up.rows[date][124].APIKeyID, up.rows[date][124].APIKeyName = 10, "  Latest name  "
	step := func() { f.svc.runUsageAuditStep(f.ctx, up, f.inst.ID, "fixture") }
	step()
	if v := f.state(t, date, date); len(v.Days) != 1 || v.Days[0].UpperID != 250 {
		t.Fatal(v)
	}
	step()
	if v := f.state(t, date, date); v.Sync.DataRevision != 1 || v.Days[0].CommittedPages != 1 {
		t.Fatal(v)
	}
	// A late row before the committed ascending boundary shifts the following page.
	row := up.rows[date][0]
	row.ID = 1
	up.rows[date] = append([]UsageAuditRecord{row}, up.rows[date]...)
	step()
	step()
	if v := f.state(t, date, date); v.Sync.LastErrorCode != auditPageDriftCode || v.Days[0].PageSize != 0 {
		t.Fatal(v)
	}
	f.now = f.now.Add(3 * time.Second)
	tomorrow := auditLocalDay(f.now).Format(time.DateOnly)
	up.err = ErrRateLimited
	for i := 0; i < 4; i++ {
		step()
	}
	if v := f.state(t, date, tomorrow); v.Sync.Status != storage.AuditBackoff || v.BackoffUntil == nil || len(v.Days) != 1 {
		t.Fatal(v)
	}
	n := len(up.calls)
	step()
	if len(up.calls) != n {
		t.Fatal("upstream called before backoff elapsed")
	}
	f.now = f.now.Add(11 * time.Second)
	up.err = nil
	for i := 0; i < 36; i++ {
		step()
		f.now = f.now.Add(time.Second)
	}
	v := f.state(t, date, tomorrow)
	if len(v.Days) != 2 || v.Days[0].Phase != storage.AuditDayVerified || v.Days[1].Phase != storage.AuditDayVerified ||
		v.Days[0].CoveredToNS != day.AddDate(0, 0, 1).UnixNano() || v.Days[1].TotalPages == nil || *v.Days[1].TotalPages != 0 || up.listCalls == 0 {
		t.Fatal(v, up.listCalls)
	}
	for _, id := range []int64{7, 9} {
		if !slices.Contains(up.userCalls, id) {
			t.Fatalf("no detail request for %d: %v", id, up.userCalls)
		}
	}
	directory, _, err := f.store.SearchUsageAuditUsers(f.ctx, f.inst.ID, v.Sync.CacheID, "", []int64{7, 8, 9}, 0, 10)
	if err != nil || len(directory) != 3 || string(directory[0].Email) != " User+Tag@Example.Com " || string(directory[1].Email) != " Case@EXAMPLE.COM " ||
		directory[2].State != storage.AuditUserMissing || directory[2].NextFetchAt == nil {
		t.Fatal(directory, err)
	}
	keys, err := f.store.UsageAuditAPIKeys(f.ctx, storage.UsageAuditLogFilter{InstanceID: f.inst.ID, CacheID: v.Sync.CacheID}, []int64{10})
	if err != nil || len(keys) != 1 || string(keys[0].Name) != "  Latest name  " {
		t.Fatal("inline key name was not saved at the page checkpoint", err)
	}
}

func TestUsageAuditWorkerBackfillsDefaultWindowAndKeepsVerifiedDays(t *testing.T) {
	for _, tc := range []struct {
		name      string
		retention int
		legacy    bool
		days      int
	}{
		{"new cache", 90, false, 30},
		{"existing cache", 90, true, 30},
		{"short retention", 8, true, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAuditFixture(t)
			f.svc.SetUsageAuditRetention(tc.retention)
			f.now = auditLocalDay(f.now).Add(36 * time.Hour).UTC()
			today := auditLocalDay(f.now)
			verifiedAt := f.now
			savedDate := today.AddDate(0, 0, -3).Format(time.DateOnly)
			if tc.legacy {
				f.commit(t, storage.UsageAuditCommit{Day: &storage.SiteOpsUsageAuditDay{
					SourceDate: savedDate, Phase: storage.AuditDayVerified, VerifiedAt: &verifiedAt,
					CoveredFromNS: today.AddDate(0, 0, -3).UnixNano(), CoveredToNS: today.AddDate(0, 0, -2).UnixNano(),
				}})
			}
			up := &auditUpstreamFixture{}
			step := func() {
				t.Helper()
				lease, err := f.store.LeaseUsageAudit(f.ctx, f.inst.ID, "window", f.now, f.now.Add(auditLeaseTime))
				if err != nil || lease == nil {
					t.Fatal(lease, err)
				}
				lookback := storage.UsageAuditDefaultLookback
				if tc.legacy {
					lookback = 24 * time.Hour
				}
				lease.DesiredFromNS = verifiedAt.Add(-lookback).UnixNano()
				out, _, err := f.svc.collectUsageAudit(f.ctx, up, *lease, f.now)
				if err != nil {
					t.Fatal(err)
				}
				out.Now = f.now
				if err := f.store.CommitUsageAudit(f.ctx, *lease, out); err != nil {
					t.Fatal(err)
				}
			}
			wantDates := make([]string, 0, tc.days+1)
			for i := 0; i <= tc.days; i++ {
				date := today.AddDate(0, 0, -i).Format(time.DateOnly)
				if !tc.legacy || date != savedDate {
					wantDates = append(wantDates, date)
				}
			}
			for i := 0; i < len(wantDates)+8 && len(up.calls) < len(wantDates); i++ {
				step()
			}
			var dates []string
			for _, call := range up.calls {
				dates = append(dates, call.Range.StartDate)
			}
			if !slices.Equal(dates, wantDates) {
				t.Fatalf("backfill dates = %v, want %v", dates, wantDates)
			}
			f.now = f.now.Add(auditRecheckEvery)
			for i := 0; i < 8 && len(up.calls) < len(dates)+3; i++ {
				step()
			}
			for i, call := range up.calls[len(dates):] {
				if want := today.AddDate(0, 0, -i).Format(time.DateOnly); call.Range.StartDate != want {
					t.Fatalf("after backfill got date %s, want %s", call.Range.StartDate, want)
				}
			}
			if len(up.calls) != len(dates)+3 {
				t.Fatalf("expected current day and two rechecks after backfill, got %d calls", len(up.calls)-len(dates))
			}
		})
	}
}

func TestUsageAuditClientSortRawAndCredentialIsolation(t *testing.T) {
	const adminKey = "fixture-private-audit-key"
	now := time.Now().UTC()
	var echo atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("x-api-key") != adminKey {
			t.Error("missing admin key")
		}
		switch r.URL.Path {
		case adminPath + "/usage":
			if q.Get("sort_by") != "id" || q.Get("sort_order") != "asc" || q.Get("exact_total") != "true" || q.Get("start_date") != "2026-12-01" ||
				q.Get("end_date") != "2026-12-01" || q.Get("timezone") != "Asia/Shanghai" {
				t.Error(r.URL.RawQuery)
			}
			ua := "  客户端 (A); Mozilla/5.0  "
			if echo.Load() {
				ua = adminKey
			}
			_ = json.NewEncoder(w).Encode(UsageAuditPage{Items: []UsageAuditRecord{{ID: 1, CreatedAt: now, UserAgent: ua, IPAddress: " 2001:0DB8::1 "}}})
		case adminPath + "/users/7":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, adminKey)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	cfg := config.SiteOpsConfig{AllowLoopback: true, PerInstanceMaxConcurrency: 1}
	client := NewClient(cfg, config.ProxyConfig{}, config.UpstreamConfig{}, nil, nil)
	target := TargetEndpoint{BaseURL: server.URL, APIKey: adminKey, InstanceID: 1, Generation: 1, CredGen: 1}
	q := UsageAuditPageQuery{Range: AnalyticsDateRange{StartDate: "2026-12-01", EndDate: "2026-12-01"}, Page: 1, PageSize: 20, ExactTotal: true}
	result, _, err := client.FetchUsageLogsPage(context.Background(), target, q)
	if err != nil || len(result.Items) != 1 || result.Items[0].UserAgent != "  客户端 (A); Mozilla/5.0  " || result.Items[0].IPAddress != " 2001:0DB8::1 " {
		t.Fatal(result, err)
	}
	echo.Store(true)
	result, meta, err := client.FetchUsageLogsPage(context.Background(), target, q)
	if err == nil || len(result.Items) != 0 || strings.Contains(meta.SanitizedError, adminKey) {
		t.Fatal(result, meta, err)
	}
	_, meta, err = client.FetchUsageAuditUser(context.Background(), target, 7)
	if !errors.Is(err, errAuditUserMissing) || strings.Contains(meta.SanitizedError, adminKey) {
		t.Fatal(meta, err)
	}
}

func TestUsageAuditAPIKeyNameProjection(t *testing.T) {
	const adminKey = "fixture-audit-admin-credential"
	const rawName = "  客户密钥 @Example  "
	const flatName = " Batch / reports "
	secret := "sk-" + strings.Repeat("x", 32)
	now := time.Now().UTC().Format(time.RFC3339)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case adminPath + "/usage":
			fmt.Fprintf(w, `{"items":[
				{"id":1,"api_key_id":10,"created_at":%q,"api_key":{"name":%q,"key":%q},"api_key_name":"other"},
				{"id":2,"api_key_id":11,"created_at":%q,"api_key_name":%q},
				{"id":3,"api_key_id":12,"created_at":%q,"api_key_name":%q},
				{"id":4,"api_key_id":13,"created_at":%q,"api_key":{"name":%q}},
				{"id":5,"api_key_id":14,"created_at":%q,"api_key_name":%q}
			]}`, now, rawName, secret, now, flatName, now, secret, now, adminKey,
				now, strings.Repeat("x", auditAPIKeyNameMaxBytes+1))
		case adminPath + "/users/7/api-keys":
			if r.URL.Query().Get("page") != "2" || r.URL.Query().Get("page_size") != "100" {
				t.Error(r.URL.RawQuery)
			}
			w.Header().Set("ETag", "\"private\"")
			fmt.Fprintf(w, `{"code":0,"data":{"page":2,"page_size":100,"total":103,"items":[
				{"id":10,"name":%q,"key":%q},
				{"id":11,"name":%q},
				{"id":12,"name":%q}
			]}}`, rawName, secret, adminKey, "APP_SECRET=fixture-value")
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := NewClient(config.SiteOpsConfig{AllowLoopback: true, PerInstanceMaxConcurrency: 1}, config.ProxyConfig{}, config.UpstreamConfig{}, nil, nil)
	target := TargetEndpoint{BaseURL: server.URL, APIKey: adminKey, InstanceID: 1, Generation: 1, CredGen: 1}
	page, _, err := client.FetchUsageLogsPage(context.Background(), target, UsageAuditPageQuery{Page: 1, PageSize: 20})
	if err != nil || len(page.Items) != 5 {
		t.Fatalf("usage projection has %d rows: %v", len(page.Items), err)
	}
	for i, want := range []string{rawName, flatName, "", "", ""} {
		if page.Items[i].APIKeyName != want {
			t.Fatalf("unexpected usage key name at row %d", i)
		}
	}
	keys, meta, err := client.FetchUsageAuditAPIKeys(context.Background(), target, 7, 2)
	if err != nil || len(keys.Items) != 3 || keys.Items[0].Name != rawName || keys.Items[1].Name != "" || keys.Items[2].Name != "" ||
		keys.HasMore == nil || *keys.HasMore || meta.ETag != "" {
		t.Fatal("unexpected key directory projection", err)
	}
}

type auditKeyUpstreamFixture struct {
	auditUpstreamFixture
	keyPages []int
}

func (f *auditKeyUpstreamFixture) FetchUsageAuditAPIKeys(_ context.Context, _ TargetEndpoint, userID int64, page int) (AnalyticsPage[usageAuditAPIKeyRecord], UpstreamFetchMeta, error) {
	if userID != 8 {
		return AnalyticsPage[usageAuditAPIKeyRecord]{}, UpstreamFetchMeta{}, errAuditUserMissing
	}
	f.keyPages = append(f.keyPages, page)
	if page == 1 {
		return AnalyticsPage[usageAuditAPIKeyRecord]{Items: []usageAuditAPIKeyRecord{{ID: 99, Name: "Another key"}}, HasMore: ptr(true)}, UpstreamFetchMeta{}, nil
	}
	return AnalyticsPage[usageAuditAPIKeyRecord]{Items: []usageAuditAPIKeyRecord{{ID: 10, Name: "  历史 Key  "}}, HasMore: ptr(false)}, UpstreamFetchMeta{}, nil
}

func TestUsageAuditAPIKeyLookupEnrichesHistoricalRowsAndClues(t *testing.T) {
	f := newAuditFixture(t)
	f.svc.SetUsageAuditRetention(1)
	f.now = auditLocalDay(f.now).Add(36 * time.Hour).UTC()
	today := auditLocalDay(f.now)
	last := today.Format(time.DateOnly)
	yesterday := today.AddDate(0, 0, -1)
	first := yesterday.Format(time.DateOnly)
	records := []UsageAuditRecord{
		{ID: 1, UserID: 8, APIKeyID: 10, CreatedAt: f.now.Add(-2 * time.Minute), IPAddress: "192.0.2.1", UserAgent: "Codex/1.0"},
		{ID: 2, UserID: 8, APIKeyID: 10, CreatedAt: f.now.Add(-time.Minute), IPAddress: "198.51.100.1", UserAgent: "Cursor/1.0"},
	}
	f.commit(t, storage.UsageAuditCommit{Logs: []storage.SiteOpsUsageAuditLog{usageAuditStorageLog(records[0]), usageAuditStorageLog(records[1])},
		Day: &storage.SiteOpsUsageAuditDay{SourceDate: last, Phase: storage.AuditDayVerified,
			VerifiedAt: &f.now, CoveredFromNS: today.UnixNano(), CoveredToNS: f.now.UnixNano()}})
	f.commit(t, storage.UsageAuditCommit{Day: &storage.SiteOpsUsageAuditDay{SourceDate: first, Phase: storage.AuditDayVerified,
		VerifiedAt: &f.now, CoveredFromNS: yesterday.UnixNano(), CoveredToNS: today.UnixNano()}})

	req := UsageAuditQueryRequest{UsageAuditStatusRequest: UsageAuditStatusRequest{
		UsageAuditEpoch: UsageAuditEpoch{f.inst.Generation, f.inst.CredGen}, Window: UsageAuditWindow{today.UTC(), f.now},
	}}
	initial, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || initial.Total != 2 || initial.Items[0].APIKeyName != "" || initial.Clues.Total != 2 {
		t.Fatal("unexpected historical snapshot", err)
	}
	up := &auditKeyUpstreamFixture{}
	for i := 0; i < 10; i++ {
		f.svc.runUsageAuditStep(f.ctx, up, f.inst.ID, "keys")
		f.now = f.now.Add(time.Second)
	}
	if !slices.Equal(up.keyPages, []int{1, 2}) || len(up.calls) != 0 {
		t.Fatalf("directory pages = %v, log calls = %d", up.keyPages, len(up.calls))
	}
	req.Snapshot = initial.Snapshot
	result, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || result.Total != 2 || result.DataRevision != initial.DataRevision ||
		result.Items[0].APIKeyName != "  历史 Key  " || result.Items[1].APIKeyName != "  历史 Key  " {
		t.Fatal("existing snapshot could not resolve historical key names", err)
	}
	locator := &testAuditLocator{label: "fixture"}
	f.svc.SetIPLocator(locator)
	value, err := f.svc.BreakdownUsageAudit(f.ctx, f.inst.ID, UsageAuditBreakdownRequest{UsageAuditEpoch: req.UsageAuditEpoch, Snapshot: req.Snapshot, Dimension: "clues"})
	clues, ok := value.(UsageAuditIPPageData[UsageAuditClue])
	if err != nil || !ok || clues.Total != 2 || len(clues.IPMeta) != 2 || locator.calls != 2 {
		t.Fatal("could not read clues", err)
	}
	for i, clue := range clues.Items {
		if clue.APIKeyName != "  历史 Key  " || result.Clues.Items[i].APIKeyName != clue.APIKeyName {
			t.Fatal("clue name did not match the directory")
		}
	}
	raw, err := json.Marshal(UsageAuditClue{Kind: "missing_telemetry"})
	if err != nil || !strings.Contains(string(raw), `"api_key_name":""`) {
		t.Fatal("unnamed clues must emit an empty string", err)
	}
}

func TestUsageAuditSingleSlotYieldsToQueuedForeground(t *testing.T) {
	client := NewClient(config.SiteOpsConfig{PerInstanceMaxConcurrency: 1}, config.ProxyConfig{}, config.UpstreamConfig{}, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := client.acquire(ctx, 1, time.Second, true, true); err != nil {
		t.Fatal(err)
	}
	foreground := make(chan error, 1)
	go func() { foreground <- client.acquire(ctx, 1, time.Second, false) }()
	for {
		client.mu.Lock()
		n := client.slots[1].foregroundQueued
		client.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	client.release(1, true)
	if err := client.acquire(ctx, 1, time.Second, true, true); !errors.Is(err, ErrQueueTimeout) {
		t.Fatal(err)
	}
	if err := <-foreground; err != nil {
		t.Fatal(err)
	}
	client.release(1)
	if err := client.acquire(ctx, 1, time.Second, true, true); err != nil {
		t.Fatal(err)
	}
	client.release(1, true)
}

func TestUsageAuditRetentionCoverageAndEmailOrdering(t *testing.T) {
	f := newAuditFixture(t)
	req := UsageAuditStatusRequest{UsageAuditEpoch: UsageAuditEpoch{1, 1}, Window: UsageAuditWindow{f.now.Add(-100 * 24 * time.Hour), f.now.Add(-89 * 24 * time.Hour)}}
	status, scheduled, err := f.svc.UsageAuditSyncStatus(f.ctx, f.inst.ID, req, true, false)
	if err != nil || !scheduled || len(status.ExpiredRanges) != 1 || len(status.MissingRanges) != 1 || status.Complete {
		t.Fatal(status, scheduled, err)
	}
	f.svc.SetUsageAuditRetention(0)
	status, _, err = f.svc.UsageAuditSyncStatus(f.ctx, f.inst.ID, req, false, false)
	if err != nil || len(status.ExpiredRanges) != 0 {
		t.Fatal(status, err)
	}
	var users []storage.SiteOpsUsageAuditUser
	for i, email := range []string{"OtherFoo@EXAMPLE.com", "Foo@Example.Com.other", "FOO@EXAMPLE.COM", "foo@example.com", "  Foo@Example.Com  "} {
		users = append(users, usageAuditStorageUser(usageAuditUserRecord{ID: int64(i + 1), Email: email, State: "active"}, f.now))
	}
	f.commit(t, storage.UsageAuditCommit{Users: users})
	found, err := f.svc.SearchUsageAuditUsers(f.ctx, f.inst.ID, UsageAuditUserRequest{UsageAuditEpoch: req.UsageAuditEpoch, Q: "FoO@Example.Com"})
	if err != nil || found.Total != 5 {
		t.Fatal(found, err)
	}
	var ids []string
	for _, user := range found.Items {
		ids = append(ids, strconv.FormatInt(int64(user.UserID), 10))
	}
	if strings.Join(ids, ",") != "3,4,2,5,1" || found.Items[3].Email != "  Foo@Example.Com  " {
		t.Fatal(ids, found.Items)
	}
}

func TestPickUsageAuditDayHonorsDesiredTodayIncremental(t *testing.T) {
	todayStart := time.Date(2026, 12, 6, 0, 0, 0, 0, usageAuditLocation)
	verifiedAt := todayStart.Add(time.Hour + 21*time.Minute + 33*time.Second).UTC()
	now := verifiedAt.Add(7 * time.Second)
	days := []storage.SiteOpsUsageAuditDay{{
		SourceDate:    todayStart.Format(time.DateOnly),
		Phase:         storage.AuditDayVerified,
		CoveredFromNS: todayStart.UTC().UnixNano(),
		CoveredToNS:   verifiedAt.UnixNano(),
		VerifiedAt:    &verifiedAt,
	}}
	// 未主动推进 desiredToNS 且距离上次同步仅 7 秒，不重复拉取。
	if day, _, _, _ := pickUsageAuditDay(days, todayStart.UTC(), now, 1, verifiedAt.UnixNano()); day != nil {
		t.Fatalf("expected nil within cooldown when desiredToNS already covered, got %+v", day)
	}
	// 显式 /sync/ensure 推进 desiredToNS 到 now 时，应立即触发当天轻量增量同步（full=false）。
	day, _, hi, full := pickUsageAuditDay(days, todayStart.UTC(), now, 1, now.UnixNano())
	if day == nil || full || !hi.Equal(now) {
		t.Fatalf("expected incremental today sync, got day=%+v full=%v hi=%v", day, full, hi)
	}
}

type testAuditLocator struct {
	ipgeo.NopLocator
	calls int
	label string
}

func (l *testAuditLocator) LookupAddr(addr netip.Addr) (ipgeo.Location, bool) {
	l.calls++
	return ipgeo.Location{Label: l.label}, true
}

func TestUsageAuditDetailFiltersAndIPMetaOnPinnedRevision(t *testing.T) {
	f := newAuditFixture(t)
	start := auditLocalDay(f.now).AddDate(0, 0, -1).UTC()
	window := UsageAuditWindow{start, start.Add(time.Hour)}
	upstream := "model-v2"
	endpoint := "/v1/responses"
	const ip = "192.0.2.1"
	const ipv6 = "2001:db8::a"
	const chain = "192.0.2.1, 192.0.2.2"
	makeLog := func(id int64, model, path, ipRaw string) storage.SiteOpsUsageAuditLog {
		return usageAuditStorageLog(UsageAuditRecord{ID: id, UserID: 10, APIKeyID: 11,
			CreatedAt: start.Add(time.Minute), Model: "model", UpstreamModel: model, InboundEndpoint: path, IPAddress: ipRaw, UserAgent: "curl/8.0"})
	}
	f.commit(t, storage.UsageAuditCommit{Logs: []storage.SiteOpsUsageAuditLog{
		makeLog(1, upstream, endpoint, ip),
		makeLog(2, upstream, endpoint, "  ::ffff:192.0.2.1  "),
		makeLog(3, upstream, endpoint, "2001:0DB8::A"),
		makeLog(4, upstream, endpoint, chain),
		makeLog(5, "MODEL-V2", endpoint, ip),
		makeLog(6, upstream, "/v1/messages", ip),
	}})
	req := UsageAuditQueryRequest{
		UsageAuditStatusRequest: UsageAuditStatusRequest{UsageAuditEpoch: UsageAuditEpoch{f.inst.Generation, f.inst.CredGen}, Window: window},
		UsageAuditPageRequest:   UsageAuditPageRequest{PageSize: ptr(2)},
		Filters:                 UsageAuditFilters{UpstreamModel: upstream, InboundEndpoint: endpoint, IPAmbiguous: ptr(false)},
		Scope:                   "detail",
	}
	locator := &testAuditLocator{label: "first"}
	f.svc.SetIPLocator(locator)
	first, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || first.Total != 3 || first.Summary.Requests != 3 || len(first.Items) != 2 ||
		first.Items[0].IP != ipv6 || first.Items[1].IP != ip || len(first.IPMeta) != 2 || locator.calls != 2 ||
		first.IPBuckets.Items == nil || first.IPBuckets.Total != 0 || first.Clues.Items == nil || first.Clues.Total != 0 {
		t.Fatalf("unexpected detail: %+v, lookups=%d, err=%v", first, locator.calls, err)
	}
	f.commit(t, storage.UsageAuditCommit{Logs: []storage.SiteOpsUsageAuditLog{makeLog(7, upstream, endpoint, "192.0.2.9")}})
	locator = &testAuditLocator{label: "live"}
	f.svc.SetIPLocator(locator)
	req.Snapshot, req.Page = first.Snapshot, ptr(2)
	second, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || second.Total != 3 || len(second.Items) != 1 || second.Items[0].ID != 1 ||
		second.DataRevision != first.DataRevision || len(second.IPMeta) != 1 || second.IPMeta[ip].Label != "live" || locator.calls != 1 {
		t.Fatalf("detail pagination changed snapshot: %+v %v", second, err)
	}
	req.Scope = "full"
	locator.calls = 0
	full, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || full.Total != 3 || full.Snapshot != first.Snapshot || full.Summary.UniqueIPs != 2 ||
		full.UABuckets.Total != 1 || full.IPBuckets.Total != 2 || len(full.IPMeta) != 2 || locator.calls != 2 {
		t.Fatalf("full upgrade changed revision or missed deduplication: %+v %v", full, err)
	}
	req.Scope = ""
	legacy, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || legacy.Snapshot != full.Snapshot || legacy.Summary != full.Summary {
		t.Fatalf("empty scope changed legacy full mode: %+v %v", legacy, err)
	}
	breakdown, err := f.svc.BreakdownUsageAudit(f.ctx, f.inst.ID, UsageAuditBreakdownRequest{
		UsageAuditEpoch: req.UsageAuditEpoch, Snapshot: first.Snapshot, Dimension: "ip",
	})
	ips, ok := breakdown.(UsageAuditIPPageData[UsageAuditIPBucket])
	if err != nil || !ok || len(ips.Items) != 2 || len(ips.IPMeta) != 2 {
		t.Fatalf("unexpected IP breakdown: %+v %v", breakdown, err)
	}
	for _, filter := range []UsageAuditFilters{
		{UpstreamModel: "model", InboundEndpoint: endpoint, IPAmbiguous: ptr(false)},
		{UpstreamModel: upstream, InboundEndpoint: "/v1/chat/completions", IPAmbiguous: ptr(false)},
		{UpstreamModel: upstream, InboundEndpoint: endpoint, IPAmbiguous: ptr(true)},
	} {
		changed := req
		changed.Filters = filter
		if _, err = f.svc.QueryUsageAudit(f.ctx, f.inst.ID, changed); !errors.Is(err, ErrUsageAuditSnapshot) {
			t.Fatalf("snapshot accepted a changed filter %+v: %v", filter, err)
		}
	}
	req.Scope, req.Snapshot, req.Page, req.Filters.IPAmbiguous = "detail", "", nil, ptr(true)
	ambiguous, err := f.svc.QueryUsageAudit(f.ctx, f.inst.ID, req)
	if err != nil || ambiguous.Total != 1 || len(ambiguous.Items) != 1 || ambiguous.Items[0].IP != "" || !ambiguous.Items[0].IPAmbiguous || len(ambiguous.IPMeta) != 0 {
		t.Fatalf("unexpected ambiguous IP projection: %+v %v", ambiguous, err)
	}
}
