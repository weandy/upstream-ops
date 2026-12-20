package intelligence

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bejix/upstream-ops/backend/gateway"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const micros = 1_000_000

type ModelPricer interface {
	Resolve(model string) gateway.ModelPricing
}

func (s *Service) SetPricingCatalog(pricer ModelPricer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pricing = pricer
}

func (s *Service) modelPrice(model string) gateway.ModelPricing {
	s.mu.RLock()
	pricing := s.pricing
	s.mu.RUnlock()
	if pricing == nil {
		return gateway.ModelPricing{}
	}
	return pricing.Resolve(model)
}

func effectiveRate(rate float64) float64 {
	if rate > 0 {
		return rate
	}
	return 1
}

func microAmount(amount float64) int64 {
	if amount <= 0 {
		return 0
	}
	return int64(math.Round(amount * micros))
}

func priceEntry(entry *storage.ProbeCostEntry, price gateway.ModelPricing, usage gateway.UsageTokens) {
	buckets := gateway.UsageBucketsForProtocol(usage, entry.Protocol)
	reference := gateway.CalculateCostWithBillingInput(price, buckets, 1, 1, "", gateway.BillingInput{RequestCount: 1}).TotalCost
	charged := reference * entry.PriceMultiplier
	entry.ReferenceMicroUSD = microAmount(reference)
	entry.ChargedMicroUSD = microAmount(charged)
	entry.CashCNYMicro = microAmount(charged * entry.RechargeRate)
}

func entryUsage(e *storage.ProbeCostEntry) gateway.UsageTokens {
	return gateway.UsageTokens{
		InputTokens: e.InputTokens, OutputTokens: e.OutputTokens, ReasoningTokens: e.ReasoningTokens,
		CacheReadTokens: e.CacheReadTokens, CacheCreationTokens: e.CacheCreationTokens,
		CacheCreation5mTokens: e.CacheCreation5mTokens, CacheCreation1hTokens: e.CacheCreation1hTokens,
	}
}

func (s *Service) estimateRequest(target *storage.ProbeTarget, key string, info llmclient.RequestInfo, price gateway.ModelPricing) (storage.ProbeCostEntry, bool, error) {
	entry := storage.ProbeCostEntry{
		TargetID: target.ID, DetectorKey: key, ModelName: info.Model,
		Protocol: info.Protocol, ReasoningEffort: info.ReasoningEffort,
		PriceMultiplier: effectiveRate(target.PriceMultiplier), RechargeRate: effectiveRate(target.RechargeRate), PriceSource: "catalog",
		InputPricePerToken: price.InputPricePerToken, OutputPricePerToken: price.OutputPricePerToken,
	}
	if !price.HasTokenPrice() && price.PerRequestPrice <= 0 && len(price.RequestTiers) == 0 {
		entry.PriceSource = "unknown"
	}
	last, err := s.Costs.LatestUsage(entry)
	usage := gateway.UsageTokens{InputTokens: info.InputTokens, OutputTokens: info.OutputLimit}
	if last != nil {
		usage = entryUsage(last)
	}
	priceEntry(&entry, price, usage)
	entry.EstimatedMicroUSD = entry.ChargedMicroUSD
	return entry, last != nil, err
}

type runMeter struct {
	mu                                   sync.Mutex
	stopped                              error
	service                              *Service
	target                               *storage.ProbeTarget
	key, executionUUID, runUUID, trigger string
	attempts                             atomic.Int32
}

func (s *Service) meterContext(ctx context.Context, target *storage.ProbeTarget, key string, opts RunOptions) (context.Context, *runMeter) {
	meter := &runMeter{service: s, target: target, key: key, executionUUID: opts.executionUUID, runUUID: opts.runUUID, trigger: "scheduled"}
	if meter.executionUUID == "" {
		meter.executionUUID = uuid.NewString()
	}
	if meter.runUUID == "" {
		meter.runUUID = uuid.NewString()
	}
	if opts.Manual {
		meter.trigger = "manual"
	}
	if opts.retestOf != "" {
		meter.trigger = "retest"
	}
	return llmclient.WithRequestMeter(ctx, meter), meter
}

func (m *runMeter) BeforeRequest(info llmclient.RequestInfo) (llmclient.AfterRequest, error) {
	s := m.service
	price := s.modelPrice(info.Model)
	entry, _, err := s.estimateRequest(m.target, m.key, info, price)
	if err != nil && s.Log != nil {
		s.Log.Warn("无法读取历史用量，使用题面估算", "err", err)
	}
	entry.RequestUUID = uuid.NewString()
	entry.ExecutionUUID, entry.RunUUID = m.executionUUID, m.runUUID
	entry.Trigger, entry.AttemptIndex = m.trigger, int(m.attempts.Add(1))
	entry.ObservedAt = time.Now().UTC()
	entry.ReferenceMicroUSD, entry.ChargedMicroUSD, entry.CashCNYMicro = 0, 0, 0
	entry.UsageSource = "unknown"
	if err := m.reserve(&entry); err != nil {
		return nil, err
	}
	persist := s.Costs.Settle
	if entry.State != storage.CostReserved {
		persist = s.Costs.Record
	}
	return func(res *llmclient.Response, callErr error) {
		finishEntry(&entry, price, info, res, callErr)
		if err := persist(&entry); err != nil && s.Log != nil {
			s.Log.Error("写入探测费用失败", "request_uuid", entry.RequestUUID, "err", err)
		}
	}, nil
}

func finishEntry(entry *storage.ProbeCostEntry, price gateway.ModelPricing, info llmclient.RequestInfo, res *llmclient.Response, callErr error) {
	if res == nil || (!res.UsageReported && (callErr != nil || !res.Complete)) {
		entry.State = storage.CostUncertain
		if errors.Is(callErr, context.Canceled) || (res != nil && res.HTTPStatus >= 400 && res.HTTPStatus < 500) {
			entry.State = storage.CostReleased
		}
		return
	}
	entry.State = storage.CostSettled
	entry.UsageSource = "reported"
	entry.InputTokens, entry.OutputTokens = max(0, res.InputTokens), max(0, res.OutputTokens)
	entry.CacheReadTokens, entry.CacheCreationTokens = max(0, res.CacheReadTokens), max(0, res.CacheCreationTokens)
	entry.CacheCreation5mTokens, entry.CacheCreation1hTokens = max(0, res.CacheCreation5mTokens), max(0, res.CacheCreation1hTokens)
	entry.ReasoningTokens = max(0, res.ReasoningTokens)
	if !res.UsageReported || res.UsageEstimated {
		entry.UsageSource = "estimated"
		if !res.UsageReported {
			entry.InputTokens = info.InputTokens
		}
	}
	priceEntry(entry, price, entryUsage(entry))
}

type CostAmounts struct {
	TargetID     uint    `json:"target_id,omitempty"`
	Calls        int64   `json:"calls"`
	Unpriced     int64   `json:"unpriced_calls"`
	ReferenceUSD float64 `json:"reference_cost_usd"`
	ChargedUSD   float64 `json:"charged_cost_usd"`
	CashCNY      float64 `json:"cash_cost_cny"`
}

func amounts(row storage.ProbeCostTotal) CostAmounts {
	return CostAmounts{
		TargetID: row.TargetID, Calls: row.Calls, Unpriced: row.Unpriced,
		ReferenceUSD: float64(row.Reference) / micros,
		ChargedUSD:   float64(row.Charged) / micros,
		CashCNY:      float64(row.Cash) / micros,
	}
}

type TargetCostTotals struct {
	TargetID uint        `json:"target_id"`
	Last24h  CostAmounts `json:"last_24h"`
	Total    CostAmounts `json:"total"`
}

type CostSummary struct {
	Days           int                `json:"days"`
	Today          CostAmounts        `json:"today"`
	Period         CostAmounts        `json:"period"`
	Targets        []CostAmounts      `json:"targets"`
	Last24h        CostAmounts        `json:"last_24h"`
	Total          CostAmounts        `json:"total"`
	TargetTotals   []TargetCostTotals `json:"target_totals"`
	UnpricedModels []string           `json:"unpriced_models"`
}

func totalCosts(rows []storage.ProbeCostTotal) CostAmounts {
	var total storage.ProbeCostTotal
	for _, row := range rows {
		total.Add(row)
	}
	return amounts(total)
}

func (s *Service) CostSummary(days int) (*CostSummary, error) {
	if days < 1 || days > 365 {
		return nil, errors.New("统计天数须在 1 到 365 之间")
	}
	settings, err := s.Costs.BudgetSettings()
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		return nil, err
	}
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	start := today.AddDate(0, 0, 1-days).UTC()
	rows, err := s.Costs.Ranking(start, now.UTC())
	if err != nil {
		return nil, err
	}
	current, err := s.Costs.Ranking(today.UTC(), now.UTC())
	if err != nil {
		return nil, err
	}
	models, err := s.Costs.UnpricedModels(start, now.UTC())
	if err != nil {
		return nil, err
	}
	totals, err := s.Costs.TargetTotals(now)
	if err != nil {
		return nil, err
	}
	result := &CostSummary{
		Days: days, Today: totalCosts(current), Period: totalCosts(rows),
		UnpricedModels: models, Targets: make([]CostAmounts, 0, len(rows)),
		TargetTotals: make([]TargetCostTotals, 0, len(totals)),
	}
	var recent, total storage.ProbeCostTotal
	for _, row := range totals {
		recent.Add(row.Last24h)
		total.Add(row.Total)
		result.TargetTotals = append(result.TargetTotals, TargetCostTotals{
			TargetID: row.TargetID, Last24h: amounts(row.Last24h), Total: amounts(row.Total),
		})
	}
	result.Last24h = amounts(recent)
	result.Total = amounts(total)
	for _, row := range rows {
		result.Targets = append(result.Targets, amounts(row))
	}
	return result, nil
}

type CostEstimate struct {
	CostAmounts
	History         bool   `json:"from_history"`
	Model           string `json:"model_name"`
	DetectorKey     string `json:"detector_key"`
	PriceSource     string `json:"price_source"`
	chargedMicroUSD int64
}

func (s *Service) Estimate(targetID uint, key string, opts RunOptions) (*CostEstimate, error) {
	target, err := s.Targets.FindByID(targetID)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		key = DetectorKeyLiveness
	}
	configKey := key
	if key == storage.ProbeKindSpeed {
		configKey = DetectorKeyLiveness
	}
	if _, ok := s.Registry.Get(configKey); !ok {
		return nil, errors.New("未知监测插件")
	}
	cfg, err := s.Configs.Find(targetID, configKey)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	model, effort, params := strings.TrimSpace(opts.ModelOverride), strings.TrimSpace(opts.ReasoningOverride), strings.TrimSpace(opts.ParamsOverride)
	if cfg != nil {
		if model == "" {
			model = cfg.ModelName
		}
		if effort == "" {
			effort = cfg.ReasoningEffort
		}
		if params == "" {
			params = storedDetectorParams(key, cfg.ParamsJSON)
		}
	}
	if model == "" {
		return nil, errors.New("请指定模型名称")
	}
	base := llmclient.Request{Model: model, Protocol: normalizeTargetProtocol(target.Protocol), ReasoningEffort: effort}
	requests, err := s.previewRequests(base, key, params, opts.Manual)
	if err != nil {
		return nil, err
	}
	price := s.modelPrice(model)
	var total storage.ProbeCostTotal
	result := &CostEstimate{Model: model, DetectorKey: key}
	for _, req := range requests {
		info, err := llmclient.PreviewRequest(req)
		if err != nil {
			return nil, err
		}
		entry, history, err := s.estimateRequest(target, key, info, price)
		if err != nil {
			return nil, err
		}
		result.History, result.PriceSource = history, entry.PriceSource
		total.Calls++
		total.Reference += entry.ReferenceMicroUSD
		total.Charged += entry.ChargedMicroUSD
		total.Cash += entry.CashCNYMicro
		if entry.PriceSource == "unknown" {
			total.Unpriced++
		}
	}
	result.CostAmounts = amounts(total)
	result.chargedMicroUSD = total.Charged
	return result, nil
}

func (s *Service) previewRequests(req llmclient.Request, key, params string, manual bool) ([]llmclient.Request, error) {
	budget, err := readDetectorBudget(key, params)
	if err != nil {
		return nil, err
	}
	req.ExplicitMaxTokens = budget > 0
	switch key {
	case storage.ProbeKindSpeed:
		req.Prompt = DefaultSpeedPrompt
		req.ReasoningEffort = ""
		req.ExplicitMaxTokens = false
		req.MaxTokens = defaultLivenessMaxTokens
	case DetectorKeyLiveness:
		p, err := parseLivenessParams(params)
		if err != nil {
			return nil, err
		}
		req.ReasoningEffort = ""
		req.Prompt = p.Prompt
		if strings.TrimSpace(req.Prompt) == "" {
			req.Prompt = DefaultLivenessPrompt
		}
		req.MaxTokens = effectiveDetectorBudget(budget, 0, defaultLivenessMaxTokens)
	case DetectorKeyCandy:
		req.Prompt = CandyPrompt
		req.MaxTokens = effectiveDetectorBudget(budget, 0, defaultCandyMaxTokens)
	case DetectorKeyPelican:
		p, err := parsePelicanParams(params)
		if err != nil {
			return nil, err
		}
		_, req.Prompt = resolvePelicanPrompt(p)
		req.MaxTokens = effectiveDetectorBudget(budget, 0, defaultPelicanMaxTokens)
	case DetectorKeyCustomPrompt:
		p, err := parseCustomPromptParams(params, true)
		if err != nil {
			return nil, err
		}
		req.Prompt, req.SystemPrompt = p.Prompt, p.SystemPrompt
		req.MaxTokens = effectiveDetectorBudget(budget, 0, defaultCustomPromptMaxTokens)
	case DetectorKeyLMFPD:
		engine, err := s.LMFPD.Engine()
		if err != nil {
			return nil, err
		}
		req.MaxTokens = effectiveDetectorBudget(budget, 0, defaultLMFPDMaxTokens)
		var rounds []llmclient.Request
		for _, ch := range engine.Challenges() {
			req.Prompt, req.SystemPrompt = ch.Prompt, ch.Instructions
			rounds = append(rounds, req)
		}
		return rounds, nil
	case DetectorKeyPromptCache:
		p, err := parsePromptCacheParams(params)
		if err != nil {
			return nil, err
		}
		corpus, _ := promptCachePrefix(p.PrefixTokensMode, req.Protocol, req.Model)
		identity, err := newPromptCacheIdentity(corpus)
		if err != nil {
			return nil, err
		}
		chat := promptCacheChatOptions{}
		rounds := []llmclient.Request{promptCacheRoundRequest(req, identity, p, chat, "", promptCacheColdEcho)}
		for i := 1; i <= p.WarmRounds; i++ {
			step := strconv.Itoa(i)
			rounds = append(rounds, promptCacheRoundRequest(req, identity, p, chat, step, "OK_"+step))
		}
		if p.ControlRound == "always" || (manual && p.ControlRound == "auto") {
			rounds = append(rounds, promptCacheRoundRequest(req, identity, p, chat, "ctrl", promptCacheControlEcho))
		}
		return rounds, nil
	}
	return []llmclient.Request{req}, nil
}
