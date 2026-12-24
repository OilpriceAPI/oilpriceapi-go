package oilpriceapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ===================
// BATCH PRICES
// ===================

func TestGetBatchPrices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/v1/prices/batch" {
			t.Errorf("expected /v1/prices/batch, got %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Token test-key" {
			t.Errorf("expected auth header, got %q", r.Header.Get("Authorization"))
		}

		var body batchPricesRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("invalid request JSON: %v", err)
		}
		if len(body.Codes) != 2 || body.Codes[0] != "BRENT_CRUDE_USD" || body.Codes[1] != "WTI_USD" {
			t.Errorf("unexpected codes payload: %+v", body.Codes)
		}

		_ = json.NewEncoder(w).Encode(BatchPricesResponse{
			Status: "success",
			Data: BatchPricesData{
				Prices: []BatchPrice{
					{Code: "BRENT_CRUDE_USD", Price: 75.42, Formatted: "$75.42", Currency: "USD", Unit: "barrel", UpdatedAt: "2026-12-24T01:00:00.000Z"},
					{Code: "WTI_USD", Price: 71.80, Formatted: "$71.80", Currency: "USD", Unit: "barrel", UpdatedAt: "2026-12-24T01:00:00.000Z"},
				},
				Meta: BatchPricesMeta{
					Requested: 2,
					Returned:  2,
					Timestamp: "2026-12-24T01:00:01Z",
					RequestID: "req-123",
				},
			},
		})
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))
	resp, err := client.GetBatchPrices(context.Background(), []string{"BRENT_CRUDE_USD", "WTI_USD"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Status != "success" || len(resp.Data.Prices) != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Data.Meta.Requested != 2 || resp.Data.Meta.Returned != 2 {
		t.Errorf("unexpected meta: %+v", resp.Data.Meta)
	}
}

func TestGetBatchPricesValidation(t *testing.T) {
	client := NewClient("test-key")
	var inputErr *InvalidInputError

	if _, err := client.GetBatchPrices(context.Background(), nil); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for empty codes, got %v", err)
	}
	if _, err := client.GetBatchPrices(context.Background(), []string{"WTI_USD", "  "}); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for blank code, got %v", err)
	}

	tooMany := make([]string, MaxBatchPriceCodes+1)
	for i := range tooMany {
		tooMany[i] = "WTI_USD"
	}
	if _, err := client.GetBatchPrices(context.Background(), tooMany); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for >50 codes, got %v", err)
	}
}

// ===================
// DIESEL HELPERS
// ===================

func TestDieselHelpers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/diesel-prices":
			state := r.URL.Query().Get("state")
			_ = json.NewEncoder(w).Encode(DieselPriceResponse{
				Status: "success",
				Data: DieselPriceData{
					RegionalAverage: DieselRegionalAverage{
						Price:       4.65,
						Currency:    "USD",
						Unit:        "gallon",
						Region:      "west_coast",
						Granularity: "state",
						Source:      "aaa",
						UpdatedAt:   "2026-12-24T00:00:00Z",
					},
					Location: DieselLocation{
						Type:      "state",
						StateCode: state,
					},
				},
			})
		case "/v1/diesel-prices/stations":
			if r.Method != http.MethodPost {
				t.Errorf("expected POST for stations, got %s", r.Method)
			}
			var in DieselStationsInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Fatalf("bad JSON: %v", err)
			}
			_ = json.NewEncoder(w).Encode(DieselStationsResponse{
				Status: "success",
				Data: DieselStationsData{
					RegionalAverage: DieselRegionalAverage{Price: 3.95, Currency: "USD", Unit: "gallon", Region: "gulf_coast"},
					Stations: []DieselStation{{
						Name:        "Pilot Travel Center",
						Address:     "100 I-10, Houston, TX",
						Location:    DieselStationLocation{Lat: in.Lat, Lng: in.Lng},
						DieselPrice: 3.79,
						Currency:    "USD",
						Unit:        "gallon",
					}},
					Metadata: DieselStationsMetadata{TotalStations: 1, Source: "google_maps"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))

	diesel, err := client.GetDieselPriceByState(context.Background(), "ca")
	if err != nil {
		t.Fatalf("GetDieselPriceByState failed: %v", err)
	}
	if diesel.Data.RegionalAverage.Price != 4.65 || diesel.Data.Location.StateCode != "CA" {
		t.Fatalf("unexpected diesel response: %+v", diesel)
	}

	var inputErr *InvalidInputError
	if _, err := client.GetDieselPriceByState(context.Background(), "CALIFORNIA"); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for invalid state code, got %v", err)
	}

	stations, err := client.GetDieselStations(context.Background(), DieselStationsInput{
		Lat:    29.7604,
		Lng:    -95.3698,
		Radius: 8047,
	})
	if err != nil {
		t.Fatalf("GetDieselStations failed: %v", err)
	}
	if len(stations.Data.Stations) != 1 || stations.Data.Stations[0].DieselPrice != 3.79 {
		t.Fatalf("unexpected stations response: %+v", stations)
	}

	if _, err := client.GetDieselStations(context.Background(), DieselStationsInput{Lat: 95, Lng: 0}); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for out-of-range lat, got %v", err)
	}
}

// ===================
// BUNKER HELPERS
// ===================

func TestBunkerHelpers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/bunker-fuels/all":
			if got := r.URL.Query().Get("ports"); got != "SIN,RTM" {
				t.Errorf("expected ports=SIN,RTM, got %q", got)
			}
			if got := r.URL.Query().Get("grade"); got != "VLSFO" {
				t.Errorf("expected grade=VLSFO, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(BunkerAllPricesResponse{
				Status: "success",
				Data: BunkerAllPricesData{
					Ports: map[string]BunkerPortEntry{
						"SIN": {
							Port:   BunkerPortInfo{Code: "SIN", Name: "Singapore", Country: "Singapore"},
							Prices: []BunkerFuelPrice{{Grade: "VLSFO", Price: 615.50, Currency: "USD", Unit: "MT"}},
						},
					},
					Metadata: BunkerResponseMetadata{PortCount: 1, Currency: "USD", Unit: "metric_ton"},
				},
			})
		case "/v1/bunker-fuels/ports/SIN":
			_ = json.NewEncoder(w).Encode(BunkerPortResponse{
				Data: BunkerPortData{
					Port:   BunkerPortInfo{Code: "SIN", Name: "Singapore", Country: "Singapore"},
					Prices: []BunkerFuelPrice{{Grade: "VLSFO", Price: 615.50, Currency: "USD", Unit: "MT"}},
				},
			})
		case "/v1/bunker-fuels/compare":
			if got := r.URL.Query().Get("ports"); got != "SIN,RTM" {
				t.Errorf("expected compare ports=SIN,RTM, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(BunkerCompareResponse{
				Status: "success",
				Data: BunkerCompareData{
					Comparison: map[string]BunkerPortEntry{
						"SIN": {Port: BunkerPortInfo{Code: "SIN", Name: "Singapore"}, Prices: []BunkerFuelPrice{{Grade: "VLSFO", Price: 615.50, Currency: "USD", Unit: "MT"}}},
						"RTM": {Port: BunkerPortInfo{Code: "RTM", Name: "Rotterdam"}, Prices: []BunkerFuelPrice{{Grade: "VLSFO", Price: 598.00, Currency: "USD", Unit: "MT"}}},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))

	all, err := client.GetBunkerPrices(context.Background(), WithBunkerPorts("sin", "rtm"), WithBunkerGrade("vlsfo"))
	if err != nil {
		t.Fatalf("GetBunkerPrices failed: %v", err)
	}
	if all.Data.Ports["SIN"].Prices[0].Price != 615.50 {
		t.Fatalf("unexpected bunker all response: %+v", all)
	}

	port, err := client.GetBunkerPortPrice(context.Background(), "sin")
	if err != nil {
		t.Fatalf("GetBunkerPortPrice failed: %v", err)
	}
	if port.Data.Port.Code != "SIN" || len(port.Data.Prices) != 1 {
		t.Fatalf("unexpected port response: %+v", port)
	}

	cmp, err := client.CompareBunkerPorts(context.Background(), []string{"SIN", "RTM"}, WithBunkerGrade("VLSFO"))
	if err != nil {
		t.Fatalf("CompareBunkerPorts failed: %v", err)
	}
	if len(cmp.Data.Comparison) != 2 {
		t.Fatalf("unexpected compare response: %+v", cmp)
	}

	var inputErr *InvalidInputError
	if _, err := client.GetBunkerPortPrice(context.Background(), "../bad"); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for invalid port code, got %v", err)
	}
	if _, err := client.CompareBunkerPorts(context.Background(), []string{"SIN"}); !errors.As(err, &inputErr) {
		t.Fatalf("expected *InvalidInputError for <2 compare ports, got %v", err)
	}
}

// ===================
// FUEL SURCHARGE CALCULATOR
// ===================

func TestCalculateFuelSurchargePure(t *testing.T) {
	t.Run("freight percent + per-mile with IEEE-754 clean boundary", func(t *testing.T) {
		// (3.85 - 1.25) / 0.05 = 52 exact steps (tests float epsilon floor handling).
		calc, err := CalculateFuelSurcharge(FuelSurchargeInput{
			Commodity:           "DIESEL_RETAIL_USD",
			CurrentPrice:        3.85,
			BasePrice:           1.25,
			Increment:           0.05,
			PercentPerIncrement: 0.5,
			Rounding:            "floor",
			MPG:                 6.5,
			LinehaulAmount:      2000.00,
			Currency:            "USD",
			Unit:                "gallon",
			SourceTimestamp:     "2026-12-21T16:00:00Z",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calc.PriceDelta != 2.6 {
			t.Errorf("expected PriceDelta 2.6, got %v", calc.PriceDelta)
		}
		if calc.SurchargePercent != 26.0 {
			t.Errorf("expected SurchargePercent 26.0, got %v", calc.SurchargePercent)
		}
		if calc.PerMileRate != 0.4 {
			t.Errorf("expected PerMileRate 0.4, got %v", calc.PerMileRate)
		}
		if calc.TotalSurcharge != 520.00 {
			t.Errorf("expected TotalSurcharge 520.00, got %v", calc.TotalSurcharge)
		}
		if calc.SourceTimestamp != "2026-12-21T16:00:00Z" {
			t.Errorf("unexpected SourceTimestamp: %q", calc.SourceTimestamp)
		}
	})

	t.Run("per-mile total surcharge over shipment miles", func(t *testing.T) {
		calc, err := CalculateFuelSurcharge(FuelSurchargeInput{
			CurrentPrice: 3.85,
			BasePrice:    1.25,
			MPG:          6.5,
			Miles:        1000,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calc.PerMileRate != 0.4 || calc.TotalSurcharge != 400.00 {
			t.Fatalf("unexpected per-mile calc: %+v", calc)
		}
	})

	t.Run("maritime BAF unit-based surcharge", func(t *testing.T) {
		calc, err := CalculateFuelSurcharge(FuelSurchargeInput{
			Commodity:    "VLSFO_SGSIN_USD",
			CurrentPrice: 615.50,
			BasePrice:    550.00,
			FuelUnits:    120.0, // metric tons
			Currency:     "USD",
			Unit:         "MT",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calc.PriceDelta != 65.5 || calc.TotalSurcharge != 7860.00 {
			t.Fatalf("unexpected maritime BAF calc: %+v", calc)
		}
	})

	t.Run("ceil and exact rounding modes", func(t *testing.T) {
		ceilCalc, err := CalculateFuelSurcharge(FuelSurchargeInput{
			CurrentPrice:        3.81,
			BasePrice:           1.25,
			Increment:           0.05,
			PercentPerIncrement: 1.0,
			Rounding:            "ceil",
		})
		if err != nil {
			t.Fatal(err)
		}
		// (3.81 - 1.25) / 0.05 = 51.2 -> ceil = 52
		if ceilCalc.SurchargePercent != 52 {
			t.Errorf("expected ceil 52%%, got %v", ceilCalc.SurchargePercent)
		}

		exactCalc, err := CalculateFuelSurcharge(FuelSurchargeInput{
			CurrentPrice:        3.81,
			BasePrice:           1.25,
			Increment:           0.05,
			PercentPerIncrement: 1.0,
			Rounding:            "exact",
		})
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(exactCalc.SurchargePercent-51.2) > 1e-4 {
			t.Errorf("expected exact 51.2%%, got %v", exactCalc.SurchargePercent)
		}
	})

	t.Run("price below base yields zero surcharge (never negative)", func(t *testing.T) {
		calc, err := CalculateFuelSurcharge(FuelSurchargeInput{
			CurrentPrice:        1.10,
			BasePrice:           1.25,
			Increment:           0.05,
			PercentPerIncrement: 1.0,
			MPG:                 6.5,
			Miles:               500,
		})
		if err != nil {
			t.Fatal(err)
		}
		if calc.PriceDelta != 0 || calc.SurchargePercent != 0 || calc.PerMileRate != 0 || calc.TotalSurcharge != 0 {
			t.Fatalf("expected all zero surcharges below base price, got %+v", calc)
		}
	})

	t.Run("validates invalid inputs", func(t *testing.T) {
		var inputErr *InvalidInputError
		if _, err := CalculateFuelSurcharge(FuelSurchargeInput{CurrentPrice: 0, BasePrice: 1.25, MPG: 6.5}); !errors.As(err, &inputErr) {
			t.Fatalf("expected error for zero CurrentPrice, got %v", err)
		}
		if _, err := CalculateFuelSurcharge(FuelSurchargeInput{CurrentPrice: 3.5, BasePrice: 1.25}); !errors.As(err, &inputErr) {
			t.Fatalf("expected error when no schedule mode set, got %v", err)
		}
		if _, err := CalculateFuelSurcharge(FuelSurchargeInput{CurrentPrice: 3.5, BasePrice: 1.25, Increment: 0.05, PercentPerIncrement: 1, Rounding: "bogus"}); !errors.As(err, &inputErr) {
			t.Fatalf("expected error for unknown rounding, got %v", err)
		}
	})
}

func TestClientCalculateFuelSurchargeWithVerifiedReceipt(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "opa-ed25519-2026-v1"
	tamperBody := false

	rawPriceJSON := []byte(`{"status":"success","data":{"code":"DIESEL_RETAIL_USD","price":3.85,"currency":"USD","unit":"gallon","source":"eia","updated_at":"2026-12-21T16:00:00Z"}}`)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks.json":
			_ = json.NewEncoder(w).Encode(jwksDocument{Keys: []jwkEntry{makeJWK(kid, pub)}})
		case "/v1/prices/latest":
			if got := r.URL.Query().Get("by_code"); got != "DIESEL_RETAIL_USD" {
				t.Errorf("expected by_code=DIESEL_RETAIL_USD, got %q", got)
			}
			hdrs := signTestPayload(t, priv, kid, "2026-12-24T02:00:00Z", rawPriceJSON)
			for k, vals := range hdrs {
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if tamperBody {
				_, _ = w.Write([]byte(`{"status":"success","data":{"code":"DIESEL_RETAIL_USD","price":9.99,"currency":"USD","unit":"gallon"}}`))
				return
			}
			_, _ = w.Write(rawPriceJSON)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))

	calc, err := client.CalculateFuelSurcharge(context.Background(), FuelSurchargeInput{
		BasePrice:           1.25,
		Increment:           0.05,
		PercentPerIncrement: 0.5,
		MPG:                 6.5,
		LinehaulAmount:      2500.00,
		VerifySignature:     true,
	})
	if err != nil {
		t.Fatalf("CalculateFuelSurcharge failed: %v", err)
	}
	if calc.Commodity != "DIESEL_RETAIL_USD" || calc.CurrentPrice != 3.85 {
		t.Fatalf("unexpected commodity/price: %+v", calc)
	}
	if calc.SurchargePercent != 26.0 || calc.PerMileRate != 0.4 || calc.TotalSurcharge != 650.00 {
		t.Fatalf("unexpected surcharge figures: %+v", calc)
	}
	if calc.SourceTimestamp != "2026-12-21T16:00:00Z" {
		t.Errorf("unexpected source timestamp: %q", calc.SourceTimestamp)
	}
	if calc.SignatureReceipt == nil || !calc.SignatureReceipt.Valid || calc.SignatureReceipt.KeyID != kid {
		t.Fatalf("expected verified SignatureReceipt attached, got %+v", calc.SignatureReceipt)
	}
	if calc.VerifyURL != DefaultVerifyURL {
		t.Errorf("expected VerifyURL %q, got %q", DefaultVerifyURL, calc.VerifyURL)
	}

	// Tampered body with VerifySignature: true must fail closed.
	tamperBody = true
	_, err = client.CalculateFuelSurcharge(context.Background(), FuelSurchargeInput{
		BasePrice:           1.25,
		Increment:           0.05,
		PercentPerIncrement: 0.5,
		VerifySignature:     true,
	})
	var verErr *SignatureVerificationError
	if !errors.As(err, &verErr) || verErr.Reason != "content_sha256_mismatch" {
		t.Fatalf("expected SignatureVerificationError(content_sha256_mismatch) on tampered body, got %v", err)
	}
}
