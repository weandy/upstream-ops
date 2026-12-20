package intelligence

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
)

func TestFetchRechargeRate(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		rate       float64
		field      string
	}{
		{"string", `{"data":{"payment_fx_rate_cny_per_usd":"6.7038","price":1}}`, 200, 6.7038, "payment_fx_rate_cny_per_usd"},
		{"priority", `{"data":{"price":1},"payment_fx_rate_cny_per_usd":7}`, 200, 7, "payment_fx_rate_cny_per_usd"},
		{"fallback", `{"payment_fx_rate_cny_per_usd":"NaN","price":6.7}`, 200, 6.7, "price"},
		{"nested", `{"data":{"price":"1"}}`, 200, 1, "price"},
		{"invalid", `{"payment_fx_rate_cny_per_usd":-1,"price":100}`, 200, 0, ""},
		{"missing", `{}`, 200, 0, ""},
		{"html", "<html>", 200, 0, ""},
		{"not found", `{"price":3}`, 404, 0, ""},
		{"oversized", strings.Repeat(" ", 256<<10) + `{"price":3}`, 200, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/api/status" || r.Method != http.MethodGet {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			result, err := FetchRechargeRate(context.Background(), server.URL+"/prefix/", "")
			if err != nil || result.Found != (tc.rate > 0) || result.Rate != tc.rate || result.SourceField != tc.field {
				t.Fatalf("got %+v, %v", result, err)
			}
		})
	}
}

func TestRechargeRateProxyAndRedirect(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "portal.example.com" {
			t.Errorf("unexpected redirect to %s", r.Host)
		}
		http.Redirect(w, r, "http://other.example.com", http.StatusFound)
	}))
	defer proxy.Close()
	got, err := FetchRechargeRate(context.Background(), "http://portal.example.com", proxy.URL)
	if err != nil || got.Found {
		t.Fatalf("redirect: %+v %v", got, err)
	}
	for _, raw := range []string{"", "ftp://portal.example.com", "http://user@portal.example.com", "http://169.254.169.254", "https://portal.example.com?x=1"} {
		if validateTargetBaseURL(raw) == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestTargetRateSaveAndSync(t *testing.T) {
	svc := NewService(openIntelTestDB(t), nil, nil, nil, nil)
	var hits, rate atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if rate.Load() == 0 {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"price":%d}`, rate.Load())
	}))
	defer server.Close()
	input := TargetInput{Name: "auto", BaseURL: server.URL, Enabled: true}
	target, err := svc.CreateTarget(input)
	if err != nil || target.RechargeRate != 1 || target.RechargeRateSyncedAt != nil {
		t.Fatalf("initial: %+v %v", target, err)
	}
	rate.Store(6)
	target, err = svc.UpdateTarget(target.ID, input)
	if err != nil || target.RechargeRate != 6 || target.RechargeRateSyncedAt == nil {
		t.Fatalf("update: %+v %v", target, err)
	}
	rate.Store(0)
	target, err = svc.UpdateTarget(target.ID, input)
	if err != nil || target.RechargeRate != 6 || target.RechargeRateSyncedAt == nil {
		t.Fatalf("retain: %+v %v", target, err)
	}
	input.Name = "second"
	second, err := svc.CreateTarget(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Name = "disabled"
	input.Enabled = false
	disabled, err := svc.CreateTarget(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Enabled = true
	hits.Store(0)
	rate.Store(7)
	input.Name = "manual"
	input.RechargeRateMode = storage.RechargeRateManual
	input.RechargeRate = 2.2
	manual, err := svc.CreateTarget(input)
	if err != nil || hits.Load() != 0 {
		t.Fatalf("manual: %v hits=%d", err, hits.Load())
	}
	svc.syncRechargeRates(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("expected one request, got %d", hits.Load())
	}
	for id, want := range map[uint]float64{target.ID: 7, second.ID: 7, disabled.ID: 1, manual.ID: 2.2} {
		saved, err := svc.GetTarget(id)
		if err != nil || saved.RechargeRate != want {
			t.Fatalf("target %d: %+v %v", id, saved, err)
		}
	}
	before, err := svc.GetTarget(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc.syncRechargeRates(context.Background())
	after, err := svc.GetTarget(second.ID)
	if err != nil || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatal("unchanged rate was rewritten")
	}
	input.RechargeRate = 7
	if _, err := svc.UpdateTarget(second.ID, input); err != nil {
		t.Fatal(err)
	}
	if err := svc.Targets.SyncRechargeRate(*before, 8, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	saved, err := svc.GetTarget(second.ID)
	if err != nil || saved.RechargeRate != 7 || saved.RechargeRateMode != "manual" {
		t.Fatalf("stale sync: %+v %v", saved, err)
	}
	input.RechargeRate = 0
	if _, err := svc.UpdateTarget(second.ID, input); err == nil {
		t.Fatal("invalid manual rate accepted")
	}
	input.RechargeRateMode = "unknown"
	if _, err := svc.UpdateTarget(second.ID, input); err == nil {
		t.Fatal("invalid mode accepted")
	}
}
