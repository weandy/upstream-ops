package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/gin-gonic/gin"
)

func registerSiteOpsErrors(sg *gin.RouterGroup, d *Deps) {
	sg.GET("/instances/:id/ops-errors", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Pragma", "no-cache")
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		q := siteops.OpsErrorsQuery{
			Scope:       strings.TrimSpace(c.Query("scope")),
			TimeRange:   strings.TrimSpace(c.Query("time_range")),
			StartTime:   strings.TrimSpace(c.Query("start_time")),
			EndTime:     strings.TrimSpace(c.Query("end_time")),
			View:        strings.TrimSpace(c.Query("view")),
			Platform:    strings.TrimSpace(c.Query("platform")),
			StatusCodes: strings.TrimSpace(c.Query("status_codes")),
			Resolved:    strings.TrimSpace(c.Query("resolved")),
			Query:       strings.TrimSpace(c.Query("q")),
		}
		if raw := strings.TrimSpace(c.Query("page")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				fail(c, http.StatusBadRequest, errors.New("invalid page"))
				return
			}
			q.Page = n
		}
		if raw := strings.TrimSpace(c.Query("page_size")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 || n > 100 {
				fail(c, http.StatusBadRequest, errors.New("invalid page_size"))
				return
			}
			q.PageSize = n
		}
		if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				fail(c, http.StatusBadRequest, errors.New("invalid group_id"))
				return
			}
			q.GroupID = &n
		}
		if raw := strings.TrimSpace(c.Query("account_id")); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				fail(c, http.StatusBadRequest, errors.New("invalid account_id"))
				return
			}
			q.AccountID = &n
		}

		res, err := d.SiteOps.GetOpsErrors(c.Request.Context(), id, q)
		if err != nil {
			failOpsErrors(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	sg.GET("/instances/:id/ops-errors/:error_id", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Pragma", "no-cache")
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		errorID, err := strconv.ParseInt(strings.TrimSpace(c.Param("error_id")), 10, 64)
		if err != nil || errorID <= 0 {
			fail(c, http.StatusBadRequest, errors.New("invalid error_id"))
			return
		}
		scope := strings.TrimSpace(c.Query("scope"))
		res, err := d.SiteOps.GetOpsErrorDetail(c.Request.Context(), id, scope, errorID)
		if err != nil {
			failOpsErrors(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})
}

func failOpsErrors(c *gin.Context, err error) {
	if errors.Is(err, siteops.ErrRiskControlInstanceDisabled) {
		c.JSON(http.StatusConflict, gin.H{"error": "站点实例已停用"})
		return
	}
	var upErr *siteops.RiskControlUpstreamError
	if errors.As(err, &upErr) {
		status := http.StatusBadGateway
		if upErr.HTTPStatus == http.StatusNotFound || upErr.HTTPStatus == http.StatusServiceUnavailable {
			status = upErr.HTTPStatus
		}
		msg := upErr.Message
		if msg == "" {
			msg = "上游运维错误接口不可用（请确认目标站点已开启运维监控）"
		}
		c.JSON(status, gin.H{"error": msg, "upstream_status": upErr.HTTPStatus})
		return
	}
	failSiteOps(c, err)
}
