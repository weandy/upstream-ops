package api

import (
	"errors"
	"net/http"

	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/gin-gonic/gin"
)

func registerIntelligenceBudget(g *gin.RouterGroup, s *intelligence.Service) {
	read := func(c *gin.Context) {
		settings, err := s.BudgetSettings()
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": settings})
	}
	g.GET("/budget/settings", read)
	g.PUT("/budget/settings", func(c *gin.Context) {
		var input intelligence.BudgetSettings
		if err := c.ShouldBindJSON(&input); err != nil {
			fail(c, http.StatusBadRequest, errors.New("预算设置格式错误"))
			return
		}
		if err := s.SaveBudgetSettings(input); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		read(c)
	})
}
