package siteops

import (
	"context"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type usageAuditLocalKey struct{}

func RequireUsageAuditAccess(authActive func() bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString("authSubject") != "" {
			c.Next()
			return
		}
		if authActive() {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
			return
		}
		if !usageAuditLocalRequest(c.Request) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code": ErrCodeAuthRequired, "error": "usage audit requires authentication or direct local loopback access",
			})
			return
		}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), usageAuditLocalKey{}, true))
		c.Next()
	}
}

func usageAuditLocalRequest(r *http.Request) bool {
	if r.Method != http.MethodPost || !IsLoopbackRemoteAddr(r.RemoteAddr) || !mailLocalAuthority(r.Host) {
		return false
	}
	var contentType string
	originSeen := false
	for name, values := range r.Header {
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "x-forwarded-") {
			return false
		}
		switch name {
		case "forwarded", "x-real-ip", "x-client-ip", "cf-connecting-ip", "true-client-ip", "via":
			return false
		case "content-type":
			if contentType != "" || len(values) != 1 || values[0] == "" {
				return false
			}
			contentType = values[0]
		case "origin":
			if originSeen || len(values) != 1 || !strings.HasPrefix(values[0], "http://") || !mailLocalAuthority(strings.TrimPrefix(values[0], "http://")) {
				return false
			}
			originSeen = true
		case "sec-fetch-site":
			for _, value := range values {
				if strings.Contains(strings.ToLower(value), "cross-site") {
					return false
				}
			}
		}
	}
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && media == "application/json"
}
