package siteops

import (
	"cmp"
	"context"
	"encoding/hex"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	anomalyMaxCollisions   = 15
	anomalyMaxSamples      = 50
	anomalyMaxUASamples    = 5
	anomalyMaxFillDailySpan = 62
)

func (s *Service) fillAnomalyDetailKeyNames(ctx context.Context, filter storage.UsageAuditLogFilter, out *UsageAuditAnomalyDetailResult) error {
	fields := make(auditKeyNameFields)
	for i := range out.CollisionWindows {
		fields.add(out.CollisionWindows[i].APIKeyID, &out.CollisionWindows[i].APIKeyName)
	}
	for i := range out.KeyBreakdowns {
		fields.add(out.KeyBreakdowns[i].APIKeyID, &out.KeyBreakdowns[i].APIKeyName)
	}
	for i := range out.EvidenceSamples {
		fields.add(out.EvidenceSamples[i].APIKeyID, &out.EvidenceSamples[i].APIKeyName)
	}
	return fields.fill(ctx, s.usageAudit.store, filter)
}

type anomalyDetailBuckets struct {
	UsageAuditCounts
	ips     map[string]UsageAuditIPBucket
	uas     map[string]UsageAuditUABucket
	subnets map[netip.Prefix]struct{}
}

func (b *anomalyDetailBuckets) add(row storage.SiteOpsUsageAuditLog, ip netip.Addr, subnet netip.Prefix) {
	b.UsageAuditCounts.add(row)
	if ip.IsValid() {
		if b.ips == nil {
			b.ips, b.subnets = make(map[string]UsageAuditIPBucket), make(map[netip.Prefix]struct{})
		}
		name := ip.String()
		entry := b.ips[name]
		if entry.Requests == 0 {
			entry.IP, entry.IPRaw = name, string(row.IPRaw)
		}
		entry.add(row)
		b.ips[name] = entry
		b.subnets[subnet] = struct{}{}
	}
	if len(row.UARaw) != 0 {
		if b.uas == nil {
			b.uas = make(map[string]UsageAuditUABucket)
		}
		raw := string(row.UARaw)
		entry := b.uas[raw]
		if entry.Requests == 0 {
			entry.UARaw, entry.ClientFamily, entry.ClientVersion = raw, row.ClientFamily, row.ClientVersion
		}
		entry.add(row)
		b.uas[raw] = entry
	}
}

func (b *anomalyDetailBuckets) topIPs() []UsageAuditIPBucket {
	return auditPageSlice(auditRank(b.ips, func(b UsageAuditIPBucket) int { return b.Requests }), 1, auditFirstBuckets, 0).Items
}

func (b *anomalyDetailBuckets) topUAs() []UsageAuditUABucket {
	return auditPageSlice(auditRank(b.uas, func(b UsageAuditUABucket) int { return b.Requests }), 1, auditFirstBuckets, 0).Items
}

type anomalyCollisionIP struct {
	entry    UsageAuditAnomalyCollisionIP
	families map[string]struct{}
}

func (ip *anomalyCollisionIP) add(row storage.SiteOpsUsageAuditLog) {
	ip.entry.Requests++
	if row.ClientFamily != "" {
		ip.families[row.ClientFamily] = struct{}{}
	}
	if len(row.UARaw) > 0 && len(ip.entry.UASamples) < anomalyMaxUASamples {
		raw := string(row.UARaw)
		if !slices.Contains(ip.entry.UASamples, raw) {
			ip.entry.UASamples = append(ip.entry.UASamples, raw)
		}
	}
}

type anomalyCollisionBucket struct {
	requests int
	ips      map[netip.Addr]*anomalyCollisionIP
	subnets  map[netip.Prefix]struct{}
}

func (bucket *anomalyCollisionBucket) add(row storage.SiteOpsUsageAuditLog, ip netip.Addr, subnet netip.Prefix) {
	bucket.requests++
	if !ip.IsValid() {
		return
	}
	if bucket.ips == nil {
		bucket.ips, bucket.subnets = make(map[netip.Addr]*anomalyCollisionIP), make(map[netip.Prefix]struct{})
	}
	entry := bucket.ips[ip]
	if entry == nil {
		entry = &anomalyCollisionIP{
			entry:    UsageAuditAnomalyCollisionIP{IP: ip.String(), IPRaw: string(row.IPRaw), Subnet: subnet.String(), UASamples: []string{}},
			families: make(map[string]struct{}),
		}
		bucket.ips[ip] = entry
	}
	bucket.subnets[subnet] = struct{}{}
	entry.add(row)
}

type anomalyDetailStats struct {
	anomalyDetailBuckets
	keys             map[int64]*anomalyDetailBuckets
	hours            []UsageAuditAnomalyHour
	days             map[string]*UsageAuditAnomalyDay
	lastDays         [24]int
	collisionStart   time.Time
	collisionBuckets map[int64]*anomalyCollisionBucket
	collisions       []UsageAuditAnomalyCollisionWindow
}

func newAnomalyDetailDay(date string) *UsageAuditAnomalyDay {
	hours := make([]UsageAuditAnomalyDayHour, 24)
	for i := range hours {
		hours[i].Hour = i
	}
	return &UsageAuditAnomalyDay{Date: date, Hours: hours}
}

func newAnomalyDetailStats() anomalyDetailStats {
	d := anomalyDetailStats{
		keys: make(map[int64]*anomalyDetailBuckets), hours: make([]UsageAuditAnomalyHour, 24),
		days: make(map[string]*UsageAuditAnomalyDay),
		collisionBuckets: make(map[int64]*anomalyCollisionBucket), collisions: []UsageAuditAnomalyCollisionWindow{},
	}
	for i := range d.hours {
		d.hours[i].Hour = i
	}
	return d
}

func (d *anomalyDetailStats) add(row storage.SiteOpsUsageAuditLog, at time.Time, ip netip.Addr, subnet netip.Prefix, minSubnets int) {
	d.anomalyDetailBuckets.add(row, ip, subnet)
	key := d.keys[row.APIKeyID]
	if key == nil {
		key = &anomalyDetailBuckets{}
		d.keys[row.APIKeyID] = key
	}
	key.add(row, ip, subnet)
	local := at.In(usageAuditLocation)
	hour := local.Hour()
	d.hours[hour].Requests++
	d.hours[hour].ActualCost += row.ActualCost
	y, m, day := local.Date()
	dayKey := y*10000 + int(m)*100 + day
	if d.lastDays[hour] != dayKey {
		d.lastDays[hour] = dayKey
		d.hours[hour].ActiveDays++
	}
	dateStr := local.Format(time.DateOnly)
	dayEntry := d.days[dateStr]
	if dayEntry == nil {
		dayEntry = newAnomalyDetailDay(dateStr)
		d.days[dateStr] = dayEntry
	}
	if dayEntry.Hours[hour].Requests == 0 {
		dayEntry.ActiveHours++
	}
	dayEntry.Requests++
	dayEntry.ActualCost += row.ActualCost
	dayEntry.Hours[hour].Requests++
	dayEntry.Hours[hour].ActualCost += row.ActualCost

	start := at.Truncate(anomalyWindow)
	if start != d.collisionStart {
		d.finishCollisions(minSubnets)
		d.collisionStart = start
	}
	bucket := d.collisionBuckets[row.APIKeyID]
	if bucket == nil {
		bucket = &anomalyCollisionBucket{}
		d.collisionBuckets[row.APIKeyID] = bucket
	}
	bucket.add(row, ip, subnet)
}

func (d *anomalyDetailStats) dailyActivity(window UsageAuditWindow) []UsageAuditAnomalyDay {
	if window.From.Before(window.To) {
		firstDay := auditLocalDay(window.From)
		lastDay := auditLocalDay(window.To.Add(-time.Nanosecond))
		spanDays := int(lastDay.Sub(firstDay)/(24*time.Hour)) + 1
		if spanDays >= 1 && spanDays <= anomalyMaxFillDailySpan {
			out := make([]UsageAuditAnomalyDay, 0, spanDays)
			for cur := firstDay; !cur.After(lastDay); cur = cur.AddDate(0, 0, 1) {
				dateStr := cur.Format(time.DateOnly)
				if existing := d.days[dateStr]; existing != nil {
					out = append(out, *existing)
				} else {
					out = append(out, *newAnomalyDetailDay(dateStr))
				}
			}
			return out
		}
	}
	keys := slices.Sorted(maps.Keys(d.days))
	out := make([]UsageAuditAnomalyDay, 0, len(keys))
	for _, dateStr := range keys {
		out = append(out, *d.days[dateStr])
	}
	return out
}

func compareAnomalyCollisions(a, b UsageAuditAnomalyCollisionWindow) int {
	return cmp.Or(cmp.Compare(b.SubnetCount, a.SubnetCount), cmp.Compare(b.Requests, a.Requests),
		b.StartAt.Compare(a.StartAt), cmp.Compare(a.APIKeyID, b.APIKeyID))
}

func (d *anomalyDetailStats) finishCollisions(minSubnets int) {
	for keyID, bucket := range d.collisionBuckets {
		if len(bucket.subnets) < minSubnets {
			continue
		}
		window := UsageAuditAnomalyCollisionWindow{
			StartAt: d.collisionStart, EndAt: d.collisionStart.Add(anomalyWindow), APIKeyID: UsageAuditID(keyID),
			SubnetCount: len(bucket.subnets), IPCount: len(bucket.ips), Requests: bucket.requests,
		}
		index, _ := slices.BinarySearchFunc(d.collisions, window, compareAnomalyCollisions)
		if index >= anomalyMaxCollisions {
			continue
		}
		window.IPs = make([]UsageAuditAnomalyCollisionIP, 0, len(bucket.ips))
		for _, sample := range bucket.ips {
			sample.entry.ClientFamilies = slices.Sorted(maps.Keys(sample.families))
			if sample.entry.ClientFamilies == nil {
				sample.entry.ClientFamilies = []string{}
			}
			window.IPs = append(window.IPs, sample.entry)
		}
		slices.SortFunc(window.IPs, func(a, b UsageAuditAnomalyCollisionIP) int {
			return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.IP, b.IP))
		})
		if len(d.collisions) == anomalyMaxCollisions {
			d.collisions = d.collisions[:anomalyMaxCollisions-1]
		}
		d.collisions = slices.Insert(d.collisions, index, window)
	}
	clear(d.collisionBuckets)
}

func (d *anomalyDetailStats) keyBreakdowns(u *anomalyUserStats, t UsageAuditAnomalyThresholds) []UsageAuditAnomalyKeyBreakdown {
	out := make([]UsageAuditAnomalyKeyBreakdown, 0, len(d.keys))
	for _, id := range slices.Sorted(maps.Keys(d.keys)) {
		bucket, key := d.keys[id], u.keys[id]
		item := UsageAuditAnomalyKeyBreakdown{
			APIKeyID: UsageAuditID(id), Requests: bucket.Requests, ActualCost: bucket.ActualCost,
			UniqueIPs: len(bucket.ips), UniqueSubnets: len(bucket.subnets), UniqueUAs: len(key.uas),
			ClientFamilies: slices.Sorted(maps.Keys(key.families)), TopIPs: bucket.topIPs(), TopUAs: bucket.topUAs(),
			TriggeredRules: []string{},
		}
		if item.ClientFamilies == nil {
			item.ClientFamilies = []string{}
		}
		if u.Requests >= t.MinUserRequests {
			if key.hitWindows >= t.ConcurrentWindows {
				item.TriggeredRules = append(item.TriggeredRules, anomalyConcurrent)
			}
			if id > 0 && len(key.families) >= t.MultiClientFamilies {
				item.TriggeredRules = append(item.TriggeredRules, anomalyClients)
			}
			if id > 0 && len(key.uas) >= t.MultiUACount {
				item.TriggeredRules = append(item.TriggeredRules, anomalyUAs)
			}
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b UsageAuditAnomalyKeyBreakdown) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.APIKeyID, b.APIKeyID))
	})
	return out
}

func (s *Service) anomalySharedIPs(ctx context.Context, filter storage.UsageAuditLogFilter, id int64, ips map[netip.Addr]struct{},
	buckets map[string]UsageAuditIPBucket, minUsers int) ([]UsageAuditAnomalySharedIP, anomalySharedStats, error) {
	byKey := make(map[string]*UsageAuditAnomalySharedIP, len(ips))
	addresses := make([]netip.Addr, 0, len(ips))
	for ip := range ips {
		addresses = append(addresses, ip)
		bucket := buckets[ip.String()]
		byKey[hex.EncodeToString(ip.AsSlice())] = &UsageAuditAnomalySharedIP{
			IP: bucket.IP, IPRaw: bucket.IPRaw, UserRequests: bucket.Requests,
		}
	}
	var stats anomalySharedStats
	err := s.usageAudit.store.ReadUsageAuditAnomalyPeers(ctx, filter, addresses, func(peer storage.UsageAuditPeerActivity) {
		bucket := byKey[peer.IPKey]
		if bucket == nil {
			return
		}
		bucket.TotalRequests += peer.Requests
		if peer.UserID != id {
			bucket.OtherUsers = append(bucket.OtherUsers, UsageAuditAnomalySharedUser{
				UsageAuditUser: UsageAuditUser{UserID: UsageAuditID(peer.UserID)}, Requests: peer.Requests,
				FirstSeenAt: time.Unix(0, peer.FirstSeenNS).UTC(), LastSeenAt: time.Unix(0, peer.LastSeenNS).UTC(),
			})
		}
	})
	if err != nil {
		return nil, stats, err
	}
	out := []UsageAuditAnomalySharedIP{}
	for _, bucket := range byKey {
		if size := len(bucket.OtherUsers) + 1; size >= minUsers {
			stats.add(size)
			slices.SortFunc(bucket.OtherUsers, func(a, b UsageAuditAnomalySharedUser) int {
				return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.UserID, b.UserID))
			})
			out = append(out, *bucket)
		}
	}
	slices.SortFunc(out, func(a, b UsageAuditAnomalySharedIP) int {
		return cmp.Or(cmp.Compare(len(b.OtherUsers), len(a.OtherUsers)), cmp.Compare(b.TotalRequests, a.TotalRequests), cmp.Compare(a.IP, b.IP))
	})
	return out, stats, nil
}

func (s *Service) anomalySamples(ctx context.Context, filter storage.UsageAuditLogFilter, peak UsageAuditAnomalyPeakWindow,
	collisions []UsageAuditAnomalyCollisionWindow) ([]UsageAuditItem, error) {
	type collisionKey struct{ key, begin int64 }
	windows := make(map[collisionKey]struct{}, len(collisions))
	for _, window := range collisions {
		windows[collisionKey{int64(window.APIKeyID), window.StartAt.Unix()}] = struct{}{}
	}
	var samples [8][]UsageAuditItem
	var count int
	err := s.usageAudit.store.ReadUsageAuditLogs(ctx, filter, func(row storage.SiteOpsUsageAuditLog) {
		at := time.Unix(0, row.CreatedAtNS)
		score := 0
		if _, ok := windows[collisionKey{row.APIKeyID, at.Truncate(anomalyWindow).Unix()}]; ok {
			score += 4
		}
		if !at.Before(peak.StartAt) && at.Before(peak.EndAt) {
			score += 2
		}
		if row.IPAmbiguous || anomalyIsScript(row) {
			score++
		}
		if count >= anomalyMaxSamples {
			replaced := false
			for i := 0; i < score; i++ {
				if end := len(samples[i]); end > 0 {
					samples[i][end-1] = UsageAuditItem{}
					samples[i] = samples[i][:end-1]
					replaced = true
					break
				}
			}
			if !replaced {
				return
			}
		} else {
			count++
		}
		samples[score] = append(samples[score], auditItem(row))
	})
	out := make([]UsageAuditItem, 0, count)
	for i := len(samples) - 1; i >= 0; i-- {
		out = append(out, samples[i]...)
	}
	return out, err
}
