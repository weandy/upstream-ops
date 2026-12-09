package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/notify"
	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/gin-gonic/gin"
)

func setupNotificationsEmailTestRouter(t *testing.T) (*gin.Engine, *storage.Notifications, *crypto.Cipher) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := storage.Open(storage.DBConfig{Path: filepath.Join(t.TempDir(), "notify-email-api.db")})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	cipher, err := crypto.NewCipher("test-notify-email-secret")
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	notifies := storage.NewNotifications(db)
	r := gin.New()
	registerNotifications(r.Group("/api"), &Deps{
		DB:       db,
		Notifies: notifies,
		Cipher:   cipher,
	})
	return r, notifies, cipher
}

func TestNotificationEmailCreateListAndPartialUpdatePreservesPassword(t *testing.T) {
	r, notifies, cipher := setupNotificationsEmailTestRouter(t)

	// 1. Invalid email config is rejected on create with 400.
	badCreate := `{"name":"bad-mail","type":"email","config":"{\"host\":\"smtp.resend.com\",\"port\":0,\"from\":\"bad\",\"to\":[]}","enabled":true}`
	reqBad := httptest.NewRequest(http.MethodPost, "/api/notifications/channels", bytes.NewBufferString(badCreate))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("bad email create status = %d, want 400, body=%s", wBad.Code, wBad.Body.String())
	}

	// 2. Create valid Resend email channel with whitespace around host/from/to.
	createCfg, _ := json.Marshal(map[string]any{
		"host":     " smtp.resend.com ",
		"port":     465,
		"username": " resend ",
		"password": "re_test_password_value",
		"from":     " UpstreamOps <noreply@example.com> ",
		"to":       []string{" admin@example.com "},
		"use_tls":  false,
	})
	createBody, _ := json.Marshal(map[string]any{
		"name":    "resend-alert",
		"type":    "email",
		"config":  string(createCfg),
		"enabled": true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/notifications/channels", bytes.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("create status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "re_test_password_value") {
		t.Fatal("create response leaked SMTP password")
	}

	// 3. GET list returns safe email_config preview without password.
	reqList := httptest.NewRequest(http.MethodGet, "/api/notifications/channels", nil)
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("list status = %d, body=%s", wList.Code, wList.Body.String())
	}
	if strings.Contains(wList.Body.String(), "re_test_password_value") {
		t.Fatal("list response leaked SMTP password")
	}
	var listResp struct {
		Data []struct {
			ID          uint                       `json:"id"`
			EmailConfig *notify.EmailConfigPreview `json:"email_config"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.Data) != 1 || listResp.Data[0].EmailConfig == nil {
		t.Fatalf("expected 1 channel with email_config preview, got: %s", wList.Body.String())
	}
	ec := listResp.Data[0].EmailConfig
	if ec.Host != "smtp.resend.com" || ec.Port != 465 || ec.Username != "resend" || !ec.HasPassword || ec.UseTLS {
		t.Fatalf("unexpected email_config preview: %+v", ec)
	}
	channelID := listResp.Data[0].ID

	// 4. Edit channel: flip use_tls=true & update recipient while leaving password empty -> preserves password!
	updateCfg, _ := json.Marshal(map[string]any{
		"host":     "smtp.resend.com",
		"port":     465,
		"username": "resend",
		"password": "",
		"from":     "UpstreamOps <noreply@example.com>",
		"to":       []string{"admin@example.com", "ops@example.com"},
		"use_tls":  true,
	})
	updateBody, _ := json.Marshal(map[string]any{
		"name":    "resend-alert",
		"type":    "email",
		"config":  string(updateCfg),
		"enabled": true,
	})
	reqUpd := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/notifications/channels/%d", channelID), bytes.NewReader(updateBody))
	reqUpd.Header.Set("Content-Type", "application/json")
	wUpd := httptest.NewRecorder()
	r.ServeHTTP(wUpd, reqUpd)
	if wUpd.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200, body=%s", wUpd.Code, wUpd.Body.String())
	}

	stored, err := notifies.FindChannel(channelID)
	if err != nil {
		t.Fatalf("find channel: %v", err)
	}
	plainCfg, err := cipher.Decrypt(stored.ConfigCipher)
	if err != nil {
		t.Fatalf("decrypt stored config: %v", err)
	}
	var parsed map[string]any
	_ = json.Unmarshal([]byte(plainCfg), &parsed)
	if parsed["password"] != "re_test_password_value" {
		t.Fatalf("expected password preserved on same-host edit, got: %v", parsed["password"] != "")
	}
	if parsed["use_tls"] != true {
		t.Fatalf("expected use_tls=true after update, got: %v", parsed["use_tls"])
	}

	// 5. Edit channel with different host and empty password -> must NOT carry old password to new host.
	otherHostCfg, _ := json.Marshal(map[string]any{
		"host":     "smtp.other.example.com",
		"port":     465,
		"username": "resend",
		"password": "",
		"from":     "noreply@example.com",
		"to":       []string{"ops@example.com"},
		"use_tls":  true,
	})
	otherBody, _ := json.Marshal(map[string]any{
		"name":    "resend-alert",
		"type":    "email",
		"config":  string(otherHostCfg),
		"enabled": true,
	})
	reqOther := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/notifications/channels/%d", channelID), bytes.NewReader(otherBody))
	reqOther.Header.Set("Content-Type", "application/json")
	wOther := httptest.NewRecorder()
	r.ServeHTTP(wOther, reqOther)
	if wOther.Code != http.StatusOK {
		t.Fatalf("other-host update status = %d, body=%s", wOther.Code, wOther.Body.String())
	}
	storedAfter, _ := notifies.FindChannel(channelID)
	plainAfter, _ := cipher.Decrypt(storedAfter.ConfigCipher)
	var parsedAfter map[string]any
	_ = json.Unmarshal([]byte(plainAfter), &parsedAfter)
	if parsedAfter["password"] != "" {
		t.Fatal("password leaked to different SMTP host on update")
	}
}
