package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/gin-gonic/gin"
)

const usageAuditInternalCode = "SITE_OPS_INTERNAL_ERROR"

var usageAuditInternalError = gin.H{"code": usageAuditInternalCode, "error": "site-ops internal error"}

// Applies before global authentication, including responses sent by AuthMiddleware.
func usageAuditResponseGuard(c *gin.Context) {
	path, ok := strings.CutPrefix(c.Request.URL.Path, "/api/site-ops/instances/")
	id, suffix, found := strings.Cut(path, "/")
	if ok && found && id != "" && suffix == "analytics/usage-audit" {
		c.Header("Cache-Control", "no-store")
		c.Header("Pragma", "no-cache")
		defer func() {
			if recover() != nil {
				c.AbortWithStatusJSON(http.StatusInternalServerError, usageAuditInternalError)
			}
		}()
	}
	c.Next()
}

func registerUsageAudit(g *gin.RouterGroup, d *Deps) {
	g.POST("/usage-audit", siteops.RequireUsageAuditAccess(func() bool {
		if d.Runtime != nil && d.Runtime.CurrentAuth() != nil {
			return true
		}
		active, _ := d.SiteOps.AccessPolicy()
		return active
	}), func(c *gin.Context) {
		var req siteops.UsageAuditRequest
		id, ok := analyticsNumber(c.Param("id"), maxAnalyticsID)
		if !ok || int64(uint(id)) != id || c.Request.URL.RawQuery != "" || !analyticsBody(c, 16<<10, &req) {
			failUsageAudit(c, siteops.ErrInvalidInput)
			return
		}
		var body []byte
		err := d.SiteOps.ScanUsageAudit(c.Request.Context(), uint(id), req, func(data *siteops.UsageAuditResponse) error {
			var err error
			body, err = json.Marshal(gin.H{"data": data})
			return err
		})
		if err != nil {
			if !errors.Is(c.Request.Context().Err(), context.Canceled) {
				failUsageAudit(c, err)
			}
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
	})
}

func failUsageAudit(c *gin.Context, err error) {
	var status int
	var code, message string
	switch {
	case errors.Is(err, siteops.ErrAuthRequired):
		c.JSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
		return
	case errors.Is(err, siteops.ErrInvalidInput):
		status, code, message = http.StatusBadRequest, "SITE_OPS_INVALID_INPUT", err.Error()
	case errors.Is(err, siteops.ErrForbidden):
		status, code, message = http.StatusForbidden, siteops.ErrCodeForbidden, siteops.ErrForbidden.Error()
	case errors.Is(err, siteops.ErrInstanceNotFound):
		status, code, message = http.StatusNotFound, "SITE_OPS_INSTANCE_NOT_FOUND", siteops.ErrInstanceNotFound.Error()
	case errors.Is(err, siteops.ErrUsageAuditInstanceDisabled):
		status, code, message = http.StatusConflict, "SITE_OPS_INSTANCE_DISABLED", siteops.ErrUsageAuditInstanceDisabled.Error()
	case errors.Is(err, siteops.ErrGenerationMismatch):
		status, code, message = http.StatusConflict, "SITE_OPS_GENERATION_MISMATCH", "site-ops instance or policy changed"
	case errors.Is(err, siteops.ErrUsageAuditBusy):
		status, code, message = http.StatusTooManyRequests, "SITE_OPS_USAGE_AUDIT_BUSY", siteops.ErrUsageAuditBusy.Error()
		c.Header("Retry-After", "1")
	case errors.Is(err, siteops.ErrRateLimited):
		status, code, message = http.StatusTooManyRequests, siteops.ErrCodeRateLimited, siteops.ErrRateLimited.Error()
	case errors.Is(err, siteops.ErrUnsupportedRoute):
		status, code, message = http.StatusNotImplemented, siteops.ErrCodeUnsupportedRoute, siteops.ErrUnsupportedRoute.Error()
	case errors.Is(err, siteops.ErrUnauthorized):
		status, code, message = http.StatusBadGateway, siteops.ErrCodeUnauthorized, siteops.ErrUnauthorized.Error()
	case errors.Is(err, siteops.ErrUsageAuditUpstream), errors.Is(err, siteops.ErrOriginNotAllowed), errors.Is(err, siteops.ErrRedirectBlocked):
		status, code, message = http.StatusBadGateway, siteops.ErrCodeUpstreamError, siteops.ErrUsageAuditUpstream.Error()
	case errors.Is(err, siteops.ErrQueueTimeout):
		status, code, message = http.StatusServiceUnavailable, siteops.ErrCodeQueueTimeout, siteops.ErrQueueTimeout.Error()
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = http.StatusGatewayTimeout, "SITE_OPS_UPSTREAM_TIMEOUT", "site-ops usage audit timed out"
	default:
		c.JSON(http.StatusInternalServerError, usageAuditInternalError)
		return
	}
	c.JSON(status, gin.H{"code": code, "error": message})
}
