package siteops

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"math"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

const (
	auditFirstBuckets = 20
	auditMaxSnapshots = 128
)

type usageAuditSnapshot struct {
	token    string
	expires  time.Time
	policy   uint64
	epoch    storage.UsageAuditEpoch
	window   UsageAuditWindow
	filter   storage.UsageAuditLogFilter
	coverage UsageAuditCoverage
	first    UsageAuditQueryResult
	full     bool
	users    map[int64]UsageAuditUser
}

func auditEpoch(id uint, request UsageAuditEpoch) (storage.UsageAuditEpoch, error) {
	epoch := storage.UsageAuditEpoch{InstanceID: id, Generation: request.Generation, CredGen: request.CredGen}
	if !validAnalyticsID(int64(id)) || !validAnalyticsID(epoch.Generation) || !validAnalyticsID(epoch.CredGen) {
		return epoch, ErrInvalidInput
	}
	return epoch, nil
}

func auditWindow(window UsageAuditWindow) (UsageAuditWindow, error) {
	if !auditTimestampValid(window.From) || !auditTimestampValid(window.To) || !window.From.Before(window.To) {
		return window, ErrInvalidInput
	}
	return UsageAuditWindow{window.From.UTC(), window.To.UTC()}, nil
}

func auditDates(window UsageAuditWindow) (string, string) {
	return window.From.In(usageAuditLocation).Format(time.DateOnly), window.To.Add(-time.Nanosecond).In(usageAuditLocation).Format(time.DateOnly)
}

func (s *Service) auditAccess(ctx context.Context) error {
	if s.usageAudit.store == nil {
		return ErrUnsupportedRoute
	}
	if ctx.Value(usageAuditLocalKey{}) != nil {
		if auth, _ := s.AccessPolicy(); auth {
			return ErrAuthRequired
		}
	}
	return ctx.Err()
}

func (s *Service) auditState(ctx context.Context, epoch storage.UsageAuditEpoch, window *UsageAuditWindow) (storage.UsageAuditStateView, error) {
	var first, last string
	if window != nil {
		first, last = auditDates(*window)
	}
	view, err := s.usageAudit.store.UsageAuditState(ctx, epoch, first, last)
	if err == nil {
		if binding := s.usageAuditProxyBinding(view.ProxyEnabled); binding != view.Sync.ProxyBinding {
			err = s.usageAudit.store.InitUsageAudit(ctx, epoch.InstanceID, s.poller.now(), binding)
			if err == nil {
				view, err = s.usageAudit.store.UsageAuditState(ctx, epoch, first, last)
			}
		}
	}
	return view, siteOpsStoreError(err)
}

func auditBuildCoverage(days []storage.SiteOpsUsageAuditDay, window UsageAuditWindow, cutoff time.Time) UsageAuditCoverage {
	out := UsageAuditCoverage{CoveredRanges: []UsageAuditWindow{}, MissingRanges: []UsageAuditWindow{}, ExpiredRanges: []UsageAuditWindow{}}
	cursor := window.From
	if cursor.Before(cutoff) {
		end := minTime(cutoff, window.To)
		out.ExpiredRanges = append(out.ExpiredRanges, UsageAuditWindow{cursor, end})
		cursor = end
	}
	for _, day := range days {
		if day.VerifiedAt == nil {
			continue
		}
		from := time.Unix(0, day.CoveredFromNS).UTC()
		to := minTime(time.Unix(0, day.CoveredToNS).UTC(), window.To)
		if !from.Before(window.To) || !cursor.Before(to) {
			continue
		}
		if cursor.Before(from) {
			out.MissingRanges = append(out.MissingRanges, UsageAuditWindow{cursor, from})
			cursor = from
		}
		last := len(out.CoveredRanges) - 1
		if last >= 0 && out.CoveredRanges[last].To.Equal(cursor) {
			out.CoveredRanges[last].To = to
		} else {
			out.CoveredRanges = append(out.CoveredRanges, UsageAuditWindow{cursor, to})
		}
		cursor = to
	}
	if cursor.Before(window.To) {
		out.MissingRanges = append(out.MissingRanges, UsageAuditWindow{cursor, window.To})
	}
	out.Complete = len(out.MissingRanges) == 0 && len(out.ExpiredRanges) == 0
	return out
}

func auditDirectory(view storage.UsageAuditStateView) UsageAuditDirectoryStatus {
	state := "pending"
	switch {
	case !view.Enabled:
		state = "paused"
	case view.Sync.DirectoryErrorCode != "":
		state = "retry_wait"
	case view.Sync.DirectoryReadyAt != nil && view.Sync.DirectoryPage == 1 && view.PendingUsers == 0:
		state = "ready"
	case view.Sync.DirectoryScanAt != nil || view.PendingUsers > 0:
		state = "syncing"
	}
	return UsageAuditDirectoryStatus{State: state, PendingUsers: view.PendingUsers, LastSuccessAt: view.Sync.DirectoryReadyAt, ReasonCode: view.Sync.DirectoryErrorCode}
}

func (s *Service) auditStatusFrom(view storage.UsageAuditStateView, window UsageAuditWindow, cutoff, now time.Time) UsageAuditStatus {
	row := view.Sync
	out := UsageAuditStatus{
		InstanceID: UsageAuditID(row.InstanceID), UsageAuditEpoch: UsageAuditEpoch{row.Generation, row.CredGen}, Window: window,
		UsageAuditCoverage: auditBuildCoverage(view.Days, window, cutoff),
		Status:             row.Status, DataRevision: strconv.FormatInt(row.DataRevision, 10), LastSuccess: row.LastSuccessAt,
		ReasonCode: row.LastErrorCode, Directory: auditDirectory(view),
	}
	if view.BackoffUntil != nil && view.BackoffUntil.After(now) {
		out.BackoffUntil = view.BackoffUntil
	}
	if client, ok := s.deps.Client.(BackoffAwareClient); ok {
		if until, active := client.AdminBackoff(row.InstanceID, row.CredGen); active && (out.BackoffUntil == nil || until.After(*out.BackoffUntil)) {
			out.BackoffUntil = &until
		}
	}
	switch {
	case !view.Enabled:
		out.Status, out.ReasonCode = storage.AuditPaused, "SITE_OPS_INSTANCE_DISABLED"
	case out.BackoffUntil != nil && out.Status != storage.AuditBlocked:
		out.Status, out.ReasonCode = storage.AuditBackoff, ErrCodeRateLimited
	case out.Status == storage.AuditRunning && row.LeaseUntil != nil && !row.LeaseUntil.After(now):
		out.Status = storage.AuditQueued
	}
	if out.ReasonCode == "" {
		switch {
		case len(out.MissingRanges) != 0:
			out.ReasonCode = "SITE_OPS_USAGE_AUDIT_INCOMPLETE"
		case len(out.ExpiredRanges) != 0:
			out.ReasonCode = "SITE_OPS_USAGE_AUDIT_EXPIRED"
		}
	}
	out.Progress.CurrentDate = row.CurrentDate
	for _, day := range view.Days {
		if day.VerifiedAt != nil {
			out.Progress.VerifiedDays++
		}
		out.Progress.CommittedPages += day.CommittedPages
		if day.SourceDate == row.CurrentDate {
			out.Progress.TotalPages = day.TotalPages
		}
	}
	return out
}

func (s *Service) UsageAuditSyncStatus(ctx context.Context, id uint, req UsageAuditStatusRequest, ensure, recheck bool) (UsageAuditStatus, bool, error) {
	var out UsageAuditStatus
	epoch, err := auditEpoch(id, req.UsageAuditEpoch)
	if err != nil {
		return out, false, err
	}
	window, err := auditWindow(req.Window)
	if err != nil {
		return out, false, err
	}
	if err := s.auditAccess(ctx); err != nil {
		return out, false, err
	}
	now := s.poller.now().UTC()
	cutoff, _ := s.usageAudit.cutoff(now)
	view, err := s.auditState(ctx, epoch, &window)
	if err != nil {
		return out, false, err
	}
	out = s.auditStatusFrom(view, window, cutoff, now)
	if !ensure || out.Complete && !recheck {
		return out, false, s.auditAccess(ctx)
	}
	ranges := out.MissingRanges
	if recheck {
		ranges = []UsageAuditWindow{window}
	}
	var collect *UsageAuditWindow
	for _, rng := range ranges {
		if rng.From.Before(cutoff) {
			rng.From = cutoff
		}
		rng.To = minTime(rng.To, now)
		if !rng.From.Before(rng.To) {
			continue
		}
		if collect == nil {
			collect = &rng
		} else {
			collect.To = rng.To
		}
	}
	if collect == nil {
		return out, false, s.auditAccess(ctx)
	}
	first, last := auditDates(*collect)
	target := storage.UsageAuditSchedule{FromNS: collect.From.UnixNano(), ToNS: collect.To.UnixNano(), FirstDay: first, LastDay: last, Recheck: recheck}
	if err := s.usageAudit.store.ScheduleUsageAudit(ctx, epoch, target, now); err != nil {
		return out, false, siteOpsStoreError(err)
	}
	s.usageAudit.signal()
	view, err = s.auditState(ctx, epoch, &window)
	if err != nil {
		return out, false, err
	}
	out = s.auditStatusFrom(view, window, cutoff, now)
	return out, !out.Complete || recheck, s.auditAccess(ctx)
}

func auditPagination(req UsageAuditPageRequest) (int, int, int, error) {
	page, size := 1, 50
	assignInput(&page, req.Page)
	assignInput(&size, req.PageSize)
	if page < 1 || size < 1 || size > 200 || int64(page) > MailMaxSafeID || page-1 > math.MaxInt/size {
		return 0, 0, 0, ErrInvalidInput
	}
	return page, size, (page - 1) * size, nil
}

func auditPage[T any](items []T, page, size, total int) UsageAuditPageData[T] {
	pages := total / size
	if total%size != 0 {
		pages++
	}
	if items == nil {
		items = []T{}
	}
	return UsageAuditPageData[T]{Items: items, Page: page, PageSize: size, Total: total, TotalPages: pages}
}

func auditPageSlice[T any](items []T, page, size, offset int) UsageAuditPageData[T] {
	first := min(offset, len(items))
	return auditPage(items[first:first+min(size, len(items)-first)], page, size, len(items))
}

func auditIDs(ids []UsageAuditID) ([]int64, error) {
	if len(ids) > 500 {
		return nil, ErrInvalidInput
	}
	var out []int64
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrInvalidInput
		}
		out = append(out, int64(id))
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func auditIPRange(raw string) (uint8, string, string, error) {
	if raw == "" {
		return 0, "", "", nil
	}
	var prefix netip.Prefix
	if addr, ok := usageAuditIP(raw); ok {
		prefix = netip.PrefixFrom(addr, addr.BitLen())
	} else {
		var err error
		prefix, err = netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			return 0, "", "", ErrInvalidInput
		}
		if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
	}
	prefix = prefix.Masked()
	last := prefix.Addr().AsSlice()
	for bit := prefix.Bits(); bit < len(last)*8; bit++ {
		last[bit/8] |= 1 << (7 - bit%8)
	}
	family := uint8(6)
	if prefix.Addr().Is4() {
		family = 4
	}
	return family, hex.EncodeToString(prefix.Addr().AsSlice()), hex.EncodeToString(last), nil
}

func auditLogFilter(in UsageAuditFilters) (out storage.UsageAuditLogFilter, err error) {
	out.UserIDs, err = auditIDs(in.UserIDs)
	if err != nil {
		return out, err
	}
	if in.BillingType != nil && *in.BillingType != 0 && *in.BillingType != 1 ||
		in.ClientFamily != "" && !knownUsageAuditClient(in.ClientFamily) ||
		in.UAExact != nil && in.UAExclude {
		return out, ErrInvalidInput
	}
	out.IPFamily, out.IPFrom, out.IPTo, err = auditIPRange(in.IP)
	if err != nil {
		return out, err
	}
	if in.APIKeyID != nil {
		out.APIKeyID = ptr(int64(*in.APIKeyID))
	}
	if in.GroupID != nil {
		out.GroupID = ptr(int64(*in.GroupID))
	}
	out.BillingType, out.Model, out.ClientFamily = in.BillingType, in.Model, in.ClientFamily
	out.UpstreamModel, out.InboundEndpoint, out.IPAmbiguous = in.UpstreamModel, in.InboundEndpoint, in.IPAmbiguous
	out.IPRaw, out.UA, out.UAExact = in.IPRawExact, in.UA, in.UAExact
	out.UAExclude = in.UAExclude
	if in.UAExact != nil {
		digest := sha256.Sum256([]byte(*in.UAExact))
		out.UAHash = digest[:]
	}
	return out, nil
}

func scopeAuditLogFilter(filter *storage.UsageAuditLogFilter, id uint, view storage.UsageAuditStateView, window UsageAuditWindow, cutoff time.Time) {
	from := window.From
	if from.Before(cutoff) {
		from = minTime(cutoff, window.To)
	}
	filter.InstanceID, filter.CacheID, filter.Revision = id, view.Sync.CacheID, view.Sync.DataRevision
	filter.FromNS, filter.ToNS = from.UnixNano(), window.To.UnixNano()
}

func (s *Service) UsageAuditFilterOptions(ctx context.Context, id uint, req UsageAuditFilterOptionsRequest) (UsageAuditFilterOptionsResult, error) {
	var out UsageAuditFilterOptionsResult
	limit := 50
	assignInput(&limit, req.Limit)
	query := strings.TrimSpace(req.Query)
	if limit < 1 || limit > 200 || utf8.RuneCountInString(query) > 200 || !storage.ValidUsageAuditFilterField(req.Field) {
		return out, ErrInvalidInput
	}
	epoch, err := auditEpoch(id, req.UsageAuditEpoch)
	if err != nil {
		return out, err
	}
	window, err := auditWindow(req.Window)
	if err != nil {
		return out, err
	}
	if err = s.auditAccess(ctx); err != nil {
		return out, err
	}
	cutoff, policy := s.usageAudit.cutoff(s.poller.now().UTC())
	view, err := s.auditState(ctx, epoch, &window)
	if err != nil {
		return out, err
	}
	var filter storage.UsageAuditLogFilter
	scopeAuditLogFilter(&filter, id, view, window, cutoff)
	items, total, err := s.usageAudit.store.UsageAuditDistinctValues(ctx, filter, req.Field, query, limit)
	if err != nil {
		return out, err
	}
	current, err := s.auditState(ctx, epoch, nil)
	if err != nil {
		return out, err
	}
	if _, currentPolicy := s.usageAudit.cutoff(s.poller.now().UTC()); current.Sync.CacheID != filter.CacheID || currentPolicy != policy {
		return out, ErrUsageAuditSnapshot
	}
	return UsageAuditFilterOptionsResult{Items: items, Total: total, Truncated: total > int64(len(items))}, s.auditAccess(ctx)
}

func (s *Service) QueryUsageAudit(ctx context.Context, id uint, req UsageAuditQueryRequest) (UsageAuditQueryResult, error) {
	var out UsageAuditQueryResult
	if req.Scope != "" && req.Scope != "full" && req.Scope != "detail" {
		return out, ErrInvalidInput
	}
	detail := req.Scope == "detail"
	var snap, prior *usageAuditSnapshot
	epoch, err := auditEpoch(id, req.UsageAuditEpoch)
	if err != nil {
		return out, err
	}
	window, err := auditWindow(req.Window)
	if err != nil {
		return out, err
	}
	filter, err := auditLogFilter(req.Filters)
	if err != nil {
		return out, err
	}
	page, size, offset, err := auditPagination(req.UsageAuditPageRequest)
	if err != nil {
		return out, err
	}
	if err := s.auditAccess(ctx); err != nil {
		return out, err
	}
	now := s.poller.now().UTC()
	if req.Snapshot != "" {
		snap, err = s.auditSnapshot(ctx, epoch, req.Snapshot, now)
		if err != nil {
			return out, err
		}
		filter.InstanceID, filter.CacheID, filter.Revision = snap.filter.InstanceID, snap.filter.CacheID, snap.filter.Revision
		filter.FromNS, filter.ToNS = snap.filter.FromNS, snap.filter.ToNS
		if window != snap.window || !reflect.DeepEqual(filter, snap.filter) {
			return out, ErrUsageAuditSnapshot
		}
		if snap.full || detail {
			items, err := s.auditDetailPage(ctx, filter, snap.first.Total, offset, size)
			if err != nil {
				return out, err
			}
			out = snap.first
			if detail {
				out = auditDetailResult(snap)
			} else {
				out.Clues.Items = slices.Clone(out.Clues.Items)
			}
			out.UsageAuditPageData = auditPage(items, page, size, snap.first.Total)
			return s.finishAuditQuery(ctx, snap, out, false, nil)
		}
		prior = snap
		copy := *snap
		snap = &copy
	} else {
		cutoff, policy := s.usageAudit.cutoff(now)
		view, err := s.auditState(ctx, epoch, &window)
		if err != nil {
			return out, err
		}
		scopeAuditLogFilter(&filter, id, view, window, cutoff)
		snap = &usageAuditSnapshot{
			token: uuid.NewString(), expires: now.Add(storage.UsageAuditSnapshotTTL), policy: policy, epoch: epoch,
			window: window, filter: filter, coverage: auditBuildCoverage(view.Days, window, cutoff),
		}
	}
	if detail {
		total, err := s.usageAudit.store.CountUsageAuditLogs(ctx, filter)
		if err != nil {
			return out, err
		}
		items, err := s.auditDetailPage(ctx, filter, int(total), offset, size)
		if err != nil {
			return out, err
		}
		snap.first.Total = int(total)
		out = auditDetailResult(snap)
		out.UsageAuditPageData = auditPage(items, page, size, int(total))
		return s.finishAuditQuery(ctx, snap, out, true, prior)
	}

	buckets, items, err := s.readAuditAggregation(ctx, snap, offset, size)
	if err != nil {
		return out, err
	}
	snap.users, err = auditUsersByID(ctx, s.usageAudit.store, filter, slices.Sorted(maps.Keys(buckets.users)))
	if err != nil {
		return out, err
	}
	data := buckets.rank(snap.coverage.Complete, snap.users)
	out = auditDetailResult(snap)
	out.UsageAuditPageData = auditPage(items, page, size, buckets.summary.Requests)
	out.Summary = buckets.summary
	out.IPBuckets = auditPageSlice(data.ips, 1, auditFirstBuckets, 0)
	out.UABuckets = auditPageSlice(data.uas, 1, auditFirstBuckets, 0)
	out.ClientBuckets = auditPageSlice(data.clients, 1, auditFirstBuckets, 0)
	out.UserBuckets = auditPageSlice(data.users, 1, auditFirstBuckets, 0)
	out.Clues = auditPageSlice(data.clues, 1, auditFirstBuckets, 0)
	snap.first, snap.full = out, true
	snap.first.Items = nil
	// Copy the visible slices so the snapshot does not retain the full rankings.
	snap.first.IPBuckets.Items = slices.Clone(out.IPBuckets.Items)
	snap.first.UABuckets.Items = slices.Clone(out.UABuckets.Items)
	snap.first.ClientBuckets.Items = slices.Clone(out.ClientBuckets.Items)
	snap.first.UserBuckets.Items = slices.Clone(out.UserBuckets.Items)
	snap.first.Clues.Items = slices.Clone(out.Clues.Items)
	return s.finishAuditQuery(ctx, snap, out, true, prior)
}

func auditDetailResult(snap *usageAuditSnapshot) UsageAuditQueryResult {
	return UsageAuditQueryResult{
		InstanceID: UsageAuditID(snap.epoch.InstanceID), UsageAuditEpoch: UsageAuditEpoch{snap.epoch.Generation, snap.epoch.CredGen},
		Window: snap.window, DataRevision: strconv.FormatInt(snap.filter.Revision, 10), Snapshot: snap.token, Coverage: snap.coverage,
		Summary:       UsageAuditSummary{UsageAuditCounts: UsageAuditCounts{Requests: snap.first.Total}},
		IPBuckets:     auditPage[UsageAuditIPBucket](nil, 1, auditFirstBuckets, 0),
		UABuckets:     auditPage[UsageAuditUABucket](nil, 1, auditFirstBuckets, 0),
		ClientBuckets: auditPage[UsageAuditClientBucket](nil, 1, auditFirstBuckets, 0),
		UserBuckets:   auditPage[UsageAuditUserBucket](nil, 1, auditFirstBuckets, 0),
		Clues:         auditPage[UsageAuditClue](nil, 1, auditFirstBuckets, 0),
	}
}

func (s *Service) auditDetailPage(ctx context.Context, filter storage.UsageAuditLogFilter, total, offset, size int) ([]UsageAuditItem, error) {
	if offset >= total {
		return nil, nil
	}
	rows, err := s.usageAudit.store.UsageAuditLogPage(ctx, filter, offset, size)
	if err != nil {
		return nil, err
	}
	items := make([]UsageAuditItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, auditItem(row))
	}
	return items, nil
}

func (s *Service) finishAuditQuery(ctx context.Context, snap *usageAuditSnapshot, out UsageAuditQueryResult, save bool, prior *usageAuditSnapshot) (UsageAuditQueryResult, error) {
	if err := s.fillAuditQueryKeyNames(ctx, snap.filter, &out); err != nil {
		return UsageAuditQueryResult{}, err
	}
	out.IPMeta = s.usageAudit.ipMeta(out.Items, out.IPBuckets.Items, out.Clues.Items)
	if err := s.checkAuditSnapshot(ctx, snap); err != nil {
		return UsageAuditQueryResult{}, err
	}
	if save && !s.usageAudit.saveSnapshot(snap, prior, s.poller.now()) {
		return out, ErrUsageAuditSnapshot
	}
	return out, nil
}

type auditKeyNameFields map[int64][]*string

func (fields auditKeyNameFields) add(id UsageAuditID, name *string) {
	if id > 0 {
		fields[int64(id)] = append(fields[int64(id)], name)
	}
}

func (fields auditKeyNameFields) fill(ctx context.Context, store *storage.SiteOpsStore, filter storage.UsageAuditLogFilter) error {
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(fields)), 500) {
		rows, err := store.UsageAuditAPIKeys(ctx, filter, ids)
		if err != nil {
			return err
		}
		for _, row := range rows {
			name := string(row.Name)
			for _, field := range fields[row.APIKeyID] {
				*field = name
			}
		}
	}
	return nil
}

func (s *Service) fillAuditQueryKeyNames(ctx context.Context, filter storage.UsageAuditLogFilter, out *UsageAuditQueryResult) error {
	fields := make(auditKeyNameFields)
	for i := range out.Items {
		fields.add(out.Items[i].APIKeyID, &out.Items[i].APIKeyName)
	}
	for i := range out.Clues.Items {
		fields.add(out.Clues.Items[i].APIKeyID, &out.Clues.Items[i].APIKeyName)
	}
	return fields.fill(ctx, s.usageAudit.store, filter)
}

func auditUsersByID(ctx context.Context, store *storage.SiteOpsStore, filter storage.UsageAuditLogFilter, ids []int64) (map[int64]UsageAuditUser, error) {
	users := make(map[int64]UsageAuditUser, len(ids))
	for chunk := range slices.Chunk(ids, 500) {
		rows, _, err := store.SearchUsageAuditUsers(ctx, filter.InstanceID, filter.CacheID, "", chunk, 0, 0)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			users[row.UserID] = auditUser(row)
		}
	}
	return users, nil
}

func (a *usageAuditCoordinator) saveSnapshot(snap, prior *usageAuditSnapshot, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if snap.policy != a.policy || !now.Before(snap.expires) {
		return false
	}
	if prior != nil {
		existing := a.snapshots[snap.token]
		if existing == nil {
			return false
		}
		if existing != prior {
			return true // Another reader already upgraded this same snapshot.
		}
	}
	var oldest *usageAuditSnapshot
	for token, previous := range a.snapshots {
		if !now.Before(previous.expires) {
			delete(a.snapshots, token)
			continue
		}
		if oldest == nil || previous.expires.Before(oldest.expires) {
			oldest = previous
		}
	}
	if len(a.snapshots) >= auditMaxSnapshots && a.snapshots[snap.token] == nil {
		delete(a.snapshots, oldest.token)
	}
	a.snapshots[snap.token] = snap
	return true
}

func (s *Service) auditSnapshot(ctx context.Context, epoch storage.UsageAuditEpoch, token string, now time.Time) (*usageAuditSnapshot, error) {
	a := &s.usageAudit
	a.mu.Lock()
	snap := a.snapshots[token]
	a.mu.Unlock()
	if snap == nil || snap.epoch != epoch || !now.Before(snap.expires) {
		inst, err := s.deps.Store.GetInstance(ctx, epoch.InstanceID)
		if err != nil {
			return nil, err
		}
		if inst.Generation != epoch.Generation || inst.CredGen != epoch.CredGen {
			return nil, ErrGenerationMismatch
		}
		return nil, ErrUsageAuditSnapshot
	}
	return snap, s.checkAuditSnapshot(ctx, snap)
}

func (s *Service) checkAuditSnapshot(ctx context.Context, snap *usageAuditSnapshot) error {
	inst, err := s.deps.Store.GetInstance(ctx, snap.epoch.InstanceID)
	if err != nil {
		return err
	}
	if inst.Generation != snap.epoch.Generation || inst.CredGen != snap.epoch.CredGen {
		return ErrGenerationMismatch
	}
	cacheID, err := s.usageAudit.store.UsageAuditCacheID(ctx, snap.epoch.InstanceID)
	if err != nil || cacheID != snap.filter.CacheID {
		return ErrUsageAuditSnapshot
	}
	now := s.poller.now()
	_, policy := s.usageAudit.cutoff(now)
	if policy != snap.policy || !now.Before(snap.expires) {
		return ErrUsageAuditSnapshot
	}
	return s.auditAccess(ctx)
}

func (s *Service) BreakdownUsageAudit(ctx context.Context, id uint, req UsageAuditBreakdownRequest) (any, error) {
	epoch, err := auditEpoch(id, req.UsageAuditEpoch)
	if err != nil {
		return nil, err
	}
	page, size, offset, err := auditPagination(req.UsageAuditPageRequest)
	if err != nil {
		return nil, err
	}
	if req.Snapshot == "" || !slices.Contains([]string{"ip", "ua", "client", "user", "clues"}, req.Dimension) {
		return nil, ErrInvalidInput
	}
	if err := s.auditAccess(ctx); err != nil {
		return nil, err
	}
	snap, err := s.auditSnapshot(ctx, epoch, req.Snapshot, s.poller.now())
	if err != nil {
		return nil, err
	}
	buckets, _, err := s.readAuditAggregation(ctx, snap, 0, 0)
	if err != nil {
		return nil, err
	}
	users := snap.users
	if !snap.full && (req.Dimension == "user" || req.Dimension == "clues") {
		users, err = auditUsersByID(ctx, s.usageAudit.store, snap.filter, slices.Sorted(maps.Keys(buckets.users)))
		if err != nil {
			return nil, err
		}
	}
	data := buckets.rank(snap.coverage.Complete, users)
	var out any
	switch req.Dimension {
	case "ip":
		ips := auditPageSlice(data.ips, page, size, offset)
		out = UsageAuditIPPageData[UsageAuditIPBucket]{ips, s.usageAudit.ipMeta(nil, ips.Items, nil)}
	case "ua":
		out = auditPageSlice(data.uas, page, size, offset)
	case "client":
		out = auditPageSlice(data.clients, page, size, offset)
	case "user":
		out = auditPageSlice(data.users, page, size, offset)
	default:
		clues := auditPageSlice(data.clues, page, size, offset)
		fields := make(auditKeyNameFields)
		for i := range clues.Items {
			fields.add(clues.Items[i].APIKeyID, &clues.Items[i].APIKeyName)
		}
		if err := fields.fill(ctx, s.usageAudit.store, snap.filter); err != nil {
			return nil, err
		}
		out = UsageAuditIPPageData[UsageAuditClue]{clues, s.usageAudit.ipMeta(nil, nil, clues.Items)}
	}
	return out, s.checkAuditSnapshot(ctx, snap)
}

func (s *Service) SearchUsageAuditUsers(ctx context.Context, id uint, req UsageAuditUserRequest) (UsageAuditUserResult, error) {
	var out UsageAuditUserResult
	epoch, err := auditEpoch(id, req.UsageAuditEpoch)
	if err != nil {
		return out, err
	}
	page, size, offset, err := auditPagination(req.UsageAuditPageRequest)
	if err != nil {
		return out, err
	}
	ids, err := auditIDs(req.UserIDs)
	if err != nil {
		return out, err
	}
	if err := s.auditAccess(ctx); err != nil {
		return out, err
	}
	view, err := s.auditState(ctx, epoch, nil)
	if err != nil {
		return out, err
	}
	if len(ids) != 0 || view.Sync.DirectoryReadyAt == nil {
		schedule := storage.UsageAuditSchedule{DirectoryUserIDs: ids, RequestDirectory: true}
		if err := s.usageAudit.store.ScheduleUsageAudit(ctx, epoch, schedule, s.poller.now().UTC()); err != nil {
			return out, siteOpsStoreError(err)
		}
		s.usageAudit.signal()
		view, err = s.auditState(ctx, epoch, nil)
		if err != nil {
			return out, err
		}
	}
	rows, total, err := s.usageAudit.store.SearchUsageAuditUsers(ctx, id, view.Sync.CacheID, strings.ToLower(req.Q), ids, offset, size)
	if err != nil {
		return out, err
	}
	items := make([]UsageAuditUser, 0, len(rows))
	for _, row := range rows {
		items = append(items, auditUser(row))
	}
	out = UsageAuditUserResult{UsageAuditPageData: auditPage(items, page, size, int(total)), Directory: auditDirectory(view)}
	if _, err = s.auditState(ctx, epoch, nil); err != nil {
		return out, err
	}
	return out, s.auditAccess(ctx)
}

func auditUser(row storage.SiteOpsUsageAuditUser) UsageAuditUser {
	return UsageAuditUser{UserID: UsageAuditID(row.UserID), Email: string(row.Email), State: row.State}
}

func auditUserOrPending(users map[int64]UsageAuditUser, id int64) UsageAuditUser {
	user, ok := users[id]
	if !ok {
		user = UsageAuditUser{UserID: UsageAuditID(id), State: storage.AuditUserPending}
	}
	return user
}

func auditItem(row storage.SiteOpsUsageAuditLog) UsageAuditItem {
	item := UsageAuditItem{
		ID: UsageAuditID(row.UpstreamLogID), UserID: UsageAuditID(row.UserID), APIKeyID: UsageAuditID(row.APIKeyID), AccountID: UsageAuditID(row.AccountID),
		CreatedAt: time.Unix(0, row.CreatedAtNS).UTC(), Model: string(row.Model), UpstreamModel: string(row.UpstreamModel),
		InboundEndpoint: string(row.InboundEndpoint), BillingType: row.BillingType, IPRaw: string(row.IPRaw),
		IPAmbiguous: row.IPAmbiguous, IPFamily: row.IPFamily, UARaw: string(row.UARaw), ClientFamily: row.ClientFamily, ClientVersion: row.ClientVersion,
		InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheCreationTokens: row.CacheCreationTokens,
		CacheReadTokens: row.CacheReadTokens, TotalTokens: row.TotalTokens, ActualCost: row.ActualCost,
	}
	if !item.IPAmbiguous {
		if addr, ok := usageAuditIP(item.IPRaw); ok {
			item.IP = addr.String()
		}
	}
	if row.GroupID != nil {
		item.GroupID = ptr(UsageAuditID(*row.GroupID))
	}
	return item
}

func (s *Service) readAuditAggregation(ctx context.Context, snap *usageAuditSnapshot, offset, size int) (auditAggregation, []UsageAuditItem, error) {
	agg := auditAggregation{
		ips: make(map[string]UsageAuditIPBucket), uas: make(map[string]UsageAuditUABucket), clients: make(map[string]UsageAuditClientBucket),
		users: make(map[int64]UsageAuditUserBucket), ipUsers: make(map[string]map[int64]struct{}), keys: make(map[int64]*auditKeyStats),
	}
	var items []UsageAuditItem
	err := s.usageAudit.store.ReadUsageAuditLogs(ctx, snap.filter, func(row storage.SiteOpsUsageAuditLog) {
		index := agg.summary.Requests
		if size > 0 && index >= offset && index-offset < size {
			items = append(items, auditItem(row))
		}
		agg.add(row)
	})
	return agg, items, err
}

type auditKeyStats struct {
	ips, families map[string]struct{}
	users         map[int64]struct{}
	requests      int
}

type auditAggregation struct {
	summary UsageAuditSummary
	ips     map[string]UsageAuditIPBucket
	uas     map[string]UsageAuditUABucket
	clients map[string]UsageAuditClientBucket
	users   map[int64]UsageAuditUserBucket
	ipUsers map[string]map[int64]struct{}
	keys    map[int64]*auditKeyStats
}

func (counts *UsageAuditCounts) add(row storage.SiteOpsUsageAuditLog) {
	counts.Requests++
	counts.TotalTokens += row.TotalTokens
	counts.ActualCost += row.ActualCost
}

func (a *auditAggregation) add(row storage.SiteOpsUsageAuditLog) {
	a.summary.add(row)
	if len(row.IPRaw) == 0 {
		a.summary.MissingIPRecords++
	}
	if len(row.UARaw) == 0 {
		a.summary.MissingUARecords++
	}
	if len(row.IPRaw) == 0 || len(row.UARaw) == 0 {
		a.summary.MissingTelemetryRecords++
	}
	if row.IPAmbiguous {
		a.summary.AmbiguousIPRecords++
	}

	var ip string
	if row.IPFamily != 0 {
		if addr, ok := usageAuditIP(string(row.IPRaw)); ok {
			ip = addr.String()
		}
	}
	if ip != "" {
		bucket := a.ips[ip]
		if bucket.Requests == 0 {
			bucket.IP, bucket.IPRaw = ip, string(row.IPRaw)
		}
		bucket.add(row)
		a.ips[ip] = bucket
		if row.UserID > 0 {
			if a.ipUsers[ip] == nil {
				a.ipUsers[ip] = make(map[int64]struct{})
			}
			a.ipUsers[ip][row.UserID] = struct{}{}
		}
	}
	if len(row.UARaw) != 0 {
		ua := string(row.UARaw)
		bucket := a.uas[ua]
		bucket.UARaw, bucket.ClientFamily, bucket.ClientVersion = ua, row.ClientFamily, row.ClientVersion
		bucket.add(row)
		a.uas[ua] = bucket
	}
	client := a.clients[row.ClientFamily]
	client.ClientFamily = row.ClientFamily
	client.add(row)
	a.clients[row.ClientFamily] = client
	if row.UserID > 0 {
		user := a.users[row.UserID]
		user.add(row)
		a.users[row.UserID] = user
	}
	if row.APIKeyID > 0 {
		key := a.keys[row.APIKeyID]
		if key == nil {
			key = &auditKeyStats{ips: make(map[string]struct{}), families: make(map[string]struct{}), users: make(map[int64]struct{})}
			a.keys[row.APIKeyID] = key
		}
		key.requests++
		if row.UserID > 0 {
			key.users[row.UserID] = struct{}{}
		}
		if ip != "" {
			key.ips[ip] = struct{}{}
		}
		if len(row.UARaw) != 0 {
			key.families[row.ClientFamily] = struct{}{}
		}
	}
}

type auditRankings struct {
	ips     []UsageAuditIPBucket
	uas     []UsageAuditUABucket
	clients []UsageAuditClientBucket
	users   []UsageAuditUserBucket
	clues   []UsageAuditClue
}

func (a *auditAggregation) rank(complete bool, users map[int64]UsageAuditUser) auditRankings {
	a.summary.UniqueIPs, a.summary.UniqueUserAgents = len(a.ips), len(a.uas)
	a.summary.UniqueClientFamilies, a.summary.UniqueUsers = len(a.clients), len(a.users)
	for id, bucket := range a.users {
		bucket.UsageAuditUser = auditUserOrPending(users, id)
		a.users[id] = bucket
	}
	userClues := func(ids map[int64]struct{}) []UsageAuditUser {
		out := make([]UsageAuditUser, 0, len(ids))
		for _, id := range slices.Sorted(maps.Keys(ids)) {
			out = append(out, auditUserOrPending(users, id))
		}
		return out
	}
	var clues []UsageAuditClue
	for _, id := range slices.Sorted(maps.Keys(a.keys)) {
		key := a.keys[id]
		if len(key.ips) > 1 {
			clues = append(clues, UsageAuditClue{Kind: "multi_ip_key", APIKeyID: UsageAuditID(id), Requests: key.requests,
				IPAddresses: slices.Sorted(maps.Keys(key.ips)), Users: userClues(key.users)})
		}
		if len(key.families) > 1 {
			clues = append(clues, UsageAuditClue{Kind: "multi_client_family_key", APIKeyID: UsageAuditID(id), Requests: key.requests,
				ClientFamilies: slices.Sorted(maps.Keys(key.families)), Users: userClues(key.users)})
		}
	}
	for _, ip := range slices.Sorted(maps.Keys(a.ipUsers)) {
		if ids := a.ipUsers[ip]; len(ids) > 1 {
			clues = append(clues, UsageAuditClue{Kind: "shared_ip_users", IPAddresses: []string{ip}, Requests: a.ips[ip].Requests, Users: userClues(ids)})
		}
	}
	missing := a.summary.MissingTelemetryRecords
	if complete && missing > a.summary.Requests-missing {
		clues = append(clues, UsageAuditClue{Kind: "missing_telemetry", Requests: missing})
	}
	return auditRankings{
		ips:     auditRank(a.ips, func(b UsageAuditIPBucket) int { return b.Requests }),
		uas:     auditRank(a.uas, func(b UsageAuditUABucket) int { return b.Requests }),
		clients: auditRank(a.clients, func(b UsageAuditClientBucket) int { return b.Requests }),
		users:   auditRank(a.users, func(b UsageAuditUserBucket) int { return b.Requests }),
		clues:   clues,
	}
}

func auditRank[K cmp.Ordered, T any](items map[K]T, count func(T) int) []T {
	keys := slices.SortedFunc(maps.Keys(items), func(a, b K) int {
		if sorted := cmp.Compare(count(items[b]), count(items[a])); sorted != 0 {
			return sorted
		}
		return cmp.Compare(a, b)
	})
	out := make([]T, 0, len(keys))
	for _, key := range keys {
		out = append(out, items[key])
	}
	return out
}
