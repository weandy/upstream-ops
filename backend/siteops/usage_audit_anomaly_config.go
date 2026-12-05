package siteops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

var ErrUsageAuditAnomalyWriteForbidden = errors.New("anomaly configuration requires authenticated write access")

var usageAuditAnomalyPresets = map[string]UsageAuditAnomalyThresholds{
	"relaxed": {
		MinUserRequests: 30, ConcurrentIPSubnets: 4, ConcurrentWindows: 3, WideIPSubnets: 12,
		MultiClientFamilies: 5, MultiUACount: 15, SharedIPUsers: 6, ActiveHours24h: 24, Peak10mRequests: 240,
		ScriptOrAmbiguousPct: 90, ScriptMinRequests: 80, SubscriptionBoost: 8,
	},
	"standard": {
		MinUserRequests: 20, ConcurrentIPSubnets: 3, ConcurrentWindows: 2, WideIPSubnets: 8,
		MultiClientFamilies: 4, MultiUACount: 10, SharedIPUsers: 4, ActiveHours24h: 22, Peak10mRequests: 150,
		ScriptOrAmbiguousPct: 75, ScriptMinRequests: 40, SubscriptionBoost: 10,
	},
	"strict": {
		MinUserRequests: 10, ConcurrentIPSubnets: 2, ConcurrentWindows: 2, WideIPSubnets: 5,
		MultiClientFamilies: 3, MultiUACount: 6, SharedIPUsers: 3, ActiveHours24h: 20, Peak10mRequests: 90,
		ScriptOrAmbiguousPct: 60, ScriptMinRequests: 20, SubscriptionBoost: 12,
	},
}

func (t UsageAuditAnomalyThresholds) valid() bool {
	for _, r := range [...]struct{ value, min, max int }{
		{t.MinUserRequests, 1, 1_000_000}, {t.ConcurrentIPSubnets, 2, 256},
		{t.ConcurrentWindows, 1, 144}, {t.WideIPSubnets, 2, 100_000},
		{t.MultiClientFamilies, 2, 19}, {t.MultiUACount, 2, 100_000},
		{t.SharedIPUsers, 2, 100_000}, {t.ActiveHours24h, 1, 24},
		{t.Peak10mRequests, 2, 1_000_000}, {t.ScriptOrAmbiguousPct, 1, 100},
		{t.ScriptMinRequests, 1, 1_000_000}, {t.SubscriptionBoost, 0, 30},
	} {
		if r.value < r.min || r.value > r.max {
			return false
		}
	}
	return true
}

func (t *UsageAuditAnomalyThresholds) UnmarshalJSON(data []byte) error {
	type fields UsageAuditAnomalyThresholds
	// Zero is invalid for every field except subscription_boost.
	out := fields{SubscriptionBoost: -1}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		return err
	}
	if !UsageAuditAnomalyThresholds(out).valid() {
		return ErrInvalidInput
	}
	*t = UsageAuditAnomalyThresholds(out)
	return nil
}

func (in UsageAuditAnomalyConfigInput) effective() (UsageAuditAnomalyConfig, error) {
	var out UsageAuditAnomalyConfig
	if thresholds, ok := usageAuditAnomalyPresets[in.Preset]; ok {
		if in.Thresholds != nil && *in.Thresholds != thresholds {
			return out, ErrInvalidInput
		}
		return UsageAuditAnomalyConfig{Preset: in.Preset, Thresholds: thresholds}, nil
	}
	if in.Preset != "custom" || in.Thresholds == nil || !in.Thresholds.valid() {
		return out, ErrInvalidInput
	}
	return UsageAuditAnomalyConfig{Preset: in.Preset, Thresholds: *in.Thresholds}, nil
}

func storedAnomalyConfig(row storage.SiteOpsUsageAuditAnomalyConfig) (UsageAuditAnomalyConfig, error) {
	if row.Revision == 0 {
		return UsageAuditAnomalyConfig{Preset: "standard", Thresholds: usageAuditAnomalyPresets["standard"]}, nil
	}
	out := UsageAuditAnomalyConfig{Preset: row.Preset}
	if _, known := usageAuditAnomalyPresets[out.Preset]; !known && out.Preset != "custom" {
		return out, errors.New("invalid stored usage audit anomaly preset")
	}
	if err := json.Unmarshal([]byte(row.ThresholdsJSON), &out.Thresholds); err != nil {
		return out, errors.New("invalid stored usage audit anomaly configuration")
	}
	return out, nil
}

func anomalyConfigResult(scope storage.UsageAuditAnomalyScope, cfg UsageAuditAnomalyConfig) UsageAuditAnomalyConfigResult {
	return UsageAuditAnomalyConfigResult{
		InstanceID: UsageAuditID(scope.InstanceID), UsageAuditEpoch: UsageAuditEpoch{scope.Generation, scope.CredGen},
		UsageAuditAnomalyConfig: cfg, UpdatedAt: scope.UpdatedAt, Presets: maps.Clone(usageAuditAnomalyPresets),
	}
}

func (s *Service) GetUsageAuditAnomalyConfig(ctx context.Context, id uint) (UsageAuditAnomalyConfigResult, error) {
	var out UsageAuditAnomalyConfigResult
	if !validAnalyticsID(int64(id)) {
		return out, ErrInvalidInput
	}
	if err := s.auditAccess(ctx); err != nil {
		return out, err
	}
	scope, err := s.usageAudit.store.UsageAuditAnomalyScope(ctx, id, "", "")
	if err != nil {
		return out, siteOpsStoreError(err)
	}
	cfg, err := storedAnomalyConfig(scope.SiteOpsUsageAuditAnomalyConfig)
	if err != nil {
		return out, err
	}
	return anomalyConfigResult(scope, cfg), s.auditAccess(ctx)
}

func (s *Service) PutUsageAuditAnomalyConfig(ctx context.Context, id uint, in UsageAuditAnomalyConfigUpdate) (UsageAuditAnomalyConfigResult, error) {
	var out UsageAuditAnomalyConfigResult
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.auth || ctx.Value(usageAuditLocalKey{}) != nil {
		return out, ErrUsageAuditAnomalyWriteForbidden
	}
	if s.usageAudit.store == nil {
		return out, ErrUnsupportedRoute
	}
	if !validAnalyticsID(int64(id)) || !validAnalyticsID(in.Generation) {
		return out, ErrInvalidInput
	}
	cfg, err := in.effective()
	if err != nil {
		return out, err
	}
	thresholds, err := json.Marshal(cfg.Thresholds)
	if err != nil {
		return out, err
	}
	now := s.poller.now().Truncate(time.Millisecond)
	scope, err := s.usageAudit.store.PutUsageAuditAnomalyConfig(ctx, in.Generation, storage.SiteOpsUsageAuditAnomalyConfig{
		InstanceID: id, Preset: cfg.Preset, ThresholdsJSON: string(thresholds), UpdatedAt: &now,
	})
	if err != nil {
		return out, siteOpsStoreError(err)
	}
	return anomalyConfigResult(scope, cfg), nil
}
