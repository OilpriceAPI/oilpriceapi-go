package oilpriceapi

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	// HeaderBillingStatus carries a proactive billing status warning on API
	// responses (for example, "past_due" or "payment_failed").
	HeaderBillingStatus = "X-OilPriceAPI-Billing-Status"
	// HeaderBillingAction carries the self-serve billing portal URL associated
	// with a proactive billing warning header.
	HeaderBillingAction = "X-OilPriceAPI-Billing-Action"
)

// BillingWarning captures proactive account billing status surfaced by API
// response headers (X-OilPriceAPI-Billing-Status / X-OilPriceAPI-Billing-Action)
// or a 402 payment_failed error body.
type BillingWarning struct {
	Status    string `json:"status"`
	ActionURL string `json:"action_url,omitempty"`
	Message   string `json:"message,omitempty"`
}

// AuthenticationError is returned when API authentication fails.
type AuthenticationError struct {
	Message string
}

func (e *AuthenticationError) Error() string {
	return fmt.Sprintf("authentication error: %s", e.Message)
}

// RateLimitError is returned when the rate limit is exceeded.
type RateLimitError struct {
	Message    string
	RetryAfter int
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limit exceeded: %s (retry after %d seconds)", e.Message, e.RetryAfter)
}

// NotFoundError is returned when a resource is not found.
type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("not found: %s", e.Message)
}

// ServerError is returned when the API returns a server error.
type ServerError struct {
	Message    string
	StatusCode int
}

func (e *ServerError) Error() string {
	return fmt.Sprintf("server error (%d): %s", e.StatusCode, e.Message)
}

// APIError is a generic API error. On HTTP 402 Payment Required responses, the
// self-serve recovery URL fields are populated when present in the response
// payload or headers.
type APIError struct {
	Message               string
	StatusCode            int
	CheckoutURL           string
	CreditPackCheckoutURL string
	UpgradeURL            string
	PortalURL             string
	BillingWarning        *BillingWarning
}

// IsPaymentRequired reports whether the error originated from an HTTP 402
// Payment Required response.
func (e *APIError) IsPaymentRequired() bool {
	return e != nil && e.StatusCode == http.StatusPaymentRequired
}

// RecoveryURL returns the highest-priority self-serve recovery URL populated on
// this error, or an empty string if none were returned.
func (e *APIError) RecoveryURL() string {
	if e == nil {
		return ""
	}
	for _, candidate := range []string{
		e.CheckoutURL,
		e.CreditPackCheckoutURL,
		e.UpgradeURL,
		e.PortalURL,
	} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

func (e *APIError) Error() string {
	base := fmt.Sprintf("API error (%d): %s", e.StatusCode, e.Message)
	var links []string
	if e.CheckoutURL != "" {
		links = append(links, "checkout="+e.CheckoutURL)
	}
	if e.CreditPackCheckoutURL != "" {
		links = append(links, "credit_pack_checkout="+e.CreditPackCheckoutURL)
	}
	if e.UpgradeURL != "" {
		links = append(links, "upgrade="+e.UpgradeURL)
	}
	if e.PortalURL != "" {
		links = append(links, "portal="+e.PortalURL)
	}
	if len(links) == 0 {
		return base
	}
	return base + " [" + strings.Join(links, ", ") + "]"
}

// SignatureVerificationError is returned when offline or online Ed25519
// attestation verification fails.
type SignatureVerificationError struct {
	Reason  string
	KeyID   string
	Message string
	Err     error
}

func (e *SignatureVerificationError) Error() string {
	var b strings.Builder
	b.WriteString("signature verification failed")
	if e.Reason != "" {
		b.WriteString(" (")
		b.WriteString(e.Reason)
		b.WriteString(")")
	}
	if e.KeyID != "" {
		b.WriteString(" [kid=")
		b.WriteString(e.KeyID)
		b.WriteString("]")
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

func (e *SignatureVerificationError) Unwrap() error { return e.Err }

// StreamRejectedError is returned when the server rejects the WebSocket
// subscription. Dataset access varies by plan and account entitlement.
type StreamRejectedError struct {
	Message string
}

func (e *StreamRejectedError) Error() string {
	if e.Message == "" {
		return "stream subscription rejected: verify the API key and account entitlement at https://www.oilpriceapi.com/pricing"
	}
	return fmt.Sprintf("stream subscription rejected: %s", e.Message)
}

// InvalidPathError is returned when a request path would address something
// other than the configured API origin, or is otherwise not a valid API path.
//
// The SDK attaches the caller's API key to every request, so a path that can
// move the request to another host is a credential-transport bug rather than a
// routing convenience. Paths must be origin-relative and begin with a single
// "/" (e.g. "/v1/prices/latest"). The offending path is echoed back; the API
// key never is.
type InvalidPathError struct {
	Path   string
	Reason string
}

func (e *InvalidPathError) Error() string {
	return fmt.Sprintf("invalid API path %q: %s (paths must be origin-relative and start with a single \"/\")", e.Path, e.Reason)
}

// InvalidInputError is returned before any request is sent when a method
// argument cannot form a valid call — an empty or path-unsafe resource ID, or an
// update that sets no fields. Field names the offending argument.
type InvalidInputError struct {
	Field  string
	Reason string
}

func (e *InvalidInputError) Error() string {
	return fmt.Sprintf("invalid input: %s %s", e.Field, e.Reason)
}

// MalformedResponseError is returned when the API answers with a success status
// but the body does not carry the resource the call promises — unparseable
// JSON, a missing object, or an object for a different resource. Returning it
// prevents a zero-value struct from being mistaken for real data.
type MalformedResponseError struct {
	StatusCode int
	Reason     string
	Err        error
}

func (e *MalformedResponseError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("malformed API response (%d): %s: %v", e.StatusCode, e.Reason, e.Err)
	}
	return fmt.Sprintf("malformed API response (%d): %s", e.StatusCode, e.Reason)
}

func (e *MalformedResponseError) Unwrap() error { return e.Err }

// ConfigurationError is returned when the client is configured with a value it
// cannot act on, such as a negative retry count. It is returned from the call
// rather than panicking at construction so an option supplied from config does
// not take a process down.
type ConfigurationError struct {
	Option string
	Reason string
}

func (e *ConfigurationError) Error() string {
	return fmt.Sprintf("invalid client configuration: %s %s", e.Option, e.Reason)
}
