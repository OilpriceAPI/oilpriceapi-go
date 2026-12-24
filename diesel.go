package oilpriceapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// DieselRegionalAverage represents the regional or state average retail diesel
// price returned by GET /v1/diesel-prices and POST /v1/diesel-prices/stations.
type DieselRegionalAverage struct {
	Price       float64 `json:"price"`
	Currency    string  `json:"currency"`
	Unit        string  `json:"unit"`
	Region      string  `json:"region"`
	Granularity string  `json:"granularity"`
	Source      string  `json:"source"`
	UpdatedAt   string  `json:"updated_at,omitempty"`
}

// DieselLocation describes how the requested location was resolved.
type DieselLocation struct {
	Type      string  `json:"type"`
	StateCode string  `json:"state_code,omitempty"`
	Zip       string  `json:"zip,omitempty"`
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`
	Note      string  `json:"note,omitempty"`
}

// DieselPriceData is the data payload returned by GET /v1/diesel-prices.
type DieselPriceData struct {
	RegionalAverage DieselRegionalAverage `json:"regional_average"`
	Location        DieselLocation        `json:"location"`
}

// DieselPriceResponse is the envelope returned by GET /v1/diesel-prices.
type DieselPriceResponse struct {
	Status string          `json:"status"`
	Data   DieselPriceData `json:"data"`
}

// DieselPriceOptions holds query filters for GetDieselPrice.
type DieselPriceOptions struct {
	State     string
	Zip       string
	Lat       float64
	Lng       float64
	hasCoords bool
}

// DieselPriceOption configures a GetDieselPrice request.
type DieselPriceOption func(*DieselPriceOptions)

// WithDieselState filters GET /v1/diesel-prices by a two-letter US state code
// (for example, "CA" or "TX").
func WithDieselState(state string) DieselPriceOption {
	return func(o *DieselPriceOptions) {
		o.State = strings.ToUpper(strings.TrimSpace(state))
	}
}

// WithDieselZip filters GET /v1/diesel-prices by a US ZIP code.
func WithDieselZip(zip string) DieselPriceOption {
	return func(o *DieselPriceOptions) {
		o.Zip = strings.TrimSpace(zip)
	}
}

// WithDieselCoordinates filters GET /v1/diesel-prices by latitude and longitude.
func WithDieselCoordinates(lat, lng float64) DieselPriceOption {
	return func(o *DieselPriceOptions) {
		o.Lat = lat
		o.Lng = lng
		o.hasCoords = true
	}
}

// DieselStationsInput contains parameters for POST /v1/diesel-prices/stations.
type DieselStationsInput struct {
	Lat      float64 `json:"lat"`
	Lng      float64 `json:"lng"`
	Radius   int     `json:"radius,omitempty"`
	FuelType string  `json:"fuel_type,omitempty"`
}

// DieselStationLocation holds geographic coordinates for a diesel station.
type DieselStationLocation struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// DieselStation represents a single station price returned by
// POST /v1/diesel-prices/stations.
type DieselStation struct {
	Name           string                `json:"name"`
	Address        string                `json:"address"`
	Location       DieselStationLocation `json:"location"`
	DieselPrice    float64               `json:"diesel_price"`
	FormattedPrice string                `json:"formatted_price,omitempty"`
	Currency       string                `json:"currency"`
	Unit           string                `json:"unit"`
	PriceDelta     *float64              `json:"price_delta,omitempty"`
	PriceVsAverage string                `json:"price_vs_average,omitempty"`
	FuelTypes      []string              `json:"fuel_types,omitempty"`
	LastUpdated    string                `json:"last_updated,omitempty"`
}

// DieselSearchArea describes the geographic search area for a stations query.
type DieselSearchArea struct {
	Center       DieselStationLocation `json:"center"`
	RadiusMeters int                   `json:"radius_meters"`
	RadiusMiles  float64               `json:"radius_miles"`
}

// DieselStationsMetadata carries metadata for a stations response.
type DieselStationsMetadata struct {
	TotalStations int     `json:"total_stations"`
	Source        string  `json:"source"`
	Cached        bool    `json:"cached"`
	APICost       float64 `json:"api_cost,omitempty"`
	Timestamp     string  `json:"timestamp,omitempty"`
	CacheAgeHours float64 `json:"cache_age_hours,omitempty"`
}

// DieselStationsData is the data payload returned by POST /v1/diesel-prices/stations.
type DieselStationsData struct {
	RegionalAverage DieselRegionalAverage  `json:"regional_average"`
	Stations        []DieselStation        `json:"stations"`
	SearchArea      DieselSearchArea       `json:"search_area"`
	Metadata        DieselStationsMetadata `json:"metadata"`
	FuelType        string                 `json:"fuel_type,omitempty"`
	Error           string                 `json:"error,omitempty"`
}

// DieselStationsResponse is the envelope returned by POST /v1/diesel-prices/stations.
type DieselStationsResponse struct {
	Status string             `json:"status"`
	Data   DieselStationsData `json:"data"`
}

// GetDieselPrice fetches US retail diesel prices via GET /v1/diesel-prices.
// Without options it returns the national average; pass WithDieselState,
// WithDieselZip, or WithDieselCoordinates to scope to a location.
func (c *Client) GetDieselPrice(ctx context.Context, opts ...DieselPriceOption) (*DieselPriceResponse, error) {
	options := &DieselPriceOptions{}
	for _, opt := range opts {
		opt(options)
	}

	query := url.Values{}
	if options.State != "" {
		query.Set("state", options.State)
	}
	if options.Zip != "" {
		query.Set("zip", options.Zip)
	}
	if options.hasCoords {
		query.Set("lat", strconv.FormatFloat(options.Lat, 'f', -1, 64))
		query.Set("lng", strconv.FormatFloat(options.Lng, 'f', -1, 64))
	}

	endpoint := "/v1/diesel-prices"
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

	var result DieselPriceResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a diesel price JSON envelope",
			Err:        err,
		}
	}
	return &result, nil
}

// GetDieselPriceByState is a convenience helper for fetching the diesel price
// for a two-letter US state code (for example, "CA" or "TX").
func (c *Client) GetDieselPriceByState(ctx context.Context, state string) (*DieselPriceResponse, error) {
	code := strings.ToUpper(strings.TrimSpace(state))
	if len(code) != 2 {
		return nil, &InvalidInputError{Field: "state", Reason: "must be a two-letter US state code"}
	}
	return c.GetDieselPrice(ctx, WithDieselState(code))
}

// GetDieselStations fetches nearby station-level diesel prices via
// POST /v1/diesel-prices/stations.
func (c *Client) GetDieselStations(ctx context.Context, input DieselStationsInput) (*DieselStationsResponse, error) {
	if input.Lat < -90 || input.Lat > 90 {
		return nil, &InvalidInputError{Field: "lat", Reason: fmt.Sprintf("must be between -90 and 90 (got %v)", input.Lat)}
	}
	if input.Lng < -180 || input.Lng > 180 {
		return nil, &InvalidInputError{Field: "lng", Reason: fmt.Sprintf("must be between -180 and 180 (got %v)", input.Lng)}
	}
	if input.Radius < 0 {
		return nil, &InvalidInputError{Field: "radius", Reason: "must not be negative"}
	}

	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}

	resp, err := c.doRequest(ctx, http.MethodPost, "/v1/diesel-prices/stations", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result DieselStationsResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a diesel stations JSON envelope",
			Err:        err,
		}
	}
	return &result, nil
}
