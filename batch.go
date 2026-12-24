package oilpriceapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// MaxBatchPriceCodes is the maximum number of commodity codes accepted in a
// single POST /v1/prices/batch request.
const MaxBatchPriceCodes = 50

// BatchPrice represents a single commodity price returned by POST /v1/prices/batch.
type BatchPrice struct {
	Code            string  `json:"code"`
	Name            string  `json:"name,omitempty"`
	Price           float64 `json:"price"`
	Formatted       string  `json:"formatted,omitempty"`
	Currency        string  `json:"currency"`
	Unit            string  `json:"unit"`
	UnitDescription string  `json:"unit_description,omitempty"`
	UpdatedAt       string  `json:"updated_at"`
	Source          string  `json:"source,omitempty"`
	PriceType       string  `json:"price_type,omitempty"`
	Stale           bool    `json:"stale,omitempty"`
}

// BatchPricesMeta carries counts, missing codes, and request metadata for a
// batch price lookup.
type BatchPricesMeta struct {
	Requested int      `json:"requested"`
	Returned  int      `json:"returned"`
	Missing   []string `json:"missing,omitempty"`
	Timestamp string   `json:"timestamp,omitempty"`
	RequestID string   `json:"request_id,omitempty"`
}

// BatchPricesData is the data payload returned by POST /v1/prices/batch.
type BatchPricesData struct {
	Prices []BatchPrice    `json:"prices"`
	Meta   BatchPricesMeta `json:"meta"`
}

// BatchPricesResponse is the full response envelope for POST /v1/prices/batch.
type BatchPricesResponse struct {
	Status string          `json:"status"`
	Data   BatchPricesData `json:"data"`
}

type batchPricesRequest struct {
	Codes []string `json:"codes"`
}

// GetBatchPrices fetches the latest prices for up to 50 commodity codes in one
// request via POST /v1/prices/batch.
//
// Example:
//
//	batch, err := client.GetBatchPrices(ctx, []string{"BRENT_CRUDE_USD", "WTI_USD", "DIESEL_USD"})
//	for _, p := range batch.Data.Prices {
//	    fmt.Printf("%s: %.2f %s/%s\n", p.Code, p.Price, p.Currency, p.Unit)
//	}
func (c *Client) GetBatchPrices(ctx context.Context, codes []string) (*BatchPricesResponse, error) {
	if len(codes) == 0 {
		return nil, &InvalidInputError{Field: "codes", Reason: "must contain at least one commodity code"}
	}
	if len(codes) > MaxBatchPriceCodes {
		return nil, &InvalidInputError{
			Field:  "codes",
			Reason: fmt.Sprintf("must contain at most %d commodity codes (got %d)", MaxBatchPriceCodes, len(codes)),
		}
	}

	cleaned := make([]string, len(codes))
	for i, code := range codes {
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			return nil, &InvalidInputError{Field: "codes", Reason: "must not contain a blank commodity code"}
		}
		cleaned[i] = trimmed
	}

	body, err := json.Marshal(batchPricesRequest{Codes: cleaned})
	if err != nil {
		return nil, err
	}

	resp, err := c.doRequest(ctx, http.MethodPost, "/v1/prices/batch", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result BatchPricesResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a batch prices JSON envelope",
			Err:        err,
		}
	}
	return &result, nil
}
