package siteops

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

func (s *Service) opsErrorsTarget(ctx context.Context, id uint) (storage.SiteOpsInstance, TargetEndpoint, OpsErrorsClient, error) {
	if !validAnalyticsID(int64(id)) {
		return storage.SiteOpsInstance{}, TargetEndpoint{}, nil, ErrInvalidInput
	}
	inst, err := s.deps.Store.GetInstance(ctx, id)
	if err != nil {
		return storage.SiteOpsInstance{}, TargetEndpoint{}, nil, err
	}
	if !inst.Enabled {
		return *inst, TargetEndpoint{}, nil, ErrRiskControlInstanceDisabled
	}
	now := s.poller.now()
	if inst.BackoffUntil != nil && inst.BackoffUntil.After(now) {
		return *inst, TargetEndpoint{}, nil, ErrRateLimited
	}
	if aware, ok := s.deps.Client.(BackoffAwareClient); ok {
		if until, active := aware.AdminBackoff(inst.ID, inst.CredGen); active && until.After(now) {
			return *inst, TargetEndpoint{}, nil, ErrRateLimited
		}
	}
	target, err := s.targetForInstance(*inst)
	if err != nil {
		return *inst, TargetEndpoint{}, nil, err
	}
	client, ok := s.deps.Client.(OpsErrorsClient)
	if !ok || client == nil {
		return *inst, target, nil, errUpstreamRequest
	}
	return *inst, target, client, nil
}

// GetOpsErrors 按需代理查询目标 Sub2API 实例的上游错误或请求错误列表。
func (s *Service) GetOpsErrors(ctx context.Context, id uint, q OpsErrorsQuery) (*OpsErrorsPage, error) {
	inst, target, client, err := s.opsErrorsTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.FetchOpsErrors(ctx, target, q)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	return res, nil
}

// GetOpsErrorDetail 按需代理查询单条上游错误或请求错误的完整上下文与耗时分段。
func (s *Service) GetOpsErrorDetail(ctx context.Context, id uint, scope string, errorID int64) (*OpsErrorDetail, error) {
	if errorID <= 0 {
		return nil, fmt.Errorf("%w: error_id", ErrInvalidInput)
	}
	inst, target, client, err := s.opsErrorsTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.FetchOpsErrorDetail(ctx, target, scope, errorID)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	return res, nil
}

// enrichSLADegradedTransitions 仅在站点新触发 SLA/上游错误率告警时，以短超时拉取最近上游错误样本并附加归因摘要；
// 任何拉取失败均静默降级，绝不阻塞或影响原告警派发。
func (w *instanceWorker) enrichSLADegradedTransitions(ctx context.Context, transitions []EventTransition) {
	p := w.poller
	client, ok := p.deps.Client.(OpsErrorsClient)
	if !ok || client == nil || len(transitions) == 0 {
		return
	}
	var hitIdx []int
	for i := range transitions {
		tr := transitions[i]
		if tr.NewlyTransitioned && tr.Kind == DeliveryKindAlert && tr.Event.RuleKey == RuleSLADegraded {
			hitIdx = append(hitIdx, i)
		}
	}
	if len(hitIdx) == 0 {
		return
	}

	target, err := w.target()
	if err != nil {
		return
	}
	if err := w.unlockTarget(&target); err != nil {
		return
	}
	attrCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	page, _, err := client.FetchOpsErrors(attrCtx, target, OpsErrorsQuery{
		Scope:     OpsErrorScopeUpstream,
		TimeRange: "1h",
		View:      "errors",
		Page:      1,
		PageSize:  30,
	})
	if err != nil || page == nil || len(page.Items) == 0 {
		return
	}
	attr := BuildUpstreamErrorAttribution(page.Items)
	if attr == nil || attr.SummaryLine == "" {
		return
	}

	for _, idx := range hitIdx {
		ev := &transitions[idx].Event
		detailMap := make(map[string]any)
		if ev.DetailJSON != "" {
			_ = json.Unmarshal([]byte(ev.DetailJSON), &detailMap)
		}
		detailMap["attribution_summary"] = attr.SummaryLine
		detailMap["upstream_error_attribution"] = attr
		ev.DetailJSON = marshalDetailMap(detailMap)
		if p.deps.EventStore != nil {
			_ = p.deps.EventStore.UpsertEvent(ctx, ev)
		}
	}
}
