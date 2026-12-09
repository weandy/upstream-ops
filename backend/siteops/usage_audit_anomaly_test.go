package siteops

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

func TestUsageAuditAnomalyRulesAndEvidence(t *testing.T) {
	f := newAuditFixture(t)
	start := auditLocalDay(f.now).AddDate(0, 0, -2).Add(12 * time.Hour).UTC()
	window := UsageAuditWindow{start, start.Add(26 * time.Hour)}
	thresholds := usageAuditAnomalyPresets["standard"]
	thresholds.MinUserRequests, thresholds.ConcurrentIPSubnets = 4, 2
	thresholds.WideIPSubnets, thresholds.MultiClientFamilies, thresholds.MultiUACount, thresholds.SharedIPUsers = 3, 3, 4, 3
	thresholds.ActiveHours24h, thresholds.Peak10mRequests = 24, 20
	thresholds.ScriptMinRequests, thresholds.ScriptOrAmbiguousPct = 30, 45
	req := UsageAuditAnomalyAnalyzeRequest{UsageAuditAnomalyRequest: UsageAuditAnomalyRequest{
		UsageAuditStatusRequest: UsageAuditStatusRequest{UsageAuditEpoch: UsageAuditEpoch{f.inst.Generation, f.inst.CredGen}, Window: window},
		ConfigOverride:          &UsageAuditAnomalyConfigInput{Preset: "custom", Thresholds: &thresholds},
	}, UsageAuditPageRequest: UsageAuditPageRequest{PageSize: ptr(1)}}

	const target = int64(9007199254740993)
	const rawIP = "  192.0.2.7  "
	const rawV6 = "  2001:0DB8:ABCD::A  "
	const rawUA = "  claude-code/2.1 (中)  "
	const keyName = "  客户端 Key (中)  "
	const email = "  Person@EXAMPLE.COM  "
	const peerEmail = "  Peer@EXAMPLE.COM "
	const chain = "192.0.2.7, 198.51.100.8"
	var logs []storage.SiteOpsUsageAuditLog
	add := func(user int64, at time.Duration, ip, ua string, billing int) {
		logs = append(logs, usageAuditStorageLog(UsageAuditRecord{
			ID: int64(len(logs)) + 1, UserID: user, APIKeyID: user + 100, AccountID: 9,
			CreatedAt: start.Add(at), IPAddress: ip, UserAgent: ua, BillingType: billing,
			InputTokens: 20, OutputTokens: 10, ActualCost: 0.25,
		}))
	}
	for hour := 0; hour < 24; hour++ {
		add(target, time.Duration(hour)*time.Hour+time.Minute, rawIP, rawUA, hour%2)
	}
	add(target, 2*time.Minute, rawV6, "Cursor/1.1", 1)
	add(target, 3*time.Minute, "2001:db8:abcd::b", "Cherry Studio/2.0", 1)
	add(target, 22*time.Minute, "198.51.100.8", "openai-python/3.0", 1)
	add(target, 23*time.Minute, rawIP, rawUA, 1)
	for i := 0; i < 36; i++ {
		add(target, 9*time.Minute+time.Duration(i)*4*time.Second, chain, "  python-requests/3.0  ", 1)
	}
	for i := 0; i < 4; i++ {
		add(71, 7*time.Minute+time.Duration(i)*time.Second, "::ffff:192.0.2.7", rawUA, 0)
	}
	add(72, 8*time.Minute, rawIP, rawUA, 0)
	add(73, 8*time.Minute, "192.0.2.99", rawUA, 0)
	add(0, 8*time.Minute, rawIP, rawUA, 0)
	midnight := auditLocalDay(start).AddDate(0, 0, 1)
	f.commit(t, storage.UsageAuditCommit{Logs: logs, APIKeys: []storage.SiteOpsUsageAuditAPIKey{
		{APIKeyID: target + 100, UserID: target, Name: []byte(keyName), ObservedAtNS: f.now.UnixNano()},
	}, Users: []storage.SiteOpsUsageAuditUser{
		usageAuditStorageUser(usageAuditUserRecord{ID: target, Email: email, State: storage.AuditUserActive}, f.now),
		usageAuditStorageUser(usageAuditUserRecord{ID: 71, Email: peerEmail, State: storage.AuditUserActive}, f.now),
	}, Day: &storage.SiteOpsUsageAuditDay{SourceDate: start.In(usageAuditLocation).Format(time.DateOnly), Phase: storage.AuditDayVerified,
		VerifiedAt: &f.now, CoveredFromNS: start.UnixNano(), CoveredToNS: midnight.UnixNano()}})
	f.commit(t, storage.UsageAuditCommit{Day: &storage.SiteOpsUsageAuditDay{
		SourceDate: midnight.Format(time.DateOnly), Phase: storage.AuditDayVerified, VerifiedAt: &f.now,
		CoveredFromNS: midnight.UnixNano(), CoveredToNS: window.To.UnixNano(),
	}})

	list, err := f.svc.AnalyzeUsageAuditAnomalies(f.ctx, f.inst.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if list.Snapshot == "" || list.DataRevision != "1" || !list.Coverage.Complete || list.Total != 2 || list.TotalPages != 2 || len(list.Items) != 1 {
		t.Fatalf("invalid page %+v", list)
	}
	wantSummary := UsageAuditAnomalySummary{AnalyzedUsers: 4, FlaggedUsers: 2, HighCount: 1, LowCount: 1,
		TotalRequests: len(logs), TotalActualCost: float64(len(logs)) * 0.25, RuleCounts: make(map[string]int)}
	for _, kind := range anomalyRuleKinds {
		wantSummary.RuleCounts[kind] = 1
	}
	wantSummary.RuleCounts[anomalyShared] = 2
	if !reflect.DeepEqual(list.Summary, wantSummary) {
		t.Fatalf("invalid summary %+v", list.Summary)
	}
	item := list.Items[0]
	if item.UserID != UsageAuditID(target) || item.Email != email || item.Severity != "high" || item.RiskScore != 100 ||
		item.UniqueSubnets != 3 || item.UniqueIPs != 4 || item.UniqueKeys != 1 || item.UniqueUAs != 5 ||
		item.MaxConsecutiveHours != 24 || item.MaxActiveHours24h != 24 || !slices.Equal(item.BillingTypes, []int{0, 1}) {
		t.Fatalf("invalid anomaly user %+v", item)
	}
	detailReq := UsageAuditAnomalyDetailRequest{UsageAuditAnomalyRequest: req.UsageAuditAnomalyRequest, UserID: UsageAuditID(target)}
	detailReq.Snapshot, detailReq.ConfigOverride = list.Snapshot, nil
	locator := &testAuditLocator{label: "fixture"}
	f.svc.SetIPLocator(locator)
	detail, err := f.svc.UsageAuditAnomalyUserDetail(f.ctx, f.inst.ID, detailReq)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.IPMeta) != 4 || locator.calls != 4 || detail.IPMeta["2001:db8:abcd::a"].Label != "fixture" || detail.EvidenceSamples[0].IP != "" {
		t.Fatalf("unexpected anomaly IP metadata: %+v lookups=%d", detail.IPMeta, locator.calls)
	}
	if !reflect.DeepEqual(item, detail.UsageAuditAnomalyUser) || !reflect.DeepEqual(list.UsageAuditAnomalyResultMeta, detail.UsageAuditAnomalyResultMeta) {
		t.Fatalf("snapshot list and detail disagree: %+v", detail.UsageAuditAnomalyUser)
	}
	if len(detail.CollisionWindows) != 2 || !detail.CollisionWindows[0].StartAt.Equal(start) || detail.CollisionWindows[0].SubnetCount != 2 ||
		detail.CollisionWindows[0].IPCount != 3 || detail.CollisionWindows[0].Requests != 18 || detail.CollisionWindows[0].APIKeyName != keyName {
		t.Fatalf("invalid collision windows %+v", detail.CollisionWindows)
	}
	v6 := slices.IndexFunc(detail.CollisionWindows[0].IPs, func(ip UsageAuditAnomalyCollisionIP) bool { return ip.IPRaw == rawV6 })
	if v6 < 0 || detail.CollisionWindows[0].IPs[v6].Subnet != "2001:db8:abcd::/48" ||
		!slices.Equal(detail.CollisionWindows[0].IPs[v6].UASamples, []string{"Cursor/1.1"}) {
		t.Fatalf("invalid raw IPv6 evidence %+v", detail.CollisionWindows[0].IPs)
	}
	if len(detail.SharedIPs) != 1 || detail.SharedIPs[0].IP != "192.0.2.7" || detail.SharedIPs[0].IPRaw != rawIP ||
		detail.SharedIPs[0].UserRequests != 25 || detail.SharedIPs[0].TotalRequests != 30 {
		t.Fatalf("invalid shared IP evidence %+v", detail.SharedIPs)
	}
	peers := detail.SharedIPs[0].OtherUsers
	if len(peers) != 2 || peers[0].UserID != 71 || peers[0].Email != peerEmail || peers[0].Requests != 4 ||
		!peers[0].FirstSeenAt.Equal(start.Add(7*time.Minute)) || !peers[0].LastSeenAt.Equal(start.Add(7*time.Minute+3*time.Second)) ||
		peers[1].State != storage.AuditUserPending {
		t.Fatalf("invalid peers %+v", peers)
	}
	if len(detail.HourlyActivity) != 24 || detail.HourlyActivity[12].Requests != 41 || detail.HourlyActivity[12].ActiveDays != 1 ||
		detail.HourlyActivity[0].Requests != 1 || detail.HourlyActivity[0].ActiveDays != 1 ||
		detail.Peak10mWindow.Requests != 38 || detail.Peak10mWindow.ActualCost != 9.5 || !detail.Peak10mWindow.StartAt.Equal(start.Add(2*time.Minute)) {
		t.Fatalf("invalid activity %+v %+v", detail.Peak10mWindow, detail.HourlyActivity)
	}
	if len(detail.KeyBreakdowns) != 1 || !slices.Equal(detail.KeyBreakdowns[0].TriggeredRules, []string{anomalyConcurrent, anomalyClients, anomalyUAs}) ||
		detail.KeyBreakdowns[0].APIKeyName != keyName || len(detail.EvidenceSamples) != 50 ||
		detail.EvidenceSamples[0].APIKeyName != keyName || detail.EvidenceSamples[0].IPRaw != chain || detail.TopIPs[0].IPRaw != rawIP ||
		!slices.ContainsFunc(detail.TopUAs, func(ua UsageAuditUABucket) bool { return ua.UARaw == rawUA }) {
		t.Fatalf("invalid evidence %+v %+v", detail.KeyBreakdowns, detail.TopUAs)
	}

	add(target, 24*time.Hour+time.Minute, rawIP, rawUA, 1)
	f.commit(t, storage.UsageAuditCommit{Logs: logs[len(logs)-1:], Users: []storage.SiteOpsUsageAuditUser{
		usageAuditStorageUser(usageAuditUserRecord{ID: target, Email: "changed@example.com", State: storage.AuditUserActive}, f.now),
		usageAuditStorageUser(usageAuditUserRecord{ID: 71, Email: "changed-peer@example.com", State: storage.AuditUserActive}, f.now),
	}})
	req.Snapshot, req.ConfigOverride, req.Page = list.Snapshot, nil, ptr(2)
	second, err := f.svc.AnalyzeUsageAuditAnomalies(f.ctx, f.inst.ID, req)
	if err != nil || second.Total != 2 || len(second.Items) != 1 || second.Items[0].UserID != 71 || second.DataRevision != "1" {
		t.Fatalf("invalid second page %+v %v", second, err)
	}
	req.Page = nil
	req.Filters = UsageAuditAnomalyFilters{BillingType: ptr(1), Severities: []string{"high"}, RuleKinds: []string{anomalyBurst}, Q: " PERSON@EXAMPLE "}
	filtered, err := f.svc.AnalyzeUsageAuditAnomalies(f.ctx, f.inst.ID, req)
	if err != nil || filtered.Total != 1 || !reflect.DeepEqual(filtered.Summary, wantSummary) || !reflect.DeepEqual(filtered.Items[0], item) {
		t.Fatalf("invalid filters %+v %v", filtered, err)
	}
	still, err := f.svc.UsageAuditAnomalyUserDetail(f.ctx, f.inst.ID, detailReq)
	if err != nil || !reflect.DeepEqual(still, detail) {
		t.Fatal("ingestion changed evidence on a pinned snapshot", err)
	}
	detailReq.Snapshot = ""
	detailReq.ConfigOverride = &UsageAuditAnomalyConfigInput{Preset: "custom", Thresholds: &thresholds}
	fresh, err := f.svc.UsageAuditAnomalyUserDetail(f.ctx, f.inst.ID, detailReq)
	if err != nil || fresh.Email != "changed@example.com" || fresh.SharedIPs[0].OtherUsers[0].Email != "changed-peer@example.com" ||
		fresh.DataRevision != "2" || fresh.Requests != detail.Requests+1 || fresh.HourlyActivity[12].ActiveDays != 2 {
		t.Fatal("fresh details did not see the new revision", err)
	}

	f.now = f.now.Add(storage.UsageAuditSnapshotTTL)
	if _, err := f.svc.AnalyzeUsageAuditAnomalies(f.ctx, f.inst.ID, req); !errors.Is(err, ErrUsageAuditSnapshot) {
		t.Fatal("expected TTL expiration", err)
	}
	detailReq.Snapshot, detailReq.ConfigOverride = list.Snapshot, nil
	if _, err := f.svc.UsageAuditAnomalyUserDetail(f.ctx, f.inst.ID, detailReq); !errors.Is(err, ErrUsageAuditSnapshot) {
		t.Fatal("expected detail TTL expiration", err)
	}
}

func TestUsageAuditAnomalyFalsePositivesAndSubscription(t *testing.T) {
	start := time.Date(2026, 11, 14, 15, 50, 0, 0, time.UTC)
	thresholds := usageAuditAnomalyPresets["strict"]
	thresholds.MinUserRequests, thresholds.Peak10mRequests, thresholds.ScriptMinRequests = 3, 3, 3
	thresholds.ScriptOrAmbiguousPct = 75
	thresholds.ActiveHours24h = 24
	read := func(rows []UsageAuditRecord, billingType int) *anomalyUserStats {
		t.Helper()
		slices.SortStableFunc(rows, func(a, b UsageAuditRecord) int { return b.CreatedAt.Compare(a.CreatedAt) })
		u := newAnomalyUserStats()
		var burst anomalyBurstScan
		for _, record := range rows {
			record.BillingType = billingType
			row := usageAuditStorageLog(record)
			ip, subnet := anomalyIP(row)
			u.add(row, record.CreatedAt, ip, subnet, thresholds)
			burst.add(u, row, record.CreatedAt, start.Add(72*time.Hour))
		}
		return u
	}
	makeRow := func(offset time.Duration, key int64, ip, ua string) UsageAuditRecord {
		return UsageAuditRecord{CreatedAt: start.Add(offset), APIKeyID: key, IPAddress: ip, UserAgent: ua, ActualCost: 0.125}
	}
	t.Run("subnet rotation, one window per key, and missing UA", func(t *testing.T) {
		rows := []UsageAuditRecord{
			makeRow(0, 1, "192.0.2.1", "cursor/1"),
			makeRow(time.Minute, 1, "::ffff:192.0.2.2", "cursor/1"),
			makeRow(15*time.Minute, 1, "192.0.2.3", "cursor/1"),
			makeRow(16*time.Minute, 1, "198.51.100.1", ""),
			makeRow(30*time.Minute, 2, "192.0.2.4", "codex/1"),
			makeRow(31*time.Minute, 2, "198.51.100.2", "anthropic-sdk/1"),
			makeRow(32*time.Minute, 2, "192.0.2.5, 203.0.113.1", ""),
		}
		out := read(rows, 0).result(UsageAuditUser{}, thresholds)
		if out.UniqueIPs != 6 || out.UniqueSubnets != 2 || out.UniqueClientFamilies != 3 || out.UniqueUAs != 3 ||
			len(out.Reasons) != 1 || out.Reasons[0].Kind != anomalyBurst {
			t.Fatalf("rotation/mixed keys produced a false positive %+v", out)
		}
	})
	t.Run("only one attributed key, multiple matching buckets", func(t *testing.T) {
		u := read([]UsageAuditRecord{
			makeRow(0, 0, "192.0.2.1", "cursor/1"), makeRow(time.Minute, 0, "2001:db8:1::1", "cursor/1"),
			makeRow(19*time.Minute, 0, "192.0.2.2", "cursor/1"), makeRow(20*time.Minute-time.Second, 0, "2001:db8:1::2", "cursor/1"),
		}, 0)
		out := u.result(UsageAuditUser{}, thresholds)
		if out.UniqueKeys != 0 || len(out.Reasons) == 0 || out.Reasons[0].Kind != anomalyConcurrent ||
			out.Reasons[0].Metrics["qualifying_windows"] != 2 {
			t.Fatalf("missing expected keyless concurrency %+v", out)
		}
	})
	t.Run("half-open rolling peak and subscription boost", func(t *testing.T) {
		rows := []UsageAuditRecord{
			makeRow(8*time.Minute, 1, "", "curl/1"), makeRow(10*time.Minute, 1, "", "curl/1"),
			makeRow(12*time.Minute, 1, "192.0.2.9, 192.0.2.5", "curl/1"), makeRow(18*time.Minute, 1, "", "codex/1"),
		}
		u := read(rows, 0)
		payg := u.result(UsageAuditUser{}, thresholds)
		onPlan := read(rows, 1).result(UsageAuditUser{}, thresholds)
		if payg.RiskScore != 40 || onPlan.RiskScore != 52 || payg.Peak10mRequests != 3 || u.peak.ActualCost != .375 ||
			!u.peak.StartAt.Equal(start.Add(8*time.Minute)) || !u.peak.EndAt.Equal(start.Add(18*time.Minute)) {
			t.Fatalf("wrong peak or subscription score %+v %+v", payg, onPlan)
		}
		if len(payg.Reasons) != 2 || payg.Reasons[1].Metrics["matching_requests"] != 3 ||
			payg.Reasons[1].Metrics["script_requests"] != 3 || payg.Reasons[1].Metrics["ambiguous_ip_requests"] != 1 {
			t.Fatal("script and ambiguous overlap must count once", payg.Reasons)
		}
		tooFew := read(rows[:2], 1).result(UsageAuditUser{}, thresholds)
		if tooFew.RiskScore != 0 || len(tooFew.Reasons) != 0 {
			t.Fatal("minimum request gate did not hold")
		}
		withHigherFloor := thresholds
		withHigherFloor.ScriptMinRequests, withHigherFloor.ScriptOrAmbiguousPct = 5, 100
		out := u.result(UsageAuditUser{}, withHigherFloor)
		if len(out.Reasons) != 1 || out.Reasons[0].Kind != anomalyBurst {
			t.Fatal("script sample floor or ratio did not hold", out.Reasons)
		}
	})
	t.Run("24 active hours cannot accumulate across dates with gaps", func(t *testing.T) {
		var rows []UsageAuditRecord
		for i := 0; i < 24; i++ {
			rows = append(rows, makeRow(time.Duration(2*i)*time.Hour, 1, "192.0.2.1", "codex/1"))
		}
		out := read(rows, 0).result(UsageAuditUser{}, thresholds)
		if out.MaxActiveHours24h != 12 || out.MaxConsecutiveHours != 1 || len(out.Reasons) != 0 {
			t.Fatalf("non-continuous activity was flagged %+v", out)
		}
	})
}

func TestUsageAuditAnomalySort(t *testing.T) {
	makeUser := func(id, score, requests int, cost float64, severity string) UsageAuditAnomalyUser {
		return UsageAuditAnomalyUser{UsageAuditUser: UsageAuditUser{UserID: UsageAuditID(id)}, RiskScore: score,
			UsageAuditCounts: UsageAuditCounts{Requests: requests, ActualCost: cost}, Severity: severity}
	}
	items := []UsageAuditAnomalyUser{
		makeUser(9, 60, 50, 9, "medium"), makeUser(2, 15, 80, 4, "low"), makeUser(3, 65, 30, 2, "high"),
		makeUser(1, 65, 30, 2, "high"), makeUser(6, 65, 10, 3, "high"), makeUser(5, 65, 40, 2, "high"), makeUser(7, 70, 2, 0, "high"),
	}
	slices.SortFunc(items, rankAnomalyUsers)
	for i, id := range []UsageAuditID{7, 6, 5, 1, 3, 9, 2} {
		if items[i].UserID != id {
			t.Fatal(items)
		}
	}
}
