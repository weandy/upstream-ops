package api

import (
	"net/http"

	"github.com/bejix/upstream-ops/backend/siteops"
	"github.com/gin-gonic/gin"
)

func registerUsageAuditAnomalies(audit *gin.RouterGroup, d *Deps) {
	g := audit.Group("/anomalies")
	g.POST("/config/get", auditHandler(func(c *gin.Context, id uint, req *struct{}) (int, any, error) {
		if req == nil {
			return 0, nil, siteops.ErrInvalidInput
		}
		data, err := d.SiteOps.GetUsageAuditAnomalyConfig(c.Request.Context(), id)
		return http.StatusOK, data, err
	}))
	g.PUT("/config", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditAnomalyConfigUpdate) (int, any, error) {
		data, err := d.SiteOps.PutUsageAuditAnomalyConfig(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
	g.POST("/analyze", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditAnomalyAnalyzeRequest) (int, any, error) {
		data, err := d.SiteOps.AnalyzeUsageAuditAnomalies(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
	g.POST("/user-detail", auditHandler(func(c *gin.Context, id uint, req siteops.UsageAuditAnomalyDetailRequest) (int, any, error) {
		data, err := d.SiteOps.UsageAuditAnomalyUserDetail(c.Request.Context(), id, req)
		return http.StatusOK, data, err
	}))
}
