package siteops

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var _ OpsErrorsClient = (*Client)(nil)

func (c *Client) FetchOpsErrors(ctx context.Context, inst TargetEndpoint, q OpsErrorsQuery) (*OpsErrorsPage, UpstreamFetchMeta, error) {
	scope, err := normalizeOpsErrorScope(q.Scope)
	if err != nil {
		res := failedFetch(UpstreamFetchMeta{Endpoint: EndpointOpsUpstreamErrors}, err)
		return nil, res.meta, res.err
	}
	ep := EndpointOpsUpstreamErrors
	routePath := "/ops/upstream-errors"
	if scope == OpsErrorScopeRequest {
		ep = EndpointOpsRequestErrors
		routePath = "/ops/request-errors"
	}

	view, err := normalizeOpsViewFilter(q.View)
	if err != nil {
		res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, err)
		return nil, res.meta, res.err
	}
	statusCodes, err := normalizeStatusCodesParam(q.StatusCodes)
	if err != nil {
		res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, err)
		return nil, res.meta, res.err
	}
	resolved, err := normalizeOpsResolvedFilter(q.Resolved)
	if err != nil {
		res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, err)
		return nil, res.meta, res.err
	}

	params := url.Values{}
	page := q.Page
	if page <= 0 {
		page = 1
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > opsErrorsMaxPageSize {
		pageSize = opsErrorsMaxPageSize
	}
	params.Set("page", strconv.Itoa(page))
	params.Set("page_size", strconv.Itoa(pageSize))
	params.Set("view", view)

	startStr := strings.TrimSpace(q.StartTime)
	endStr := strings.TrimSpace(q.EndTime)
	if startStr != "" || endStr != "" {
		if startStr != "" {
			if _, err := time.Parse(time.RFC3339, startStr); err != nil {
				res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, fmt.Errorf("%w: start_time", ErrInvalidInput))
				return nil, res.meta, res.err
			}
			params.Set("start_time", startStr)
		}
		if endStr != "" {
			if _, err := time.Parse(time.RFC3339, endStr); err != nil {
				res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, fmt.Errorf("%w: end_time", ErrInvalidInput))
				return nil, res.meta, res.err
			}
			params.Set("end_time", endStr)
		}
	} else {
		tr, err := normalizeOpsTimeRangeParam(q.TimeRange)
		if err != nil {
			res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, err)
			return nil, res.meta, res.err
		}
		if tr == "today" {
			nowUTC := time.Now().UTC()
			nowBJ := nowUTC.In(locUTC8)
			startBJ := time.Date(nowBJ.Year(), nowBJ.Month(), nowBJ.Day(), 0, 0, 0, 0, locUTC8)
			endUTC := nowUTC
			if !endUTC.After(startBJ.UTC()) {
				endUTC = startBJ.UTC().Add(time.Second)
			}
			params.Set("start_time", startBJ.UTC().Format(time.RFC3339))
			params.Set("end_time", endUTC.Format(time.RFC3339))
		} else {
			params.Set("time_range", tr)
		}
	}

	if platform := strings.TrimSpace(q.Platform); platform != "" {
		params.Set("platform", platform)
	}
	if q.GroupID != nil && *q.GroupID > 0 {
		params.Set("group_id", strconv.FormatInt(*q.GroupID, 10))
	}
	if q.AccountID != nil && *q.AccountID > 0 {
		params.Set("account_id", strconv.FormatInt(*q.AccountID, 10))
	}
	if statusCodes != "" {
		params.Set("status_codes", statusCodes)
	}
	if resolved != "" {
		params.Set("resolved", resolved)
	}
	if kw := strings.TrimSpace(q.Query); kw != "" {
		params.Set("q", kw)
	}

	fullPath := adminPath + routePath + "?" + params.Encode()
	out, meta, err := fetchSpec(c, ctx, inst, requestSpec{
		endpoint:     ep,
		method:       http.MethodGet,
		path:         fullPath,
		parserTag:    ep,
		policy:       cachePolicyNoCache,
		bypassFlight: true,
	}, ParseOpsErrorsPage)
	if err != nil {
		return nil, meta, err
	}
	out.Scope = scope
	if !meta.ObservedAt.IsZero() {
		out.ObservedAt = meta.ObservedAt.UTC().Format(time.RFC3339)
	}
	return out, meta, nil
}

func (c *Client) FetchOpsErrorDetail(ctx context.Context, inst TargetEndpoint, rawScope string, errorID int64) (*OpsErrorDetail, UpstreamFetchMeta, error) {
	scope, err := normalizeOpsErrorScope(rawScope)
	if err != nil {
		res := failedFetch(UpstreamFetchMeta{Endpoint: EndpointOpsUpstreamErrorDetail}, err)
		return nil, res.meta, res.err
	}
	ep := EndpointOpsUpstreamErrorDetail
	routePath := fmt.Sprintf("/ops/upstream-errors/%d", errorID)
	if scope == OpsErrorScopeRequest {
		ep = EndpointOpsRequestErrorDetail
		routePath = fmt.Sprintf("/ops/request-errors/%d", errorID)
	}
	if errorID <= 0 {
		res := failedFetch(UpstreamFetchMeta{Endpoint: ep}, fmt.Errorf("%w: error_id", ErrInvalidInput))
		return nil, res.meta, res.err
	}
	return fetchSpec(c, ctx, inst, requestSpec{
		endpoint:     ep,
		method:       http.MethodGet,
		path:         adminPath + routePath,
		parserTag:    ep,
		policy:       cachePolicyNoCache,
		bypassFlight: true,
	}, ParseOpsErrorDetail)
}
