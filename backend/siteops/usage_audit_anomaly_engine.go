package siteops

import (
	"cmp"
	"fmt"
	"maps"
	"math/bits"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	anomalyConcurrent = "concurrent_ip_subnets"
	anomalyWide       = "wide_ip_dispersion"
	anomalyClients    = "multi_client_key"
	anomalyUAs        = "multi_ua_key"
	anomalyShared     = "shared_ip_users"
	anomalyAlwaysOn   = "always_on_activity"
	anomalyBurst      = "high_frequency_burst"
	anomalyScript     = "script_or_ambiguous_traffic"
	anomalyWindow     = 10 * time.Minute
)

var anomalyRuleKinds = [...]string{
	anomalyConcurrent, anomalyWide, anomalyClients, anomalyUAs, anomalyShared, anomalyAlwaysOn, anomalyBurst, anomalyScript,
}

var anomalySeverityRank = map[string]int{"high": 3, "medium": 2, "low": 1}

func anomalyIP(row storage.SiteOpsUsageAuditLog) (netip.Addr, netip.Prefix) {
	if row.IPFamily != 0 && !row.IPAmbiguous {
		if addr, ok := usageAuditIP(string(row.IPRaw)); ok {
			prefixBits := 48
			if addr.Is4() {
				prefixBits = 24
			}
			return addr, netip.PrefixFrom(addr, prefixBits).Masked()
		}
	}
	return netip.Addr{}, netip.Prefix{}
}

func anomalyIsScript(row storage.SiteOpsUsageAuditLog) bool {
	switch row.ClientFamily {
	case "python_http", "go_http", "node_http", "curl", "missing":
		return true
	default:
		return len(row.UARaw) == 0
	}
}

type anomalyDualStackResolver struct {
	meta  *auditIPMetadata
	cache map[netip.Prefix]string
}

func newAnomalyDualStackResolver(meta *auditIPMetadata) *anomalyDualStackResolver {
	if meta == nil || meta.locator == nil {
		return nil
	}
	return &anomalyDualStackResolver{meta: meta, cache: make(map[netip.Prefix]string)}
}

// group 返回同城同运营商的双栈归并键；解析不出明确城市与运营商时返回空串（不归并，防代理绕过）。
func (r *anomalyDualStackResolver) group(addr netip.Addr, subnet netip.Prefix) string {
	if r == nil || r.meta == nil || !addr.IsValid() || !subnet.IsValid() {
		return ""
	}
	if cached, ok := r.cache[subnet]; ok {
		return cached
	}
	group := ""
	if loc, ok := r.meta.lookupAddr(addr); ok {
		country := strings.TrimSpace(loc.Country)
		province := strings.TrimSpace(loc.Province)
		city := strings.TrimSpace(loc.City)
		isp := strings.TrimSpace(loc.ISP)
		if country != "" && city != "" && isp != "" {
			group = country + "|" + province + "|" + city + "|" + isp
		}
	}
	r.cache[subnet] = group
	return group
}

// effectiveSubnetCount 对同一城市+运营商内的 IPv4 /24 与 IPv6 /48 取 max(v4数, v6数)，
// 消除单户双栈网段翻倍，同时保留同城多户同协议拼车与跨城/跨运营商并发检测。
func effectiveSubnetCount(subnets map[netip.Prefix]string) int {
	if len(subnets) == 0 {
		return 0
	}
	type pair struct{ v4, v6 int }
	grouped := make(map[string]pair)
	total := 0
	for prefix, group := range subnets {
		if group == "" {
			total++
			continue
		}
		p := grouped[group]
		if prefix.Addr().Is4() {
			p.v4++
		} else {
			p.v6++
		}
		grouped[group] = p
	}
	for _, p := range grouped {
		total += max(p.v4, p.v6)
	}
	return total
}

type anomalyKeyStats struct {
	families            map[string]struct{}
	uas                 map[string]struct{}
	bucket              int64
	subnets             map[netip.Prefix]string
	hitWindows          int
	maxSubnets          int
	hardHitWindows      int
	effectiveMaxSubnets int
}

func (key *anomalyKeyStats) add(row storage.SiteOpsUsageAuditLog, at time.Time, subnet netip.Prefix, geoGroup string, minSubnets int) {
	if len(row.UARaw) > 0 {
		key.uas[string(row.UARaw)] = struct{}{}
	}
	if row.ClientFamily != "" && row.ClientFamily != "missing" {
		key.families[row.ClientFamily] = struct{}{}
	}
	if !subnet.IsValid() {
		return
	}
	bucket := at.Truncate(anomalyWindow).Unix()
	if key.bucket != bucket {
		key.bucket = bucket
		clear(key.subnets)
	}
	beforeRaw := len(key.subnets)
	beforeEff := effectiveSubnetCount(key.subnets)
	if existing, ok := key.subnets[subnet]; !ok || (existing == "" && geoGroup != "") {
		key.subnets[subnet] = geoGroup
	}
	afterRaw := len(key.subnets)
	afterEff := effectiveSubnetCount(key.subnets)
	if beforeRaw < minSubnets && afterRaw >= minSubnets {
		key.hitWindows++
	}
	if beforeEff < minSubnets && afterEff >= minSubnets {
		key.hardHitWindows++
	}
	key.maxSubnets = max(key.maxSubnets, afterRaw)
	key.effectiveMaxSubnets = max(key.effectiveMaxSubnets, afterEff)
}

type anomalySharedStats struct {
	ips      int
	maxUsers int
}

func (stats *anomalySharedStats) add(users int) {
	stats.ips++
	stats.maxUsers = max(stats.maxUsers, users)
}

type anomalyUserStats struct {
	UsageAuditCounts
	firstSeen, lastSeen time.Time
	billingTypes        [2]bool
	ips                 map[netip.Addr]struct{}
	subnets             map[netip.Prefix]struct{}
	uas, families       map[string]struct{}
	keys                map[int64]*anomalyKeyStats
	activeHours         uint32
	lastHour            int64
	consecutiveHours    int
	maxHours24h         int
	maxConsecutive      int
	script, ambiguous   int
	suspect             int
	shared              anomalySharedStats
	burstRequests       int
	burstCost           float64
	peak                UsageAuditAnomalyPeakWindow
}

func newAnomalyUserStats() *anomalyUserStats {
	return &anomalyUserStats{
		ips: make(map[netip.Addr]struct{}), subnets: make(map[netip.Prefix]struct{}),
		uas: make(map[string]struct{}), families: make(map[string]struct{}), keys: make(map[int64]*anomalyKeyStats),
	}
}

func (u *anomalyUserStats) add(row storage.SiteOpsUsageAuditLog, at time.Time, ip netip.Addr, subnet netip.Prefix, geoGroup string, t UsageAuditAnomalyThresholds) {
	u.UsageAuditCounts.add(row)
	if u.Requests == 1 {
		u.lastSeen = at
	}
	u.firstSeen = at
	if row.BillingType == 0 || row.BillingType == 1 {
		u.billingTypes[row.BillingType] = true
	}
	if ip.IsValid() {
		u.ips[ip] = struct{}{}
		u.subnets[subnet] = struct{}{}
	}
	if len(row.UARaw) > 0 {
		u.uas[string(row.UARaw)] = struct{}{}
	}
	if row.ClientFamily != "" && row.ClientFamily != "missing" {
		u.families[row.ClientFamily] = struct{}{}
	}

	key := u.keys[row.APIKeyID]
	if key == nil {
		key = &anomalyKeyStats{families: make(map[string]struct{}), uas: make(map[string]struct{}), subnets: make(map[netip.Prefix]string)}
		u.keys[row.APIKeyID] = key
	}
	key.add(row, at, subnet, geoGroup, t.ConcurrentIPSubnets)
	u.addHour(at)
	script := anomalyIsScript(row)
	if script {
		u.script++
	}
	if row.IPAmbiguous {
		u.ambiguous++
	}
	if script || row.IPAmbiguous {
		u.suspect++
	}
}

func (u *anomalyUserStats) addHour(at time.Time) {
	// Use a continuous civil-hour index so Shanghai midnight does not reset
	// the rolling or consecutive-hour count.
	local := at.In(usageAuditLocation)
	_, offset := local.Zone()
	secondsIntoHour := local.Minute()*60 + local.Second()
	hour := (at.Unix() + int64(offset-secondsIntoHour)) / 3600
	if u.Requests > 1 && hour == u.lastHour {
		return
	}
	gap := u.lastHour - hour
	if u.Requests > 1 && gap == 1 {
		u.consecutiveHours++
	} else {
		u.consecutiveHours = 1
	}
	u.lastHour = hour
	const mask24 = (1 << 24) - 1
	if u.Requests == 1 || gap >= 24 {
		u.activeHours = 1
	} else {
		u.activeHours = (u.activeHours<<uint(gap) | 1) & mask24
	}
	u.maxHours24h = max(u.maxHours24h, bits.OnesCount32(u.activeHours))
	u.maxConsecutive = max(u.maxConsecutive, u.consecutiveHours)
}

type anomalyBurstEntry struct {
	user *anomalyUserStats
	ns   int64
	cost float64
}

// The descending scan needs only timestamps and costs from the trailing ten
// minutes. Per-user counters let the same queue expire entries for idle users.
type anomalyBurstScan struct {
	entries []anomalyBurstEntry
	head    int
}

func (scan *anomalyBurstScan) add(u *anomalyUserStats, row storage.SiteOpsUsageAuditLog, at, to time.Time) {
	for scan.head < len(scan.entries) {
		entry := scan.entries[scan.head]
		if uint64(entry.ns)-uint64(row.CreatedAtNS) < uint64(anomalyWindow) {
			break
		}
		entry.user.burstRequests--
		entry.user.burstCost -= entry.cost
		if entry.user.burstRequests == 0 {
			entry.user.burstCost = 0
		}
		scan.head++
	}
	if scan.head >= 1024 && scan.head >= len(scan.entries)-scan.head {
		n := copy(scan.entries, scan.entries[scan.head:])
		clear(scan.entries[n:])
		scan.entries, scan.head = scan.entries[:n], 0
	}
	scan.entries = append(scan.entries, anomalyBurstEntry{u, row.CreatedAtNS, row.ActualCost})
	u.burstRequests++
	u.burstCost += row.ActualCost
	// Descending order makes the earliest start win equal request counts.
	if u.burstRequests >= u.peak.Requests {
		u.peak = UsageAuditAnomalyPeakWindow{at, minTime(at.Add(anomalyWindow), to), u.burstRequests, u.burstCost}
	}
}

func (u *anomalyUserStats) result(identity UsageAuditUser, t UsageAuditAnomalyThresholds) UsageAuditAnomalyUser {
	out := UsageAuditAnomalyUser{
		UsageAuditUser: identity, UsageAuditCounts: u.UsageAuditCounts, BillingTypes: []int{},
		UniqueIPs: len(u.ips), UniqueSubnets: len(u.subnets), UniqueUAs: len(u.uas), UniqueClientFamilies: len(u.families),
		MaxActiveHours24h: u.maxHours24h, MaxConsecutiveHours: u.maxConsecutive, Peak10mRequests: u.peak.Requests,
		FirstSeenAt: u.firstSeen, LastSeenAt: u.lastSeen, Severity: "low", Reasons: []UsageAuditAnomalyReason{},
	}
	for billingType, seen := range u.billingTypes {
		if seen {
			out.BillingTypes = append(out.BillingTypes, billingType)
		}
	}
	out.UniqueKeys = len(u.keys)
	if _, withoutKey := u.keys[0]; withoutKey {
		out.UniqueKeys--
	}
	if u.Requests < t.MinUserRequests {
		return out
	}
	out.Reasons = u.reasons(t)
	boost := false
	for _, reason := range out.Reasons {
		out.RiskScore += reason.Score
		boost = boost || reason.Kind != anomalyShared
	}
	if boost && u.billingTypes[1] {
		out.RiskScore += t.SubscriptionBoost
	}
	out.RiskScore = min(100, out.RiskScore)
	switch {
	case out.RiskScore >= 65:
		out.Severity = "high"
	case out.RiskScore >= 30:
		out.Severity = "medium"
	}
	return out
}

func (u *anomalyUserStats) reasons(t UsageAuditAnomalyThresholds) []UsageAuditAnomalyReason {
	out := []UsageAuditAnomalyReason{}
	add := func(kind, severity string, score int, title, summary string, metrics map[string]any) {
		out = append(out, UsageAuditAnomalyReason{kind, severity, score, title, summary, metrics})
	}
	var concurrentKeys, clientKeys, uaKeys []UsageAuditID
	var hitWindows, maxSubnets, hardHitWindows, maxEffectiveSubnets, maxFamilies, maxUAs int
	for _, id := range slices.Sorted(maps.Keys(u.keys)) {
		key := u.keys[id]
		if key.hitWindows >= t.ConcurrentWindows {
			concurrentKeys = append(concurrentKeys, UsageAuditID(id))
			hitWindows += key.hitWindows
			maxSubnets = max(maxSubnets, key.maxSubnets)
			if key.hardHitWindows >= t.ConcurrentWindows {
				hardHitWindows += key.hardHitWindows
			}
			maxEffectiveSubnets = max(maxEffectiveSubnets, key.effectiveMaxSubnets)
		}
		if id > 0 && len(key.families) >= t.MultiClientFamilies {
			clientKeys = append(clientKeys, UsageAuditID(id))
			maxFamilies = max(maxFamilies, len(key.families))
		}
		if id > 0 && len(key.uas) >= t.MultiUACount {
			uaKeys = append(uaKeys, UsageAuditID(id))
			maxUAs = max(maxUAs, len(key.uas))
		}
	}
	if len(concurrentKeys) > 0 {
		dualStackOnly := hardHitWindows == 0
		severity, score := "high", 40
		summary := fmt.Sprintf("命中 %d 个多网段时段，单个时段最多 %d 个网段", hitWindows, maxSubnets)
		if dualStackOnly {
			severity, score = "medium", 20
			summary = fmt.Sprintf("命中 %d 个多网段时段（含同城同运营商 IPv4/IPv6 双栈，最高 %d 网段 / 等效 %d 出口）", hitWindows, maxSubnets, maxEffectiveSubnets)
		}
		add(anomalyConcurrent, severity, score, "短时跨网段并发", summary,
			map[string]any{
				"api_key_ids":           concurrentKeys,
				"qualifying_windows":    hitWindows,
				"max_subnets":           maxSubnets,
				"effective_max_subnets": maxEffectiveSubnets,
				"dual_stack_only":       dualStackOnly,
				"window_minutes":        10,
			})
	}
	if len(u.subnets) >= t.WideIPSubnets {
		add(anomalyWide, "medium", 15, "访问网段分散", fmt.Sprintf("分析时段内使用了 %d 个不同网段", len(u.subnets)),
			map[string]any{"unique_subnets": len(u.subnets)})
	}
	if len(clientKeys) > 0 {
		add(anomalyClients, "medium", 18, "同一密钥混用不同客户端", fmt.Sprintf("单把密钥最多使用 %d 种客户端家族", maxFamilies),
			map[string]any{"api_key_ids": clientKeys, "max_client_families": maxFamilies})
	}
	if len(uaKeys) > 0 {
		add(anomalyUAs, "low", 10, "同一密钥出现多种 UA", fmt.Sprintf("单把密钥最多使用 %d 种原始 UA", maxUAs),
			map[string]any{"api_key_ids": uaKeys, "max_unique_uas": maxUAs})
	}
	if u.shared.ips > 0 {
		score := 20 + min(10, 2*(u.shared.maxUsers-t.SharedIPUsers))
		add(anomalyShared, "medium", score, "同一 IP 出现多个活跃用户", fmt.Sprintf("%d 个共享 IP，单个 IP 最多关联 %d 位用户（含当前用户）", u.shared.ips, u.shared.maxUsers),
			map[string]any{"shared_ip_count": u.shared.ips, "max_users_on_ip": u.shared.maxUsers})
	}
	if u.maxHours24h >= t.ActiveHours24h {
		add(anomalyAlwaysOn, "medium", 30, "长时间活跃", fmt.Sprintf("连续 24 小时内最多有 %d 个活跃小时", u.maxHours24h),
			map[string]any{"max_active_hours_24h": u.maxHours24h, "max_consecutive_hours": u.maxConsecutive})
	}
	if u.peak.Requests >= t.Peak10mRequests {
		add(anomalyBurst, "medium", 25, "短时高频调用", fmt.Sprintf("10 分钟内最多 %d 次请求", u.peak.Requests),
			map[string]any{"peak_10m_requests": u.peak.Requests, "start_at": u.peak.StartAt, "end_at": u.peak.EndAt, "actual_cost": u.peak.ActualCost})
	}
	if u.Requests >= t.ScriptMinRequests && int64(u.suspect)*100 >= int64(u.Requests)*int64(t.ScriptOrAmbiguousPct) {
		pct := float64(u.suspect) * 100 / float64(u.Requests)
		add(anomalyScript, "low", 15, "脚本或多跳 IP 请求占比高", fmt.Sprintf("%d 次请求匹配脚本、UA 缺失或无法确定的 IP，占 %.1f%%", u.suspect, pct),
			map[string]any{"matching_requests": u.suspect, "script_requests": u.script, "ambiguous_ip_requests": u.ambiguous,
				"total_requests": u.Requests, "percentage": pct})
	}
	return out
}

func rankAnomalyUsers(a, b UsageAuditAnomalyUser) int {
	return cmp.Or(cmp.Compare(anomalySeverityRank[b.Severity], anomalySeverityRank[a.Severity]),
		cmp.Compare(b.RiskScore, a.RiskScore), cmp.Compare(b.ActualCost, a.ActualCost),
		cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.UserID, b.UserID))
}
