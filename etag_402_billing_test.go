package oilpriceapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestETag304Caching(t *testing.T) {
	var hits int32
	var sawIfNoneMatch int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.Header.Get("If-None-Match") == `"etag-brent-v1"` {
			atomic.AddInt32(&sawIfNoneMatch, 1)
			w.Header().Set("ETag", `"etag-brent-v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"etag-brent-v1"`)
		_ = json.NewEncoder(w).Encode(PricesResponse{
			Status: "success",
			Data: PriceData{
				Prices: []Price{{
					Code:      "BRENT_CRUDE_USD",
					Price:     76.12,
					Currency:  "USD",
					Unit:      "barrel",
					UpdatedAt: "2026-12-24T01:00:00Z",
				}},
			},
		})
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))

	// First request: 200 OK, stores ETag.
	p1, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD"))
	if err != nil {
		t.Fatalf("first request failed: %v", err)
	}
	if p1.Data.Prices[0].Price != 76.12 {
		t.Fatalf("unexpected price %v", p1.Data.Prices[0].Price)
	}

	// Second request: sends If-None-Match, gets 304, replays cached body as 200.
	p2, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD"))
	if err != nil {
		t.Fatalf("second request (304 replay) failed: %v", err)
	}
	if p2.Data.Prices[0].Price != 76.12 {
		t.Fatalf("unexpected replayed price %v", p2.Data.Prices[0].Price)
	}
	if got := atomic.LoadInt32(&sawIfNoneMatch); got != 1 {
		t.Fatalf("expected 1 conditional If-None-Match request, got %d", got)
	}

	stats := client.ETagCacheStats()
	if stats.Entries != 1 || stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("unexpected cache stats: %+v", stats)
	}

	// ClearETagCache forces a fresh fetch without If-None-Match.
	client.ClearETagCache()
	if _, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD")); err != nil {
		t.Fatalf("request after clear failed: %v", err)
	}
	if got := atomic.LoadInt32(&sawIfNoneMatch); got != 1 {
		t.Fatalf("expected If-None-Match count unchanged after clear, got %d", got)
	}
}

func TestETagCacheOptOutAndBoundedEviction(t *testing.T) {
	t.Run("opt out disables ETag caching", func(t *testing.T) {
		var sawCond int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("If-None-Match") != "" {
				atomic.AddInt32(&sawCond, 1)
			}
			w.Header().Set("ETag", `"etag-1"`)
			_ = json.NewEncoder(w).Encode(PricesResponse{
				Status: "success",
				Data:   PriceData{Prices: []Price{{Code: "WTI_USD", Price: 70.0, Currency: "USD", Unit: "barrel"}}},
			})
		}))
		defer server.Close()

		client := NewClient("test-key", WithBaseURL(server.URL), WithETagCache(false))
		for i := 0; i < 2; i++ {
			if _, err := client.GetLatestPrices(context.Background(), WithCommodity("WTI_USD")); err != nil {
				t.Fatalf("request %d failed: %v", i, err)
			}
		}
		if got := atomic.LoadInt32(&sawCond); got != 0 {
			t.Fatalf("expected 0 If-None-Match headers when opted out, got %d", got)
		}
	})

	t.Run("bounded size evicts oldest entries cleanly and is concurrency-safe", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code := r.URL.Query().Get("by_code")
			etag := fmt.Sprintf(`"etag-%s"`, code)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			_ = json.NewEncoder(w).Encode(PricesResponse{
				Status: "success",
				Data:   PriceData{Prices: []Price{{Code: code, Price: 71.0, Currency: "USD", Unit: "barrel"}}},
			})
		}))
		defer server.Close()

		client := NewClient("test-key", WithBaseURL(server.URL), WithETagCacheMaxEntries(2))
		for _, code := range []string{"A", "B", "C"} {
			if _, err := client.GetLatestPrices(context.Background(), WithCommodity(code)); err != nil {
				t.Fatalf("fetch %s failed: %v", code, err)
			}
		}
		if stats := client.ETagCacheStats(); stats.Entries != 2 {
			t.Fatalf("expected cache bounded to 2 entries, got %d", stats.Entries)
		}

		// Concurrent GETs under -race.
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				code := fmt.Sprintf("CODE_%d", idx%4)
				if _, err := client.GetLatestPrices(context.Background(), WithCommodity(code)); err != nil {
					t.Errorf("concurrent GET %s failed: %v", code, err)
				}
			}(i)
		}
		wg.Wait()
		if stats := client.ETagCacheStats(); stats.Entries > 2 {
			t.Fatalf("expected cache entries <= 2 after concurrent access, got %d", stats.Entries)
		}
	})
}

func TestPaymentRequired402RecoveryURLs(t *testing.T) {
	t.Run("parses top-level 402 recovery URLs and includes them in Error()", func(t *testing.T) {
		body := `{
			"error": "Payment Required",
			"error_code": "PAYMENT_REQUIRED",
			"checkout_url": "https://checkout.stripe.com/c/pay/plan_123",
			"credit_pack_checkout_url": "https://checkout.stripe.com/c/pay/credits_456",
			"upgrade_url": "https://www.oilpriceapi.com/pricing?utm_source=api_402",
			"portal_url": "https://www.oilpriceapi.com/billing/portal"
		}`

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(HeaderBillingStatus, "payment_failed")
			w.Header().Set(HeaderBillingAction, "https://www.oilpriceapi.com/billing/portal")
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(body))
		}))
		defer server.Close()

		var hooked []BillingWarning
		client := NewClient("test-key",
			WithBaseURL(server.URL),
			WithOnBillingWarning(func(w BillingWarning) {
				hooked = append(hooked, w)
			}),
		)

		_, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD"))
		if err == nil {
			t.Fatal("expected 402 error")
		}

		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T: %v", err, err)
		}
		if !apiErr.IsPaymentRequired() || apiErr.StatusCode != http.StatusPaymentRequired {
			t.Fatalf("expected 402 payment required error, got status %d", apiErr.StatusCode)
		}
		if apiErr.CheckoutURL != "https://checkout.stripe.com/c/pay/plan_123" {
			t.Errorf("unexpected CheckoutURL: %q", apiErr.CheckoutURL)
		}
		if apiErr.CreditPackCheckoutURL != "https://checkout.stripe.com/c/pay/credits_456" {
			t.Errorf("unexpected CreditPackCheckoutURL: %q", apiErr.CreditPackCheckoutURL)
		}
		if apiErr.UpgradeURL != "https://www.oilpriceapi.com/pricing?utm_source=api_402" {
			t.Errorf("unexpected UpgradeURL: %q", apiErr.UpgradeURL)
		}
		if apiErr.PortalURL != "https://www.oilpriceapi.com/billing/portal" {
			t.Errorf("unexpected PortalURL: %q", apiErr.PortalURL)
		}
		if apiErr.RecoveryURL() != apiErr.CheckoutURL {
			t.Errorf("expected RecoveryURL to prioritize CheckoutURL, got %q", apiErr.RecoveryURL())
		}

		errText := apiErr.Error()
		for _, want := range []string{
			"API error (402):",
			apiErr.CheckoutURL,
			apiErr.CreditPackCheckoutURL,
			apiErr.UpgradeURL,
			apiErr.PortalURL,
		} {
			if !strings.Contains(errText, want) {
				t.Errorf("expected Error() to contain %q, got %q", want, errText)
			}
		}

		if apiErr.BillingWarning == nil || apiErr.BillingWarning.Status != "payment_failed" {
			t.Fatalf("expected billing warning on 402 error, got %+v", apiErr.BillingWarning)
		}
		if len(hooked) != 1 || hooked[0].Status != "payment_failed" {
			t.Fatalf("expected billing warning callback on 402, got %+v", hooked)
		}
	})

	t.Run("extracts nested 402 recovery URLs from live API paywall payload", func(t *testing.T) {
		body := `{
			"error": "Payment Required",
			"recommended_plan": {"plan": "exploration", "checkout_url": "https://www.oilpriceapi.com/pricing?plan=exploration"},
			"options": {
				"upgrade": {"url": "https://www.oilpriceapi.com/pricing"},
				"purchase_credits": {"url": "https://www.oilpriceapi.com/billing/credits"}
			},
			"billing_warning": {
				"status": "payment_failed",
				"message": "Update your card to restore access.",
				"action_url": "https://www.oilpriceapi.com/billing/portal"
			}
		}`

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(body))
		}))
		defer server.Close()

		client := NewClient("test-key", WithBaseURL(server.URL))
		_, err := client.GetLatestPrices(context.Background())
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T", err)
		}
		if apiErr.CheckoutURL != "https://www.oilpriceapi.com/pricing?plan=exploration" {
			t.Errorf("unexpected nested CheckoutURL: %q", apiErr.CheckoutURL)
		}
		if apiErr.CreditPackCheckoutURL != "https://www.oilpriceapi.com/billing/credits" {
			t.Errorf("unexpected nested CreditPackCheckoutURL: %q", apiErr.CreditPackCheckoutURL)
		}
		if apiErr.UpgradeURL != "https://www.oilpriceapi.com/pricing" {
			t.Errorf("unexpected nested UpgradeURL: %q", apiErr.UpgradeURL)
		}
		if apiErr.PortalURL != "https://www.oilpriceapi.com/billing/portal" {
			t.Errorf("unexpected nested PortalURL: %q", apiErr.PortalURL)
		}
		if apiErr.BillingWarning == nil || apiErr.BillingWarning.Message == "" {
			t.Errorf("expected nested billing_warning, got %+v", apiErr.BillingWarning)
		}
	})
}

func TestProactiveBillingWarningHeadersOn2xxAnd304(t *testing.T) {
	var warnMode int32 = 1 // 1 = past_due on 200, 2 = past_due on 304, 0 = clean

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := atomic.LoadInt32(&warnMode)
		if r.Header.Get("If-None-Match") == `"etag-bw"` && mode == 2 {
			w.Header().Set(HeaderBillingStatus, "past_due")
			w.Header().Set(HeaderBillingAction, "https://www.oilpriceapi.com/billing/portal")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if mode == 1 {
			w.Header().Set(HeaderBillingStatus, "past_due")
			w.Header().Set(HeaderBillingAction, "https://www.oilpriceapi.com/billing/portal")
			w.Header().Set("ETag", `"etag-bw"`)
		}
		_ = json.NewEncoder(w).Encode(PricesResponse{
			Status: "success",
			Data:   PriceData{Prices: []Price{{Code: "BRENT_CRUDE_USD", Price: 74.5, Currency: "USD", Unit: "barrel"}}},
		})
	}))
	defer server.Close()

	var mu sync.Mutex
	var events []BillingWarning
	client := NewClient("test-key",
		WithBaseURL(server.URL),
		WithOnBillingWarning(func(w BillingWarning) {
			mu.Lock()
			events = append(events, w)
			mu.Unlock()
		}),
	)

	if client.LastBillingWarning() != nil {
		t.Fatal("expected nil LastBillingWarning before any request")
	}

	// 1. 200 OK with X-OilPriceAPI-Billing-Status: past_due
	if _, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	bw := client.LastBillingWarning()
	if bw == nil || bw.Status != "past_due" || bw.ActionURL != "https://www.oilpriceapi.com/billing/portal" {
		t.Fatalf("unexpected LastBillingWarning: %+v", bw)
	}

	// 2. 304 Not Modified still surfaces billing warning headers
	atomic.StoreInt32(&warnMode, 2)
	if _, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD")); err != nil {
		t.Fatalf("unexpected error on 304: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 billing warning callbacks (200 + 304), got %d", len(events))
	}

	// 3. Clean 200 clears LastBillingWarning
	atomic.StoreInt32(&warnMode, 0)
	client.ClearETagCache()
	if _, err := client.GetLatestPrices(context.Background(), WithCommodity("BRENT_CRUDE_USD")); err != nil {
		t.Fatalf("unexpected error on clean 200: %v", err)
	}
	if client.LastBillingWarning() != nil {
		t.Fatalf("expected LastBillingWarning cleared on clean 200, got %+v", client.LastBillingWarning())
	}
}
