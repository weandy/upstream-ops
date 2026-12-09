package siteops

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bejix/upstream-ops/backend/storage"
)

func (s *Service) riskControlTarget(ctx context.Context, id uint) (storage.SiteOpsInstance, TargetEndpoint, RiskControlClient, error) {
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
	client, ok := s.deps.Client.(RiskControlClient)
	if !ok || client == nil {
		return *inst, target, nil, errUpstreamRequest
	}
	return *inst, target, client, nil
}

func (s *Service) wrapRiskControlError(ctx context.Context, inst storage.SiteOpsInstance, meta UpstreamFetchMeta, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRateLimited) {
		var until time.Time
		if aware, ok := s.deps.Client.(BackoffAwareClient); ok {
			if t, active := aware.AdminBackoff(inst.ID, inst.CredGen); active {
				until = t
			}
		}
		if until.IsZero() && meta.RetryAfter != nil && *meta.RetryAfter > 0 {
			until = s.poller.now().Add(*meta.RetryAfter)
		}
		if !until.IsZero() && s.deps.AnalyticsStore != nil {
			_ = s.deps.AnalyticsStore.ExtendAdminBackoff(ctx, inst.ID, inst.Generation, until)
		}
		return err
	}
	if errors.Is(err, errUpstreamStatus) && meta.HTTPStatus != 0 {
		return &RiskControlUpstreamError{
			HTTPStatus: meta.HTTPStatus,
			Message:    SanitizeErrorText(meta.SanitizedError, 200),
		}
	}
	return err
}

func (s *Service) invalidateRiskControlCaches(ctx context.Context, inst storage.SiteOpsInstance, endpoints ...string) error {
	if s.analytics == nil {
		return nil
	}
	binding := analyticsTargetBinding(inst.BaseURL)
	if base, err := s.deps.Validator.ValidateBaseURL(inst.BaseURL); err == nil && base != "" {
		binding = analyticsTargetBinding(base)
	}
	invalidateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.analytics.invalidateEndpoints(invalidateCtx, inst.ID, inst.Generation, binding, endpoints...)
}

func (s *Service) GetRiskControlStatus(ctx context.Context, id uint) (*RiskControlStatus, error) {
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.FetchRiskControlRuntimeStatus(ctx, target)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	if res != nil && res.ObservedAt == "" && !meta.ObservedAt.IsZero() {
		res.ObservedAt = meta.ObservedAt.UTC().Format(time.RFC3339)
	}
	return res, nil
}

func (s *Service) GetRiskControlConfig(ctx context.Context, id uint) (*RiskControlConfig, error) {
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.FetchRiskControlConfig(ctx, target)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	return res, nil
}

func validateRiskControlConfigUpdate(in UpdateRiskControlConfigInput) error {
	if in.Mode != nil {
		switch *in.Mode {
		case "off", "observe", "pre_block":
		default:
			return fmt.Errorf("%w: mode", ErrInvalidInput)
		}
	}
	if in.Engine != nil && *in.Engine != "" {
		switch *in.Engine {
		case "openai", "typesafe":
		default:
			return fmt.Errorf("%w: engine", ErrInvalidInput)
		}
	}
	if in.SampleRate != nil && (*in.SampleRate < 0 || *in.SampleRate > 100) {
		return fmt.Errorf("%w: sample_rate", ErrInvalidInput)
	}
	if in.KeywordBlockingMode != nil && *in.KeywordBlockingMode != "" {
		switch *in.KeywordBlockingMode {
		case "keyword_only", "keyword_and_api", "api_only":
		default:
			return fmt.Errorf("%w: keyword_blocking_mode", ErrInvalidInput)
		}
	}
	if in.APIKeysMode != "" && in.APIKeysMode != "append" && in.APIKeysMode != "replace" {
		return fmt.Errorf("%w: api_keys_mode", ErrInvalidInput)
	}
	if in.ModelFilter != nil && in.ModelFilter.Type != "" {
		switch in.ModelFilter.Type {
		case "all", "include", "exclude":
		default:
			return fmt.Errorf("%w: model_filter.type", ErrInvalidInput)
		}
	}
	for engineKey, sub := range in.EngineConfigs {
		if engineKey != "openai" && engineKey != "typesafe" {
			return fmt.Errorf("%w: engine_configs key", ErrInvalidInput)
		}
		if sub.APIKeysMode != "" && sub.APIKeysMode != "append" && sub.APIKeysMode != "replace" {
			return fmt.Errorf("%w: engine_configs.api_keys_mode", ErrInvalidInput)
		}
	}
	return nil
}

func (s *Service) UpdateRiskControlConfig(ctx context.Context, id uint, in UpdateRiskControlConfigInput) (*RiskControlConfig, error) {
	if err := validateRiskControlConfigUpdate(in); err != nil {
		return nil, err
	}
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.UpdateRiskControlConfig(ctx, target, in)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	if err := s.invalidateRiskControlCaches(ctx, inst, EndpointRiskControlStatus); err != nil {
		return nil, err
	}
	if s.deps.Log != nil {
		s.deps.Log.Info("site-ops risk-control config updated",
			"instance_id", inst.ID,
			"action", "update_config",
			"enabled", res.Enabled,
			"mode", res.Mode,
			"engine", res.Engine,
		)
	}
	return res, nil
}

func (s *Service) TestRiskControlAPIKeys(ctx context.Context, id uint, in RiskControlAPIKeyTestInput) (*RiskControlAPIKeyTestResult, error) {
	if in.Engine != "" && in.Engine != "openai" && in.Engine != "typesafe" {
		return nil, fmt.Errorf("%w: engine", ErrInvalidInput)
	}
	if in.TimeoutMS < 0 || in.TimeoutMS > 60000 {
		return nil, fmt.Errorf("%w: timeout_ms", ErrInvalidInput)
	}
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.TestRiskControlAPIKeys(ctx, target, in)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	return res, nil
}

func parseRiskControlDateQuery(raw string) bool {
	if _, err := time.Parse(time.RFC3339, raw); err == nil {
		return true
	}
	if _, err := time.Parse("2006-01-02", raw); err == nil {
		return true
	}
	return false
}

func normalizeRiskControlLogsQuery(q RiskControlLogsQuery) (RiskControlLogsQuery, error) {
	if q.Page == 0 {
		q.Page = 1
	} else if q.Page < 1 || q.Page > 10000 {
		return q, fmt.Errorf("%w: page", ErrInvalidInput)
	}
	if q.PageSize == 0 {
		q.PageSize = 20
	} else if q.PageSize < 1 || q.PageSize > 100 {
		return q, fmt.Errorf("%w: page_size", ErrInvalidInput)
	}
	q.Result = strings.TrimSpace(q.Result)
	if q.Result != "" {
		switch q.Result {
		case "hit", "blocked", "pass", "error":
		default:
			return q, fmt.Errorf("%w: result", ErrInvalidInput)
		}
	}
	if q.GroupID != nil && !validAnalyticsID(*q.GroupID) {
		return q, fmt.Errorf("%w: group_id", ErrInvalidInput)
	}
	q.Endpoint = strings.TrimSpace(q.Endpoint)
	if utf8.RuneCountInString(q.Endpoint) > 128 {
		return q, fmt.Errorf("%w: endpoint", ErrInvalidInput)
	}
	q.Search = strings.TrimSpace(q.Search)
	if utf8.RuneCountInString(q.Search) > 200 {
		return q, fmt.Errorf("%w: search", ErrInvalidInput)
	}
	q.From = strings.TrimSpace(q.From)
	if q.From != "" && !parseRiskControlDateQuery(q.From) {
		return q, fmt.Errorf("%w: from", ErrInvalidInput)
	}
	q.To = strings.TrimSpace(q.To)
	if q.To != "" && !parseRiskControlDateQuery(q.To) {
		return q, fmt.Errorf("%w: to", ErrInvalidInput)
	}
	return q, nil
}

func (s *Service) ListRiskControlLogs(ctx context.Context, id uint, q RiskControlLogsQuery) (*RiskControlLogsPage, error) {
	nq, err := normalizeRiskControlLogsQuery(q)
	if err != nil {
		return nil, err
	}
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.FetchRiskControlLogs(ctx, target, nq)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	return res, nil
}

func (s *Service) UnbanRiskControlUser(ctx context.Context, id uint, userID int64) (*RiskControlUnbanResult, error) {
	if !validAnalyticsID(userID) {
		return nil, fmt.Errorf("%w: user_id", ErrInvalidInput)
	}
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.UnbanRiskControlUser(ctx, target, userID)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	if err := s.invalidateRiskControlCaches(ctx, inst, EndpointRiskControlStatus, EndpointUsersPage); err != nil {
		return nil, err
	}
	if s.deps.Log != nil {
		s.deps.Log.Info("site-ops risk-control user unbanned",
			"instance_id", inst.ID,
			"action", "unban_user",
			"user_id", userID,
			"status", res.Status,
		)
	}
	return res, nil
}

func (s *Service) DeleteRiskControlHash(ctx context.Context, id uint, inputHash string) (*RiskControlDeleteHashResult, error) {
	hash := strings.TrimSpace(inputHash)
	if hash == "" || utf8.RuneCountInString(hash) > 256 {
		return nil, fmt.Errorf("%w: input_hash", ErrInvalidInput)
	}
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.DeleteRiskControlHash(ctx, target, hash)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	if err := s.invalidateRiskControlCaches(ctx, inst, EndpointRiskControlStatus); err != nil {
		return nil, err
	}
	if s.deps.Log != nil {
		prefix := hash
		if len(prefix) > 12 {
			prefix = prefix[:12]
		}
		s.deps.Log.Info("site-ops risk-control hash deleted",
			"instance_id", inst.ID,
			"action", "delete_hash",
			"hash_prefix", prefix,
			"deleted", res.Deleted,
		)
	}
	return res, nil
}

func (s *Service) ClearRiskControlHashes(ctx context.Context, id uint) (*RiskControlClearHashesResult, error) {
	inst, target, client, err := s.riskControlTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	res, meta, err := client.ClearRiskControlHashes(ctx, target)
	if err != nil {
		return nil, s.wrapRiskControlError(ctx, inst, meta, err)
	}
	if err := s.invalidateRiskControlCaches(ctx, inst, EndpointRiskControlStatus); err != nil {
		return nil, err
	}
	if s.deps.Log != nil {
		s.deps.Log.Info("site-ops risk-control hashes cleared",
			"instance_id", inst.ID,
			"action", "clear_hashes",
			"deleted", res.Deleted,
		)
	}
	return res, nil
}
