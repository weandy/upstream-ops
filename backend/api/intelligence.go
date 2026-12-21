package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/embed"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func registerIntelligence(g *gin.RouterGroup, d *Deps) {
	if d.Intelligence == nil {
		return
	}
	ig := g.Group("/intelligence")
	registerIntelligenceCost(ig, d.Intelligence)
	registerIntelligenceBudget(ig, d.Intelligence)
	registerIntelligenceConnections(ig, d.Intelligence)

	ig.GET("/detectors", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"data": d.Intelligence.ListDetectorMetas()})
	})

	ig.GET("/quiet-hours", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"data": d.Intelligence.CurrentQuietHours()})
	})

	ig.GET("/overviews", func(c *gin.Context) {
		list, err := d.Intelligence.ListTargetOverviews()
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": list})
	})

	ig.GET("/compare", func(c *gin.Context) {
		window := strings.TrimSpace(c.Query("window"))
		idsParam := strings.TrimSpace(c.Query("ids"))
		var ids []uint
		if idsParam != "" {
			for _, part := range strings.Split(idsParam, ",") {
				p := strings.TrimSpace(part)
				if p == "" {
					continue
				}
				v, err := strconv.ParseUint(p, 10, 64)
				if err != nil || v == 0 {
					fail(c, http.StatusBadRequest, errors.New("invalid ids parameter"))
					return
				}
				ids = append(ids, uint(v))
			}
		}
		res, err := d.Intelligence.CompareTargets(ids, window)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	ig.GET("/targets", func(c *gin.Context) {
		list, err := d.Intelligence.ListTargets()
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": list})
	})

	ig.POST("/targets/detect-recharge-rate", func(c *gin.Context) {
		var in struct {
			TargetID     uint   `json:"target_id"`
			BaseURL      string `json:"base_url"`
			ProxyEnabled bool   `json:"proxy_enabled"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := d.Intelligence.DetectRechargeRate(c.Request.Context(), in.TargetID, in.BaseURL, in.ProxyEnabled)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": result})
	})

	ig.POST("/targets", func(c *gin.Context) {
		in := intelligence.TargetInput{Enabled: true}
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		target, err := d.Intelligence.CreateTarget(in)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": target})
	})

	ig.GET("/targets/:id", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		target, err := d.Intelligence.GetTarget(id)
		if err != nil {
			failLookup(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": target})
	})

	ig.PUT("/targets/:id", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var in intelligence.TargetInput
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		target, err := d.Intelligence.UpdateTarget(id, in)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": target})
	})

	ig.DELETE("/targets/:id", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		if err := d.Intelligence.DeleteTarget(id); err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"deleted": true}})
	})

	toggleTarget := func(c *gin.Context, enabled bool) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		target, err := d.Intelligence.SetTargetEnabled(id, enabled)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": target})
	}

	ig.POST("/targets/:id/enable", func(c *gin.Context) {
		toggleTarget(c, true)
	})

	ig.POST("/targets/:id/disable", func(c *gin.Context) {
		toggleTarget(c, false)
	})

	ig.POST("/targets/:id/ensure-key", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		target, err := d.Intelligence.EnsureChannelKey(c.Request.Context(), id)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": target})
	})

	ig.GET("/targets/:id/models", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		models, err := d.Intelligence.FetchTargetModels(c.Request.Context(), id)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": models})
	})

	ig.POST("/targets/:id/speed", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		sample, err := d.Intelligence.RunSpeedNow(c.Request.Context(), id, "")
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": sample})
	})

	ig.POST("/targets/:id/liveness", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var body struct {
			ModelName string `json:"model_name"`
		}
		_ = c.ShouldBindJSON(&body)
		sample, err := d.Intelligence.RunLivenessNow(c.Request.Context(), id, body.ModelName)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": sample})
	})

	ig.GET("/targets/:id/overview", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		ov, err := d.Intelligence.GetTargetOverview(id)
		if err != nil {
			failLookup(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": ov})
	})

	ig.GET("/targets/:id/samples", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		q, err := parseSampleQuery(c)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		page, err := d.Intelligence.GetTargetSamples(id, q)
		if err != nil {
			failLookup(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": page})
	})

	ig.GET("/targets/:id/trend", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		series, err := d.Intelligence.GetTargetPerformanceTrend(id, strings.TrimSpace(c.Query("window")))
		if err != nil {
			failLookup(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": series})
	})

	ig.GET("/targets/:id/detectors", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		cfgs, err := d.Intelligence.GetTargetDetectors(id)
		if err != nil {
			failLookup(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": cfgs})
	})

	ig.PUT("/targets/:id/detectors", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var body struct {
			Items []intelligence.DetectorConfigInput `json:"items"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		cfgs, err := d.Intelligence.SaveTargetDetectors(id, body.Items)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": cfgs})
	})

	ig.POST("/targets/:id/run", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		var body struct {
			DetectorKey     string `json:"detector_key"`
			ModelName       string `json:"model_name"`
			ReasoningEffort string `json:"reasoning_effort"`
			ParamsJSON      string `json:"params_json"`
			Async           bool   `json:"async"`
		}
		if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body: " + err.Error()})
			return
		}
		key := strings.TrimSpace(body.DetectorKey)
		asyncQuery := strings.ToLower(strings.TrimSpace(c.Query("async")))
		isAsync := body.Async || asyncQuery == "1" || asyncQuery == "true"
		opts := intelligence.RunOptions{
			Manual:            true,
			ModelOverride:     body.ModelName,
			ReasoningOverride: body.ReasoningEffort,
			ParamsOverride:    body.ParamsJSON,
		}

		if isAsync {
			job, err := d.Intelligence.StartManualRunJob(id, key, opts)
			if err != nil {
				failLookupOrBadRequest(c, err)
				return
			}
			c.JSON(http.StatusAccepted, gin.H{"data": job})
			return
		}

		// 同步兼容路径：使用 WithoutCancel 防止前端或 CDN 超时断连中途掐死正在生成的上游探测。
		runCtx := context.WithoutCancel(c.Request.Context())
		if key == "" {
			results, err := d.Intelligence.RunEnabledDetectors(runCtx, id)
			if err != nil {
				failLookupOrBadRequest(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"data": results})
			return
		}
		res, err := d.Intelligence.ExecuteDetector(runCtx, id, key, opts)
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res})
	})

	ig.GET("/jobs/:job_id", func(c *gin.Context) {
		jobID := strings.TrimSpace(c.Param("job_id"))
		if jobID == "" {
			fail(c, http.StatusBadRequest, errors.New("job_id is required"))
			return
		}
		job, ok := d.Intelligence.GetManualRunJob(jobID)
		if !ok {
			fail(c, http.StatusNotFound, errors.New("job not found"))
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": job})
	})

	ig.GET("/targets/:id/runs", func(c *gin.Context) {
		id, ok := parseRequiredUintParam(c, "id")
		if !ok {
			return
		}
		detectorKey := strings.TrimSpace(c.Query("detector"))
		limit := queryInt(c, "limit", 48)
		if limit > 200 {
			limit = 200
		}
		runs, err := d.Intelligence.ListTargetRuns(id, detectorKey, limit)
		if err != nil {
			failLookup(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": runs})
	})

	ig.POST("/runs/:run_uuid/retest", func(c *gin.Context) {
		job, err := d.Intelligence.StartRetestJob(c.Param("run_uuid"))
		if err != nil {
			failLookupOrBadRequest(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"data": job})
	})

	ig.GET("/runs/:run_uuid/artifact", func(c *gin.Context) {
		runUUID := strings.TrimSpace(c.Param("run_uuid"))
		if runUUID == "" {
			fail(c, http.StatusBadRequest, errors.New("run_uuid is required"))
			return
		}
		run, err := d.Intelligence.GetRunArtifact(runUUID)
		if err != nil {
			failLookup(c, err)
			return
		}
		if strings.TrimSpace(run.ArtifactSVG) == "" {
			fail(c, http.StatusNotFound, errors.New("artifact not found"))
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Header("Content-Security-Policy", embed.PelicanSandboxCSP)
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(run.ArtifactSVG))
	})
}

func parseSampleQuery(c *gin.Context) (storage.ProbeSampleQuery, error) {
	q := storage.ProbeSampleQuery{
		Kind:    c.DefaultQuery("kind", "all"),
		Verdict: c.DefaultQuery("verdict", "all"),
		Trigger: c.DefaultQuery("trigger", "all"),
	}
	if !slices.Contains([]string{"all", storage.ProbeKindSpeed, storage.ProbeKindLiveness}, q.Kind) ||
		!slices.Contains([]string{"all", "genuine_sse", "buffered", "insufficient_steady_window", "failed"}, q.Verdict) ||
		!slices.Contains([]string{"all", "auto", "manual"}, q.Trigger) {
		return q, errors.New("invalid sample filter")
	}
	for key, dst := range map[string]*time.Time{"from": &q.From, "to": &q.To} {
		if raw := c.Query(key); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return q, errors.New("invalid RFC3339 time: " + key)
			}
			*dst = t.UTC()
		}
	}
	if !q.From.IsZero() && !q.To.IsZero() && !q.From.Before(q.To) {
		return q, errors.New("from must precede to")
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if err != nil || limit < 1 {
		return q, errors.New("invalid limit")
	}
	q.Limit = limit
	before, err := strconv.ParseUint(c.DefaultQuery("before_id", "0"), 10, 63)
	if err != nil {
		return q, errors.New("invalid before_id")
	}
	q.BeforeID = uint(before)
	return q, nil
}

func parseRequiredUintParam(c *gin.Context, name string) (uint, bool) {
	v, err := parseUintParam(c, name)
	if err != nil || v == 0 {
		fail(c, http.StatusBadRequest, errors.New("invalid id"))
		return 0, false
	}
	return v, true
}

func failLookup(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, err)
		return
	}
	fail(c, http.StatusInternalServerError, err)
}

func failLookupOrBadRequest(c *gin.Context, err error) {
	var exceeded *intelligence.BudgetExceededError
	if errors.As(err, &exceeded) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": exceeded.Error(), "code": "budget_exceeded", "details": exceeded})
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, err)
		return
	}
	fail(c, http.StatusBadRequest, err)
}
