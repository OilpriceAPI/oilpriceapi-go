package oilpriceapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	// MaxBunkerComparePorts is the maximum number of ports accepted by
	// GET /v1/bunker-fuels/compare.
	MaxBunkerComparePorts = 10
)

// BunkerPortInfo describes a bunkering port returned on port-scoped bunker
// fuel responses.
type BunkerPortInfo struct {
	Code       string `json:"code"`
	Name       string `json:"name"`
	Country    string `json:"country"`
	Timezone   string `json:"timezone,omitempty"`
	VolumeRank *int   `json:"volume_rank,omitempty"`
}

// BunkerFuelPrice represents a single fuel-grade price at a port.
type BunkerFuelPrice struct {
	Grade         string   `json:"grade"`
	GradeName     string   `json:"grade_name,omitempty"`
	Price         float64  `json:"price"`
	Currency      string   `json:"currency"`
	Unit          string   `json:"unit"`
	Change24h     *float64 `json:"change_24h,omitempty"`
	ChangePct24h  *float64 `json:"change_pct_24h,omitempty"`
	SupplierCount *int     `json:"supplier_count,omitempty"`
	Availability  string   `json:"availability,omitempty"`
	PriceType     string   `json:"price_type,omitempty"`
	AgeHours      *float64 `json:"age_hours,omitempty"`
	LastUpdated   string   `json:"last_updated,omitempty"`
}

// BunkerPortEntry pairs port metadata with its per-grade bunker prices.
type BunkerPortEntry struct {
	Port   BunkerPortInfo    `json:"port"`
	Prices []BunkerFuelPrice `json:"prices"`
}

// BunkerResponseMetadata carries response metadata for bunker fuel endpoints.
type BunkerResponseMetadata struct {
	RequestID                 string `json:"request_id,omitempty"`
	Timestamp                 string `json:"timestamp,omitempty"`
	CacheTTL                  int    `json:"cache_ttl,omitempty"`
	DataSource                string `json:"data_source,omitempty"`
	Currency                  string `json:"currency,omitempty"`
	Unit                      string `json:"unit,omitempty"`
	PortCount                 int    `json:"port_count,omitempty"`
	RequestedPortCount        int    `json:"requested_port_count,omitempty"`
	IncludesBrokerIndications bool   `json:"includes_broker_indications,omitempty"`
}

// BunkerAllPricesData is the data payload returned by GET /v1/bunker-fuels/all.
type BunkerAllPricesData struct {
	Ports    map[string]BunkerPortEntry `json:"ports"`
	Missing  []string                   `json:"missing,omitempty"`
	Metadata BunkerResponseMetadata     `json:"metadata"`
}

// BunkerAllPricesResponse is the envelope returned by GET /v1/bunker-fuels/all.
type BunkerAllPricesResponse struct {
	Status string              `json:"status,omitempty"`
	Data   BunkerAllPricesData `json:"data"`
}

// BunkerPortData is the data payload returned by GET /v1/bunker-fuels/ports/{port_code}.
type BunkerPortData struct {
	Port     BunkerPortInfo         `json:"port"`
	Prices   []BunkerFuelPrice      `json:"prices"`
	Spreads  map[string]interface{} `json:"spreads,omitempty"`
	Metadata BunkerResponseMetadata `json:"metadata"`
}

// BunkerPortResponse is the envelope returned by GET /v1/bunker-fuels/ports/{port_code}.
type BunkerPortResponse struct {
	Status string         `json:"status,omitempty"`
	Data   BunkerPortData `json:"data"`
}

// BunkerCompareData is the data payload returned by GET /v1/bunker-fuels/compare.
type BunkerCompareData struct {
	Comparison map[string]BunkerPortEntry `json:"comparison,omitempty"`
	Ports      map[string]BunkerPortEntry `json:"ports,omitempty"`
	Spreads    map[string]interface{}     `json:"spreads,omitempty"`
	Metadata   BunkerResponseMetadata     `json:"metadata,omitempty"`
}

// BunkerCompareResponse is the envelope returned by GET /v1/bunker-fuels/compare.
type BunkerCompareResponse struct {
	Status string            `json:"status,omitempty"`
	Data   BunkerCompareData `json:"data"`
}

// BunkerOptions holds optional query filters for bunker fuel endpoints.
type BunkerOptions struct {
	Ports              []string
	Grade              string
	IncludeIndications bool
}

// BunkerOption configures a bunker fuel request.
type BunkerOption func(*BunkerOptions)

// WithBunkerPorts restricts GET /v1/bunker-fuels/all to the given port codes
// (3-letter shorthand such as "SIN", "RTM", "FUJ" or 5-letter UN/LOCODEs such
// as "SGSIN", "NLRTM").
func WithBunkerPorts(ports ...string) BunkerOption {
	return func(o *BunkerOptions) {
		for _, p := range ports {
			if trimmed := strings.ToUpper(strings.TrimSpace(p)); trimmed != "" {
				o.Ports = append(o.Ports, trimmed)
			}
		}
	}
}

// WithBunkerGrade filters bunker prices to a single fuel grade (for example,
// "VLSFO", "MGO", or "HSFO").
func WithBunkerGrade(grade string) BunkerOption {
	return func(o *BunkerOptions) {
		o.Grade = strings.ToUpper(strings.TrimSpace(grade))
	}
}

// WithBunkerIndications opts into including broker indication feeds alongside
// delivered spot assessments (sets include_indications=true).
func WithBunkerIndications(include bool) BunkerOption {
	return func(o *BunkerOptions) {
		o.IncludeIndications = include
	}
}

// GetBunkerPrices fetches port-specific bunker fuel prices via
// GET /v1/bunker-fuels/all. Availability varies by plan and account entitlement.
func (c *Client) GetBunkerPrices(ctx context.Context, opts ...BunkerOption) (*BunkerAllPricesResponse, error) {
	options := &BunkerOptions{}
	for _, opt := range opts {
		opt(options)
	}

	query := url.Values{}
	if len(options.Ports) > 0 {
		query.Set("ports", strings.Join(options.Ports, ","))
	}
	if options.Grade != "" {
		query.Set("grade", options.Grade)
	}
	if options.IncludeIndications {
		query.Set("include_indications", "true")
	}

	endpoint := "/v1/bunker-fuels/all"
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result BunkerAllPricesResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a bunker prices JSON envelope",
			Err:        err,
		}
	}
	return &result, nil
}

// GetBunkerPortPrice fetches bunker fuel prices and port spreads for a single
// port via GET /v1/bunker-fuels/ports/{port_code}.
//
// portCode may be a 3-letter port code ("SIN", "RTM", "FUJ") or a 5-letter
// UN/LOCODE ("SGSIN", "NLRTM").
func (c *Client) GetBunkerPortPrice(ctx context.Context, portCode string, opts ...BunkerOption) (*BunkerPortResponse, error) {
	code := strings.ToUpper(strings.TrimSpace(portCode))
	if err := validateBunkerPortCode(code); err != nil {
		return nil, err
	}

	options := &BunkerOptions{}
	for _, opt := range opts {
		opt(options)
	}

	query := url.Values{}
	if options.Grade != "" {
		query.Set("grade", options.Grade)
	}
	if options.IncludeIndications {
		query.Set("include_indications", "true")
	}

	endpoint := "/v1/bunker-fuels/ports/" + url.PathEscape(code)
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result BunkerPortResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a bunker port JSON envelope",
			Err:        err,
		}
	}
	return &result, nil
}

// CompareBunkerPorts compares bunker fuel prices across 2 to 10 ports via
// GET /v1/bunker-fuels/compare.
func (c *Client) CompareBunkerPorts(ctx context.Context, ports []string, opts ...BunkerOption) (*BunkerCompareResponse, error) {
	if len(ports) < 2 {
		return nil, &InvalidInputError{Field: "ports", Reason: "must contain at least 2 port codes"}
	}
	if len(ports) > MaxBunkerComparePorts {
		return nil, &InvalidInputError{
			Field:  "ports",
			Reason: fmt.Sprintf("must contain at most %d port codes (got %d)", MaxBunkerComparePorts, len(ports)),
		}
	}

	cleaned := make([]string, len(ports))
	for i, p := range ports {
		code := strings.ToUpper(strings.TrimSpace(p))
		if err := validateBunkerPortCode(code); err != nil {
			return nil, err
		}
		cleaned[i] = code
	}

	options := &BunkerOptions{}
	for _, opt := range opts {
		opt(options)
	}

	query := url.Values{}
	query.Set("ports", strings.Join(cleaned, ","))
	if options.Grade != "" {
		query.Set("grade", options.Grade)
	}

	endpoint := "/v1/bunker-fuels/compare?" + query.Encode()

	resp, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result BunkerCompareResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a bunker compare JSON envelope",
			Err:        err,
		}
	}
	return &result, nil
}

func validateBunkerPortCode(code string) error {
	if len(code) < 3 || len(code) > 5 {
		return &InvalidInputError{Field: "port_code", Reason: "must be a 3 to 5 letter port code (e.g. SIN, RTM, SGSIN)"}
	}
	for i := 0; i < len(code); i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return &InvalidInputError{Field: "port_code", Reason: "must contain only ASCII letters"}
		}
	}
	return nil
}
