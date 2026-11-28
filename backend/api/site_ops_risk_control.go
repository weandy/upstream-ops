package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/gin-gonic/gin"
)

func riskControlBody(c *gin.Context, limit int64, allowEmpty bool, dst any) bool {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return false
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return allowEmpty
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return false
	}
	return dec.Decode(new(any)) == io.EOF
}

func registerSiteOpsRiskControl(sg *gin.RouterGroup, d *Deps) {
	svc := d.SiteOps
	g := sg.Group("/instances/:id/risk-control")
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Pragma", "no-cache")
		c.Next()
	})

	g.GET("/status", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		res, err := svc.GetRiskControlStatus(c.Request.Context(), id)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.GET("/config", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		res, err := svc.GetRiskControlConfig(c.Request.Context(), id)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.PUT("/config", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var in siteops.UpdateRiskControlConfigInput
		if !riskControlBody(c, 512<<10, false, &in) {
			failRiskControl(c, siteops.ErrInvalidInput)
			return
		}
		res, err := svc.UpdateRiskControlConfig(c.Request.Context(), id, in)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.POST("/api-keys/test", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var in siteops.RiskControlAPIKeyTestInput
		if !riskControlBody(c, 1<<20, true, &in) {
			failRiskControl(c, siteops.ErrInvalidInput)
			return
		}
		res, err := svc.TestRiskControlAPIKeys(c.Request.Context(), id, in)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.GET("/logs", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		q := siteops.RiskControlLogsQuery{
			Result:   strings.TrimSpace(c.Query("result")),
			Endpoint: strings.TrimSpace(c.Query("endpoint")),
			Search:   strings.TrimSpace(c.Query("search")),
			From:     strings.TrimSpace(c.Query("from")),
			To:       strings.TrimSpace(c.Query("to")),
		}
		if raw := strings.TrimSpace(c.Query("page")); raw != "" {
			v, valid := analyticsNumber(raw, 10000)
			if !valid {
				failRiskControl(c, siteops.ErrInvalidInput)
				return
			}
			q.Page = int(v)
		}
		if raw := strings.TrimSpace(c.Query("page_size")); raw != "" {
			v, valid := analyticsNumber(raw, 100)
			if !valid {
				failRiskControl(c, siteops.ErrInvalidInput)
				return
			}
			q.PageSize = int(v)
		}
		if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
			v, valid := analyticsNumber(raw, maxAnalyticsID)
			if !valid {
				failRiskControl(c, siteops.ErrInvalidInput)
				return
			}
			q.GroupID = &v
		}
		res, err := svc.ListRiskControlLogs(c.Request.Context(), id, q)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.POST("/users/:user_id/unban", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		userID, ok := analyticsNumber(c.Param("user_id"), maxAnalyticsID)
		if !ok {
			failRiskControl(c, siteops.ErrInvalidInput)
			return
		}
		res, err := svc.UnbanRiskControlUser(c.Request.Context(), id, userID)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.DELETE("/hashes", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var in siteops.RiskControlDeleteHashInput
		if !riskControlBody(c, 16<<10, false, &in) || strings.TrimSpace(in.InputHash) == "" {
			failRiskControl(c, siteops.ErrInvalidInput)
			return
		}
		res, err := svc.DeleteRiskControlHash(c.Request.Context(), id, in.InputHash)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	g.DELETE("/hashes/all", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		res, err := svc.ClearRiskControlHashes(c.Request.Context(), id)
		if err != nil {
			failRiskControl(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})
}

func failRiskControl(c *gin.Context, err error) {
	var upstreamErr *siteops.RiskControlUpstreamError
	switch {
	case errors.Is(err, siteops.ErrAuthRequired):
		c.JSON(http.StatusForbidden, gin.H{"code": siteops.ErrCodeAuthRequired, "error": siteops.ErrAuthRequired.Error()})
	case errors.Is(err, siteops.ErrInvalidInput):
		c.JSON(http.StatusBadRequest, gin.H{"error": siteops.SanitizeErrorText(err.Error(), 200)})
	case errors.Is(err, siteops.ErrOriginNotAllowed):
		c.JSON(http.StatusBadRequest, gin.H{"code": siteops.ErrCodeOriginNotAllowed, "error": siteops.ErrOriginNotAllowed.Error()})
	case errors.Is(err, siteops.ErrInstanceNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": siteops.ErrInstanceNotFound.Error()})
	case errors.Is(err, siteops.ErrRiskControlInstanceDisabled):
		c.JSON(http.StatusConflict, gin.H{"code": siteops.ErrCodeInstanceDisabled, "error": "站点已禁用，请先启用该站点实例"})
	case errors.Is(err, siteops.ErrGenerationMismatch):
		c.JSON(http.StatusConflict, gin.H{"error": siteops.ErrGenerationMismatch.Error()})
	case errors.Is(err, siteops.ErrRateLimited):
		c.JSON(http.StatusTooManyRequests, gin.H{"code": siteops.ErrCodeRateLimited, "error": siteops.ErrRateLimited.Error()})
	case errors.Is(err, siteops.ErrQueueTimeout):
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": siteops.ErrCodeQueueTimeout, "error": siteops.ErrQueueTimeout.Error()})
	case errors.Is(err, siteops.ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"code": siteops.ErrCodeForbidden, "error": "当前站点 Admin API Key 无风控中心接口权限（403）"})
	case errors.Is(err, siteops.ErrUnsupportedRoute):
		c.JSON(http.StatusNotImplemented, gin.H{"code": siteops.ErrCodeUnsupportedRoute, "error": "上游站点版本不支持风控中心接口（404）"})
	case errors.Is(err, siteops.ErrUnauthorized):
		c.JSON(http.StatusBadGateway, gin.H{"code": siteops.ErrCodeUnauthorized, "error": "上游凭据已失效（401）"})
	case errors.As(err, &upstreamErr):
		c.JSON(http.StatusBadGateway, gin.H{
			"code":            siteops.ErrCodeUpstreamError,
			"upstream_status": upstreamErr.HTTPStatus,
			"error":           upstreamErr.Error(),
		})
	default:
		_ = strconv.Itoa(0)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "site-ops risk-control internal error"})
	}
}
