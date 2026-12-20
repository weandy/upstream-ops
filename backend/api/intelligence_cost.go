package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/gin-gonic/gin"
)

func registerIntelligenceCost(g *gin.RouterGroup, s *intelligence.Service) {
	g.GET("/cost/summary", func(c *gin.Context) {
		// days 仅控制自然日统计周期，滚动 24 小时与历史累计始终按全部目标汇总。
		days := queryInt(c, "days", 7)
		if days < 1 || days > 365 {
			fail(c, http.StatusBadRequest, errors.New("统计天数须在 1 到 365 之间"))
			return
		}
		summary, err := s.CostSummary(days)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": summary})
	})
	g.POST("/targets/:id/estimate", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var input struct {
			DetectorKey     string `json:"detector_key"`
			ModelName       string `json:"model_name"`
			ReasoningEffort string `json:"reasoning_effort"`
		}
		if err := c.ShouldBindJSON(&input); err != nil && !errors.Is(err, io.EOF) {
			fail(c, http.StatusBadRequest, errors.New("费用预览参数格式错误"))
			return
		}
		estimate, err := s.Estimate(id, input.DetectorKey, intelligence.RunOptions{Manual: true, ModelOverride: input.ModelName, ReasoningOverride: input.ReasoningEffort})
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": estimate})
	})
}
