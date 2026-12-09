package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

func TestDispatcherClaimsCooldownOnlyWithMatchingSubscribers(t *testing.T) {
	db, repo, cipher := openNotifyTestDB(t)
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	raw, _ := json.Marshal(webhookConfig{URL: target.URL})
	encrypted, err := cipher.Encrypt(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	ch := &storage.NotificationChannel{
		Name: "fixture", Type: storage.NotifyWebhook, ConfigCipher: encrypted, Enabled: true,
		Subscriptions: `[{"channel_ids":[2]}]`,
	}
	if err := repo.CreateChannel(ch); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(repo, cipher, nil, Policy{BalanceLowCooldown: time.Minute})
	ctx := context.Background()
	msg := Message{Event: storage.EventBalanceLow, ChannelID: 1, Subject: "fixture subject"}
	if err := d.Dispatch(ctx, msg); err != nil {
		t.Fatal(err)
	}
	ch.Subscriptions = "invalid fixture"
	if err := repo.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	if err := d.Dispatch(ctx, msg); err == nil || !strings.Contains(err.Error(), "invalid subscriptions") {
		t.Fatalf("corrupt subscriptions error = %v", err)
	}
	batch := RateNotificationBatch{Added: []ChannelRateChange{{ChannelID: 1, Change: RateChange{GroupName: "fixture"}}}}
	if err := d.DispatchRateNotificationBatch(ctx, batch); err == nil || !strings.Contains(err.Error(), "invalid subscriptions") {
		t.Fatalf("corrupt batch subscriptions error = %v", err)
	}
	var claims int64
	if err := db.Model(&storage.NotificationCooldown{}).Count(&claims).Error; err != nil || claims != 0 || hits.Load() != 0 {
		t.Fatalf("non-matching subscriber affected delivery: claims=%d, hits=%d, err=%v", claims, hits.Load(), err)
	}
	ch.Subscriptions = `[{"channel_ids":[1]}]`
	if err := repo.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := d.Dispatch(cancelled, msg); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled dispatch returned %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := d.Dispatch(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("got %d deliveries for two matching notifications within the cooldown", hits.Load())
	}
}

func TestDispatcherTestSendLogsConfigErrorAndDirectDoesNot(t *testing.T) {
	_, repo, cipher := openNotifyTestDB(t)
	raw, err := cipher.Encrypt(`{"url":"invalid fixture"}`)
	if err != nil {
		t.Fatal(err)
	}
	ch := &storage.NotificationChannel{
		Name: "fixture", Type: storage.NotifyWebhook, Enabled: true, ConfigCipher: raw,
	}
	if err = repo.CreateChannel(ch); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(repo, cipher, nil, Policy{NotificationPrefix: "[fixture] "})
	ctx := context.Background()
	if err := d.Send(ctx, ch, Message{Subject: "test subject"}); err == nil {
		t.Fatal("test send accepted an invalid webhook")
	}
	if err := d.SendDirect(ctx, ch.ID, "private direct", ""); err == nil {
		t.Fatal("direct send accepted an invalid webhook")
	}
	logs, err := repo.ListLogs(10)
	if err != nil || len(logs) != 1 || logs[0].Success || logs[0].Subject != "[fixture] test subject" || logs[0].ErrorMessage == "" {
		t.Fatalf("unexpected notification log: %v, %v", logs, err)
	}
}
