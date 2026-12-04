package siteops

import (
	"context"
	"net/http"
	"strconv"
)

var _ UsageAuditClient = (*Client)(nil)

type usageAuditClientKey struct{}

type usageAuditClientScope struct {
	epoch   uint64
	request *privateRequest
}

func (c *Client) watchUsageAudit(ctx context.Context, id uint, cancel context.CancelCauseFunc) (context.Context, func()) {
	c.mu.Lock()
	request := c.trackPrivateLocked(id, func() { cancel(ErrGenerationMismatch) })
	scope := usageAuditClientScope{c.policyEpoch, request}
	c.mu.Unlock()
	return context.WithValue(ctx, usageAuditClientKey{}, scope), func() { c.untrackPrivate(request) }
}

func (c *Client) usageAuditScopeValidLocked(ctx context.Context) bool {
	scope, ok := ctx.Value(usageAuditClientKey{}).(usageAuditClientScope)
	if !ok {
		return true
	}
	_, tracked := c.privateRequests[scope.request]
	return tracked && scope.epoch == c.policyEpoch
}

func (c *Client) FetchUsageLogsPage(ctx context.Context, target TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
	params := dateParams(q.Range)
	params.Set("page", strconv.Itoa(q.Page))
	params.Set("page_size", strconv.Itoa(q.PageSize))
	params.Set("sort_by", "created_at")
	params.Set("sort_order", "desc")
	params.Set("exact_total", "false")
	for name, id := range map[string]*int64{"user_id": q.UserID, "api_key_id": q.APIKeyID, "group_id": q.GroupID} {
		if id != nil {
			params.Set(name, strconv.FormatInt(*id, 10))
		}
	}
	if q.Model != "" {
		params.Set("model", q.Model)
	}
	if q.BillingType != nil {
		params.Set("billing_type", strconv.Itoa(*q.BillingType))
	}
	spec := requestSpec{endpoint: EndpointUsageLogs, method: http.MethodGet, path: adminPath + "/usage?" + params.Encode(),
		parserTag: EndpointUsageLogs, policy: cachePolicyNoCache, lowPriority: true, bypassFlight: true}
	return fetchSpec(c, ctx, target, spec, func(raw []byte) (UsageAuditPage, error) {
		return parseUsageAuditPage(raw, q)
	})
}
