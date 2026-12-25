package oilpriceapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// UK NBP gas and Irish power have two routes only: the base route (the whole
// curve for one trading date) and /historical (one contract). Rows carry
// "settlement", not "last_price", and NBP currency is "GBp" (pence).

func settlementServer(t *testing.T, body string) (*Client, *[]*url.URL) {
	t.Helper()
	var requests []*url.URL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return NewClient("test-key", WithBaseURL(server.URL)), &requests
}

func TestGetSettlementCurve(t *testing.T) {
	const body = `{"name":"UK NBP Natural Gas Futures","exchange":"ICE Futures Europe","currency":"GBp",
		"unit":"pence per therm","trade_date":"2026-12-23","stale":false,"contracts":[
		{"contract":"2027-Q1","period":"quarter","delivery_start":"2027-01-01","delivery_end":"2027-03-31",
		"settlement":161.73,"derived":true}]}`

	for family, slug := range map[string]string{
		"nbp-gas": "nbp-gas", "NBP": "nbp-gas", "irish-power": "irish-power", "ISEM": "irish-power",
	} {
		client, requests := settlementServer(t, body)
		curve, err := client.GetSettlementCurve(context.Background(), family, "2026-12-23")
		if err != nil {
			t.Fatalf("GetSettlementCurve(%q): %v", family, err)
		}
		if got, want := (*requests)[0].String(), "/v1/futures/"+slug+"?date=2026-12-23"; got != want {
			t.Errorf("requested %q, want %q", got, want)
		}
		if curve.Currency != "GBp" || curve.Unit != "pence per therm" || curve.TradeDate != "2026-12-23" {
			t.Errorf("unexpected header: %+v", curve)
		}
		if len(curve.Contracts) != 1 || curve.Contracts[0].Settlement != 161.73 || !curve.Contracts[0].Derived {
			t.Errorf("unexpected contracts: %+v", curve.Contracts)
		}
	}

	client, requests := settlementServer(t, body)
	if _, err := client.GetSettlementCurve(context.Background(), "nbp-gas", ""); err != nil {
		t.Fatal(err)
	}
	if got := (*requests)[0].String(); got != "/v1/futures/nbp-gas" {
		t.Errorf("empty date should send no query, got %q", got)
	}
}

func TestGetSettlementHistory(t *testing.T) {
	client, requests := settlementServer(t, `{"currency":"EUR","unit":"EUR per MWh","contract":"2027-Q1",
		"period":"quarter","derived":false,"count":1,
		"settlements":[{"trade_date":"2026-12-23","settlement":138.2}]}`)

	history, err := client.GetSettlementHistory(context.Background(), "irish-power", "2027-Q1", "2026-12-01", "2026-12-23")
	if err != nil {
		t.Fatal(err)
	}
	if got := (*requests)[0].Path; got != "/v1/futures/irish-power/historical" {
		t.Errorf("unexpected path %q", got)
	}
	want := url.Values{"contract": {"2027-Q1"}, "start_date": {"2026-12-01"}, "end_date": {"2026-12-23"}}
	if got := (*requests)[0].Query().Encode(); got != want.Encode() {
		t.Errorf("query %q, want %q", got, want.Encode())
	}
	if len(history.Settlements) != 1 || history.Settlements[0].Settlement != 138.2 {
		t.Errorf("unexpected settlements: %+v", history.Settlements)
	}
}

func TestSettlementCurveRefusals(t *testing.T) {
	ctx := context.Background()
	client, requests := settlementServer(t, `{}`)

	_, latestErr := client.GetFuturesLatest(ctx, WithContract("nbp-gas"))
	_, curveErr := client.GetFuturesCurve(ctx, WithContract("ISEM"))
	_, familyErr := client.GetSettlementCurve(ctx, "brent", "")
	_, historyFamilyErr := client.GetSettlementHistory(ctx, "brent", "2027-01", "", "")
	_, blankErr := client.GetSettlementHistory(ctx, "nbp-gas", " ", "", "")

	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"latest decodes last_price, which these lack": {latestErr, "GetSettlementCurve"},
		"curve has no route":                          {curveErr, "GetSettlementCurve"},
		"other family":                                {familyErr, "nbp-gas"},
		"other family history":                        {historyFamilyErr, "nbp-gas"},
		"blank contract":                              {blankErr, "2027-Q1"},
	} {
		if tc.err == nil || !strings.Contains(tc.err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error naming %q", name, tc.err, tc.want)
		}
	}
	if len(*requests) != 0 {
		t.Errorf("refusals must not reach the API, got %d requests", len(*requests))
	}
}

func TestGetSettlementCurveSurfacesAPIErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"DATA_NOT_AVAILABLE","message":"No nbp-gas settlements"}}`))
	}))
	defer server.Close()
	client := NewClient("test-key", WithBaseURL(server.URL), WithRetries(0))
	if _, err := client.GetSettlementCurve(context.Background(), "nbp-gas", "2026-12-25"); err == nil {
		t.Fatal("expected an error for a date without settlements")
	}
}
