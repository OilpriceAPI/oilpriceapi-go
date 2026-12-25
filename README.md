# OilPriceAPI Go SDK

The official Go client for source-timestamped oil, gas, refined-product,
futures, and related energy data from [OilPriceAPI](https://www.oilpriceapi.com).

[![Go Reference](https://pkg.go.dev/badge/github.com/OilpriceAPI/oilpriceapi-go.svg)](https://pkg.go.dev/github.com/OilpriceAPI/oilpriceapi-go)
[![Tests](https://github.com/OilpriceAPI/oilpriceapi-go/actions/workflows/test.yml/badge.svg)](https://github.com/OilpriceAPI/oilpriceapi-go/actions/workflows/test.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[Get an API key](https://www.oilpriceapi.com/auth/signup?utm_source=go-sdk) |
[Documentation](https://docs.oilpriceapi.com) |
[API explorer](https://api.oilpriceapi.com/swagger) |
[Pricing](https://www.oilpriceapi.com/pricing?utm_source=go-sdk-limit)

## Requirements

- Go 1.21 or newer
- API base URL: `https://api.oilpriceapi.com`
- Auth header: `Authorization: Token YOUR_API_KEY`
- Environment variable used by the executable example: `OILPRICEAPI_KEY`

## Install

```bash
go get github.com/OilpriceAPI/oilpriceapi-go
```

## First Request

The canonical authenticated first request is:

```text
GET /v1/prices/latest?by_code=BRENT_CRUDE_USD
```

Run the repository's tested example:

```bash
export OILPRICEAPI_KEY="your-api-key"
go run github.com/OilpriceAPI/oilpriceapi-go/example@latest
```

The same request in application code:

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    oilpriceapi "github.com/OilpriceAPI/oilpriceapi-go"
)

func main() {
    client := oilpriceapi.NewClient(os.Getenv("OILPRICEAPI_KEY"))
    response, err := client.GetLatestPrices(
        context.Background(),
        oilpriceapi.WithCommodity("BRENT_CRUDE_USD"),
    )
    if err != nil {
        log.Fatal(err)
    }

    price := response.Data.Prices[0]
    fmt.Printf("%s %.2f %s/%s as of %s\n",
        price.Code, price.Price, price.Currency, price.Unit, price.UpdatedAt)
}
```

Production returns a singleton `data` object for this endpoint. The SDK
normalizes that object to one entry in `response.Data.Prices`. It also accepts
the legacy `data.prices[]` response for backward compatibility and rejects a
successful response that contains no usable price.

For missing configuration and actionable 401, 403, and 429 recovery, use the
exact executable source in [`example/main.go`](example/main.go). CI copies that
file into a clean consumer module and runs every recovery path against fixtures.

## Several Prices In One Request

`by_code` accepts up to **20 comma-separated commodity codes**, and the whole call
counts as **one request** — not one per code. Batching is the cheapest way to make
an allowance go further: twenty codes in one call stretches it twenty times.

```go
resp, err := client.GetLatestPrices(ctx,
    oilpriceapi.WithCommodity("BRENT_CRUDE_USD,WTI_USD,NATURAL_GAS_USD"))
if err != nil {
    log.Fatal(err)
}
for _, p := range resp.Data.Prices {
    fmt.Printf("%s %.2f %s\n", p.Code, p.Price, p.Currency)
}
```

One code returns a single price; two or more populate `Data.Prices`.

Asking for more than 20 codes returns `400 Too many commodity codes requested
(max: 20, requested: N)`. An unrecognised code also returns `400`, with a "did you
mean" suggestion — so validate your code list once rather than on every poll.

For current plan allowances and the polling interval that fits them, see
[Rate Limiting](https://docs.oilpriceapi.com/guides/rate-limiting#how-often-to-poll).


## Demo Request

The demo endpoint does not require an API key:

```go
client := oilpriceapi.NewClient("")
response, err := client.GetDemoPrices(context.Background())
if err != nil {
    log.Fatal(err)
}
for _, price := range response.Data.Prices {
    fmt.Printf("%s %.2f %s/%s\n",
        price.Code, price.Price, price.Currency, price.Unit)
}
```

Demo availability and limits are returned by the endpoint. Authenticated
dataset access and limits vary by plan, source, and account entitlement.

## Client Options

```go
client := oilpriceapi.NewClient(apiKey,
    oilpriceapi.WithTimeout(15*time.Second),
    oilpriceapi.WithRetries(2),
    oilpriceapi.WithETagCache(true),             // enabled by default; pass false to opt out
    oilpriceapi.WithETagCacheMaxEntries(512),    // bounded LRU cache for GET 304 replay
    oilpriceapi.WithOnBillingWarning(func(w oilpriceapi.BillingWarning) {
        log.Printf("billing status=%s action=%s", w.Status, w.ActionURL)
    }),
)
```

`WithBaseURL` and `WithHTTPClient` are available for testing and custom network
configuration. All client methods accept `context.Context`.

## Batch Prices

Fetch up to 50 commodity codes in a single `POST /v1/prices/batch` request:

```go
batch, err := client.GetBatchPrices(ctx, []string{
    "BRENT_CRUDE_USD",
    "WTI_USD",
    "DIESEL_USD",
})
if err != nil {
    log.Fatal(err)
}
for _, p := range batch.Data.Prices {
    fmt.Printf("%s: %.2f %s/%s (updated %s)\n", p.Code, p.Price, p.Currency, p.Unit, p.UpdatedAt)
}
```

## Offline Ed25519 Signature Verification

Signed OilPriceAPI JSON responses carry `X-OilPriceAPI-*` Ed25519 attestation
headers. Verify any captured response offline using only the Go standard library
against `https://api.oilpriceapi.com/.well-known/jwks.json` (with 1-hour JWKS
caching and automatic refresh on key rotation), or online via `POST /v1/verify`:

```go
// Offline verification (zero external dependencies)
receipt, err := oilpriceapi.VerifyResponse(ctx, rawBody, resp.Header)
if err != nil {
    log.Fatalf("invalid receipt: %v", err)
}
fmt.Printf("verified=%v kid=%s sha256=%s verify_url=%s\n",
    receipt.Valid, receipt.KeyID, receipt.ContentSHA256, receipt.VerifyURL)

// Or verify online via POST /v1/verify (no API key required)
onlineReceipt, err := client.VerifyOnline(ctx, oilpriceapi.VerifyRequest{
    Body:      string(rawBody),
    Timestamp: resp.Header.Get(oilpriceapi.HeaderSignatureTimestamp),
    Signature: resp.Header.Get(oilpriceapi.HeaderSignature),
})
```

## Fuel Surcharge Invoice Audits

Compute freight or maritime fuel surcharges (FSC/BAF) with source timestamps
and attached cryptographic receipts:

```go
calc, err := client.CalculateFuelSurcharge(ctx, oilpriceapi.FuelSurchargeInput{
    Commodity:           "DIESEL_RETAIL_USD",
    BasePrice:           1.25,
    Increment:           0.05,
    PercentPerIncrement: 1.0,
    MPG:                 6.5,
    LinehaulAmount:      2500.00,
    VerifySignature:     true, // verifies Ed25519 headers offline via JWKS
})
if err != nil {
    log.Fatal(err)
}
fmt.Printf("FSC=%.2f%% per_mile=$%.4f total=$%.2f as_of=%s verify=%s\n",
    calc.SurchargePercent, calc.PerMileRate, calc.TotalSurcharge,
    calc.SourceTimestamp, calc.VerifyURL)
```

For diesel and bunker fuel lookups directly, use `GetDieselPrice`,
`GetDieselPriceByState`, `GetDieselStations`, `GetBunkerPrices`,
`GetBunkerPortPrice`, and `CompareBunkerPorts`.

## Core Methods

| Use case | SDK method |
| --- | --- |
| Latest price | `GetLatestPrices` |
| Batch prices (up to 50 codes) | `GetBatchPrices` |
| Historical prices | `GetHistoricalPrices` |
| Commodity catalog | `GetCommodities` |
| Futures and curves | `GetFuturesLatest`, `GetFuturesCurve` |
| UK NBP gas and Irish power settlements | `GetSettlementCurve`, `GetSettlementHistory` |
| Forecasts | `GetForecasts` |
| Storage and rig counts | `GetStorage`, `GetRigCounts` |
| Diesel retail & stations | `GetDieselPrice`, `GetDieselPriceByState`, `GetDieselStations` |
| Bunker & marine fuels | `GetBunkerPrices`, `GetBunkerPortPrice`, `CompareBunkerPorts`, `GetMarineFuels` |
| Fuel surcharge invoice audits | `CalculateFuelSurcharge`, `client.CalculateFuelSurcharge` |
| Ed25519 receipt verification | `VerifyResponse`, `SignatureVerifier`, `client.VerifyResponse`, `client.VerifyOnline` |
| Drilling intelligence | `GetDrillingSummary` |
| Well production | `client.WellProduction()` |
| Alerts | `GetAlerts`, `CreateAlert`, `UpdateAlert`, `DeleteAlert` |
| Webhooks | `ListWebhooks`, `CreateWebhook`, `UpdateWebhook`, `DeleteWebhook` |
| Analytics | `GetAnalyticsPerformance`, `GetAnalyticsCorrelation`, `GetAnalyticsTrend`, `GetAnalyticsForecast` |
| Energy intelligence | `client.EI()` |
| Market brief | `GetMarketBrief` |
| Agent subscriptions | `GetSubscriptions`, `CreateSubscription`, `GetSubscription`, `UpdateSubscription`, `PauseSubscription`, `ResumeSubscription`, `DeleteSubscription`, `GetSubscriptionEvents` |
| WebSocket stream | `StreamPrices` |

Use the [Go package reference](https://pkg.go.dev/github.com/OilpriceAPI/oilpriceapi-go)
for method parameters and response types. Availability varies by dataset, plan,
source, and account entitlement; the current source is
[pricing](https://www.oilpriceapi.com/pricing).

## Well Production

```go
summary, err := client.WellProduction().GetSummary(ctx)
if err != nil {
    log.Fatal(err)
}
if summary.Data.Coverage == nil {
    log.Fatal("well-production coverage is unavailable")
}

covered := make(map[string]bool)
for _, state := range summary.Data.Coverage.WellLevelStatesWithData {
    covered[state] = true
}

permits, err := client.EI().SearchWellPermits(ctx, oilpriceapi.WellPermitSearchQuery{
    States:   "TX",
    WellName: "Eagle",
})
if err != nil {
    log.Fatal(err)
}

isAPI14 := func(value string) bool {
    if len(value) != 14 {
        return false
    }
    for _, digit := range value {
        if digit < '0' || digit > '9' {
            return false
        }
    }
    return true
}

for _, permit := range permits.WellPermits {
    if !covered[permit.StateCode] || !isAPI14(permit.APINumber) {
        continue
    }
    production, err := client.WellProduction().GetWellDetail(ctx, permit.APINumber)
    if err != nil {
        log.Print(err)
        continue
    }
    fmt.Println(permit.Well.Name, production.Data.Data)
}
```

The accessor also supports state summaries, state and well history, top
producers, and cycle-time analysis. Check the returned coverage metadata
before treating a state or well-level result as complete.

## Historical Prices

```go
response, err := client.GetHistoricalPrices(ctx, "BRENT_CRUDE_USD",
    oilpriceapi.WithPeriod("week"),
)
```

For a custom range, use `WithStartDate`, `WithEndDate`, and `WithInterval`.

## Futures

```go
response, err := client.GetFuturesLatest(ctx,
    oilpriceapi.WithContract("brent"),
)
if err == nil && response.FrontMonth != nil {
    fmt.Printf("%s %.2f\n",
        response.FrontMonth.ContractMonth,
        response.FrontMonth.LastPrice,
    )
}
```

`WithContract` accepts the API slug or a supported short code such as `BZ` or
`CL`. The SDK keeps unknown slugs forward-compatible.

UK NBP gas and Irish power are daily settlement curves with their own methods:

```go
curve, err := client.GetSettlementCurve(ctx, "nbp-gas", "2026-12-23")
history, err := client.GetSettlementHistory(ctx, "irish-power", "2027-Q1", "2026-12-01", "")
```

NBP is quoted in pence per therm (`Currency` is `GBp`, not pounds); its
quarters, seasons and years are averages derived from the monthly contracts and
are marked `Derived`. Irish power is quoted in EUR per MWh and is thinly traded,
so a settlement may be an exchange estimate. The UK day-ahead price is the
ordinary code `NATURAL_GAS_NBP_DAY_AHEAD_GBP`, also in pence per therm.

## Typed Errors & Self-Serve 402 Recovery

```go
response, err := client.GetLatestPrices(ctx,
    oilpriceapi.WithCommodity("BRENT_CRUDE_USD"),
)
if err != nil {
    var authErr *oilpriceapi.AuthenticationError
    var rateErr *oilpriceapi.RateLimitError
    var apiErr *oilpriceapi.APIError

    switch {
    case errors.As(err, &authErr):
        log.Print("replace OILPRICEAPI_KEY with an active key")
    case errors.As(err, &rateErr):
        log.Printf("retry after %d seconds", rateErr.RetryAfter)
    case errors.As(err, &apiErr) && apiErr.IsPaymentRequired():
        log.Printf("payment required: checkout=%s credit_pack=%s upgrade=%s portal=%s",
            apiErr.CheckoutURL, apiErr.CreditPackCheckoutURL, apiErr.UpgradeURL, apiErr.PortalURL)
    case errors.As(err, &apiErr) && apiErr.StatusCode == 403:
        log.Print("review dataset access at https://www.oilpriceapi.com/pricing")
    default:
        log.Printf("request failed: %v", err)
    }
}

if warning := client.LastBillingWarning(); warning != nil {
    log.Printf("proactive billing warning: status=%s portal=%s", warning.Status, warning.ActionURL)
}
```

The SDK also exposes `NotFoundError`, `ServerError`, `SignatureVerificationError`,
and `StreamRejectedError`.

## Raw Escape Hatch

Use `Raw` for a versioned API route that does not yet have a typed method:

```go
var result map[string]any
err := client.Raw(ctx, http.MethodGet, "/v1/some/versioned/route",
    url.Values{"days": {"30"}}, &result)
```

## Streaming

`StreamPrices` opens an ActionCable WebSocket and returns typed updates.
Check `stream.Err()` after `Updates()` closes. Availability varies by account
entitlement; a rejected subscription returns `StreamRejectedError` with a
recovery link.

Source timestamps describe the values in each response. They do not imply one
sitewide update interval: refresh cadence varies by source, market hours,
dataset, and plan.

## Reviewed Product Facts

The versioned, reviewed contract is
[`product-facts.json`](https://api.oilpriceapi.com/product-facts.json). Mutable
offer, catalog, freshness, entitlement, and data-rights claims should link to
that contract instead of being copied into SDK documentation.

Current reviewed catalog wording: a broad catalog spanning crude oil, natural
gas, refined products, futures, marine fuels, carbon markets, metals, forex,
and selected energy-intelligence datasets. See the
[commodity catalog](https://www.oilpriceapi.com/commodities) for current
availability.

Standard plans provide API access, normalization, monitoring, and delivery;
they do not grant ownership of source data or unrestricted raw-data
redistribution rights. See the
[data usage policy](https://www.oilpriceapi.com/legal/data-usage).

## Verify This Repository

```bash
go test ./...
go test -race ./...
go vet ./...
./scripts/clean-install-smoke.sh
```

The guarded production suite requires `OILPRICEAPI_TEST_KEY`:

```bash
OILPRICEAPI_TEST_KEY="your-test-key" go test -tags live -run TestLiveGetLatestPrice ./...
```

## Support

- [Documentation](https://docs.oilpriceapi.com)
- [API explorer](https://api.oilpriceapi.com/swagger)
- [Status](https://status.oilpriceapi.com)
- [GitHub issues](https://github.com/OilpriceAPI/oilpriceapi-go/issues)
- support@oilpriceapi.com

MIT licensed. See [LICENSE](LICENSE).
