package siteops

import (
	"context"
	"net/http"
	"strconv"
	"strings"
)

var _ UsageAuditClient = (*Client)(nil)

func isUsageAuditEndpoint(endpoint string) bool {
	return endpoint == EndpointUsageLogs || endpoint == endpointAuditUser || endpoint == endpointAuditUsers
}

func (c *Client) FetchUsageLogsPage(ctx context.Context, target TargetEndpoint, q UsageAuditPageQuery) (UsageAuditPage, UpstreamFetchMeta, error) {
	params := dateParams(q.Range)
	params.Set("page", strconv.Itoa(q.Page))
	params.Set("page_size", strconv.Itoa(q.PageSize))
	params.Set("sort_by", "id")
	order := "asc"
	if q.Descending {
		order = "desc"
	}
	params.Set("sort_order", order)
	params.Set("exact_total", strconv.FormatBool(q.ExactTotal))
	spec := requestSpec{endpoint: EndpointUsageLogs, method: http.MethodGet, path: adminPath + "/usage?" + params.Encode(),
		policy: cachePolicyNoCache, lowPriority: true, bypassFlight: true}
	return fetchSpec(c, ctx, target, spec, func(raw []byte) (UsageAuditPage, error) {
		page, err := parseUsageAuditPage(raw, q)
		if err != nil {
			return page, err
		}
		for _, row := range page.Items {
			if auditCredentialEcho(target.APIKey, row.IPAddress, row.UserAgent, row.Model, row.UpstreamModel, row.InboundEndpoint) {
				return UsageAuditPage{}, errInvalidPayload
			}
		}
		return page, nil
	})
}

func auditCredentialEcho(key string, values ...string) bool {
	if key != "" {
		for _, v := range values {
			if strings.Contains(v, key) {
				return true
			}
		}
	}
	return false
}

func auditUserProjection(w userWire, key string) (usageAuditUserRecord, error) {
	if w.ID <= 0 || auditCredentialEcho(key, w.Email) {
		return usageAuditUserRecord{}, errInvalidPayload
	}
	state := "active"
	if strings.EqualFold(w.Status, "deleted") {
		state = "deleted"
	} else if w.Email == "" {
		state = "missing"
	}
	return usageAuditUserRecord{ID: w.ID, Email: w.Email, State: state}, nil
}

func (c *Client) FetchUsageAuditUsers(ctx context.Context, t TargetEndpoint, page int) (MailDirectoryPage[usageAuditUserRecord], UpstreamFetchMeta, error) {
	spec := mailRequestSpec(endpointAuditUsers, "/users", page)
	return fetchSpec(c, ctx, t, spec, func(raw []byte) (MailDirectoryPage[usageAuditUserRecord], error) {
		out, err := mailPage(raw, "users", func(w userWire) (usageAuditUserRecord, error) {
			return auditUserProjection(w, t.APIKey)
		})
		if err == nil && (out.Truncated || (out.Page != nil && *out.Page != page) ||
			(out.PageSize != nil && (*out.PageSize < 1 || *out.PageSize > 100 || len(out.Items) > *out.PageSize))) {
			err = errInvalidPayload
		}
		return out, err
	})
}

func (c *Client) FetchUsageAuditUser(ctx context.Context, t TargetEndpoint, id int64) (usageAuditUserRecord, UpstreamFetchMeta, error) {
	spec := requestSpec{endpoint: endpointAuditUser, method: http.MethodGet, path: adminPath + "/users/" + strconv.FormatInt(id, 10),
		policy: cachePolicyNoCache, lowPriority: true, bypassFlight: true}
	return fetchSpec(c, ctx, t, spec, func(raw []byte) (usageAuditUserRecord, error) {
		var wire userWire
		if err := decodeProjection(raw, &wire); err != nil || wire.ID != id {
			return usageAuditUserRecord{}, errInvalidPayload
		}
		return auditUserProjection(wire, t.APIKey)
	})
}
