package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/gateway/protocol"
	"github.com/gin-gonic/gin"
)

func TestSSEEventHasPayloadStrict(t *testing.T) {
	rt := &Runtime{Service: &Service{}}
	if rt.sseEventHasPayload([]string{": ping", ""}) {
		t.Fatalf("comment-only event should not have payload")
	}
	if rt.sseEventHasPayload([]string{`{"error":{"message":"quota exhausted"}}`}) {
		t.Fatalf("raw JSON non-SSE line should not be treated as SSE payload")
	}
	if !rt.sseEventHasPayload([]string{`data: {"id":"1"}`}) {
		t.Fatalf("data line should have payload")
	}
}

func TestSSEBodyHasData(t *testing.T) {
	if sseBodyHasData([]byte("")) {
		t.Fatalf("empty body should have no data")
	}
	if sseBodyHasData([]byte(": ping\n\ndata: [DONE]\n\n")) {
		t.Fatalf("comment and DONE only should have no data")
	}
	if sseBodyHasData([]byte(`{"error":"bad"}`)) {
		t.Fatalf("non-SSE JSON should have no data")
	}
	if !sseBodyHasData([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n")) {
		t.Fatalf("valid SSE body should have data")
	}
}

func TestForwardStreamRejectsEmptyAndJSONErrorBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name         string
		body         string
		wantContains string
	}{
		{name: "empty 200 stream", body: ""},
		{name: "comment only 200 stream", body: ": keepalive\n\n"},
		{name: "200 json error body", body: `{"error":{"message":"quota exhausted"}}`, wantContains: "quota exhausted"},
	}

	for _, tc := range cases {
		t.Run("incremental/"+tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-4o","stream":true}`)))

			headers := http.Header{"Content-Type": []string{"text/event-stream"}}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     headers,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}

			rt := &Runtime{Service: &Service{}}
			res := rt.forwardStreamIncremental(
				context.Background(),
				context.Background(),
				func() {},
				c,
				resp,
				time.Now(),
				5*time.Second,
				protocol.KindOpenAIChat,
				protocol.KindOpenAIChat,
				"gpt-4o",
				false,
				headers,
				http.StatusOK,
			)
			if res.Committed {
				t.Fatalf("expected uncommitted result so caller can failover")
			}
			if !errors.Is(res.Err, errEmptyUpstreamStream) {
				t.Fatalf("Err = %v, want errEmptyUpstreamStream", res.Err)
			}
			if tc.wantContains != "" && !strings.Contains(res.Err.Error(), tc.wantContains) {
				t.Fatalf("Err = %q, want to contain %q", res.Err.Error(), tc.wantContains)
			}
		})

		t.Run("buffered/"+tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-4o","stream":true}`)))

			headers := http.Header{"Content-Type": []string{"text/event-stream"}}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     headers,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}

			rt := &Runtime{Service: &Service{}}
			res := rt.forwardStreamBufferedWithToolBridge(
				c,
				resp,
				time.Now(),
				5*time.Second,
				protocol.KindOpenAIChat,
				protocol.KindOpenAIChat,
				"gpt-4o",
				false,
				headers,
				http.StatusOK,
				protocol.ResponsesToolBridge{},
			)
			if res.Committed {
				t.Fatalf("expected uncommitted buffered result so caller can failover")
			}
			if !errors.Is(res.Err, errEmptyUpstreamStream) {
				t.Fatalf("buffered Err = %v, want errEmptyUpstreamStream", res.Err)
			}
			if tc.wantContains != "" && !strings.Contains(res.Err.Error(), tc.wantContains) {
				t.Fatalf("buffered Err = %q, want to contain %q", res.Err.Error(), tc.wantContains)
			}
		})
	}
}
