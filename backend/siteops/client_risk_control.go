package siteops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var _ RiskControlClient = (*Client)(nil)

func requestRiskControl[T any](
	c *Client,
	ctx context.Context,
	inst TargetEndpoint,
	ep, method, path string,
	params url.Values,
	reqBody any,
	parse func([]byte) (T, error),
) (T, UpstreamFetchMeta, error) {
	var zero T
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	var body []byte
	if reqBody != nil {
		var err error
		body, err = json.Marshal(reqBody)
		if err != nil {
			return zero, UpstreamFetchMeta{Endpoint: ep}, errUpstreamRequest
		}
	}
	return fetchSpec(c, ctx, inst, requestSpec{
		endpoint:     ep,
		method:       method,
		path:         adminPath + path,
		body:         body,
		parserTag:    ep,
		policy:       cachePolicyNoCache,
		bypassFlight: true,
	}, parse)
}

func (c *Client) FetchRiskControlRuntimeStatus(ctx context.Context, inst TargetEndpoint) (*RiskControlStatus, UpstreamFetchMeta, error) {
	return requestRiskControl(c, ctx, inst, EndpointRiskControlStatus, http.MethodGet, "/risk-control/status", nil, nil, ParseRiskControlRuntimeStatus)
}

func (c *Client) FetchRiskControlConfig(ctx context.Context, inst TargetEndpoint) (*RiskControlConfig, UpstreamFetchMeta, error) {
	return requestRiskControl(c, ctx, inst, EndpointRiskControlConfig, http.MethodGet, "/risk-control/config", nil, nil, ParseRiskControlConfig)
}

func (c *Client) UpdateRiskControlConfig(ctx context.Context, inst TargetEndpoint, in UpdateRiskControlConfigInput) (*RiskControlConfig, UpstreamFetchMeta, error) {
	return requestRiskControl(c, ctx, inst, EndpointRiskControlConfig, http.MethodPut, "/risk-control/config", nil, in, ParseRiskControlConfig)
}

func (c *Client) TestRiskControlAPIKeys(ctx context.Context, inst TargetEndpoint, in RiskControlAPIKeyTestInput) (*RiskControlAPIKeyTestResult, UpstreamFetchMeta, error) {
	return requestRiskControl(c, ctx, inst, EndpointRiskControlKeyTest, http.MethodPost, "/risk-control/api-keys/test", nil, in, ParseRiskControlAPIKeyTestResult)
}

func (c *Client) FetchRiskControlLogs(ctx context.Context, inst TargetEndpoint, q RiskControlLogsQuery) (*RiskControlLogsPage, UpstreamFetchMeta, error) {
	params := url.Values{}
	if q.Page > 0 {
		params.Set("page", strconv.Itoa(q.Page))
	}
	if q.PageSize > 0 {
		params.Set("page_size", strconv.Itoa(q.PageSize))
	}
	if q.Result != "" {
		params.Set("result", q.Result)
	}
	if q.GroupID != nil && *q.GroupID > 0 {
		params.Set("group_id", strconv.FormatInt(*q.GroupID, 10))
	}
	if q.Endpoint != "" {
		params.Set("endpoint", q.Endpoint)
	}
	if q.Search != "" {
		params.Set("search", q.Search)
	}
	if q.From != "" {
		params.Set("from", q.From)
	}
	if q.To != "" {
		params.Set("to", q.To)
	}
	return requestRiskControl(c, ctx, inst, EndpointRiskControlLogs, http.MethodGet, "/risk-control/logs", params, nil, ParseRiskControlLogsPage)
}

func (c *Client) UnbanRiskControlUser(ctx context.Context, inst TargetEndpoint, userID int64) (*RiskControlUnbanResult, UpstreamFetchMeta, error) {
	if userID <= 0 {
		res := failedFetch(UpstreamFetchMeta{Endpoint: EndpointRiskControlUnban}, ErrInvalidInput)
		return nil, res.meta, res.err
	}
	path := fmt.Sprintf("/risk-control/users/%d/unban", userID)
	return requestRiskControl(c, ctx, inst, EndpointRiskControlUnban, http.MethodPost, path, nil, nil, ParseRiskControlUnbanResult)
}

func (c *Client) DeleteRiskControlHash(ctx context.Context, inst TargetEndpoint, inputHash string) (*RiskControlDeleteHashResult, UpstreamFetchMeta, error) {
	hash := strings.TrimSpace(inputHash)
	if hash == "" {
		res := failedFetch(UpstreamFetchMeta{Endpoint: EndpointRiskControlHashDelete}, ErrInvalidInput)
		return nil, res.meta, res.err
	}
	return requestRiskControl(c, ctx, inst, EndpointRiskControlHashDelete, http.MethodDelete, "/risk-control/hashes", nil, RiskControlDeleteHashInput{InputHash: hash}, ParseRiskControlDeleteHashResult)
}

func (c *Client) ClearRiskControlHashes(ctx context.Context, inst TargetEndpoint) (*RiskControlClearHashesResult, UpstreamFetchMeta, error) {
	return requestRiskControl(c, ctx, inst, EndpointRiskControlHashClear, http.MethodDelete, "/risk-control/hashes/all", nil, nil, ParseRiskControlClearHashesResult)
}
