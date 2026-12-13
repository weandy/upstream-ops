package siteops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/config"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/storage"
)

type audienceFixture struct {
	MailAudienceClient
	pages  [][]userWire
	subs   []MailDirectorySubscription
	groups []SanitizedGroupInfo
	total  *int64
	calls  int
}

func (f *audienceFixture) FetchMailUsersPage(ctx context.Context, inst TargetEndpoint, n int, project MailProjectAddress) (MailDirectoryPage[MailDirectoryUser], UpstreamFetchMeta, error) {
	f.calls++
	if n > len(f.pages) {
		return MailDirectoryPage[MailDirectoryUser]{}, UpstreamFetchMeta{}, errors.New("unexpected extra page")
	}
	page := MailDirectoryPage[MailDirectoryUser]{Page: ptr(n), PageSize: ptr(len(f.pages[0])), HasMore: ptr(n < len(f.pages)), Total: f.total}
	for _, w := range f.pages[n-1] {
		u := MailDirectoryUser{
			ID:                   w.ID,
			Role:                 w.Role,
			Status:               w.Status,
			CreatedAt:            w.CreatedAt,
			BalanceUSD:           w.Balance,
			AllowedGroups:        w.AllowedGroups,
			RestrictPublicGroups: w.RestrictPublicGroups,
		}
		if u.Status == "active" && u.Role == "user" {
			p, e := project(u, w.Email)
			if e != nil {
				return page, UpstreamFetchMeta{}, e
			}
			u.Address = p
		}
		page.Items = append(page.Items, u)
	}
	return page, UpstreamFetchMeta{}, nil
}
func (f *audienceFixture) FetchMailSubscriptionsPage(context.Context, TargetEndpoint, int) (MailDirectoryPage[MailDirectorySubscription], UpstreamFetchMeta, error) {
	return MailDirectoryPage[MailDirectorySubscription]{Items: f.subs, HasMore: ptr(false)}, UpstreamFetchMeta{}, nil
}
func (f *audienceFixture) FetchAnalyticsGroups(context.Context, TargetEndpoint) ([]SanitizedGroupInfo, UpstreamFetchMeta, error) {
	return f.groups, UpstreamFetchMeta{}, nil
}
func (f *audienceFixture) FetchUsersUsageBatch(context.Context, TargetEndpoint, []int64) (map[int64]SanitizedUserQuickUsage, UpstreamFetchMeta, error) {
	return nil, UpstreamFetchMeta{}, nil
}
func audienceSetup(t *testing.T) (*audienceFixture, MailAudienceOptions) {
	now := time.Now()
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	c, _ := crypto.NewCipher(t.Name())
	u := func(id int64, email string) userWire {
		return userWire{ID: id, Email: email, Role: "user", Status: "active", CreatedAt: &from, Balance: ptr(25.0)}
	}
	f := &audienceFixture{pages: [][]userWire{{u(5, "first@example.com"), u(2, "second@example.com")}, {u(1, "FIRST@example.com"), u(4, "fourth@example.com")}}, subs: []MailDirectorySubscription{{ID: 1, UserID: 2, GroupID: 8, GroupName: "A", Status: "active", StartsAt: &from, ExpiresAt: &until}}}
	o := MailAudienceOptions{AsOf: now, Spec: MailAudienceSpec{Mode: MailAudienceModeAll}, Scope: storage.MailScopeKey{InstanceID: 1, TargetBinding: "A"}, Seed: make([]byte, 32), Cipher: c, FindSuppressed: func(context.Context, storage.MailScopeKey, []string) (map[string]bool, error) { return nil, nil }}
	return f, o
}
func TestMailAudienceModes(t *testing.T) {
	f, o := audienceSetup(t)
	hash, _ := MailEmailHash(o.Seed, "fourth@example.com")
	o.FindSuppressed = func(context.Context, storage.MailScopeKey, []string) (map[string]bool, error) {
		return map[string]bool{hash: true}, nil
	}
	r, e := ResolveMailAudience(context.Background(), f, o)
	if e != nil || len(r.Rows) != 0 || r.Preview.RecipientCount != 2 || r.Preview.DuplicateCount != 1 || r.Preview.SuppressedCount != 1 || r.Preview.Samples[0].UserID != 1 {
		t.Fatal(r, e)
	}
	o.Spec = MailAudienceSpec{Mode: MailAudienceModeSelected, UserIDs: []int64{5, 2, 2}}
	f.calls = 0
	r, e = ResolveMailAudience(context.Background(), f, o)
	if e != nil || f.calls != 1 || r.Preview.RecipientCount != 2 {
		t.Fatal("selected early stop", r, e)
	}
	o.Spec = MailAudienceSpec{Mode: MailAudienceModeGroups, GroupIDs: []int64{8}}
	o.BatchID = 7
	o.UsedVars = []MailTemplateVar{MailTemplateVarPlanName}
	r, e = ResolveMailAudience(context.Background(), f, o)
	if e != nil || len(r.Rows) != 1 || r.Rows[0].UserID != 2 {
		t.Fatal("groups", r, e)
	}
	row := r.Rows[0]
	payload, e := OpenMailItem(o.Cipher, o.Scope, o.Seed, storage.SiteOpsMailItem{BatchID: 7, UserID: row.UserID, EmailHash: row.EmailHash, PayloadCipher: &row.PayloadCipher})
	if e != nil || payload.Vars.PlanName != "A" || payload.Vars.BalanceUSD != "" {
		t.Fatal("personalized projection", e)
	}
	o.Spec = MailAudienceSpec{Mode: MailAudienceModeSegment, Tags: []MailSegmentTag{MailSegmentTagExpiringSoon}}
	r, e = ResolveMailAudience(context.Background(), f, o)
	if e != nil || len(r.Rows) != 1 || r.Rows[0].UserID != 2 {
		t.Fatal("segment", r, e)
	}
	o.Spec = MailAudienceSpec{Mode: MailAudienceMode(MailBatchModeRetryFailed)}
	o.RetryFailed = map[int64]string{2: row.EmailHash, 5: row.EmailHash}
	r, e = ResolveMailAudience(context.Background(), f, o)
	if e != nil || len(r.Rows) != 1 || r.Rows[0].UserID != 2 || r.Counts.Excluded != 1 {
		t.Fatal("retry UID/hash mismatch", r, e)
	}
}
func TestMailAudienceCoverageAndDrift(t *testing.T) {
	f, o := audienceSetup(t)
	o.Spec = MailAudienceSpec{Mode: MailAudienceModeSegment, ActivityStates: []MailActivityState{MailActivityStateLow}}
	if _, e := ResolveMailAudience(context.Background(), f, o); e != ErrMailPrepCoverageIncomplete {
		t.Fatal("missing usage became low", e)
	}
	o.Spec = MailAudienceSpec{Mode: MailAudienceModeAll}
	f.pages[1][0].ID = f.pages[0][0].ID
	if _, e := ResolveMailAudience(context.Background(), f, o); e != ErrMailPrepPageDrift {
		t.Fatal("duplicate ID", e)
	}
	f.total = ptr(int64(0))
	if _, e := ResolveMailAudience(context.Background(), f, o); e != ErrMailPrepPageDrift {
		t.Fatal("inconsistent total", e)
	}
	f.total = nil
	f.pages = nil
	for i := int64(1); i <= 6; i++ {
		f.pages = append(f.pages, []userWire{{ID: i, Role: "user", Status: "active", Email: fmt.Sprintf("user%d@example.com", i)}})
	}
	r, e := ResolveMailAudience(context.Background(), f, o)
	if e != nil || !r.Preview.IsEstimate || r.Counts.Pages != 5 || r.Preview.RecipientCount != 5 {
		t.Fatal("preview budget", r, e)
	}
}
func TestMailPrivateClientIsolation(t *testing.T) {
	var hits atomic.Int32
	var backoff atomic.Bool
	start := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") != "" {
			t.Error("private request used ETag")
		}
		if backoff.Load() {
			w.WriteHeader(429)
			return
		}
		start <- struct{}{}
		<-release
		w.Header().Set("ETag", "private-tag")
		fmt.Fprint(w, `{"items":[{"id":4,"email":"private@example.com","role":"user","status":"active","secret":"ignored"}]}`)
	}))
	defer server.Close()
	defer unblock()
	c, inst := testClient(server.URL, config.SiteOpsConfig{PerInstanceMaxConcurrency: 4})
	out := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			project := func(u MailDirectoryUser, email string) (MailAddressProjection, error) {
				return MailAddressProjection{EmailHash: fmt.Sprint(i)}, nil
			}
			p, meta, e := c.FetchMailUsersPage(context.Background(), inst, 1, project)
			if e == nil {
				encoded, _ := json.Marshal(p)
				if len(p.Items) != 1 || p.Items[0].Address.EmailHash != fmt.Sprint(i) || p.Page != nil || p.PageSize != nil || p.Total != nil || p.HasMore != nil || meta.ETag != "" || strings.Contains(string(encoded), "private@example.com") {
					e = errors.New("projection or metadata leaked")
				}
			}
			out <- e
		}(i)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-start:
		case <-time.After(2 * time.Second):
			t.Fatal("private requests shared a flight")
		}
	}
	c.mu.Lock()
	flights := len(c.flights)
	c.mu.Unlock()
	if flights != 0 {
		t.Fatal("private request in shared flight map")
	}
	unblock()
	for i := 0; i < 2; i++ {
		if err := <-out; err != nil {
			t.Fatal(err)
		}
	}
	if len(c.cache) != 0 || hits.Load() != 2 {
		t.Fatal("unexpected shared state")
	}
	backoff.Store(true)
	_, _, e := c.FetchMailSubscriptionsPage(context.Background(), inst, 1)
	if !errors.Is(e, ErrRateLimited) {
		t.Fatal(e)
	}
	_, _, e = c.FetchMailUsersPage(context.Background(), inst, 1, nil)
	if !errors.Is(e, ErrRateLimited) || hits.Load() != 3 {
		t.Fatal("backoff not shared", e)
	}
	other, endpoint := testClient(server.URL, config.SiteOpsConfig{PerInstanceMaxConcurrency: 1})
	if _, _, e := other.FetchMailUsersPage(context.Background(), endpoint, 1, nil); !errors.Is(e, ErrQueueTimeout) {
		t.Fatal("missing L1 slot reserve", e)
	}
}

func TestMailAudienceStandardGroups(t *testing.T) {
	now := time.Now()
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	c, _ := crypto.NewCipher(t.Name())

	f := &audienceFixture{
		pages: [][]userWire{{
			{ID: 1, Email: "admin@example.com", Role: "admin", Status: "active", CreatedAt: &from, Balance: ptr(99.0), AllowedGroups: []int64{4}},
			{ID: 2, Email: "sub@example.com", Role: "user", Status: "active", CreatedAt: &from, Balance: ptr(10.0)},
			{ID: 3, Email: "exclusive@example.com", Role: "user", Status: "active", CreatedAt: &from, Balance: ptr(20.0), AllowedGroups: []int64{4}},
			{ID: 4, Email: "restricted@example.com", Role: "user", Status: "active", CreatedAt: &from, Balance: ptr(30.0), RestrictPublicGroups: true},
			{ID: 5, Email: "restricted-pub@example.com", Role: "user", Status: "active", CreatedAt: &from, Balance: ptr(40.0), AllowedGroups: []int64{21}, RestrictPublicGroups: true},
		}},
		subs: []MailDirectorySubscription{
			{ID: 1, UserID: 2, GroupID: 10, GroupName: "CHATGPT", Status: "active", StartsAt: &from, ExpiresAt: &until},
		},
		groups: []SanitizedGroupInfo{
			{ID: 4, Name: "OpenAI(走余额)", SubscriptionType: ptr("standard"), IsExclusive: ptr(true), Status: "active"},
			{ID: 10, Name: "CHATGPT(走订阅)", SubscriptionType: ptr("subscription"), IsExclusive: ptr(true), Status: "active"},
			{ID: 21, Name: "DeepSeek分组", SubscriptionType: ptr("standard"), IsExclusive: ptr(false), Status: "active"},
		},
	}
	baseOpts := func(groupIDs ...int64) MailAudienceOptions {
		return MailAudienceOptions{
			AsOf:           now,
			BatchID:        9,
			Spec:           MailAudienceSpec{Mode: MailAudienceModeGroups, GroupIDs: groupIDs},
			Scope:          storage.MailScopeKey{InstanceID: 1, TargetBinding: "A"},
			UsedVars:       []MailTemplateVar{MailTemplateVarPlanName},
			Seed:           make([]byte, 32),
			Cipher:         c,
			FindSuppressed: func(context.Context, storage.MailScopeKey, []string) (map[string]bool, error) { return nil, nil },
		}
	}

	// 1. 专属按量分组 #4：仅命中拥有 allowed_groups=4 的活跃普通用户 #3（排除管理员 #1 及未授权用户）
	res, err := ResolveMailAudience(context.Background(), f, baseOpts(4))
	if err != nil || len(res.Rows) != 1 || res.Rows[0].UserID != 3 || res.Counts.Excluded != 4 {
		t.Fatalf("exclusive standard group: rows=%d err=%v counts=%+v", len(res.Rows), err, res.Counts)
	}
	payload, err := OpenMailItem(c, baseOpts(4).Scope, baseOpts(4).Seed, storage.SiteOpsMailItem{
		BatchID: 9, UserID: res.Rows[0].UserID, EmailHash: res.Rows[0].EmailHash, PayloadCipher: &res.Rows[0].PayloadCipher,
	})
	if err != nil || payload.Vars.PlanName != "按量余额" {
		t.Fatalf("exclusive standard group plan_name: payload=%+v err=%v", payload, err)
	}

	// 2. 公开按量分组 #21：命中所有未受限普通用户 (#2,#3) 以及显式授权的受限用户 (#5)，排除管理员 (#1) 和未授权受限用户 (#4)
	res, err = ResolveMailAudience(context.Background(), f, baseOpts(21))
	if err != nil || len(res.Rows) != 3 {
		t.Fatalf("public standard group: rows=%+v err=%v counts=%+v", res.Rows, err, res.Counts)
	}
	gotIDs := []int64{res.Rows[0].UserID, res.Rows[1].UserID, res.Rows[2].UserID}
	if gotIDs[0] != 2 || gotIDs[1] != 3 || gotIDs[2] != 5 {
		t.Fatalf("public standard group ids=%v, want [2 3 5]", gotIDs)
	}

	// 3. 混合选择（订阅组 #10 + 专属按量组 #4）：同时命中订阅用户 #2 和专属按量用户 #3
	res, err = ResolveMailAudience(context.Background(), f, baseOpts(10, 4))
	if err != nil || len(res.Rows) != 2 || res.Rows[0].UserID != 2 || res.Rows[1].UserID != 3 {
		t.Fatalf("mixed groups: rows=%+v err=%v", res.Rows, err)
	}
}

func TestFetchMailUsersPreservesGroupPermissions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case adminPath + "/users":
			fmt.Fprint(w, `{"items":[{"id":3,"email":"user3@example.com","role":"user","status":"active","allowed_groups":[4,4,-1,21],"restrict_public_groups":true}]}`)
		case adminPath + "/groups/all":
			fmt.Fprint(w, `{"code":0,"data":[{"id":4,"name":"OpenAI(走余额)","platform":"openai","status":"active","subscription_type":"standard","is_exclusive":true}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	c, inst := testClient(server.URL, config.SiteOpsConfig{PerInstanceMaxConcurrency: 2})
	page, _, err := c.FetchMailUsersPage(context.Background(), inst, 1, func(u MailDirectoryUser, email string) (MailAddressProjection, error) {
		return MailAddressProjection{EmailHash: email}, nil
	})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("FetchMailUsersPage: err=%v items=%+v", err, page.Items)
	}
	u := page.Items[0]
	if !u.RestrictPublicGroups || len(u.AllowedGroups) != 2 || u.AllowedGroups[0] != 4 || u.AllowedGroups[1] != 21 {
		t.Fatalf("user permissions not preserved: %+v", u)
	}

	groups, _, err := c.FetchAnalyticsGroups(context.Background(), inst)
	if err != nil || len(groups) != 1 || groups[0].SubscriptionType == nil || *groups[0].SubscriptionType != "standard" || groups[0].IsExclusive == nil || !*groups[0].IsExclusive {
		t.Fatalf("group metadata not preserved: err=%v groups=%+v", err, groups)
	}
}

func TestMailAudienceExcludeUserIDs(t *testing.T) {
	now := time.Now()
	from := now.Add(-time.Hour)
	c, _ := crypto.NewCipher(t.Name())

	users := make([]userWire, 0, 25)
	for i := int64(1); i <= 25; i++ {
		users = append(users, userWire{
			ID:        i,
			Email:     fmt.Sprintf("u%d@example.com", i),
			Role:      "user",
			Status:    "active",
			CreatedAt: &from,
			Balance:   ptr(10.0),
		})
	}
	f := &audienceFixture{
		pages: [][]userWire{users},
		groups: []SanitizedGroupInfo{
			{ID: 21, Name: "公开分组", SubscriptionType: ptr("standard"), IsExclusive: ptr(false), Status: "active"},
		},
	}

	// 1. 预览应返回超过 20 条（完整展示 25 条），方便前端在筛选结果里剔除
	opts := MailAudienceOptions{
		AsOf:           now,
		Spec:           MailAudienceSpec{Mode: MailAudienceModeGroups, GroupIDs: []int64{21}, ExcludeUserIDs: []int64{2, 5, 25}},
		Scope:          storage.MailScopeKey{InstanceID: 1, TargetBinding: "A"},
		Seed:           make([]byte, 32),
		Cipher:         c,
		FindSuppressed: func(context.Context, storage.MailScopeKey, []string) (map[string]bool, error) { return nil, nil },
	}
	res, err := ResolveMailAudience(context.Background(), f, opts)
	if err != nil || res.Preview.RecipientCount != 22 || res.Counts.Excluded != 3 || len(res.Preview.Samples) != 22 {
		t.Fatalf("exclude_user_ids preview: err=%v preview=%+v counts=%+v samples=%d", err, res.Preview, res.Counts, len(res.Preview.Samples))
	}
	for _, s := range res.Preview.Samples {
		if s.UserID == 2 || s.UserID == 5 || s.UserID == 25 {
			t.Fatalf("excluded user %d leaked into samples", s.UserID)
		}
	}

	// 2. 校验非法 exclude_user_ids（<=0 必须报错）
	if err := ValidateMailAudience(MailAudienceSpec{Mode: MailAudienceModeAll, ExcludeUserIDs: []int64{0}}); err == nil {
		t.Fatal("expected error for non-positive exclude_user_ids")
	}
}
