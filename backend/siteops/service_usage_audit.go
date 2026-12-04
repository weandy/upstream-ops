package siteops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bejix/upstream-ops/backend/storage"
)

const usageAuditFinishReserve = 400 * time.Millisecond

var usageAuditLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return locUTC8
	}
	return loc
}()

type usageAuditQuery struct {
	UsageAuditPageQuery
	ip                        netip.Prefix
	ua, uaExact, clientFamily string
	scanPages, limit          int
}

func normalizeUsageAudit(req UsageAuditRequest, now time.Time) (usageAuditQuery, error) {
	q := usageAuditQuery{UsageAuditPageQuery: UsageAuditPageQuery{
		UserID: req.UserID, APIKeyID: req.APIKeyID, GroupID: req.GroupID, BillingType: req.BillingType,
		Model: strings.TrimSpace(req.Model),
	}, ua: strings.ToLower(req.UA), uaExact: req.UAExact, clientFamily: req.ClientFamily}
	if !validAnalyticsID(req.Generation) || !validAnalyticsID(req.CredGen) {
		return q, fmt.Errorf("%w: generation or cred_gen", ErrInvalidInput)
	}
	for _, id := range []*int64{req.UserID, req.APIKeyID, req.GroupID} {
		if id != nil && !validAnalyticsID(*id) {
			return q, fmt.Errorf("%w: id filter", ErrInvalidInput)
		}
	}
	if req.APIKeyID != nil && req.UserID == nil {
		return q, fmt.Errorf("%w: api_key_id requires user_id", ErrInvalidInput)
	}
	if req.BillingType != nil && *req.BillingType != 0 && *req.BillingType != 1 {
		return q, fmt.Errorf("%w: billing_type", ErrInvalidInput)
	}
	if utf8.RuneCountInString(q.Model) > 256 || utf8.RuneCountInString(q.ua) > 512 ||
		utf8.RuneCountInString(q.uaExact) > 2048 || (q.ua != "" && q.uaExact != "") {
		return q, fmt.Errorf("%w: model or UA filter", ErrInvalidInput)
	}
	if q.clientFamily != "" && !knownUsageAuditClient(q.clientFamily) {
		return q, fmt.Errorf("%w: client_family", ErrInvalidInput)
	}
	if len(req.IP) > 128 {
		return q, fmt.Errorf("%w: ip", ErrInvalidInput)
	}
	if ip := strings.TrimSpace(req.IP); ip != "" {
		prefix, err := parseUsageAuditIPFilter(ip)
		if err != nil {
			return q, fmt.Errorf("%w: ip", ErrInvalidInput)
		}
		q.ip = prefix
	}

	days, maxDays, scanPages := 1, 7, 2
	if req.UserID != nil {
		days, maxDays, scanPages = 7, 31, 3
	}
	q.Page, q.PageSize, q.scanPages, q.limit = 1, 200, scanPages, 200
	assignInput(&q.Page, req.Page)
	assignInput(&q.PageSize, req.PageSize)
	assignInput(&q.scanPages, req.ScanPages)
	assignInput(&q.limit, req.Limit)
	if q.Page < 1 || q.Page > usageAuditMaxPage || q.PageSize < 20 || q.PageSize > 200 ||
		q.scanPages < 1 || q.scanPages > 5 || q.limit < 20 || q.limit > 500 {
		return q, fmt.Errorf("%w: pagination", ErrInvalidInput)
	}

	start, end := req.StartDate, req.EndDate
	if start == "" && end == "" {
		local := now.In(usageAuditLocation)
		start, end = local.AddDate(0, 0, 1-days).Format(time.DateOnly), local.Format(time.DateOnly)
	}
	from, fromErr := time.ParseInLocation(time.DateOnly, start, usageAuditLocation)
	to, toErr := time.ParseInLocation(time.DateOnly, end, usageAuditLocation)
	if fromErr != nil || toErr != nil || from.Format(time.DateOnly) != start || to.Format(time.DateOnly) != end ||
		to.Before(from) || !to.Before(from.AddDate(0, 0, maxDays)) {
		return q, fmt.Errorf("%w: date range", ErrInvalidInput)
	}
	q.Range = AnalyticsDateRange{StartDate: start, EndDate: end, Timezone: "Asia/Shanghai"}
	return q, nil
}

func parseUsageAuditIPFilter(ip string) (netip.Prefix, error) {
	if addr, ok := usageAuditIP(ip); ok {
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	prefix, err := netip.ParsePrefix(ip)
	if err != nil {
		return netip.Prefix{}, err
	}
	if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
		prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
	}
	return prefix.Masked(), nil
}

type usageAuditRound struct {
	id     uint
	cancel context.CancelCauseFunc
}

type usageAuditState struct {
	mu           sync.Mutex
	stopped      bool
	changing     bool
	authActive   bool
	batchSeconds int
	rounds       map[*usageAuditRound]struct{}
	slots        map[uint]chan struct{}
}

func (a *usageAuditState) invalidateLocked(id uint) {
	for round := range a.rounds {
		if id == 0 || round.id == id {
			round.cancel(ErrGenerationMismatch)
		}
	}
}

func (a *usageAuditState) invalidate(id uint) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.invalidateLocked(id)
}

func (a *usageAuditState) setStopped(stopped bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = stopped
	if stopped {
		a.invalidateLocked(0)
	}
}

func (a *usageAuditState) changePolicy(seconds int, authActive, changing bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.changing = changing
	a.authActive = authActive
	a.batchSeconds = seconds
	if changing {
		a.invalidateLocked(0)
	}
}

func (a *usageAuditState) begin(ctx context.Context, id uint) (context.Context, *usageAuditRound, time.Duration, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped || a.changing {
		return nil, nil, 0, ErrGenerationMismatch
	}
	if a.authActive && ctx.Value(usageAuditLocalKey{}) != nil {
		return nil, nil, 0, ErrAuthRequired
	}
	ctx, cancel := context.WithCancelCause(ctx)
	round := &usageAuditRound{id, cancel}
	if a.rounds == nil {
		a.rounds = make(map[*usageAuditRound]struct{})
	}
	a.rounds[round] = struct{}{}
	budget := time.Duration(min(a.batchSeconds, 20)) * time.Second
	return ctx, round, budget, nil
}

func (a *usageAuditState) end(round *usageAuditRound) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.rounds, round)
	round.cancel(nil)
}

func (a *usageAuditState) acquire(ctx context.Context, id uint) (func(), error) {
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for {
		a.mu.Lock()
		if wait.Err() != nil {
			a.mu.Unlock()
			if err := context.Cause(ctx); err != nil {
				return nil, err
			}
			return nil, ErrUsageAuditBusy
		}
		occupied := a.slots[id]
		if occupied == nil {
			if a.slots == nil {
				a.slots = make(map[uint]chan struct{})
			}
			a.slots[id] = make(chan struct{})
			a.mu.Unlock()
			return func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				close(a.slots[id])
				delete(a.slots, id)
			}, nil
		}
		a.mu.Unlock()
		select {
		case <-occupied:
		case <-wait.Done():
		}
	}
}

func (s *Service) checkUsageAuditInstance(ctx context.Context, id uint, req UsageAuditRequest, initial bool) (*storage.SiteOpsInstance, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	inst, err := s.deps.Store.GetInstance(ctx, id)
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if c, ok := s.deps.Client.(*Client); ok {
		c.mu.Lock()
		valid := c.usageAuditScopeValidLocked(ctx)
		c.mu.Unlock()
		if !valid {
			return nil, ErrGenerationMismatch
		}
	}
	if err != nil {
		if !initial && errors.Is(err, ErrInstanceNotFound) {
			return nil, ErrGenerationMismatch
		}
		return nil, err
	}
	if !inst.Enabled {
		return nil, ErrUsageAuditInstanceDisabled
	}
	if inst.ID != id || inst.Generation != req.Generation || inst.CredGen != req.CredGen {
		return nil, ErrGenerationMismatch
	}
	return inst, nil
}

// ScanUsageAudit runs an uncached scan. prepare stages the response for delivery;
// the caller may publish it only once the final scope check succeeds.
func (s *Service) ScanUsageAudit(ctx context.Context, id uint, req UsageAuditRequest, prepare func(*UsageAuditResponse) error) error {
	started := time.Now()
	if !validAnalyticsID(int64(id)) {
		return ErrInvalidInput
	}
	q, err := normalizeUsageAudit(req, s.poller.now())
	if err != nil {
		return err
	}
	roundCtx, round, budget, err := s.usageAudit.begin(ctx, id)
	if err != nil {
		return err
	}
	defer s.usageAudit.end(round)
	if c, ok := s.deps.Client.(*Client); ok {
		var release func()
		roundCtx, release = c.watchUsageAudit(roundCtx, id, round.cancel)
		defer release()
	}
	deadline := started.Add(budget)
	finishCtx, finish := context.WithDeadline(roundCtx, deadline)
	defer finish()
	scanCtx, stopScan := context.WithDeadline(finishCtx, deadline.Add(-usageAuditFinishReserve))
	defer stopScan()

	if _, err := s.checkUsageAuditInstance(scanCtx, id, req, true); err != nil {
		return err
	}
	client, ok := s.deps.Client.(UsageAuditClient)
	if !ok {
		return ErrUnsupportedRoute
	}
	release, err := s.usageAudit.acquire(scanCtx, id)
	if err != nil {
		return err
	}
	defer release()
	inst, err := s.checkUsageAuditInstance(scanCtx, id, req, false)
	if err != nil {
		return err
	}
	target, err := s.targetForInstance(*inst)
	if err != nil {
		return err
	}
	result := UsageAuditResponse{
		InstanceID: id, Generation: req.Generation, CredGen: req.CredGen,
		StartDate: q.Range.StartDate, EndDate: q.Range.EndDate, Page: q.Page, PageSize: q.PageSize,
	}
	records, scanErr := s.scanUsageAuditPages(scanCtx, finishCtx, client, target, req, q, &result)
	if scanErr != nil {
		if cause := context.Cause(finishCtx); cause != nil {
			return cause
		}
		return scanErr
	}
	aggregateUsageAudit(&result, records, q)
	if err := prepare(&result); err != nil {
		return err
	}
	_, err = s.checkUsageAuditInstance(finishCtx, id, req, false)
	return err
}

func (s *Service) scanUsageAuditPages(ctx, finishCtx context.Context, client UsageAuditClient, target TargetEndpoint, req UsageAuditRequest, q usageAuditQuery, out *UsageAuditResponse) ([]UsageAuditRecord, error) {
	seen := make(map[int64]struct{})
	records := make([]UsageAuditRecord, 0, q.scanPages*q.PageSize)
	last := min(q.Page+q.scanPages-1, usageAuditMaxPage)
	for ; q.Page <= last; q.Page++ {
		page, meta, until, err := s.readUsageAuditPage(ctx, client, target, req, q.UsageAuditPageQuery)
		if err != nil {
			switch {
			case errors.Is(err, ErrRateLimited):
				if until == nil {
					until, err = s.persistUsageAuditBackoff(finishCtx, target, meta)
					if err != nil {
						return nil, err
					}
				}
				if out.ScannedPages == 0 {
					return nil, ErrRateLimited
				}
				out.BackoffUntil = until
				out.continueFrom("rate_limited", q.Page)
			case errors.Is(err, context.DeadlineExceeded) || meta.HTTPStatus == http.StatusGatewayTimeout:
				if out.ScannedPages == 0 {
					return nil, context.DeadlineExceeded
				}
				out.continueFrom("timeout", q.Page)
			default:
				return nil, err
			}
			break
		}
		out.ScannedPages++
		if q.UserID != nil && page.Total != nil {
			out.UpstreamTotal, out.UpstreamTotalExact = page.Total, true
		}
		for _, record := range page.Items {
			if _, exists := seen[record.ID]; !exists {
				seen[record.ID] = struct{}{}
				records = append(records, record)
			}
		}
		if !page.hasMore(q.Page, q.PageSize) {
			out.StopReason = "exhausted"
			break
		}
		if q.Page == usageAuditMaxPage {
			out.StopReason, out.ScanTruncated = "page_limit", true
			break
		}
		if q.Page == last {
			out.continueFrom("scan_limit", q.Page+1)
		}
	}
	return records, nil
}

func (p UsageAuditPage) hasMore(page, size int) bool {
	if len(p.Items) < size {
		return false
	}
	if p.Pages != nil {
		return int64(page) < *p.Pages
	}
	return p.Total == nil || int64(page*size) < *p.Total
}

func (out *UsageAuditResponse) continueFrom(reason string, page int) {
	out.StopReason, out.ScanTruncated, out.HasMore, out.NextPage = reason, true, true, ptr(page)
}

func (s *Service) readUsageAuditPage(ctx context.Context, client UsageAuditClient, target TargetEndpoint, req UsageAuditRequest, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, *time.Time, error) {
	inst, err := s.checkUsageAuditInstance(ctx, target.InstanceID, req, false)
	if err != nil {
		return UsageAuditPage{}, UpstreamFetchMeta{}, nil, err
	}
	if inst.BackoffUntil != nil && inst.BackoffUntil.After(s.poller.now()) {
		return UsageAuditPage{}, UpstreamFetchMeta{}, inst.BackoffUntil, ErrRateLimited
	}
	page, meta, err := client.FetchUsageLogsPage(ctx, target, q)
	if err != nil && !errors.Is(err, ErrUnauthorized) && !errors.Is(err, ErrForbidden) &&
		!errors.Is(err, ErrUnsupportedRoute) && !errors.Is(err, ErrRateLimited) && !errors.Is(err, ErrQueueTimeout) &&
		!errors.Is(err, ErrGenerationMismatch) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		err = ErrUsageAuditUpstream
	}
	return page, meta, nil, err
}

func (s *Service) persistUsageAuditBackoff(ctx context.Context, target TargetEndpoint, meta UpstreamFetchMeta) (*time.Time, error) {
	now := s.poller.now()
	delay := 30 * time.Second
	if meta.RetryAfter != nil {
		delay = *meta.RetryAfter
	}
	until := now.Add(delay).UTC()
	if client, ok := s.deps.Client.(BackoffAwareClient); ok {
		if shared, active := client.AdminBackoff(target.InstanceID, target.CredGen); active {
			until = shared.UTC()
		}
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if store := s.deps.AnalyticsStore; store != nil {
		if err := store.ExtendAdminBackoff(ctx, target.InstanceID, target.Generation, until); err != nil {
			if errors.Is(err, ErrInstanceNotFound) {
				return nil, ErrGenerationMismatch
			}
			return nil, err
		}
	}
	return &until, nil
}

func (q usageAuditQuery) matches(record UsageAuditRecord) bool {
	if q.ip.IsValid() {
		ip, ok := usageAuditIP(record.IPAddress)
		if record.IPAmbiguous || !ok || !q.ip.Contains(ip) {
			return false
		}
	}
	return (q.uaExact == "" || record.UserAgent == q.uaExact) &&
		(q.ua == "" || strings.Contains(strings.ToLower(record.UserAgent), q.ua) || strings.Contains(record.ClientFamily, q.ua)) &&
		(q.clientFamily == "" || record.ClientFamily == q.clientFamily)
}

type usageAuditKeyStats struct {
	ips, families map[string]struct{}
	userIDs       map[int64]struct{}
	requests      int
}

func (c *UsageAuditCounts) add(record UsageAuditRecord) {
	c.Requests++
	c.TotalTokens += record.TotalTokens
	c.ActualCost += record.ActualCost
}

func aggregateUsageAudit(out *UsageAuditResponse, records []UsageAuditRecord, q usageAuditQuery) {
	out.ScannedRecords = len(records)
	out.Records = make([]UsageAuditRecord, 0, min(q.limit, len(records)))
	out.Clues = []UsageAuditClue{}
	ips := make(map[string]UsageAuditIPBucket)
	agents := make(map[string]UsageAuditUABucket)
	clients := make(map[string]UsageAuditClientBucket)
	users := make(map[int64]UsageAuditUserBucket)
	ipUsers := make(map[string]map[int64]struct{})
	keys := make(map[int64]*usageAuditKeyStats)
	var total UsageAuditCounts
	missing := 0
	for _, record := range records {
		if out.CoveredFrom == nil || record.CreatedAt.Before(*out.CoveredFrom) {
			out.CoveredFrom = ptr(record.CreatedAt)
		}
		if out.CoveredTo == nil || record.CreatedAt.After(*out.CoveredTo) {
			out.CoveredTo = ptr(record.CreatedAt)
		}
		if !q.matches(record) {
			continue
		}
		total.add(record)
		out.Records = append(out.Records, record)
		if record.IPAddress == "" {
			out.Summary.MissingIPRecords++
		}
		if record.UserAgent == "" {
			out.Summary.MissingUARecords++
		}
		if record.IPAddress == "" || record.UserAgent == "" {
			missing++
		}
		if record.IPAmbiguous {
			out.Summary.AmbiguousIPRecords++
		}
		if record.IPAddress != "" && !record.IPAmbiguous {
			ip := ips[record.IPAddress]
			ip.IPAddress = record.IPAddress
			ip.add(record)
			ips[record.IPAddress] = ip
			if record.UserID > 0 {
				if ipUsers[record.IPAddress] == nil {
					ipUsers[record.IPAddress] = make(map[int64]struct{})
				}
				ipUsers[record.IPAddress][record.UserID] = struct{}{}
			}
		}
		if record.UserAgent != "" {
			ua := agents[record.UserAgent]
			ua.UserAgent, ua.ClientFamily, ua.ClientVersion = record.UserAgent, record.ClientFamily, record.ClientVersion
			ua.add(record)
			agents[record.UserAgent] = ua
		}
		client := clients[record.ClientFamily]
		client.ClientFamily = record.ClientFamily
		client.add(record)
		clients[record.ClientFamily] = client
		if record.UserID > 0 {
			user := users[record.UserID]
			user.UserID = record.UserID
			user.add(record)
			users[record.UserID] = user
		}
		if record.APIKeyID > 0 {
			key := keys[record.APIKeyID]
			if key == nil {
				key = &usageAuditKeyStats{make(map[string]struct{}), make(map[string]struct{}), make(map[int64]struct{}), 0}
				keys[record.APIKeyID] = key
			}
			key.requests++
			if record.UserID > 0 {
				key.userIDs[record.UserID] = struct{}{}
			}
			if record.IPAddress != "" && !record.IPAmbiguous {
				key.ips[record.IPAddress] = struct{}{}
			}
			if record.UserAgent != "" {
				key.families[record.ClientFamily] = struct{}{}
			}
		}
	}
	out.MatchedRecords = total.Requests
	out.Summary.Requests, out.Summary.TotalTokens, out.Summary.ActualCost = total.Requests, total.TotalTokens, total.ActualCost
	out.Summary.UniqueIPs, out.Summary.UniqueUserAgents = len(ips), len(agents)
	out.Summary.UniqueClientFamilies, out.Summary.UniqueUsers = len(clients), len(users)
	out.IPBuckets = usageAuditBuckets(ips, func(b UsageAuditIPBucket) int { return b.Requests }, 50)
	out.UABuckets = usageAuditBuckets(agents, func(b UsageAuditUABucket) int { return b.Requests }, 50)
	out.ClientBuckets = usageAuditBuckets(clients, func(b UsageAuditClientBucket) int { return b.Requests }, len(clients))
	out.UserBuckets = usageAuditBuckets(users, func(b UsageAuditUserBucket) int { return b.Requests }, 50)

	for _, id := range slices.Sorted(maps.Keys(keys)) {
		key := keys[id]
		if len(key.ips) > 1 {
			out.Clues = append(out.Clues, UsageAuditClue{Kind: "multi_ip_key", APIKeyID: id, Requests: key.requests,
				IPAddresses: slices.Sorted(maps.Keys(key.ips)), UserIDs: slices.Sorted(maps.Keys(key.userIDs))})
		}
		if len(key.families) > 1 {
			out.Clues = append(out.Clues, UsageAuditClue{Kind: "multi_client_family_key", APIKeyID: id, Requests: key.requests,
				ClientFamilies: slices.Sorted(maps.Keys(key.families)), UserIDs: slices.Sorted(maps.Keys(key.userIDs))})
		}
	}
	for _, ip := range slices.Sorted(maps.Keys(ipUsers)) {
		if len(ipUsers[ip]) > 1 {
			out.Clues = append(out.Clues, UsageAuditClue{Kind: "shared_ip_users", IPAddresses: []string{ip},
				Requests: ips[ip].Requests, UserIDs: slices.Sorted(maps.Keys(ipUsers[ip]))})
		}
	}
	if missing > 0 {
		out.Clues = append(out.Clues, UsageAuditClue{Kind: "missing_telemetry", Requests: missing})
	}
	out.RecordsTruncated = len(out.Records) > q.limit
	out.Records = out.Records[:min(len(out.Records), q.limit)]
}

func usageAuditBuckets[K cmp.Ordered, V any](buckets map[K]V, count func(V) int, limit int) []V {
	keys := slices.SortedFunc(maps.Keys(buckets), func(a, b K) int {
		if byCount := cmp.Compare(count(buckets[b]), count(buckets[a])); byCount != 0 {
			return byCount
		}
		return cmp.Compare(a, b)
	})
	keys = keys[:min(len(keys), limit)]
	ranked := make([]V, 0, len(keys))
	for _, key := range keys {
		ranked = append(ranked, buckets[key])
	}
	return ranked
}
