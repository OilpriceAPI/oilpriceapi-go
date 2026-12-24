package oilpriceapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
)

// DefaultFuelSurchargeCommodity is the default benchmark commodity code used by
// Client.CalculateFuelSurcharge when neither CurrentPrice nor Commodity is set.
const DefaultFuelSurchargeCommodity = "DIESEL_RETAIL_USD"

// FuelSurchargeInput configures a freight or maritime fuel surcharge (FSC/BAF)
// calculation.
//
// Supported calculation modes (combinable when computing both % and per-mile):
//   - Percentage schedule: set BasePrice, Increment, and PercentPerIncrement
//     (optional Rounding: "floor" [default], "ceil", or "exact"; optional
//     LinehaulAmount to compute TotalSurcharge).
//   - Per-mile schedule: set BasePrice and MPG (optional Miles to compute
//     TotalSurcharge).
//   - Maritime / unit-based BAF: set BasePrice and FuelUnits (metric tons or
//     gallons) to compute TotalSurcharge = max(0, CurrentPrice - BasePrice) * FuelUnits.
//
// When calling the pure package-level CalculateFuelSurcharge function,
// CurrentPrice must be provided. When calling Client.CalculateFuelSurcharge
// with CurrentPrice <= 0, the client fetches the latest benchmark price for
// Commodity (defaulting to "DIESEL_RETAIL_USD"), captures the source timestamp,
// and attaches the cryptographic SignatureReceipt and VerifyURL from the signed
// response headers.
type FuelSurchargeInput struct {
	Commodity           string
	CurrentPrice        float64
	BasePrice           float64
	Increment           float64
	PercentPerIncrement float64
	Rounding            string
	MPG                 float64
	Miles               float64
	LinehaulAmount      float64
	FuelUnits           float64
	Currency            string
	Unit                string
	Source              string
	SourceTimestamp     string
	Receipt             *SignatureReceipt
	// VerifySignature, when true on Client.CalculateFuelSurcharge, verifies
	// the Ed25519 signature headers offline via JWKS before returning the
	// calculation and fails closed if verification fails.
	VerifySignature bool
}

// FuelSurchargeCalculation is the typed audit result returned by
// CalculateFuelSurcharge and Client.CalculateFuelSurcharge.
type FuelSurchargeCalculation struct {
	Commodity        string            `json:"commodity,omitempty"`
	CurrentPrice     float64           `json:"current_price"`
	BasePrice        float64           `json:"base_price"`
	PriceDelta       float64           `json:"price_delta"`
	Currency         string            `json:"currency,omitempty"`
	Unit             string            `json:"unit,omitempty"`
	SurchargePercent float64           `json:"surcharge_percent"`
	PerMileRate      float64           `json:"per_mile_rate"`
	TotalSurcharge   float64           `json:"total_surcharge"`
	Source           string            `json:"source,omitempty"`
	SourceTimestamp  string            `json:"source_timestamp,omitempty"`
	SignatureReceipt *SignatureReceipt `json:"signature_receipt,omitempty"`
	VerifyURL        string            `json:"verify_url,omitempty"`
}

// CalculateFuelSurcharge computes freight or maritime fuel surcharge (FSC/BAF)
// figures purely locally with zero external dependencies.
//
// Fuel prices at or below BasePrice produce a zero surcharge (never negative).
// If input.Receipt is supplied, it is attached to the calculation alongside its
// VerifyURL for invoice audit trails.
func CalculateFuelSurcharge(input FuelSurchargeInput) (*FuelSurchargeCalculation, error) {
	if err := validateFuelSurchargeInput(input, true); err != nil {
		return nil, err
	}

	rounding := strings.ToLower(strings.TrimSpace(input.Rounding))
	if rounding == "" {
		rounding = "floor"
	}

	delta := input.CurrentPrice - input.BasePrice
	if delta < 0 {
		delta = 0
	}

	var surchargePct float64
	if input.Increment > 0 && input.PercentPerIncrement > 0 && delta > 0 {
		rawSteps := delta / input.Increment
		var steps float64
		switch rounding {
		case "floor":
			steps = math.Floor(rawSteps + 1e-9)
		case "ceil":
			steps = math.Ceil(rawSteps - 1e-9)
		case "exact":
			steps = rawSteps
		}
		if steps < 0 {
			steps = 0
		}
		surchargePct = roundDecimal(steps*input.PercentPerIncrement, 4)
	}

	var perMile float64
	if input.MPG > 0 && delta > 0 {
		perMile = roundDecimal(delta/input.MPG, 4)
	}

	var total float64
	switch {
	case input.LinehaulAmount > 0 && surchargePct > 0:
		total = roundDecimal(input.LinehaulAmount*(surchargePct/100.0), 2)
	case input.Miles > 0 && perMile > 0:
		total = roundDecimal(input.Miles*perMile, 2)
	case input.FuelUnits > 0 && delta > 0:
		total = roundDecimal(input.FuelUnits*delta, 2)
	}

	var receiptCopy *SignatureReceipt
	verifyURL := ""
	if input.Receipt != nil {
		r := *input.Receipt
		if r.VerifyURL == "" {
			r.VerifyURL = DefaultVerifyURL
		}
		receiptCopy = &r
		verifyURL = r.VerifyURL
	}

	return &FuelSurchargeCalculation{
		Commodity:        strings.TrimSpace(input.Commodity),
		CurrentPrice:     roundDecimal(input.CurrentPrice, 4),
		BasePrice:        roundDecimal(input.BasePrice, 4),
		PriceDelta:       roundDecimal(delta, 4),
		Currency:         input.Currency,
		Unit:             input.Unit,
		SurchargePercent: surchargePct,
		PerMileRate:      perMile,
		TotalSurcharge:   total,
		Source:           input.Source,
		SourceTimestamp:  input.SourceTimestamp,
		SignatureReceipt: receiptCopy,
		VerifyURL:        verifyURL,
	}, nil
}

// CalculateFuelSurcharge fetches the latest benchmark fuel price (when
// input.CurrentPrice <= 0) and computes the typed freight or maritime fuel
// surcharge with source timestamp and cryptographic SignatureReceipt /
// VerifyURL attached for invoice audits.
//
// Set input.VerifySignature = true to perform offline Ed25519 JWKS verification
// of the price response headers before returning the calculation.
func (c *Client) CalculateFuelSurcharge(ctx context.Context, input FuelSurchargeInput) (*FuelSurchargeCalculation, error) {
	if err := validateFuelSurchargeInput(input, false); err != nil {
		return nil, err
	}

	if input.CurrentPrice > 0 {
		return CalculateFuelSurcharge(input)
	}

	commodity := strings.TrimSpace(input.Commodity)
	if commodity == "" {
		commodity = DefaultFuelSurchargeCommodity
	}

	endpoint := "/v1/prices/latest?by_code=" + url.QueryEscape(commodity)
	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var pricesResp PricesResponse
	if err := json.Unmarshal(rawBody, &pricesResp); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a latest prices JSON envelope",
			Err:        err,
		}
	}
	if len(pricesResp.Data.Prices) == 0 {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "latest prices response contained no price entry",
		}
	}

	price := pricesResp.Data.Prices[0]
	receipt := ExtractSignatureReceipt(resp.Header)
	if input.VerifySignature {
		verified, verifyErr := c.VerifyResponse(ctx, rawBody, resp.Header)
		if verifyErr != nil {
			return nil, verifyErr
		}
		receipt = verified
	}

	resolved := input
	resolved.Commodity = price.Code
	resolved.CurrentPrice = price.Price
	if resolved.Currency == "" {
		resolved.Currency = price.Currency
	}
	if resolved.Unit == "" {
		resolved.Unit = price.Unit
	}
	if resolved.Source == "" {
		resolved.Source = price.Source
	}
	if resolved.SourceTimestamp == "" {
		resolved.SourceTimestamp = price.UpdatedAt
		if resolved.SourceTimestamp == "" {
			resolved.SourceTimestamp = price.CreatedAt
		}
	}
	if receipt != nil {
		resolved.Receipt = receipt
	}

	return CalculateFuelSurcharge(resolved)
}

func validateFuelSurchargeInput(input FuelSurchargeInput, requireCurrentPrice bool) error {
	if requireCurrentPrice && (math.IsNaN(input.CurrentPrice) || math.IsInf(input.CurrentPrice, 0) || input.CurrentPrice <= 0) {
		return &InvalidInputError{Field: "current_price", Reason: "must be a positive number"}
	}
	if !requireCurrentPrice && (math.IsNaN(input.CurrentPrice) || math.IsInf(input.CurrentPrice, 0) || input.CurrentPrice < 0) {
		return &InvalidInputError{Field: "current_price", Reason: "must not be negative"}
	}
	if math.IsNaN(input.BasePrice) || math.IsInf(input.BasePrice, 0) || input.BasePrice < 0 {
		return &InvalidInputError{Field: "base_price", Reason: "must not be negative"}
	}
	if math.IsNaN(input.Increment) || math.IsInf(input.Increment, 0) || input.Increment < 0 {
		return &InvalidInputError{Field: "increment", Reason: "must not be negative"}
	}
	if math.IsNaN(input.PercentPerIncrement) || math.IsInf(input.PercentPerIncrement, 0) || input.PercentPerIncrement < 0 {
		return &InvalidInputError{Field: "percent_per_increment", Reason: "must not be negative"}
	}
	if math.IsNaN(input.MPG) || math.IsInf(input.MPG, 0) || input.MPG < 0 {
		return &InvalidInputError{Field: "mpg", Reason: "must not be negative"}
	}
	if math.IsNaN(input.Miles) || math.IsInf(input.Miles, 0) || input.Miles < 0 {
		return &InvalidInputError{Field: "miles", Reason: "must not be negative"}
	}
	if math.IsNaN(input.LinehaulAmount) || math.IsInf(input.LinehaulAmount, 0) || input.LinehaulAmount < 0 {
		return &InvalidInputError{Field: "linehaul_amount", Reason: "must not be negative"}
	}
	if math.IsNaN(input.FuelUnits) || math.IsInf(input.FuelUnits, 0) || input.FuelUnits < 0 {
		return &InvalidInputError{Field: "fuel_units", Reason: "must not be negative"}
	}

	rounding := strings.ToLower(strings.TrimSpace(input.Rounding))
	switch rounding {
	case "", "floor", "ceil", "exact":
	default:
		return &InvalidInputError{
			Field:  "rounding",
			Reason: fmt.Sprintf("must be one of \"floor\", \"ceil\", \"exact\" (got %q)", input.Rounding),
		}
	}

	hasPercent := input.Increment > 0 && input.PercentPerIncrement > 0
	hasPerMile := input.MPG > 0
	hasUnits := input.FuelUnits > 0
	if !hasPercent && !hasPerMile && !hasUnits {
		return &InvalidInputError{
			Field:  "schedule",
			Reason: "must specify increment & percent_per_increment, mpg, or fuel_units",
		}
	}
	return nil
}

func roundDecimal(val float64, places int) float64 {
	factor := math.Pow(10, float64(places))
	return math.Round(val*factor) / factor
}
