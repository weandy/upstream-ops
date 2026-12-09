package siteops

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/ipgeo"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

const (
	auditPageSize       = 100
	auditPageTimeout    = 4 * time.Second
	auditLeaseTime      = 45 * time.Second
	auditRecheckEvery   = 15 * time.Minute
	auditDirectoryEvery = 6 * time.Hour
	auditPageDriftCode  = "SITE_OPS_USAGE_AUDIT_PAGE_DRIFT"
)

var errAuditPageDrift = errors.New("usage audit page changed during scan")

var usageAuditLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return locUTC8
	}
	return loc
}()

type usageAuditCoordinator struct {
	store            *storage.SiteOpsStore
	locator          ipgeo.Locator
	mu               sync.Mutex
	retentionDays    int
	active           map[uint]context.CancelFunc
	snapshots        map[string]*usageAuditSnapshot
	anomalySnapshots map[string]*usageAuditAnomalySnapshot
	wake             chan struct{}
	cancel           context.CancelFunc
	done             chan struct{}
	policy           uint64
}

func (s *Service) SetIPLocator(locator ipgeo.Locator) {
	a := &s.usageAudit
	a.mu.Lock()
	defer a.mu.Unlock()
	a.locator = locator
}

func (a *usageAuditCoordinator) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *usageAuditCoordinator) invalidate(id uint) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.invalidateLocked(id)
}

func (a *usageAuditCoordinator) invalidateLocked(id uint) {
	if id == 0 {
		a.policy++
	}
	for key, snap := range a.snapshots {
		if id == 0 || snap.epoch.InstanceID == id {
			delete(a.snapshots, key)
		}
	}
	for key, snap := range a.anomalySnapshots {
		if id == 0 || snap.epoch.InstanceID == id {
			delete(a.anomalySnapshots, key)
		}
	}
	for key, cancel := range a.active {
		if id == 0 || key == id {
			cancel()
		}
	}
	a.signal()
}

func (s *Service) startUsageAudit(instances []storage.SiteOpsInstance, ctx context.Context) error {
	a := &s.usageAudit
	if a.store == nil {
		return nil
	}
	for _, inst := range instances {
		if err := a.store.InitUsageAudit(ctx, inst.ID, s.poller.now(), s.usageAuditProxyBinding(inst.ProxyEnabled)); err != nil && !errors.Is(err, storage.ErrSiteOpsNotFound) {
			return err
		}
	}
	client, ok := s.deps.Client.(UsageAuditClient)
	if ok {
		workerCtx, cancel := context.WithCancel(context.Background())
		a.cancel, a.done = cancel, make(chan struct{})
		go s.runUsageAudit(workerCtx, client, a.done)
	}
	return nil
}

func (s *Service) usageAuditProxyBinding(enabled bool) string {
	client, ok := s.deps.Client.(*Client)
	if !enabled || !ok {
		return ""
	}
	client.mu.Lock()
	proxy := client.runtime.proxy
	client.mu.Unlock()
	if !proxy.Enabled {
		return ""
	}
	active, err := proxy.ActiveURL()
	if err != nil {
		return "invalid_proxy"
	}
	parsed, err := url.Parse(active)
	if err != nil {
		return "invalid_proxy"
	}
	binding := sha256.Sum256([]byte(parsed.Scheme + "://" + strings.ToLower(parsed.Host)))
	return hex.EncodeToString(binding[:])
}

func (s *Service) stopUsageAudit() {
	a := &s.usageAudit
	a.invalidate(0)
	if a.cancel != nil {
		a.cancel()
		<-a.done
		a.cancel, a.done = nil, nil
	}
}

func (s *Service) SetUsageAuditRetention(days int) {
	a := &s.usageAudit
	days = max(0, days)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.retentionDays != days {
		a.retentionDays = days
		a.invalidateLocked(0)
	}
}

func (a *usageAuditCoordinator) cutoff(now time.Time) (time.Time, uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.retentionDays <= 0 {
		return time.Time{}, a.policy
	}
	return now.UTC().AddDate(0, 0, -a.retentionDays), a.policy
}

func (s *Service) runUsageAudit(ctx context.Context, client UsageAuditClient, done chan struct{}) {
	a := &s.usageAudit
	defer close(done)
	var jobs sync.WaitGroup
	defer jobs.Wait()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	owner := uuid.NewString()
	const maxJobs = 4
	for ctx.Err() == nil {
		a.mu.Lock()
		spare := maxJobs - len(a.active)
		a.mu.Unlock()
		if spare > 0 {
			pickCtx, cancel := context.WithTimeout(ctx, time.Second)
			ids, err := a.store.DueUsageAudit(pickCtx, s.poller.now(), 2*maxJobs)
			cancel()
			if err == nil {
				a.mu.Lock()
				for _, id := range ids {
					if _, occupied := a.active[id]; occupied {
						continue
					}
					if len(a.active) == maxJobs {
						break
					}
					jobCtx, cancelJob := context.WithCancel(ctx)
					a.active[id] = cancelJob
					jobs.Add(1)
					go func(id uint) {
						defer jobs.Done()
						defer cancelJob()
						s.runUsageAuditStep(jobCtx, client, id, owner)
						a.mu.Lock()
						delete(a.active, id)
						a.mu.Unlock()
					}(id)
				}
				a.mu.Unlock()
			}
		}
		select {
		case <-ticker.C:
		case <-a.wake:
		case <-ctx.Done():
		}
	}
}

func (s *Service) runUsageAuditStep(ctx context.Context, client UsageAuditClient, id uint, owner string) {
	a := &s.usageAudit
	now := s.poller.now().UTC()
	lease, err := a.store.LeaseUsageAudit(ctx, id, owner, now, now.Add(auditLeaseTime))
	if err != nil || lease == nil {
		return
	}
	// A cancelled or interrupted lease can be reclaimed after its deadline.
	ctx, cancel := context.WithTimeout(ctx, auditLeaseTime-5*time.Second)
	defer cancel()
	result, meta, err := s.collectUsageAudit(ctx, client, *lease, now)
	finished := s.poller.now().UTC()
	result.Now = finished
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		result = usageAuditRetry(result, meta, err, finished)
		if errors.Is(err, ErrRateLimited) {
			if client, ok := s.deps.Client.(BackoffAwareClient); ok {
				if until, active := client.AdminBackoff(lease.InstanceID, lease.CredGen); active && until.After(result.Next) {
					result.Next, result.BackoffUntil = until, &until
				}
			}
		}
	}
	if err := a.store.CommitUsageAudit(ctx, *lease, result); err != nil &&
		!errors.Is(err, storage.ErrSiteOpsNotFound) && !errors.Is(err, storage.ErrSiteOpsGenerationMismatch) &&
		!errors.Is(err, storage.ErrUsageAuditLeaseLost) && ctx.Err() == nil && s.deps.Log != nil {
		s.deps.Log.Warn("site-ops usage audit checkpoint failed", "instance_id", id)
	}
}

func usageAuditRetry(result storage.UsageAuditCommit, meta UpstreamFetchMeta, err error, now time.Time) storage.UsageAuditCommit {
	out := storage.UsageAuditCommit{Status: storage.AuditRetryWait, Next: now.Add(15 * time.Second), Now: now, ErrorCode: ErrCodeUpstreamError}
	switch {
	case errors.Is(err, ErrRateLimited):
		delay := 30 * time.Second
		if meta.RetryAfter != nil {
			delay = max(time.Second, *meta.RetryAfter)
		}
		out.Status, out.Next, out.ErrorCode = storage.AuditBackoff, now.Add(delay), ErrCodeRateLimited
		out.BackoffUntil = &out.Next
	case errors.Is(err, ErrQueueTimeout):
		out.Next, out.ErrorCode = now.Add(2*time.Second), ErrCodeQueueTimeout
	case errors.Is(err, ErrUnsupportedRoute), errors.Is(err, ErrForbidden), errors.Is(err, ErrUnauthorized), errors.Is(err, ErrOriginNotAllowed):
		out.Status, out.ErrorCode = storage.AuditBlocked, errorCode(err)
		out.Next = now.Add(5 * time.Minute)
	case errors.Is(err, errAuditPageDrift):
		out.Next, out.ErrorCode, out.Day = now.Add(2*time.Second), auditPageDriftCode, result.Day
	case errors.Is(err, context.DeadlineExceeded):
		out.ErrorCode = "SITE_OPS_UPSTREAM_TIMEOUT"
	}
	return out
}

func nextAuditPoll(now time.Time, id uint) time.Time {
	return now.Add(time.Minute + time.Duration(id%11)*time.Second - 5*time.Second)
}

func auditLocalDay(t time.Time) time.Time {
	y, m, d := t.In(usageAuditLocation).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, usageAuditLocation)
}

func auditTimestampValid(t time.Time) bool {
	return !t.IsZero() && time.Unix(0, t.UnixNano()).Equal(t)
}

func (s *Service) collectUsageAudit(ctx context.Context, client UsageAuditClient, lease storage.SiteOpsUsageAuditSync, now time.Time) (storage.UsageAuditCommit, UpstreamFetchMeta, error) {
	out := storage.UsageAuditCommit{Status: storage.AuditQueued, Next: now}
	var meta UpstreamFetchMeta
	inst, err := s.deps.Store.GetInstance(ctx, lease.InstanceID)
	if err != nil || inst.Generation != lease.Generation || inst.CredGen != lease.CredGen || !inst.Enabled {
		if err == nil {
			err = ErrGenerationMismatch
		}
		return out, meta, err
	}
	if binding := s.usageAuditProxyBinding(inst.ProxyEnabled); binding != lease.ProxyBinding {
		if err := s.usageAudit.store.InitUsageAudit(ctx, inst.ID, now, binding); err != nil {
			return out, meta, err
		}
		return out, meta, ErrGenerationMismatch
	}
	if inst.BackoffUntil != nil && inst.BackoffUntil.After(now) {
		delay := inst.BackoffUntil.Sub(now)
		meta.RetryAfter = &delay
		return out, meta, ErrRateLimited
	}
	target, err := s.targetForInstance(*inst)
	if err != nil {
		return out, meta, err
	}
	cutoff, _ := s.usageAudit.cutoff(now)
	// Apply the rolling default to existing caches too, using their verified days as checkpoints.
	from := now.Add(-storage.UsageAuditDefaultLookback)
	if lease.DesiredFromNS != 0 {
		from = minTime(from, time.Unix(0, lease.DesiredFromNS).UTC())
	}
	today := auditLocalDay(now)
	if lease.LastSuccessAt != nil {
		from = minTime(from, today.AddDate(0, 0, -2))
	}
	if !cutoff.IsZero() && from.Before(cutoff) {
		from = cutoff
	}
	days, err := s.usageAudit.store.UsageAuditDays(ctx, lease, auditLocalDay(from).Format(time.DateOnly), today.Format(time.DateOnly))
	if err != nil {
		return out, meta, err
	}
	day, scanFrom, scanTo, force := pickUsageAuditDay(days, from, now, lease.InstanceID, lease.DesiredToNS)
	if day != nil && lease.FenceToken%3 != 0 {
		return syncUsageAuditDay(ctx, client, target, out, *day, scanFrom, scanTo, now, force)
	}

	keyClient, hasKeyClient := client.(usageAuditAPIKeyClient)
	keysDue := hasKeyClient && (lease.APIKeyLookupAfter == nil || !now.Before(*lease.APIKeyLookupAfter))
	if keysDue && lease.FenceToken%6 == 0 {
		return s.syncUsageAuditAPIKeys(ctx, keyClient, target, lease, now, cutoff)
	}
	if lease.DirectoryNextAt == nil || !now.Before(*lease.DirectoryNextAt) {
		worked, directory, meta, err := s.syncUsageAuditDirectory(ctx, client, target, lease, now, day == nil)
		if worked || err != nil {
			directory.DirectoryWorked = worked
			return directory, meta, err
		}
	}
	if day != nil {
		return syncUsageAuditDay(ctx, client, target, out, *day, scanFrom, scanTo, now, force)
	}
	if keysDue {
		return s.syncUsageAuditAPIKeys(ctx, keyClient, target, lease, now, cutoff)
	}
	out.Status = storage.AuditIdle
	out.Next = now.Add(time.Duration(1+rand.IntN(4)) * time.Second)
	// An idle runner checks occasionally for queued user lookups and day boundaries.
	if lease.DirectoryReadyAt != nil && (lease.DirectoryNextAt == nil || lease.DirectoryNextAt.After(now)) {
		out.Next = minTime(nextAuditPoll(now, lease.InstanceID), today.AddDate(0, 0, 1))
		if lease.DirectoryNextAt != nil {
			out.Next = minTime(out.Next, *lease.DirectoryNextAt)
		}
	}
	return out, meta, nil
}

func pickUsageAuditDay(days []storage.SiteOpsUsageAuditDay, from, now time.Time, id uint, desiredToNS int64) (*storage.SiteOpsUsageAuditDay, time.Time, time.Time, bool) {
	byDate := make(map[string]storage.SiteOpsUsageAuditDay, len(days))
	for _, day := range days {
		byDate[day.SourceDate] = day
	}
	today := auditLocalDay(now)
	for start := today; !start.Before(auditLocalDay(from)); start = start.AddDate(0, 0, -1) {
		end := start.AddDate(0, 0, 1)
		lo, hi := start, end
		if lo.Before(from) {
			// Audit the whole upstream day. Coverage clipping happens at query time.
			lo = auditLocalDay(from)
		}
		hi = minTime(hi, now)
		if !lo.Before(hi) {
			continue
		}
		date := start.Format(time.DateOnly)
		day := byDate[date]
		day.SourceDate = date
		if day.Phase == storage.AuditDayScanning {
			return &day, lo, hi, day.PageSize == 0
		}
		forced := day.RecheckRequestedAt != nil && (day.ScanStartedAt == nil || day.ScanStartedAt.Before(*day.RecheckRequestedAt))
		missing := day.VerifiedAt == nil || day.CoveredFromNS > lo.UnixNano() || (!start.Equal(today) && day.CoveredToNS < hi.UnixNano())
		dueToday := start.Equal(today) && day.VerifiedAt != nil && !now.Before(nextAuditPoll(*day.VerifiedAt, id))
		// 显式 /sync/ensure 将 desired_to_ns 推前时，允许立刻对当天做一次轻量增量同步，不受 60 秒轮询冷却阻塞。
		desiredToday := start.Equal(today) && day.VerifiedAt != nil && min(desiredToNS, hi.UnixNano()) > day.CoveredToNS
		recent := !start.Before(today.AddDate(0, 0, -2)) && start.Before(today)
		dueRecent := recent && day.VerifiedAt != nil && now.Sub(*day.VerifiedAt) >= auditRecheckEvery
		if forced || missing || dueToday || desiredToday || dueRecent {
			return &day, lo, hi, forced || missing || dueRecent
		}
	}
	return nil, time.Time{}, time.Time{}, false
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func syncUsageAuditDay(ctx context.Context, client UsageAuditClient, target TargetEndpoint, out storage.UsageAuditCommit, day storage.SiteOpsUsageAuditDay, from, to, now time.Time, full bool) (storage.UsageAuditCommit, UpstreamFetchMeta, error) {
	query := UsageAuditPageQuery{Range: AnalyticsDateRange{StartDate: day.SourceDate, EndDate: day.SourceDate, Timezone: "Asia/Shanghai"}}
	fetch := func(page, size int, desc, exact bool) (UsageAuditPage, UpstreamFetchMeta, error) {
		pageCtx, cancel := context.WithTimeout(ctx, auditPageTimeout)
		defer cancel()
		query.Page, query.PageSize, query.Descending, query.ExactTotal = page, size, desc, exact
		return client.FetchUsageLogsPage(pageCtx, target, query)
	}
	var meta UpstreamFetchMeta
	out.Day = &day
	finish := func() {
		if day.VerifiedAt == nil || day.ScanFromNS < day.CoveredFromNS {
			day.CoveredFromNS = day.ScanFromNS
		}
		if day.VerifiedAt == nil || day.ScanToNS > day.CoveredToNS {
			day.CoveredToNS = day.ScanToNS
		}
		day.Phase, day.TotalPages, day.VerifiedAt = storage.AuditDayVerified, ptr(day.CommittedPages), &now
	}
	drift := func() (storage.UsageAuditCommit, UpstreamFetchMeta, error) {
		day.Phase, day.PageSize, day.NextPage, day.CommittedPages = storage.AuditDayScanning, 0, 1, 0
		day.BoundaryHash, day.BoundaryLastID, day.TotalPages = "", 0, nil
		return out, meta, errAuditPageDrift
	}
	if day.Phase != storage.AuditDayScanning || day.PageSize == 0 {
		head, fetched, err := fetch(1, 1, true, true)
		meta = fetched
		if err != nil {
			return out, meta, err
		}
		day.Phase, day.PageSize, day.ScanFromNS, day.ScanToNS = storage.AuditDayScanning, auditPageSize, from.UnixNano(), to.UnixNano()
		day.ScanStartedAt = &now
		var headID int64
		if len(head.Items) > 0 {
			headID = head.Items[0].ID
		}
		if full || headID < day.UpperID || day.BoundaryHash == "" {
			day.NextPage, day.CommittedPages, day.BoundaryHash, day.BoundaryLastID = 1, 0, "", 0
		} else {
			// Re-read the final committed page. It may have gained records beyond the old upper ID.
			day.NextPage = day.CommittedPages
		}
		day.UpperID, day.TotalPages = headID, nil
		if head.Total != nil {
			total := *head.Total / auditPageSize
			if *head.Total%auditPageSize != 0 {
				total++
			}
			if int64(int(total)) == total {
				day.TotalPages = ptr(int(total))
			}
		}
		if headID == 0 {
			finish()
			return out, meta, nil
		}
		// Persist the upper bound before reading the first ascending page.
		return out, meta, nil
	}

	var page UsageAuditPage
	if day.NextPage != day.CommittedPages {
		var err error
		page, meta, err = fetch(day.NextPage, day.PageSize, false, false)
		if errors.Is(err, errAuditPageDrift) {
			return drift()
		}
		if err != nil {
			return out, meta, err
		}
	}
	if day.BoundaryHash != "" {
		// Read the previous boundary after the candidate page. An offset shift
		// during that read must be detected before the new checkpoint is saved.
		boundary, fetched, err := fetch(day.CommittedPages, day.PageSize, false, false)
		meta = fetched
		if errors.Is(err, errAuditPageDrift) {
			return drift()
		}
		if err != nil {
			return out, meta, err
		}
		if auditBoundaryHash(boundary.Items, day.BoundaryLastID) != day.BoundaryHash {
			return drift()
		}
		if day.NextPage == day.CommittedPages {
			page = boundary
		}
	}

	var last int64
	for _, record := range page.Items {
		if record.ID <= last || (day.NextPage > day.CommittedPages && record.ID <= day.BoundaryLastID) {
			return drift()
		}
		if record.ID > day.UpperID {
			break
		}
		if record.CreatedAt.In(usageAuditLocation).Format(time.DateOnly) != day.SourceDate {
			return drift()
		}
		last = record.ID
		out.Logs = append(out.Logs, usageAuditStorageLog(record))
		if name := usageAuditAPIKeyName(record.APIKeyName, target.APIKey); record.APIKeyID > 0 && name != "" {
			out.APIKeys = append(out.APIKeys, storage.SiteOpsUsageAuditAPIKey{
				APIKeyID: record.APIKeyID, UserID: record.UserID, Name: []byte(name),
				ObservedAtNS: record.CreatedAt.UnixNano(), LogID: record.ID,
			})
		}
	}
	if last == 0 || last < day.UpperID && len(page.Items) < day.PageSize {
		return drift()
	}
	day.CommittedPages, day.NextPage = day.NextPage, day.NextPage+1
	day.BoundaryLastID, day.BoundaryHash = last, auditBoundaryHash(page.Items, last)
	if last == day.UpperID {
		finish()
	}
	return out, meta, nil
}

func auditBoundaryHash(rows []UsageAuditRecord, through int64) string {
	h := sha256.New()
	var encoded [8]byte
	for _, row := range rows {
		if row.ID > through {
			break
		}
		binary.BigEndian.PutUint64(encoded[:], uint64(row.ID))
		h.Write(encoded[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func usageAuditStorageLog(row UsageAuditRecord) storage.SiteOpsUsageAuditLog {
	family, version := classifyUsageAuditClient(row.UserAgent)
	ip, valid := usageAuditIP(row.IPAddress)
	var ipFamily uint8
	var ipKey string
	if valid {
		ipFamily = 6
		if ip.Is4() {
			ipFamily = 4
		}
		ipKey = hex.EncodeToString(ip.AsSlice())
	}
	uaHash := sha256.Sum256([]byte(row.UserAgent))
	return storage.SiteOpsUsageAuditLog{
		UpstreamLogID: row.ID, CreatedAtNS: row.CreatedAt.UTC().UnixNano(), UserID: row.UserID, APIKeyID: row.APIKeyID,
		AccountID: row.AccountID, GroupID: row.GroupID, Model: []byte(row.Model), UpstreamModel: []byte(row.UpstreamModel),
		InboundEndpoint: []byte(row.InboundEndpoint), BillingType: row.BillingType, IPRaw: []byte(row.IPAddress),
		IPAmbiguous: !valid && row.IPAddress != "", IPFamily: ipFamily, IPKey: ipKey, UARaw: []byte(row.UserAgent), UAHash: uaHash[:],
		ClientFamily: family, ClientVersion: version, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
		CacheCreationTokens: row.CacheCreationTokens, CacheReadTokens: row.CacheReadTokens,
		TotalTokens: row.InputTokens + row.OutputTokens + row.CacheCreationTokens + row.CacheReadTokens, ActualCost: row.ActualCost,
	}
}

func (s *Service) syncUsageAuditDirectory(ctx context.Context, client UsageAuditClient, target TargetEndpoint, lease storage.SiteOpsUsageAuditSync, now time.Time, logsIdle bool) (bool, storage.UsageAuditCommit, UpstreamFetchMeta, error) {
	out := storage.UsageAuditCommit{Status: storage.AuditQueued, Next: now}
	ctx, cancel := context.WithTimeout(ctx, auditPageTimeout)
	defer cancel()
	var meta UpstreamFetchMeta
	due, found, err := s.usageAudit.store.DueUsageAuditUser(ctx, lease, now)
	if err != nil {
		return false, out, meta, err
	}
	listReady := lease.DirectoryPage > 1 || lease.DirectoryReadyAt == nil || now.Sub(*lease.DirectoryReadyAt) >= auditDirectoryEvery
	if found && (!listReady || lease.FenceToken%2 == 0) {
		record, meta, err := client.FetchUsageAuditUser(ctx, target, due.UserID)
		if errors.Is(err, errAuditUserMissing) {
			state := storage.AuditUserMissing
			if len(due.Email) != 0 {
				state = storage.AuditUserDeleted
			}
			due.State, due.ObservedAt, due.NextFetchAt = state, &now, ptr(now.Add(5*time.Minute))
			out.Users = []storage.SiteOpsUsageAuditUser{due}
			return true, out, meta, nil
		}
		if err != nil {
			return usageAuditDirectoryError(out, meta, err, now)
		}
		out.Users = []storage.SiteOpsUsageAuditUser{usageAuditStorageUser(record, now)}
		return true, out, meta, nil
	}
	if !listReady {
		return false, out, meta, nil
	}
	page := max(1, lease.DirectoryPage)
	list, meta, err := client.FetchUsageAuditUsers(ctx, target, page)
	if err != nil {
		return usageAuditDirectoryError(out, meta, err, now)
	}
	seen := make(map[int64]bool, len(list.Items))
	for _, record := range list.Items {
		if seen[record.ID] {
			return usageAuditDirectoryError(out, meta, errInvalidPayload, now)
		}
		seen[record.ID] = true
		out.Users = append(out.Users, usageAuditStorageUser(record, now))
	}
	out.DirectoryScanAt = lease.DirectoryScanAt
	if page == 1 || out.DirectoryScanAt == nil {
		out.DirectoryScanAt = &now
	}
	size := 100
	if list.PageSize != nil {
		size = *list.PageSize
	}
	more := len(list.Items) == size
	if list.HasMore != nil {
		more = *list.HasMore
	} else if list.Total != nil {
		more = int64(page)*int64(size) < *list.Total
	}
	if more && len(list.Items) == 0 {
		return usageAuditDirectoryError(out, meta, errInvalidPayload, now)
	}
	out.DirectoryPage = page + 1
	if !more {
		out.DirectoryPage, out.DirectoryReadyAt = 1, &now
		if logsIdle {
			out.Next = now.Add(time.Second)
		}
	}
	return true, out, meta, nil
}

func (s *Service) syncUsageAuditAPIKeys(ctx context.Context, client usageAuditAPIKeyClient, target TargetEndpoint, lease storage.SiteOpsUsageAuditSync, now, cutoff time.Time) (storage.UsageAuditCommit, UpstreamFetchMeta, error) {
	out := storage.UsageAuditCommit{Status: storage.AuditQueued, Next: now}
	user, err := s.usageAudit.store.DueUsageAuditAPIKeyUser(ctx, lease, now, cutoff)
	if err != nil {
		return out, UpstreamFetchMeta{}, err
	}
	if user.UserID == 0 {
		out.APIKeyLookupAfter = ptr(nextAuditPoll(now, lease.InstanceID))
		return out, UpstreamFetchMeta{}, nil
	}

	page := max(1, user.APIKeyLookupPage)
	ctx, cancel := context.WithTimeout(ctx, auditPageTimeout)
	defer cancel()
	result, meta, err := client.FetchUsageAuditAPIKeys(ctx, target, user.UserID, page)
	switch {
	case errors.Is(err, ErrRateLimited):
		return out, meta, err
	case errors.Is(err, ErrUnsupportedRoute), errors.Is(err, ErrForbidden), errors.Is(err, ErrUnauthorized):
		out.APIKeyLookupAfter = ptr(now.Add(auditDirectoryEvery))
		return out, meta, nil
	}
	lookup := &storage.UsageAuditAPIKeyLookup{UserID: user.UserID, After: ptr(now.Add(auditDirectoryEvery))}
	out.APIKeyLookup = lookup
	if err != nil {
		if !errors.Is(err, errAuditUserMissing) {
			lookup.Page, lookup.After = page, ptr(now.Add(30*time.Second))
		}
		return out, meta, nil
	}
	for _, key := range result.Items {
		if name := usageAuditAPIKeyName(key.Name, target.APIKey); name != "" {
			out.APIKeys = append(out.APIKeys, storage.SiteOpsUsageAuditAPIKey{
				APIKeyID: key.ID, UserID: user.UserID, Name: []byte(name), ObservedAtNS: now.UnixNano(),
			})
		}
	}
	more := len(result.Items) >= result.PageSize && result.PageSize > 0
	if result.HasMore != nil {
		more = *result.HasMore
	}
	if more && len(result.Items) > 0 && page < 100 {
		lookup.Page, lookup.After = page+1, nil
	}
	return out, meta, nil
}

func usageAuditDirectoryError(out storage.UsageAuditCommit, meta UpstreamFetchMeta, err error, now time.Time) (bool, storage.UsageAuditCommit, UpstreamFetchMeta, error) {
	if errors.Is(err, ErrRateLimited) {
		return false, out, meta, err
	}
	wait := 30 * time.Second
	if errors.Is(err, ErrUnsupportedRoute) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthorized) {
		wait = 5 * time.Minute
	}
	out.DirectoryNextAt = ptr(now.Add(wait))
	out.DirectoryErrorCode = errorCode(err)
	return true, out, meta, nil
}

func usageAuditStorageUser(row usageAuditUserRecord, now time.Time) storage.SiteOpsUsageAuditUser {
	user := storage.SiteOpsUsageAuditUser{UserID: row.ID, Email: []byte(row.Email), EmailFold: []byte(strings.ToLower(row.Email)), State: row.State, ObservedAt: &now}
	if len(user.EmailFold) > 1024 {
		user.EmailFoldFull = user.EmailFold
		user.EmailFold = user.EmailFold[:1024]
	}
	if row.State != storage.AuditUserActive {
		user.NextFetchAt = ptr(now.Add(5 * time.Minute))
	}
	return user
}
