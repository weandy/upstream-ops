package siteops

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

var ErrUsageAuditAnomalyUserNotFound = errors.New("user has no usage logs in the selected window")

type usageAuditAnomalySnapshot struct {
	epoch          storage.UsageAuditEpoch
	filter         storage.UsageAuditLogFilter
	policy         uint64
	configRevision int64
	expires        time.Time
	meta           UsageAuditAnomalyResultMeta
	summary        UsageAuditAnomalySummary
	items          []UsageAuditAnomalyUser
	users          map[int64]UsageAuditUser
}

func (s *Service) usageAuditAnomalySnapshot(ctx context.Context, id uint, req UsageAuditAnomalyRequest) (*usageAuditAnomalySnapshot, error) {
	epoch, err := auditEpoch(id, req.UsageAuditEpoch)
	if err != nil {
		return nil, err
	}
	window, err := auditWindow(req.Window)
	if err != nil {
		return nil, err
	}
	var override UsageAuditAnomalyConfig
	if req.ConfigOverride != nil {
		override, err = req.ConfigOverride.effective()
		if err != nil {
			return nil, err
		}
	}
	if err := s.auditAccess(ctx); err != nil {
		return nil, err
	}

	now := s.poller.now()
	cutoff, policy := s.usageAudit.cutoff(now)
	var first, last string
	if req.Snapshot == "" {
		first, last = auditDates(window)
	}
	scope, err := s.usageAudit.store.UsageAuditAnomalyScope(ctx, id, first, last)
	if err != nil {
		return nil, siteOpsStoreError(err)
	}
	if scope.CacheID != "" && scope.ProxyBinding != s.usageAuditProxyBinding(scope.ProxyEnabled) {
		return nil, ErrUsageAuditSnapshot
	}
	if req.Snapshot != "" {
		a := &s.usageAudit
		a.mu.Lock()
		snap := a.anomalySnapshots[req.Snapshot]
		a.mu.Unlock()
		if snap == nil || snap.epoch != epoch || snap.meta.Window != window ||
			scope.Generation != epoch.Generation || scope.CredGen != epoch.CredGen ||
			(req.ConfigOverride != nil && override != snap.meta.EffectiveConfig) ||
			!snap.matches(scope, policy, s.poller.now()) {
			return nil, ErrUsageAuditSnapshot
		}
		return snap, s.auditAccess(ctx)
	}
	if scope.Generation != epoch.Generation || scope.CredGen != epoch.CredGen {
		return nil, ErrGenerationMismatch
	}

	cfg := override
	if req.ConfigOverride == nil {
		cfg, err = storedAnomalyConfig(scope.SiteOpsUsageAuditAnomalyConfig)
		if err != nil {
			return nil, err
		}
	}
	from := window.From
	if from.Before(cutoff) {
		from = minTime(cutoff, window.To)
	}
	return &usageAuditAnomalySnapshot{
		epoch: epoch, policy: policy, configRevision: scope.Revision, expires: now.Add(storage.UsageAuditSnapshotTTL),
		filter: storage.UsageAuditLogFilter{
			InstanceID: id, CacheID: scope.CacheID, Revision: scope.DataRevision, FromNS: from.UnixNano(), ToNS: window.To.UnixNano(),
		},
		meta: UsageAuditAnomalyResultMeta{
			InstanceID: UsageAuditID(id), UsageAuditEpoch: req.UsageAuditEpoch, Window: window,
			DataRevision: strconv.FormatInt(scope.DataRevision, 10), EffectiveConfig: cfg,
			Coverage: auditBuildCoverage(scope.Days, window, cutoff),
		},
	}, nil
}

func (snap *usageAuditAnomalySnapshot) matches(scope storage.UsageAuditAnomalyScope, policy uint64, now time.Time) bool {
	return now.Before(snap.expires) && snap.policy == policy &&
		snap.filter.CacheID == scope.CacheID && snap.configRevision == scope.Revision
}

func (s *Service) checkAnomalySnapshot(ctx context.Context, snap *usageAuditAnomalySnapshot) error {
	scope, err := s.usageAudit.store.UsageAuditAnomalyScope(ctx, snap.epoch.InstanceID, "", "")
	if err != nil {
		return siteOpsStoreError(err)
	}
	if scope.Generation != snap.epoch.Generation || scope.CredGen != snap.epoch.CredGen {
		if snap.meta.Snapshot != "" {
			return ErrUsageAuditSnapshot
		}
		return ErrGenerationMismatch
	}
	now := s.poller.now()
	_, policy := s.usageAudit.cutoff(now)
	if !snap.matches(scope, policy, now) ||
		(scope.CacheID != "" && scope.ProxyBinding != s.usageAuditProxyBinding(scope.ProxyEnabled)) {
		return ErrUsageAuditSnapshot
	}
	return s.auditAccess(ctx)
}

func (a *usageAuditCoordinator) saveAnomalySnapshot(snap *usageAuditAnomalySnapshot, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if snap.policy != a.policy || !now.Before(snap.expires) {
		return false
	}
	var oldest *usageAuditAnomalySnapshot
	for token, previous := range a.anomalySnapshots {
		if !now.Before(previous.expires) {
			delete(a.anomalySnapshots, token)
		} else if oldest == nil || previous.expires.Before(oldest.expires) {
			oldest = previous
		}
	}
	if len(a.anomalySnapshots) >= auditMaxSnapshots {
		delete(a.anomalySnapshots, oldest.meta.Snapshot)
	}
	a.anomalySnapshots[snap.meta.Snapshot] = snap
	return true
}

func (f UsageAuditAnomalyFilters) valid() bool {
	if f.BillingType != nil && *f.BillingType != 0 && *f.BillingType != 1 ||
		len(f.Severities) > len(anomalySeverityRank) || len(f.RuleKinds) > len(anomalyRuleKinds) || len(f.Q) > 1024 {
		return false
	}
	for _, severity := range f.Severities {
		if anomalySeverityRank[severity] == 0 {
			return false
		}
	}
	for _, kind := range f.RuleKinds {
		if !slices.Contains(anomalyRuleKinds[:], kind) {
			return false
		}
	}
	return true
}

func (f UsageAuditAnomalyFilters) matches(row UsageAuditAnomalyUser) bool {
	if f.BillingType != nil && !slices.Contains(row.BillingTypes, *f.BillingType) ||
		len(f.Severities) > 0 && !slices.Contains(f.Severities, row.Severity) {
		return false
	}
	if f.Q != "" && !strings.Contains(strings.ToLower(row.Email), f.Q) && !strings.Contains(strconv.FormatInt(int64(row.UserID), 10), f.Q) {
		return false
	}
	return len(f.RuleKinds) == 0 || slices.ContainsFunc(row.Reasons, func(reason UsageAuditAnomalyReason) bool {
		return slices.Contains(f.RuleKinds, reason.Kind)
	})
}

func (s *Service) AnalyzeUsageAuditAnomalies(ctx context.Context, id uint, req UsageAuditAnomalyAnalyzeRequest) (UsageAuditAnomalyAnalyzeResult, error) {
	var out UsageAuditAnomalyAnalyzeResult
	page, size, offset, err := auditPagination(req.UsageAuditPageRequest)
	if err != nil || !req.Filters.valid() {
		return out, ErrInvalidInput
	}
	snap, err := s.usageAuditAnomalySnapshot(ctx, id, req.UsageAuditAnomalyRequest)
	if err != nil {
		return out, err
	}
	if req.Snapshot == "" {
		if err = s.populateAnomalySnapshot(ctx, snap); err != nil {
			return out, err
		}
		if err = s.checkAnomalySnapshot(ctx, snap); err != nil {
			return out, err
		}
		snap.meta.Snapshot = uuid.NewString()
		if !s.usageAudit.saveAnomalySnapshot(snap, s.poller.now()) {
			return out, ErrUsageAuditSnapshot
		}
	}
	req.Filters.Q = strings.ToLower(strings.TrimSpace(req.Filters.Q))
	items := make([]UsageAuditAnomalyUser, 0, size)
	total := 0
	for _, row := range snap.items {
		if !req.Filters.matches(row) {
			continue
		}
		if total >= offset && len(items) < size {
			items = append(items, row)
		}
		total++
	}
	return UsageAuditAnomalyAnalyzeResult{
		UsageAuditAnomalyResultMeta: snap.meta, Summary: snap.summary,
		UsageAuditPageData: auditPage(items, page, size, total),
	}, s.auditAccess(ctx)
}

func (s *Service) populateAnomalySnapshot(ctx context.Context, snap *usageAuditAnomalySnapshot) error {
	thresholds := snap.meta.EffectiveConfig.Thresholds
	ipMeta := s.usageAudit.ipMetadata()
	geo := newAnomalyDualStackResolver(&ipMeta)
	users := make(map[int64]*anomalyUserStats)
	var bursts anomalyBurstScan
	snap.summary.RuleCounts = make(map[string]int, len(anomalyRuleKinds))
	for _, kind := range anomalyRuleKinds {
		snap.summary.RuleCounts[kind] = 0
	}
	if snap.filter.CacheID != "" && snap.filter.FromNS < snap.filter.ToNS {
		err := s.usageAudit.store.ReadUsageAuditLogs(ctx, snap.filter, func(row storage.SiteOpsUsageAuditLog) {
			snap.summary.TotalRequests++
			snap.summary.TotalActualCost += row.ActualCost
			if row.UserID <= 0 {
				return
			}
			u := users[row.UserID]
			if u == nil {
				u = newAnomalyUserStats()
				users[row.UserID] = u
			}
			at := time.Unix(0, row.CreatedAtNS).UTC()
			ip, subnet := anomalyIP(row)
			u.add(row, at, ip, subnet, geo.group(ip, subnet), thresholds)
			bursts.add(u, row, at, snap.meta.Window.To)
		})
		if err != nil {
			return err
		}
	}
	snap.summary.AnalyzedUsers = len(users)
	directory, err := auditUsersByID(ctx, s.usageAudit.store, snap.filter, slices.Sorted(maps.Keys(users)))
	if err != nil {
		return err
	}
	snap.users = directory
	// Every user's canonical IP set already represents distinct user/IP pairs.
	ipUsers := make(map[netip.Addr]int)
	for _, u := range users {
		for ip := range u.ips {
			ipUsers[ip]++
		}
	}
	for id, u := range users {
		if u.Requests < thresholds.MinUserRequests {
			continue
		}
		for ip := range u.ips {
			if count := ipUsers[ip]; count >= thresholds.SharedIPUsers {
				u.shared.add(count)
			}
		}
		item := u.result(auditUserOrPending(directory, id), thresholds)
		if len(item.Reasons) == 0 {
			continue
		}
		snap.items = append(snap.items, item)
		snap.summary.FlaggedUsers++
		for _, reason := range item.Reasons {
			snap.summary.RuleCounts[reason.Kind]++
		}
		switch item.Severity {
		case "high":
			snap.summary.HighCount++
		case "medium":
			snap.summary.MediumCount++
		default:
			snap.summary.LowCount++
		}
	}
	slices.SortFunc(snap.items, rankAnomalyUsers)
	return nil
}

func (s *Service) UsageAuditAnomalyUserDetail(ctx context.Context, id uint, req UsageAuditAnomalyDetailRequest) (UsageAuditAnomalyDetailResult, error) {
	var out UsageAuditAnomalyDetailResult
	if req.UserID <= 0 {
		return out, ErrInvalidInput
	}
	snap, err := s.usageAuditAnomalySnapshot(ctx, id, req.UsageAuditAnomalyRequest)
	if err != nil {
		return out, err
	}
	if snap.filter.CacheID == "" || snap.filter.FromNS >= snap.filter.ToNS {
		return out, ErrUsageAuditAnomalyUserNotFound
	}
	thresholds := snap.meta.EffectiveConfig.Thresholds
	ipMeta := s.usageAudit.ipMetadata()
	geo := newAnomalyDualStackResolver(&ipMeta)
	u, evidence := newAnomalyUserStats(), newAnomalyDetailStats()
	var bursts anomalyBurstScan
	filter := snap.filter
	filter.UserIDs = []int64{int64(req.UserID)}
	err = s.usageAudit.store.ReadUsageAuditLogs(ctx, filter, func(row storage.SiteOpsUsageAuditLog) {
		at := time.Unix(0, row.CreatedAtNS).UTC()
		ip, subnet := anomalyIP(row)
		u.add(row, at, ip, subnet, geo.group(ip, subnet), thresholds)
		bursts.add(u, row, at, snap.meta.Window.To)
		evidence.add(row, at, ip, subnet, thresholds.ConcurrentIPSubnets)
	})
	if err != nil {
		return out, err
	}
	if u.Requests == 0 {
		if err = s.checkAnomalySnapshot(ctx, snap); err != nil {
			return out, err
		}
		return out, ErrUsageAuditAnomalyUserNotFound
	}
	evidence.finishCollisions(thresholds.ConcurrentIPSubnets)
	shared, sharedStats, err := s.anomalySharedIPs(ctx, snap.filter, int64(req.UserID), u.ips, evidence.ips, thresholds.SharedIPUsers)
	if err != nil {
		return out, err
	}
	u.shared = sharedStats
	directory := snap.users
	if directory == nil {
		ids := map[int64]struct{}{int64(req.UserID): {}}
		for _, ip := range shared {
			for _, peer := range ip.OtherUsers {
				ids[int64(peer.UserID)] = struct{}{}
			}
		}
		directory, err = auditUsersByID(ctx, s.usageAudit.store, snap.filter, slices.Sorted(maps.Keys(ids)))
		if err != nil {
			return out, err
		}
	}
	for _, ip := range shared {
		for i := range ip.OtherUsers {
			peer := &ip.OtherUsers[i]
			peer.UsageAuditUser = auditUserOrPending(directory, int64(peer.UserID))
		}
	}
	samples, err := s.anomalySamples(ctx, filter, u.peak, evidence.collisions)
	if err != nil {
		return out, err
	}
	out = UsageAuditAnomalyDetailResult{
		UsageAuditAnomalyResultMeta: snap.meta, UsageAuditAnomalyUser: u.result(auditUserOrPending(directory, int64(req.UserID)), thresholds),
		CollisionWindows: evidence.collisions, SharedIPs: shared, HourlyActivity: evidence.hours, DailyActivity: evidence.dailyActivity(snap.meta.Window), Peak10mWindow: &u.peak,
		KeyBreakdowns: evidence.keyBreakdowns(u, thresholds), TopIPs: evidence.topIPs(), TopUAs: evidence.topUAs(), EvidenceSamples: samples,
	}
	if err := s.fillAnomalyDetailKeyNames(ctx, filter, &out); err != nil {
		return UsageAuditAnomalyDetailResult{}, err
	}
	out.IPMeta = s.usageAudit.anomalyIPMeta(out, &ipMeta)
	return out, s.checkAnomalySnapshot(ctx, snap)
}
