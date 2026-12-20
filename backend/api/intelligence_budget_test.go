package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/gateway"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

type probePrice struct{}

func (probePrice) Resolve(string) gateway.ModelPricing {
	return gateway.ModelPricing{OutputPricePerToken: 1e-6}
}

func TestBudgetHTTPPreflight(t *testing.T) {
	cipher, _ := crypto.NewCipher("api-test-secret-32-bytes-minimum!")
	svc := intelligence.NewService(openTestDB(t), cipher, nil, apiStubLLM{}, nil)
	svc.SetPricingCatalog(probePrice{})
	target, err := svc.CreateTarget(intelligence.TargetInput{Name: "预算测试", BaseURL: "https://portal.example.com", APIKey: "test-only", SourceKind: storage.ProbeSourceDirect, RechargeRateMode: storage.RechargeRateManual, RechargeRate: 1})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	registerIntelligence(r.Group("/api"), &Deps{Intelligence: svc})
	request := func(method, path, body string, status int, expected ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/intelligence"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("接口 %s 状态 %d 响应 %s", path, w.Code, w.Body.String())
		}
		for _, field := range expected {
			if !strings.Contains(w.Body.String(), field) {
				t.Fatalf("接口 %s 缺少 %s，响应 %s", path, field, w.Body.String())
			}
		}
	}
	request(http.MethodGet, "/budget/settings", "", 200, `"mode":"off"`)
	request(http.MethodPut, "/budget/settings", `{"mode":"enforce","timezone":"Asia/Shanghai","daily_limit_usd":0.000001}`, 200, `"mode":"enforce"`)
	prefix := fmt.Sprintf("/targets/%d", target.ID)
	request(http.MethodPost, prefix+"/estimate", `{"model_name":"test"}`, 200, `"charged_cost_usd":0.001024`)
	request(http.MethodPost, prefix+"/run", `{"async":true,"detector_key":"candy","model_name":"test"}`, 422, `"code":"budget_exceeded"`)
	request(http.MethodPost, prefix+"/liveness", `{"model_name":"test"}`, 422, `"scope":"global_daily"`)
	request(http.MethodGet, "/cost/summary?days=7", "", 200, `"calls":0`, `"today":`, `"period":`, `"targets":[]`, `"last_24h":`, `"total":`, `"target_totals":[]`)
}
