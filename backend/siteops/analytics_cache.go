package siteops

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

var errProjectionMiss = errors.New("analytics projection unavailable")

// A 403 invalidates other in-flight leaves too. Only the endpoint that returned
// the denial may be skipped when rebuilding the response.
var errForbiddenFence = fmt.Errorf("analytics projections invalidated: %w", ErrForbidden)

type hardFence struct {
	token uint64
	cause error
}

type analyticsTokenKey struct{}
type analyticsScope struct {
	id           uint
	gen, cred    int64
	epoch, token uint64
	binding      string
}
type projectionEndpoint struct {
	id       uint
	endpoint string
}

type projectionRevision struct {
	number      uint64
	diskInvalid bool
}

type leafKey struct {
	analyticsScope
	endpoint, method string
	params           [32]byte
	revision         uint64
}
type leafEntry struct {
	key  leafKey
	data []byte
	meta DomainMeta
}
type leafFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  leafEntry
	err     error
}
type AnalyticsCache struct {
	mu         sync.Mutex
	now        func() time.Time
	epoch      uint64
	tokens     map[uint]uint64
	hardFences map[uint]hardFence
	revisions  map[projectionEndpoint]projectionRevision
	entries    map[leafKey]*list.Element
	lru        list.List
	flights    map[leafKey]*leafFlight
	store      AnalyticsSnapshotStore
	stopped    bool
}

func newAnalyticsCache(now func() time.Time) *AnalyticsCache {
	if now == nil {
		now = time.Now
	}
	return &AnalyticsCache{now: now, tokens: map[uint]uint64{}, hardFences: map[uint]hardFence{}, revisions: map[projectionEndpoint]projectionRevision{}, entries: map[leafKey]*list.Element{}, flights: map[leafKey]*leafFlight{}}
}
func (c *AnalyticsCache) scope(id uint, gen, cred int64) analyticsScope {
	c.mu.Lock()
	defer c.mu.Unlock()
	return analyticsScope{id: id, gen: gen, cred: cred, epoch: c.epoch, token: c.tokens[id]}
}
func (c *AnalyticsCache) validLocked(k analyticsScope) bool {
	return !c.stopped && c.epoch == k.epoch && c.tokens[k.id] == k.token
}
func (c *AnalyticsCache) valid(k analyticsScope) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.validLocked(k)
}
func (c *AnalyticsCache) failureLocked(k analyticsScope) error {
	if c.stopped || k.epoch != c.epoch {
		return ErrGenerationMismatch
	}
	if fence := c.hardFences[k.id]; fence.token > k.token {
		return fence.cause
	}
	return errForbiddenFence
}
func (c *AnalyticsCache) scopeError(k analyticsScope) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.validLocked(k) {
		return nil
	}
	return c.failureLocked(k)
}
func (c *AnalyticsCache) remove(e *list.Element) {
	delete(c.entries, e.Value.(leafEntry).key)
	c.lru.Remove(e)
}
func (c *AnalyticsCache) invalidate(id uint, cause error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateLocked(id, cause)
}

func (k leafKey) projection() projectionEndpoint {
	return projectionEndpoint{k.id, k.endpoint}
}

func (c *AnalyticsCache) projectionRevision(id uint, endpoint string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revisions[projectionEndpoint{id, endpoint}].number
}

func (c *AnalyticsCache) invalidateEndpoints(ctx context.Context, id uint, gen int64, binding string, endpoints ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var result error
	for _, endpoint := range endpoints {
		key := projectionEndpoint{id, endpoint}
		revision := c.revisions[key]
		revision.number++
		for k, elem := range c.entries {
			if k.projection() == key {
				c.remove(elem)
			}
		}
		for k, flight := range c.flights {
			if k.projection() == key {
				flight.cancel()
				delete(c.flights, k)
			}
		}
		if c.store != nil {
			err := c.store.ClearAnalyticsSnapshots(ctx, id, gen, binding, endpoint)
			// A failed deletion must never make older persisted data eligible again.
			revision.diskInvalid = err != nil
			result = errors.Join(result, err)
		}
		c.revisions[key] = revision
	}
	return result
}

func (c *AnalyticsCache) invalidateLocked(id uint, cause error) {
	if id == 0 {
		c.epoch++
		clear(c.tokens)
		clear(c.hardFences)
	} else {
		c.tokens[id]++
		if cause != ErrForbidden {
			c.hardFences[id] = hardFence{c.tokens[id], cause}
		}
	}
	var retained []leafEntry
	for k, e := range c.entries {
		if id != 0 && k.id != id {
			continue
		}
		if cause == ErrForbidden {
			// 撤销单端点权限后仍可组合已验证的非个人投影。
			switch k.endpoint {
			case EndpointRiskControlStatus, EndpointBackups, EndpointChannelMonitorV2, EndpointAnalyticsGroups, EndpointDashboardModels, EndpointModelMismatch, EndpointDashboardGroups:
				v := e.Value.(leafEntry)
				v.key.token = c.tokens[id]
				retained = append(retained, v)
			}
		}
		c.remove(e)
	}
	for _, v := range retained {
		c.entries[v.key] = c.lru.PushBack(v)
	}
	for k, f := range c.flights {
		if id == 0 || k.id == id {
			f.cancel()
			delete(c.flights, k)
		}
	}
}
func (c *AnalyticsCache) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	c.invalidateLocked(0, ErrGenerationMismatch)
}
func (c *AnalyticsCache) insertLocked(entry leafEntry) {
	if old := c.entries[entry.key]; old != nil {
		c.remove(old)
	}
	if len(entry.data) > 128<<10 {
		return
	}
	c.entries[entry.key] = c.lru.PushFront(entry)
	var globalBytes, localBytes, localCount int
	// 从新到旧扫描，先保留最近使用且仍在本站与全局预算内的投影。
	globalCount := 0
	for elem := c.lru.Front(); elem != nil; {
		next := elem.Next()
		v := elem.Value.(leafEntry)
		n := len(v.data)
		if v.key.id == entry.key.id {
			localBytes += n
			localCount++
			if localCount > 200 || localBytes > 2<<20 {
				c.remove(elem)
				elem = next
				continue
			}
		}
		globalCount++
		globalBytes += n
		if globalCount > 1024 || globalBytes > 16<<20 {
			c.remove(elem)
		}
		elem = next
	}
}
func ttlFor(endpoint string) time.Duration {
	switch endpoint {
	case EndpointBackups, EndpointRiskControlStatus, EndpointChannelMonitorV2:
		return 3 * time.Minute
	case EndpointUsageStats, EndpointDashboardModels, EndpointModelMismatch, EndpointDashboardGroups:
		return 10 * time.Minute
	}
	return 5 * time.Minute
}

type leafOptions struct {
	force, only, today, backoff bool
	deadline                    time.Time
	timeout                     time.Duration
	clientFences                bool
	reuse                       func(leafEntry) bool
}

func nextMidnight(t time.Time) time.Time {
	d := t.In(locUTC8)
	return time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, locUTC8)
}
func loadProjection[T any](ctx context.Context, c *AnalyticsCache, k leafKey, o leafOptions, fetch func(context.Context) (T, UpstreamFetchMeta, error)) (T, DomainMeta, bool, error) {
	var zero T
	c.mu.Lock()
	if !c.validLocked(k.analyticsScope) {
		err := c.failureLocked(k.analyticsScope)
		c.mu.Unlock()
		return zero, DomainMeta{}, false, err
	}
	k.revision = c.revisions[k.projection()].number
	cached, err := c.snapshotLocked(ctx, k)
	if err != nil {
		c.mu.Unlock()
		return zero, DomainMeta{}, false, err
	}
	if cached.data != nil && (o.only || !o.force || o.backoff || o.reuse != nil && o.reuse(cached) || c.now().Sub(*cached.meta.VerifiedAt) < 5*time.Second) {
		c.mu.Unlock()
		return decodeLeaf[T](cached, c.now(), o.backoff, true)
	}
	if o.only || o.backoff {
		c.mu.Unlock()
		if o.backoff && !o.only {
			return zero, DomainMeta{}, false, ErrRateLimited
		}
		return zero, DomainMeta{}, false, errProjectionMiss
	}
	f := c.flights[k]
	if f == nil {
		timeout := o.timeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		work, cancel := context.WithTimeout(context.WithValue(context.Background(), analyticsTokenKey{}, k), timeout)
		f = &leafFlight{done: make(chan struct{}), cancel: cancel}
		c.flights[k] = f
		go func() {
			defer cancel()
			defer func() {
				if recover() != nil {
					c.mu.Lock()
					defer c.mu.Unlock()
					if c.flights[k] == f {
						delete(c.flights, k)
					}
					f.err = errUpstreamRequest
					close(f.done)
				}
			}()
			var value T
			var meta UpstreamFetchMeta
			err := work.Err()
			if err == nil && c.valid(k.analyticsScope) {
				value, meta, err = fetch(work)
			}
			var data []byte
			if err == nil {
				data, err = json.Marshal(value)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if !c.validLocked(k.analyticsScope) {
				fence := c.failureLocked(k.analyticsScope)
				if fence != errForbiddenFence || !errors.Is(err, ErrForbidden) {
					err = fence
				}
			} else if c.revisions[k.projection()].number != k.revision {
				err = ErrGenerationMismatch
			} else if c.flights[k] != f || work.Err() != nil {
				err = work.Err()
				if err == nil {
					err = context.Canceled
				}
			}
			if c.flights[k] == f {
				delete(c.flights, k)
			}
			if (errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbidden)) && !o.clientFences && c.validLocked(k.analyticsScope) {
				c.revokeLocked(k, err)
			}
			if err == nil {
				at := meta.ObservedAt
				if at.IsZero() {
					at = c.now()
				}
				ver := meta.VerifiedAt
				if ver.IsZero() {
					ver = at
				}
				end := at.Add(ttlFor(k.endpoint))
				shorten := func(t time.Time) {
					if t.After(at) && t.Before(end) {
						end = t
					}
				}
				if o.today {
					shorten(nextMidnight(at))
				}
				shorten(o.deadline)
				if p, ok := any(value).(*SanitizedSubscriptionProgress); ok && p != nil {
					if p.ExpiresAt != nil {
						shorten(*p.ExpiresAt)
					}
					for _, w := range []*RollingWindowView{p.Daily, p.Weekly, p.Monthly} {
						if w != nil {
							r := windowReset(w, at)
							if r.After(at) {
								shorten(r)
							}
						}
					}
				}
				dm := DomainMeta{Quality: QualityTrusted, ObservedAt: &at, VerifiedAt: &ver, ExpiresAt: &end}
				f.result = leafEntry{k, data, dm}
				err = c.saveLocked(work, f.result)
			}
			f.err = err
			close(f.done)
		}()
	}
	f.waiters++
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		c.mu.Lock()
		f.waiters--
		if f.waiters == 0 && c.flights[k] == f {
			delete(c.flights, k)
			f.cancel()
		}
		c.mu.Unlock()
		return zero, DomainMeta{}, false, ctx.Err()
	case <-f.done:
		c.mu.Lock()
		revised := c.revisions[k.projection()].number != k.revision
		c.mu.Unlock()
		if revised {
			return zero, DomainMeta{}, false, ErrGenerationMismatch
		}
		if f.err == nil {
			return decodeLeaf[T](f.result, c.now(), false, false)
		}
		if cached.data != nil && staleAllowed(f.err) && c.valid(k.analyticsScope) {
			cached.meta.Quality, cached.meta.Reason = QualityStale, errorCode(f.err)
			c.mu.Lock()
			if c.revisions[k.projection()].number != k.revision {
				c.mu.Unlock()
				return zero, DomainMeta{}, false, ErrGenerationMismatch
			}
			if elem := c.entries[k]; elem != nil && elem.Value.(leafEntry).meta.ObservedAt.Equal(*cached.meta.ObservedAt) {
				elem.Value = cached
			}
			c.mu.Unlock()
			value, meta, _, err := decodeLeaf[T](cached, c.now(), errors.Is(f.err, ErrRateLimited), true)
			if err == nil {
				return value, meta, true, f.err
			}
		}
		return zero, DomainMeta{}, false, f.err
	}
}
func newLeafKey(s analyticsScope, ep, method string, params any) leafKey {
	b, _ := json.Marshal(params)
	return leafKey{analyticsScope: s, endpoint: ep, method: method, params: sha256.Sum256(b)}
}

func cloneDomainMeta(v DomainMeta) DomainMeta {
	v.ObservedAt = cloneTimePtr(v.ObservedAt)
	v.VerifiedAt = cloneTimePtr(v.VerifiedAt)
	v.ExpiresAt = cloneTimePtr(v.ExpiresAt)
	return v
}

func decodeLeaf[T any](entry leafEntry, now time.Time, backoff, hit bool) (T, DomainMeta, bool, error) {
	var dst T
	meta := cloneDomainMeta(entry.meta)
	if backoff {
		meta.Quality, meta.Reason = QualityStale, "backoff"
	} else if meta.Reason == "" && meta.ExpiresAt != nil && !meta.ExpiresAt.After(now) {
		meta.Quality, meta.Reason = QualityStale, "stale"
	}
	err := json.Unmarshal(entry.data, &dst)
	return dst, meta, hit, err
}

func staleAllowed(err error) bool {
	return !errors.Is(err, ErrUnauthorized) && !errors.Is(err, ErrForbidden) &&
		!errors.Is(err, ErrGenerationMismatch) && !errors.Is(err, ErrOriginNotAllowed) &&
		!errors.Is(err, ErrRedirectBlocked) && !errors.Is(err, context.Canceled)
}

func (c *AnalyticsCache) snapshotLocked(ctx context.Context, k leafKey) (leafEntry, error) {
	if elem := c.entries[k]; elem != nil {
		c.lru.MoveToFront(elem)
		return elem.Value.(leafEntry), nil
	}
	if c.store == nil || c.revisions[k.projection()].diskInvalid {
		return leafEntry{}, nil
	}
	c.mu.Unlock()
	row, err := c.store.GetAnalyticsSnapshot(ctx, k.id, k.binding, k.endpoint, k.method, hex.EncodeToString(k.params[:]))
	c.mu.Lock()
	if !c.validLocked(k.analyticsScope) {
		return leafEntry{}, c.failureLocked(k.analyticsScope)
	}
	if c.revisions[k.projection()].number != k.revision {
		return leafEntry{}, ErrGenerationMismatch
	}
	if elem := c.entries[k]; elem != nil {
		return elem.Value.(leafEntry), nil
	}
	if err != nil || row == nil {
		return leafEntry{}, err
	}
	entry := leafEntry{k, []byte(row.PayloadJSON), DomainMeta{
		Quality: QualityTrusted, ObservedAt: &row.ObservedAt, VerifiedAt: &row.VerifiedAt, ExpiresAt: row.ExpiresAt,
	}}
	c.insertLocked(entry)
	return entry, nil
}

func (c *AnalyticsCache) persistSnapshotLocked(ctx context.Context, entry leafEntry) error {
	store := c.store
	if store == nil {
		return nil
	}
	k, m := entry.key, entry.meta
	return store.UpsertAnalyticsSnapshot(ctx, k.gen, storage.SiteOpsAnalyticsSnapshot{
		InstanceID: k.id, TargetBinding: k.binding, Endpoint: k.endpoint, Method: k.method,
		ParamsHash: hex.EncodeToString(k.params[:]), PayloadJSON: string(entry.data),
		ObservedAt: *m.ObservedAt, VerifiedAt: *m.VerifiedAt, ExpiresAt: m.ExpiresAt,
	})
}

func (c *AnalyticsCache) saveLocked(ctx context.Context, entry leafEntry) error {
	k, m := entry.key, entry.meta
	if elem := c.entries[k]; elem != nil {
		old := elem.Value.(leafEntry).meta
		if old.ObservedAt.After(*m.ObservedAt) || old.ObservedAt.Equal(*m.ObservedAt) && old.VerifiedAt.After(*m.VerifiedAt) {
			return nil
		}
	}
	// Serialize persistence with endpoint invalidation so an older upsert cannot
	// land after the corresponding persisted snapshots were removed.
	if err := c.persistSnapshotLocked(ctx, entry); err != nil {
		return err
	}
	c.insertLocked(entry)
	return nil
}

func (c *AnalyticsCache) revokeLocked(k leafKey, cause error) {
	if c.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		endpoint := ""
		if errors.Is(cause, ErrForbidden) {
			endpoint = k.endpoint
		}
		_ = c.store.ClearAnalyticsSnapshots(ctx, k.id, k.gen, k.binding, endpoint)
	}
	c.invalidateLocked(k.id, cause)
	if errors.Is(cause, ErrForbidden) {
		for key, elem := range c.entries {
			if key.id == k.id && key.endpoint == k.endpoint {
				c.remove(elem)
			}
		}
	}
}
