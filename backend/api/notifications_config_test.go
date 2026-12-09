package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bejix/upstream-ops/backend/storage"
)

func TestNotificationConfigPreviewsAndPartialEdits(t *testing.T) {
	cases := []struct {
		kind         storage.NotificationChannelType
		create       string
		preview      string
		edit         string
		editFields   string
		changeTarget string
		targetFields string
		invalid      string
	}{
		{storage.NotifyTelegram,
			`{"bot_token":"123:fixture_secret","chat_id":"-10"}`, `{"chat_id":"-10","has_bot_token":true}`,
			`{"chat_id":"-20","bot_token":""}`, `{"chat_id":"-20","bot_token":"123:fixture_secret"}`,
			"", "", `{"bot_token":"bad/token"}`},
		{storage.NotifyWebhook,
			`{"url":"https://fixture_user:fixture_pass@webhook.example/hook/fixture_path?key=fixture_query","headers":{"authorization":"Bearer fixture_header","x-custom":"fixture_value"}}`,
			`{"url_host":"webhook.example","has_url":true,"method":"POST","has_headers":true,"header_keys":["Authorization","X-Custom"]}`,
			`{"method":"get","url":"","headers":null}`,
			`{"method":"GET","url":"https://fixture_user:fixture_pass@webhook.example/hook/fixture_path?key=fixture_query","headers":{"Authorization":"Bearer fixture_header","X-Custom":"fixture_value"}}`,
			`{"URL":"https://webhook.example/other?key=fixture_new"}`, `{"headers":null,"method":"GET"}`, `{"method":"CONNECT"}`},
		{storage.NotifyWecom,
			`{"webhook_url":"https://wecom.example/hook?key=fixture_query"}`, `{"has_webhook_url":true,"webhook_host":"wecom.example","has_secret":false}`,
			`{"webhook_url":""}`, `{"webhook_url":"https://wecom.example/hook?key=fixture_query"}`,
			`{"webhook_url":"https://other.example/hook?key=fixture_new"}`, `{"webhook_url":"https://other.example/hook?key=fixture_new"}`, `{"webhook_url":"ftp://wecom.example/hook"}`},
		{storage.NotifyDingTalk,
			`{"webhook_url":"https://ding.example/hook?key=fixture_query","secret":"fixture_secret"}`, `{"has_webhook_url":true,"webhook_host":"ding.example","has_secret":true}`,
			`{"secret":"fixture_new"}`, `{"webhook_url":"https://ding.example/hook?key=fixture_query","secret":"fixture_new"}`,
			`{"webhook_url":"https://ding.example/other?key=fixture_other"}`, `{"secret":null}`, `{"secret":"invalid\nsecret"}`},
		{storage.NotifyFeishu,
			`{"webhook_url":"https://fei.example/hook/fixture_path","secret":"fixture_secret"}`, `{"has_webhook_url":true,"webhook_host":"fei.example","has_secret":true}`,
			`{"webhook_url":"","secret":""}`, `{"webhook_url":"https://fei.example/hook/fixture_path","secret":"fixture_secret"}`,
			`{"webhook_url":"https://fei.example/hook/fixture_new","secret":" "}`, `{"secret":null}`, `{"webhook_url":"https://"}`},
		{storage.NotifyServerChan3,
			`{"uid":"fixture42","sendkey":"fixture_secret"}`, `{"uid":"fixture42","has_sendkey":true}`,
			`{"uid":"FIXTURE42","sendkey":""}`, `{"uid":"FIXTURE42","sendkey":"fixture_secret"}`,
			`{"uid":"other42"}`, "", `{"uid":"evil.example","sendkey":"fixture_new"}`},
		{storage.NotifyEmail,
			`{"host":"smtp.example","port":465,"username":"sender","password":"fixture_secret","from":"a@example.com","to":["b@example.com"],"use_tls":true}`,
			`{"host":"smtp.example","port":465,"username":"sender","from":"a@example.com","to":["b@example.com"],"use_tls":true,"has_password":true}`,
			`{"port":587,"to":["c@example.com"],"use_tls":false}`, `{"password":"fixture_secret","port":587,"host":"smtp.example","username":"sender","use_tls":false,"to":["c@example.com"]}`,
			`{"username":"different"}`, `{"password":"","username":"different"}`, `{"port":65536}`},
	}
	r, repo, cipher := setupNotificationsEmailTestRouter(t)
	root := "/api/notifications/channels"
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			send := func(method, path, cfg string, kind storage.NotificationChannelType, want int) *httptest.ResponseRecorder {
				t.Helper()
				var body []byte
				if method != http.MethodGet {
					body, _ = json.Marshal(map[string]any{"name": "fixture " + string(tc.kind), "type": kind, "config": cfg, "enabled": true})
				}
				req := httptest.NewRequest(method, path, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("%s %s status = %d, want %d, response=%s", method, path, w.Code, want, w.Body)
				}
				for _, marker := range []string{"fixture_secret", "fixture_query", "fixture_path", "fixture_pass", "fixture_user", "fixture_header", "fixture_value", "fixture_new", "fixture_other", "config_cipher"} {
					if strings.Contains(w.Body.String(), marker) {
						t.Fatalf("%s response contains a protected config value", method)
					}
				}
				return w
			}
			type channel struct {
				ID      uint            `json:"id"`
				Preview json.RawMessage `json:"config_preview"`
				Email   json.RawMessage `json:"email_config"`
			}
			var created struct{ Data channel }
			out := send(http.MethodPost, root, tc.create, tc.kind, http.StatusOK)
			if err := json.Unmarshal(out.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			assertNotificationFields(t, created.Data.Preview, tc.preview, true)
			if tc.kind == storage.NotifyEmail && !bytes.Equal(created.Data.Preview, created.Data.Email) {
				t.Fatal("email_config differs from config_preview")
			}
			var listed struct{ Data []channel }
			out = send(http.MethodGet, root, "", tc.kind, http.StatusOK)
			if err := json.Unmarshal(out.Body.Bytes(), &listed); err != nil || len(listed.Data) == 0 {
				t.Fatalf("invalid list: %v", err)
			}
			assertNotificationFields(t, listed.Data[len(listed.Data)-1].Preview, tc.preview, true)

			id := created.Data.ID
			path := fmt.Sprintf("%s/%d", root, id)
			stored := func() []byte {
				t.Helper()
				ch, err := repo.FindChannel(id)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := cipher.Decrypt(ch.ConfigCipher)
				if err != nil {
					t.Fatal(err)
				}
				return []byte(cfg)
			}
			out = send(http.MethodPut, path, tc.edit, tc.kind, http.StatusOK)
			var edited struct{ Data channel }
			if err := json.Unmarshal(out.Body.Bytes(), &edited); err != nil || len(edited.Data.Preview) == 0 || string(edited.Data.Preview) == "null" {
				t.Fatal("PUT response omitted the preview", err)
			}
			assertNotificationFields(t, stored(), tc.editFields, false)
			send(http.MethodPut, path, tc.invalid, tc.kind, http.StatusBadRequest)
			assertNotificationFields(t, stored(), tc.editFields, false)
			if tc.changeTarget != "" {
				status := http.StatusOK
				if tc.targetFields == "" {
					status = http.StatusBadRequest
				}
				send(http.MethodPut, path, tc.changeTarget, tc.kind, status)
				if tc.targetFields != "" {
					assertNotificationFields(t, stored(), tc.targetFields, false)
				} else {
					assertNotificationFields(t, stored(), tc.editFields, false)
				}
			}
			other := storage.NotifyTelegram
			if other == tc.kind {
				other = storage.NotifyWebhook
			}
			send(http.MethodPut, path, "", other, http.StatusBadRequest)
		})
	}
}

func assertNotificationFields(t *testing.T, raw []byte, fields string, exact bool) {
	t.Helper()
	var got, want map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(fields), &want); err != nil {
		t.Fatal(err)
	}
	if exact && len(got) != len(want) {
		t.Fatalf("preview has %d fields, expected %d", len(got), len(want))
	}
	for key, value := range want {
		if !reflect.DeepEqual(got[key], value) {
			t.Errorf("incorrect value for %q", key)
		}
	}
}
