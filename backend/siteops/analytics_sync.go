package siteops

import (
	"context"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	analyticsDefaultTopN  = 10
	analyticsStatsRefresh = 15 * time.Minute
)

type analyticsSyncWorker struct {
	cancel     context.CancelFunc
	generation int64
	interval   time.Duration
}

// The service mutex protects worker registration.
func (s *Service) reconcileAnalyticsSync(inst storage.SiteOpsInstance) {
	interval := time.Duration(analyticsConfig(inst).SyncIntervalSeconds) * time.Second
	_, supported := s.deps.Client.(P2AnalyticsClient)
	if !s.active || !inst.Enabled || !supported || interval == 0 || !IsPollingAllowed(s.auth, s.cfg) {
		s.stopAnalyticsSync(inst.ID)
		return
	}
	if current := s.analyticsSync[inst.ID]; current.interval == interval && current.generation == inst.Generation {
		return
	}
	s.stopAnalyticsSync(inst.ID)
	ctx, cancel := context.WithCancel(context.Background())
	s.analyticsSync[inst.ID] = analyticsSyncWorker{cancel, inst.Generation, interval}
	go s.runAnalyticsSync(ctx, inst.ID, interval)
}

func (s *Service) stopAnalyticsSync(id uint) {
	for key, worker := range s.analyticsSync {
		if id == 0 || key == id {
			worker.cancel()
			delete(s.analyticsSync, key)
		}
	}
}

func (s *Service) runAnalyticsSync(ctx context.Context, id uint, interval time.Duration) {
	marketInterval := max(5*time.Minute, interval)
	nextCore := s.poller.now().Add(interval)
	nextMarket := nextCore
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
			start := s.poller.now()
			coreDue, marketDue := !start.Before(nextCore), !start.Before(nextMarket)
			if coreDue {
				nextCore = start.Add(interval)
			}
			if marketDue {
				nextMarket = start.Add(marketInterval)
			}
			until := s.syncAnalyticsRound(ctx, id, coreDue, marketDue)
			next := nextCore
			if nextMarket.Before(next) {
				next = nextMarket
			}
			if until.After(next) {
				next = until
			}
			timer.Reset(max(time.Second, next.Sub(s.poller.now())))
		}
	}
}

func (s *Service) syncAnalyticsRound(ctx context.Context, id uint, core, market bool) time.Time {
	r, err := s.analyticsRequest(ctx, id, true, false)
	if err != nil || !r.inst.Enabled {
		return time.Time{}
	}
	if r.meta.BackoffUntil != nil {
		return *r.meta.BackoffUntil
	}
	if core {
		lights, _ := s.GetAnalyticsLights(ctx, id, true)
		if lights != nil && lights.BackoffUntil != nil {
			return *lights.BackoffUntil
		}
		users, _ := s.getAnalyticsUsers(ctx, id, AnalyticsUsersQuery{Page: 1, TopN: analyticsDefaultTopN, Force: true}, true)
		if users != nil && users.BackoffUntil != nil {
			return *users.BackoffUntil
		}
	}
	if market {
		r.groupsWithOptions(leafOptions{reuse: func(entry leafEntry) bool {
			return r.meta.AsOf.Sub(*entry.meta.VerifiedAt) < metadataRefreshPeriod
		}})
		if r.meta.BackoffUntil != nil {
			return *r.meta.BackoffUntil
		}
		for _, span := range []string{"30d", "7d"} {
			dashboard, _ := s.GetAnalyticsMarket(ctx, id, span, true, false)
			if dashboard != nil && dashboard.BackoffUntil != nil {
				return *dashboard.BackoffUntil
			}
		}
	}
	return time.Time{}
}
