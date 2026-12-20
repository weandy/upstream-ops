package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/embed"
	"github.com/bejix/upstream-ops/backend/intelligence"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

func TestIntelligenceSharedConnectionsHTTP(t *testing.T) {
	db, err := storage.Open(storage.DBConfig{Driver: storage.DBDriverSQLite, Path: filepath.Join(t.TempDir(), "connections.db")})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.NewCipher("connection-http-test-secret-32-bytes!")
	if err != nil {
		t.Fatal(err)
	}
	svc := intelligence.NewService(db, cipher, nil, apiStubLLM{}, nil)
	defer svc.Stop()
	public := embed.NewService(db, svc)
	svc.SetOnPublicDataChanged(public.InvalidateSnapshots)
	if _, err := public.CreateSite(embed.SiteInput{Slug: "shared", Title: "监测", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	Register(router, &Deps{DB: db, Cipher: cipher, Intelligence: svc, Embed: public})
	secrets := []string{"first-secret-value", "second-secret-value", "private-header", "api_key_cipher", `"api_key":`}
	request := func(method, path, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		raw := rec.Body.String()
		for _, secret := range secrets {
			if secret != "" && strings.Contains(raw, secret) {
				t.Fatalf("%s 返回了敏感字段", path)
			}
		}
		if rec.Code != status {
			t.Fatalf("%s %s 状态码 %d，期望 %d", method, path, rec.Code, status)
		}
		return raw
	}
	const connections = "intelligence/connections"
	const targets = "intelligence/targets"
	create := request("POST", connections, `{"name":"共享站","base_url":"https://site.example.com","api_key":"first-secret-value","extra_headers_json":"{\"Authorization\":\"private-header\"}"}`, 201)
	c, err := svc.Connections.FindByID(1)
	if err != nil || c.APIKeyCipher == "" || strings.Contains(create, c.APIKeyCipher) {
		t.Fatal("连接未正确加密或回显了密文")
	}
	secrets = append(secrets, c.APIKeyCipher)
	request("POST", connections+"/models", `{"connection_id":1}`, 200)
	payload := `{"models":["a","b","c","d","e"],"detectors":[{"detector_key":"liveness","enabled":true,"embed_visible":true}],"recharge_rate_mode":"manual","recharge_rate":6,"idempotency_key":"one"}`
	for range 2 {
		raw := request("POST", connections+"/1/targets", payload, 201)
		var res struct {
			Data []storage.ProbeTarget `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &res); err != nil || len(res.Data) != 5 || res.Data[0].ConnectionName != "共享站" || res.Data[0].EmbedVisible {
			t.Fatalf("批量响应异常：%v", err)
		}
	}
	request("DELETE", connections+"/1", "", 409)
	if !strings.Contains(request("GET", connections, "", 200), `"target_count":5`) {
		t.Fatal("引用数量有误")
	}
	request("PUT", connections+"/1", `{"name":"新站点","base_url":"https://updated.example.com","api_key":"second-secret-value"}`, 200)
	c, err = svc.Connections.FindByID(1)
	if err != nil || c.ExtraHeadersJSON == "" {
		t.Fatal("未保留原请求头")
	}
	secrets = append(secrets, c.APIKeyCipher)
	request("PUT", targets+"/1", `{"name":"公开目标","base_url":"https://ignored.example.com","api_key":"first-secret-value","enabled":true,"embed_visible":true,"recharge_rate_mode":"manual","recharge_rate":7,"tags":["测试"]}`, 200)
	for _, path := range []string{targets, targets + "/1", targets + "/1/overview", "intelligence/overviews", "intelligence/compare"} {
		raw := request("GET", path, "", 200)
		if !strings.Contains(raw, `"connection_name":"新站点"`) || !strings.Contains(raw, c.BaseURL) || !strings.Contains(raw, c.APIKeyHint) {
			t.Fatalf("%s 缺少有效连接信息", path)
		}
	}
	raw := request("GET", "public/status?site=shared", "", 200)
	if !strings.Contains(raw, "公开目标") || strings.Contains(raw, "connection_name") || strings.Contains(raw, c.BaseURL) || strings.Contains(raw, c.APIKeyHint) {
		t.Fatal("公开摘要不符合预期")
	}
	for i := 1; i <= 5; i++ {
		request("POST", fmt.Sprintf("%s/%d/detach-connection", targets, i), "", 200)
	}
	request("DELETE", connections+"/1", "", 200)
	request("GET", targets+"/1/models", "", 200)
	request("POST", connections+"/extract", `{"name":"重新提取","target_ids":[1,2]}`, 201)
	target, err := svc.GetTarget(1)
	if err != nil || target.ConnectionID == nil || target.APIKeyCipher != c.APIKeyCipher || !target.EmbedVisible || target.RechargeRate != 7 || len(target.Tags) != 1 {
		t.Fatalf("提取影响了原目标：%v", err)
	}
	request("GET", targets+"/2/models", "", 200)
}
