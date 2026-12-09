package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type notifyRoundTripFunc func(*http.Request) (*http.Response, error)

func (f notifyRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixtureNotifyTransport(t *testing.T, client *http.Client, status int, body string, inspect func(*http.Request)) {
	t.Helper()
	if client.Timeout != 30*time.Second {
		t.Fatalf("HTTP timeout = %v", client.Timeout)
	}
	client.Transport = notifyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if inspect != nil {
			inspect(r)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
}

func TestTelegramHTMLAndResponse(t *testing.T) {
	n, err := newTelegram(`{"bot_token":" 123:test_token ","chat_id":" -456 "}`)
	if err != nil {
		t.Fatal(err)
	}
	msg := Message{Subject: "_*[<title>]", Body: "body_` & <tag>"}
	fixtureNotifyTransport(t, n.http.GetClient(), 200, `{"ok":true}`, func(r *http.Request) {
		var got map[string]string
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if r.URL.Host != "api.telegram.org" || r.URL.Path != "/bot123:test_token/sendMessage" ||
			got["parse_mode"] != "HTML" || got["chat_id"] != "-456" ||
			got["text"] != "<b>_*[&lt;title&gt;]</b>\nbody_` &amp; &lt;tag&gt;" {
			t.Fatalf("unexpected Telegram request: %v", got)
		}
	})
	if err := n.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{200, 400} {
		fixtureNotifyTransport(t, n.http.GetClient(), status, `{"ok":false,"description":"invalid chat for 123:test_token"}`, nil)
		if err := n.Send(context.Background(), msg); err == nil || !strings.Contains(err.Error(), "invalid chat") || strings.Contains(err.Error(), "test_token") {
			t.Fatalf("invalid response error: %v", err)
		}
	}
	if _, err := newTelegram(`{"bot_token":"bad/token?x=1","chat_id":"-456"}`); err == nil {
		t.Fatal("accepted unsafe Bot API path")
	}
}

func TestWecomChecksResponseCode(t *testing.T) {
	n, err := newWecom(`{"webhook_url":" http://fixture.example/hook?key=fixture-access "}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ body, want string }{
		{`{"errcode":0,"errmsg":"ok"}`, ""},
		{`{"errcode":400,"errmsg":"bad credential fixture-access"}`, "bad credential"},
		{`{"errmsg":"missing code"}`, "invalid response"},
	} {
		fixtureNotifyTransport(t, n.http.GetClient(), 200, tc.body, nil)
		err := n.Send(context.Background(), Message{Subject: "test"})
		checkNotifyFixtureError(t, err, tc.want, "fixture-access")
	}
}

func TestDingTalkSignatureAndResponse(t *testing.T) {
	for _, suffix := range []string{"", "?access_token=fixture-access&timestamp=old&sign=old"} {
		n, err := newDingTalk(fmt.Sprintf(`{"webhook_url":"https://fixture.example/hook%s","secret":" signing-fixture "}`, suffix))
		if err != nil {
			t.Fatal(err)
		}
		fixtureNotifyTransport(t, n.http.GetClient(), 200, `{"errcode":310000,"errmsg":"wrong signature"}`, func(r *http.Request) {
			query := r.URL.Query()
			if r.URL.Path != "/hook" || len(query["timestamp"]) != 1 || query.Get("timestamp") == "old" || len(query["sign"]) != 1 {
				t.Fatalf("incorrect signing URL: %s", r.URL.Path)
			}
			mac := hmac.New(sha256.New, []byte("signing-fixture"))
			mac.Write([]byte(query.Get("timestamp") + "\nsigning-fixture"))
			if query.Get("sign") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) ||
				(suffix != "" && query.Get("access_token") != "fixture-access") {
				t.Fatal("query parameters lost or invalid signature")
			}
		})
		checkNotifyFixtureError(t, n.Send(context.Background(), Message{Subject: "test"}), "wrong signature", "fixture-access")
		fixtureNotifyTransport(t, n.http.GetClient(), 200, `{"errcode":0}`, nil)
		checkNotifyFixtureError(t, n.Send(context.Background(), Message{Subject: "test"}), "", "")
	}
}

func TestFeishuV2SignatureAndResponses(t *testing.T) {
	if got := feishuSignature("1700000000", "fixture-secret"); got != "eSSBpPPdWfBl7avPl9BWSBfQOnLGZ91Xn8G5oZis0sc=" {
		t.Fatalf("signature = %q", got)
	}
	n, err := newFeishu(`{"webhook_url":"https://fixture.example/hook/path-fixture","secret":"fixture-secret"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ body, want string }{
		{`{"code":0}`, ""},
		{`{"StatusCode":0,"StatusMessage":"success"}`, ""},
		{`{"code":14,"msg":"invalid signature fixture-secret"}`, "invalid signature"},
		{`{"code":0,"StatusCode":3,"StatusMessage":"invalid endpoint"}`, "invalid endpoint"},
		{`{}`, "invalid response"},
	} {
		fixtureNotifyTransport(t, n.http.GetClient(), 200, tc.body, func(r *http.Request) {
			var got struct{ Timestamp, Sign string }
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Timestamp == "" ||
				got.Sign != feishuSignature(got.Timestamp, "fixture-secret") {
				t.Fatal("invalid Feishu signing payload")
			}
		})
		checkNotifyFixtureError(t, n.Send(context.Background(), Message{Subject: "test"}), tc.want, "fixture-secret")
	}
}

func TestWebhookGETResponseAndTransport(t *testing.T) {
	n, err := newWebhook(`{"url":" https://user:fixture-pass@fixture.example/path-fixture?key=fixture-query ","method":" get ","headers":{"authorization":"Bearer fixture-header"}}`)
	if err != nil {
		t.Fatal(err)
	}
	echo := "request rejected fixture-pass path-fixture fixture-query fixture-header\r\n" + strings.Repeat("界", 300) + "never-shown"
	fixtureNotifyTransport(t, n.http.GetClient(), 403, echo, func(r *http.Request) {
		if r.Method != http.MethodGet || (r.Body != nil && r.Body != http.NoBody) || r.Header.Get("Authorization") != "Bearer fixture-header" {
			t.Fatal("GET should send headers and no body")
		}
	})
	err = n.Send(context.Background(), Message{Body: "not sent"})
	checkNotifyFixtureError(t, err, "HTTP 403: request rejected", "fixture")
	if strings.ContainsAny(err.Error(), "\r\n") || strings.Contains(err.Error(), "never-shown") || !strings.HasSuffix(err.Error(), "…") {
		t.Fatalf("unsafe response excerpt: %q", err)
	}
	n.http.GetClient().Transport = notifyRoundTripFunc(func(*http.Request) (*http.Response, error) { return nil, os.ErrDeadlineExceeded })
	err = n.Send(context.Background(), Message{Body: "test"})
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "fixture") {
		t.Fatalf("invalid timeout diagnostic: %v", err)
	}
}

func TestWebhookRedirectDoesNotForwardHeaders(t *testing.T) {
	n, err := newWebhook(`{"url":"https://fixture.example/path","headers":{"Authorization":"Bearer fixture-header"}}`)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	n.http.GetClient().Transport = notifyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect,
			Header:     http.Header{"Location": {"https://another.example/target"}},
			Body:       io.NopCloser(strings.NewReader("redirect rejected")),
		}, nil
	})
	checkNotifyFixtureError(t, n.Send(context.Background(), Message{Subject: "test"}), "HTTP 307", "fixture-header")
	if calls != 1 {
		t.Fatalf("requests = %d, want one", calls)
	}
}

func TestServerChan3UIDAndResponse(t *testing.T) {
	if _, err := newServerChan3(`{"uid":"other.example","sendkey":"fixture"}`); err == nil {
		t.Fatal("accepted unsafe host label")
	}
	n, err := newServerChan3(`{"uid":" test-42 ","sendkey":" key/fixture "}`)
	if err != nil {
		t.Fatal(err)
	}
	fixtureNotifyTransport(t, n.http.GetClient(), 200, `{"code":2,"message":"bad key key/fixture"}`, func(r *http.Request) {
		if err := r.ParseForm(); err != nil || r.URL.Host != "test-42.push.ft07.com" ||
			r.URL.EscapedPath() != "/send/key%2Ffixture.send" || r.Form.Get("title") != "test" {
			t.Fatal("unexpected Server酱 request")
		}
	})
	checkNotifyFixtureError(t, n.Send(context.Background(), Message{Subject: "test"}), "bad key", "key/fixture")
	fixtureNotifyTransport(t, n.http.GetClient(), 200, `{"code":0}`, nil)
	checkNotifyFixtureError(t, n.Send(context.Background(), Message{Subject: "test"}), "", "")
}

func checkNotifyFixtureError(t *testing.T, err error, want, secret string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), want) || (secret != "" && strings.Contains(err.Error(), secret)) {
		t.Fatalf("error = %v, want %q with credentials omitted", err, want)
	}
}
