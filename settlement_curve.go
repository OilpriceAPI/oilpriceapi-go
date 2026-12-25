package oilpriceapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// settlementCurveSlugs are the futures families served as daily settlement
// curves. They have no /curve, /ohlc, /intraday or /spreads route.
var settlementCurveSlugs = map[string]bool{"nbp-gas": true, "irish-power": true}

// SettlementContract is one contract on a SettlementCurve.
type SettlementContract struct {
	// Contract is a month ("2027-01"), quarter ("2027-Q1"), NBP season
	// ("2027-summer", "2027-winter") or year ("2027").
	Contract string `json:"contract"`
	// Period is "month", "quarter", "season" or "year".
	Period        string  `json:"period"`
	DeliveryStart string  `json:"delivery_start"`
	DeliveryEnd   string  `json:"delivery_end"`
	Settlement    float64 `json:"settlement"`
	// Derived is true for a day-weighted average of the monthly contracts
	// (NBP quarters, seasons and years), not an exchange settlement.
	Derived bool `json:"derived"`
}

// SettlementCurve is the response from /v1/futures/nbp-gas and
// /v1/futures/irish-power: every contract settled on one trading date.
type SettlementCurve struct {
	Name     string `json:"name"`
	Exchange string `json:"exchange"`
	// Currency is "GBp" (pence sterling, not pounds) for NBP and "EUR" for
	// Irish power.
	Currency string `json:"currency"`
	// Unit is "pence per therm" or "EUR per MWh".
	Unit      string `json:"unit"`
	Note      string `json:"note,omitempty"`
	TradeDate string `json:"trade_date"`
	// Stale is true when the newest curve is more than five days old.
	Stale     bool                 `json:"stale"`
	Contracts []SettlementContract `json:"contracts"`
}

// DailySettlement is one trading date in a SettlementHistory.
type DailySettlement struct {
	TradeDate  string  `json:"trade_date"`
	Settlement float64 `json:"settlement"`
}

// SettlementHistory is one contract by trading date, oldest first.
type SettlementHistory struct {
	Name        string            `json:"name"`
	Exchange    string            `json:"exchange"`
	Currency    string            `json:"currency"`
	Unit        string            `json:"unit"`
	Note        string            `json:"note,omitempty"`
	Contract    string            `json:"contract"`
	Period      string            `json:"period"`
	Derived     bool              `json:"derived"`
	StartDate   string            `json:"start_date"`
	EndDate     string            `json:"end_date"`
	Count       int               `json:"count"`
	Settlements []DailySettlement `json:"settlements"`
}

// GetSettlementCurve fetches the settlement curve for one trading date.
//
// family is "nbp-gas" (or "NBP": UK NBP gas, pence per therm) or "irish-power"
// (or "ISEM": Irish SEM baseload power, EUR per MWh). date is YYYY-MM-DD; an
// empty date returns the latest available curve. Irish power is thinly traded,
// so a settlement may be an exchange estimate.
//
// Example:
//
//	curve, err := client.GetSettlementCurve(ctx, "nbp-gas", "2026-12-23")
func (c *Client) GetSettlementCurve(ctx context.Context, family, date string) (*SettlementCurve, error) {
	slug, err := settlementSlug(family)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	if date != "" {
		params.Set("date", date)
	}
	var result SettlementCurve
	if err := c.getSettlements(ctx, "/v1/futures/"+slug, params, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetSettlementHistory fetches daily settlements for one contract.
//
// family is as for GetSettlementCurve. contract is a month ("2027-01"),
// quarter ("2027-Q1"), year ("2027") or, for NBP only, a season
// ("2027-summer", "2027-winter"). startDate and endDate are YYYY-MM-DD trading
// dates at most 1830 days apart; empty values use the API defaults (the last
// 365 days).
//
// Example:
//
//	history, err := client.GetSettlementHistory(ctx, "irish-power", "2027-Q1", "2026-12-01", "")
func (c *Client) GetSettlementHistory(ctx context.Context, family, contract, startDate, endDate string) (*SettlementHistory, error) {
	slug, err := settlementSlug(family)
	if err != nil {
		return nil, err
	}
	contract = strings.TrimSpace(contract)
	if contract == "" {
		return nil, fmt.Errorf("oilpriceapi: contract is required, e.g. \"2027-01\", \"2027-Q1\" or \"2027\"")
	}
	params := url.Values{"contract": {contract}}
	if startDate != "" {
		params.Set("start_date", startDate)
	}
	if endDate != "" {
		params.Set("end_date", endDate)
	}
	var result SettlementHistory
	if err := c.getSettlements(ctx, "/v1/futures/"+slug+"/historical", params, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) getSettlements(ctx context.Context, endpoint string, params url.Values, result interface{}) error {
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	resp, err := c.doRequest(ctx, "GET", endpoint, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.handleError(resp)
	}
	return json.NewDecoder(resp.Body).Decode(result)
}

func settlementSlug(family string) (string, error) {
	slug := futuresSlug(family)
	if !settlementCurveSlugs[slug] {
		return "", fmt.Errorf("oilpriceapi: settlement curves are available for \"nbp-gas\" and \"irish-power\", got %q", family)
	}
	return slug, nil
}

// rejectSettlementCurve stops a FuturesResponse decode of a settlement curve,
// which would report every LastPrice as zero.
func rejectSettlementCurve(slug string) error {
	if settlementCurveSlugs[slug] {
		return fmt.Errorf("oilpriceapi: %q is a daily settlement curve: use GetSettlementCurve or GetSettlementHistory", slug)
	}
	return nil
}
