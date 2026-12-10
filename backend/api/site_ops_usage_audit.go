package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/gin-gonic/gin"
)

const usageAuditInternalCode = "SITE_OPS_INTERNAL_ERROR"

var usageAuditInternalError = gin.H{"code": usageAuditInternalCode, "error": "site-ops internal error"}

// Applies before global authentication and keeps request details out of panic logs.
func usageAuditResponseGuard(c *gin.Context) {
	path, ok := strings.CutPrefix(c.Request.URL.Path, "/api/site-ops/instances/")
	id, suffix, found := strings.Cut(path, "/")
	if ok && found && id != "" && (suffix == "analytics/usage-audit" || strings.HasPrefix(suffix, "analytics/usage-audit/")) {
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
	audit := g.Group("/usage-audit", siteops.RequireUsageAuditAccess(func() bool {
		if d.Runtime != nil && d.Runtime.CurrentAuth() != nil {
			return true
		}
		active, _ := d.SiteOps.AccessPolicy()
		return active
	}))
	audit.POST("", func(c *gin.Context) {
		c.JSON(http.StatusGone, gin.H{"code": "SITE_OPS_USAGE_AUDIT_MOVED", "error": "use the usage-audit query and sync routes"})
	})
	audit.POST("/sync/status", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditStatusRequest) (int, any, error) {
		data, _, err := d.SiteOps.UsageAuditSyncStatus(c.Request.Context(), id, req, false, false)
		return http.StatusOK, data, err
	}))
	audit.POST("/sync/ensure", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditEnsureRequest) (int, any, error) {
		data, scheduled, err := d.SiteOps.UsageAuditSyncStatus(c.Request.Context(), id, req.UsageAuditStatusRequest, true, req.Recheck)
		if scheduled {
			return http.StatusAccepted, data, err
		}
		return http.StatusOK, data, err
	}))
	audit.POST("/users/search", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditUserRequest) (int, any, error) {
		data, err := d.SiteOps.SearchUsageAuditUsers(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
	audit.POST("/filter-options", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditFilterOptionsRequest) (int, any, error) {
		data, err := d.SiteOps.UsageAuditFilterOptions(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
	audit.POST("/query", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditQueryRequest) (int, any, error) {
		data, err := d.SiteOps.QueryUsageAudit(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
	audit.POST("/breakdown", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditBreakdownRequest) (int, any, error) {
		data, err := d.SiteOps.BreakdownUsageAudit(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
	registerUsageAuditAnomalies(audit, d)
}

func auditHandler[T any](handler func(*gin.Context, uint, T) (int, any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req T
		id, ok := analyticsNumber(c.Param("id"), maxAnalyticsID)
		if !ok || int64(uint(id)) != id || c.Request.URL.RawQuery != "" || !analyticsBody(c, 64<<10, &req) {
			failUsageAudit(c, siteops.ErrInvalidInput)
			return
		}
		status, data, err := handler(c, uint(id), req)
		if err != nil {
			if c.Request.Context().Err() == nil {
				failUsageAudit(c, err)
			}
			return
		}
		c.JSON(status, gin.H{"data": data})
	}
}

func failUsageAudit(c *gin.Context, err error) {
	var status int
	var code, message string
	switch {
	case errors.Is(err, siteops.ErrAuthRequired):
		c.JSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
		return
	case errors.Is(err, siteops.ErrUsageAuditAnomalyWriteForbidden):
		status, code, message = http.StatusForbidden, siteops.ErrCodeAuthRequired, siteops.ErrUsageAuditAnomalyWriteForbidden.Error()
	case errors.Is(err, siteops.ErrInvalidInput):
		status, code, message = http.StatusBadRequest, "SITE_OPS_INVALID_INPUT", "invalid usage audit request"
	case errors.Is(err, siteops.ErrInstanceNotFound):
		status, code, message = http.StatusNotFound, "SITE_OPS_INSTANCE_NOT_FOUND", siteops.ErrInstanceNotFound.Error()
	case errors.Is(err, siteops.ErrUsageAuditAnomalyUserNotFound):
		status, code, message = http.StatusNotFound, "SITE_OPS_USAGE_AUDIT_USER_NOT_FOUND", siteops.ErrUsageAuditAnomalyUserNotFound.Error()
	case errors.Is(err, siteops.ErrGenerationMismatch):
		status, code, message = http.StatusConflict, "SITE_OPS_GENERATION_MISMATCH", "site-ops instance or policy changed"
	case errors.Is(err, siteops.ErrUsageAuditSnapshot):
		status, code, message = http.StatusConflict, "SITE_OPS_USAGE_AUDIT_SNAPSHOT_EXPIRED", siteops.ErrUsageAuditSnapshot.Error()
	case errors.Is(err, siteops.ErrUnsupportedRoute):
		status, code, message = http.StatusNotImplemented, siteops.ErrCodeUnsupportedRoute, siteops.ErrUnsupportedRoute.Error()
	default:
		c.JSON(http.StatusInternalServerError, usageAuditInternalError)
		return
	}
	c.JSON(status, gin.H{"code": code, "error": message})
}
