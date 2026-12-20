package api

import (
	"errors"
	"net/http"

	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

func registerIntelligenceConnections(ig *gin.RouterGroup, svc *intelligence.Service) {
	group := ig.Group("/connections")
	group.GET("", func(c *gin.Context) {
		rows, err := svc.Connections.List()
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": rows})
	})
	save := func(c *gin.Context) {
		var id uint
		status := http.StatusCreated
		if c.Request.Method == http.MethodPut {
			var ok bool
			id, ok = parseRequiredUintParam(c, "id")
			if !ok {
				return
			}
			status = http.StatusOK
		}
		var in intelligence.ConnectionInput
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		conn, err := svc.SaveConnection(id, in)
		connectionResponse(c, status, conn, err)
	}
	group.POST("", save)
	group.PUT("/:id", save)
	group.DELETE("/:id", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		err := svc.Connections.Delete(id)
		connectionResponse(c, http.StatusOK, gin.H{"deleted": true}, err)
	})
	group.POST("/models", func(c *gin.Context) {
		var in struct {
			ConnectionID uint   `json:"connection_id" binding:"required"`
			Protocol     string `json:"protocol"`
			AuthStyle    string `json:"auth_style"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		models, err := svc.FetchConnectionModels(c.Request.Context(), in.ConnectionID, in.Protocol, in.AuthStyle)
		connectionResponse(c, http.StatusOK, models, err)
	})
	group.POST("/:id/ensure-key", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		conn, err := svc.EnsureConnectionKey(c.Request.Context(), id)
		connectionResponse(c, http.StatusOK, conn, err)
	})
	group.POST("/:id/targets", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var in intelligence.BatchCreateTargetsInput
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		targets, err := svc.BatchCreateTargetsFromConnection(id, in)
		connectionResponse(c, http.StatusCreated, targets, err)
	})
	group.POST("/extract", func(c *gin.Context) {
		var in struct {
			Name      string `json:"name"`
			TargetIDs []uint `json:"target_ids"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		conn, err := svc.ExtractTargetsToConnection(in.Name, in.TargetIDs)
		connectionResponse(c, http.StatusCreated, conn, err)
	})
	ig.POST("/targets/:id/detach-connection", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		target, err := svc.DetachTargetConnection(id)
		connectionResponse(c, http.StatusOK, target, err)
	})
}

func connectionResponse(c *gin.Context, status int, data any, err error) {
	if errors.Is(err, storage.ErrConnectionInUse) || errors.Is(err, storage.ErrConnectionChanged) {
		fail(c, http.StatusConflict, err)
		return
	}
	if err != nil {
		failLookupOrBadRequest(c, err)
		return
	}
	c.JSON(status, gin.H{"data": data})
}
