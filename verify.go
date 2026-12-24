package oilpriceapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// HeaderKeyID names the signing key identifier (RFC 8037 JWK kid).
	HeaderKeyID = "X-OilPriceAPI-Key-Id"
	// HeaderSignatureAlgorithm names the signature algorithm ("Ed25519").
	HeaderSignatureAlgorithm = "X-OilPriceAPI-Signature-Algorithm"
	// HeaderSignatureTimestamp carries the ISO-8601 UTC signing timestamp.
	HeaderSignatureTimestamp = "X-OilPriceAPI-Signature-Timestamp"
	// HeaderContentSHA256 carries the lowercase hex SHA-256 of the raw response bytes.
	HeaderContentSHA256 = "X-OilPriceAPI-Content-SHA256"
	// HeaderSignature carries the versioned Ed25519 signature ("v1=<base64url>").
	HeaderSignature = "X-OilPriceAPI-Signature"
	// HeaderVerifyURL carries the public verification portal URL for the receipt.
	HeaderVerifyURL = "X-OilPriceAPI-Verify-URL"

	// DefaultJWKSURL is the public OilPriceAPI Ed25519 JWKS endpoint.
	DefaultJWKSURL = DefaultBaseURL + "/.well-known/jwks.json"
	// DefaultVerifyURL is the public OilPriceAPI receipt verification page.
	DefaultVerifyURL = "https://www.oilpriceapi.com/verify"
	// DefaultJWKSCacheTTL is the default time-to-live for cached JWKS keys.
	DefaultJWKSCacheTTL = time.Hour

	ed25519AlgorithmName = "Ed25519"
	signaturePrefixV1    = "v1="
	maxJWKSResponseBytes = 1 << 20 // 1 MiB
)

// SignatureReceipt describes the cryptographic attestation attached to an
// OilPriceAPI response, along with verification results when verified offline
// via JWKS or online via POST /v1/verify.
type SignatureReceipt struct {
	Valid         bool   `json:"valid"`
	KeyID         string `json:"key_id,omitempty"`
	Algorithm     string `json:"algorithm,omitempty"`
	Timestamp     string `json:"timestamp,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	Signature     string `json:"signature,omitempty"`
	VerifyURL     string `json:"verify_url,omitempty"`
	VerifiedAt    string `json:"verified_at,omitempty"`
	Mode          string `json:"mode,omitempty"`
}

// VerifyRequest is the JSON payload sent to POST /v1/verify.
//
// Provide Timestamp, Signature, and either Body (raw response body string) or
// ContentSHA256 (64-character lowercase hex SHA-256 digest).
type VerifyRequest struct {
	Body          string `json:"body,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	Timestamp     string `json:"timestamp"`
	Signature     string `json:"signature"`
}

type verifyOnlineResponse struct {
	Status string           `json:"status"`
	Data   SignatureReceipt `json:"data"`
}

// jwkEntry models an RFC 8037 OKP Ed25519 JWK served by /.well-known/jwks.json.
type jwkEntry struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Alg string `json:"alg,omitempty"`
	Use string `json:"use,omitempty"`
	Kid string `json:"kid"`
	X   string `json:"x"`
}

type jwksDocument struct {
	Keys []jwkEntry `json:"keys"`
}

// VerifierOption configures a SignatureVerifier.
type VerifierOption func(*SignatureVerifier)

// WithJWKSURL sets the JWKS endpoint used for offline Ed25519 verification.
func WithJWKSURL(jwksURL string) VerifierOption {
	return func(v *SignatureVerifier) {
		if strings.TrimSpace(jwksURL) != "" {
			v.jwksURL = strings.TrimSpace(jwksURL)
		}
	}
}

// WithJWKSCacheTTL sets how long fetched JWKS keys are cached before refresh.
// A non-positive value restores DefaultJWKSCacheTTL.
func WithJWKSCacheTTL(ttl time.Duration) VerifierOption {
	return func(v *SignatureVerifier) {
		if ttl <= 0 {
			ttl = DefaultJWKSCacheTTL
		}
		v.cacheTTL = ttl
	}
}

// WithVerifierHTTPClient sets the HTTP client used to fetch JWKS documents.
// A nil client is ignored.
func WithVerifierHTTPClient(client *http.Client) VerifierOption {
	return func(v *SignatureVerifier) {
		if client != nil {
			v.httpClient = client
		}
	}
}

// WithStaticPublicKey pins an Ed25519 public key for a kid directly on the
// verifier (useful for air-gapped environments and deterministic tests).
func WithStaticPublicKey(kid string, pub ed25519.PublicKey) VerifierOption {
	return func(v *SignatureVerifier) {
		if kid == "" || len(pub) != ed25519.PublicKeySize {
			return
		}
		if v.staticKeys == nil {
			v.staticKeys = make(map[string]ed25519.PublicKey)
		}
		keyCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(keyCopy, pub)
		v.staticKeys[kid] = keyCopy
	}
}

// SignatureVerifier verifies OilPriceAPI Ed25519 response signatures offline
// using the Go standard library (crypto/ed25519, crypto/sha256, crypto/subtle,
// encoding/base64) with a thread-safe TTL-cached JWKS key ring and automatic
// refresh on unknown key IDs (key rotation).
type SignatureVerifier struct {
	jwksURL    string
	cacheTTL   time.Duration
	httpClient *http.Client
	staticKeys map[string]ed25519.PublicKey

	mu        sync.RWMutex
	keys      map[string]ed25519.PublicKey
	fetchedAt time.Time
	now       func() time.Time
}

// NewSignatureVerifier creates a zero-dependency Ed25519 SignatureVerifier.
func NewSignatureVerifier(opts ...VerifierOption) *SignatureVerifier {
	v := &SignatureVerifier{
		jwksURL:    DefaultJWKSURL,
		cacheTTL:   DefaultJWKSCacheTTL,
		httpClient: &http.Client{Timeout: DefaultTimeout},
		now:        time.Now,
	}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

var defaultSignatureVerifier = NewSignatureVerifier()

// VerifyResponse verifies an OilPriceAPI HTTP response offline against the
// public OilPriceAPI JWKS endpoint using Ed25519 and constant-time SHA-256
// content digest comparison.
func VerifyResponse(ctx context.Context, rawBody []byte, headers http.Header) (*SignatureReceipt, error) {
	return defaultSignatureVerifier.VerifyResponse(ctx, rawBody, headers)
}

// ExtractSignatureReceipt reads the X-OilPriceAPI-* attestation headers into a
// SignatureReceipt without performing cryptographic verification. It returns
// nil when no signature header is present.
func ExtractSignatureReceipt(headers http.Header) *SignatureReceipt {
	if headers == nil {
		return nil
	}
	sig := strings.TrimSpace(headers.Get(HeaderSignature))
	if sig == "" {
		return nil
	}
	verifyURL := strings.TrimSpace(headers.Get(HeaderVerifyURL))
	if verifyURL == "" {
		verifyURL = DefaultVerifyURL
	}
	return &SignatureReceipt{
		Valid:         false,
		KeyID:         strings.TrimSpace(headers.Get(HeaderKeyID)),
		Algorithm:     strings.TrimSpace(headers.Get(HeaderSignatureAlgorithm)),
		Timestamp:     strings.TrimSpace(headers.Get(HeaderSignatureTimestamp)),
		ContentSHA256: strings.ToLower(strings.TrimSpace(headers.Get(HeaderContentSHA256))),
		Signature:     sig,
		VerifyURL:     verifyURL,
		Mode:          "unverified_headers",
	}
}

// ClearCache clears the cached JWKS keys so the next verification fetches fresh
// keys from the JWKS endpoint.
func (v *SignatureVerifier) ClearCache() {
	v.mu.Lock()
	v.keys = nil
	v.fetchedAt = time.Time{}
	v.mu.Unlock()
}

// VerifyResponse verifies rawBody and headers offline using Ed25519.
//
// Steps performed:
//  1. Validates required X-OilPriceAPI-* headers and Ed25519 algorithm.
//  2. Computes SHA-256 of rawBody and compares it against
//     X-OilPriceAPI-Content-SHA256 using crypto/subtle.ConstantTimeCompare.
//  3. Resolves the 32-byte Ed25519 public key for X-OilPriceAPI-Key-Id from the
//     TTL-cached JWKS key ring, refreshing JWKS automatically if the kid is
//     not found (key rotation).
//  4. Decodes X-OilPriceAPI-Signature ("v1=<base64url>") and verifies
//     ed25519.Verify(pubKey, []byte(timestamp+"."+computedSha256Hex), sigBytes).
func (v *SignatureVerifier) VerifyResponse(ctx context.Context, rawBody []byte, headers http.Header) (*SignatureReceipt, error) {
	keyID := strings.TrimSpace(headers.Get(HeaderKeyID))
	algorithm := strings.TrimSpace(headers.Get(HeaderSignatureAlgorithm))
	timestamp := strings.TrimSpace(headers.Get(HeaderSignatureTimestamp))
	headerSHA := strings.ToLower(strings.TrimSpace(headers.Get(HeaderContentSHA256)))
	signature := strings.TrimSpace(headers.Get(HeaderSignature))
	verifyURL := strings.TrimSpace(headers.Get(HeaderVerifyURL))
	if verifyURL == "" {
		verifyURL = DefaultVerifyURL
	}

	sum := sha256.Sum256(rawBody)
	computedSHA := hex.EncodeToString(sum[:])

	receipt := &SignatureReceipt{
		Valid:         false,
		KeyID:         keyID,
		Algorithm:     algorithm,
		Timestamp:     timestamp,
		ContentSHA256: computedSHA,
		Signature:     signature,
		VerifyURL:     verifyURL,
		Mode:          "offline_jwks",
	}

	if keyID == "" {
		return receipt, &SignatureVerificationError{
			Reason:  "missing_key_id",
			Message: fmt.Sprintf("missing required header %s", HeaderKeyID),
		}
	}
	if algorithm != "" && !strings.EqualFold(algorithm, ed25519AlgorithmName) {
		return receipt, &SignatureVerificationError{
			Reason:  "unsupported_algorithm",
			KeyID:   keyID,
			Message: fmt.Sprintf("unsupported signature algorithm %q (expected %s)", algorithm, ed25519AlgorithmName),
		}
	}
	if algorithm == "" {
		receipt.Algorithm = ed25519AlgorithmName
	}
	if timestamp == "" {
		return receipt, &SignatureVerificationError{
			Reason:  "missing_timestamp",
			KeyID:   keyID,
			Message: fmt.Sprintf("missing required header %s", HeaderSignatureTimestamp),
		}
	}
	if headerSHA == "" {
		return receipt, &SignatureVerificationError{
			Reason:  "missing_content_sha256",
			KeyID:   keyID,
			Message: fmt.Sprintf("missing required header %s", HeaderContentSHA256),
		}
	}
	if signature == "" {
		return receipt, &SignatureVerificationError{
			Reason:  "missing_signature",
			KeyID:   keyID,
			Message: fmt.Sprintf("missing required header %s", HeaderSignature),
		}
	}

	// Constant-time comparison of the SHA-256 hex digest.
	if len(headerSHA) != len(computedSHA) ||
		subtle.ConstantTimeCompare([]byte(headerSHA), []byte(computedSHA)) != 1 {
		return receipt, &SignatureVerificationError{
			Reason:  "content_sha256_mismatch",
			KeyID:   keyID,
			Message: "response body SHA-256 does not match X-OilPriceAPI-Content-SHA256 header",
		}
	}

	sigBytes, err := decodeEd25519Signature(signature)
	if err != nil {
		return receipt, &SignatureVerificationError{
			Reason:  "malformed_signature",
			KeyID:   keyID,
			Message: err.Error(),
		}
	}

	pubKey, err := v.resolvePublicKey(ctx, keyID)
	if err != nil {
		return receipt, err
	}

	canonicalMsg := []byte(timestamp + "." + computedSHA)
	if !ed25519.Verify(pubKey, canonicalMsg, sigBytes) {
		return receipt, &SignatureVerificationError{
			Reason:  "invalid_signature",
			KeyID:   keyID,
			Message: "Ed25519 signature verification failed",
		}
	}

	receipt.Valid = true
	receipt.Algorithm = ed25519AlgorithmName
	receipt.VerifiedAt = v.now().UTC().Format(time.RFC3339)
	return receipt, nil
}

func decodeEd25519Signature(header string) ([]byte, error) {
	if !strings.HasPrefix(header, signaturePrefixV1) {
		return nil, fmt.Errorf("signature must start with %q", signaturePrefixV1)
	}
	encoded := strings.TrimPrefix(header, signaturePrefixV1)
	if encoded == "" {
		return nil, fmt.Errorf("signature payload is empty")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil {
		return nil, fmt.Errorf("invalid base64url signature: %w", err)
	}
	if len(decoded) != ed25519.SignatureSize {
		return nil, fmt.Errorf("unexpected Ed25519 signature length %d (expected %d)", len(decoded), ed25519.SignatureSize)
	}
	return decoded, nil
}

func (v *SignatureVerifier) resolvePublicKey(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	if staticKey, ok := v.staticKeys[kid]; ok {
		return staticKey, nil
	}

	now := v.now()
	v.mu.RLock()
	fresh := v.keys != nil && now.Sub(v.fetchedAt) < v.cacheTTL
	pub, ok := v.keys[kid]
	v.mu.RUnlock()

	if fresh && ok {
		return pub, nil
	}

	// Cache is empty, expired, or does not contain kid (possible key rotation):
	// fetch a fresh JWKS document.
	keys, err := v.fetchJWKS(ctx)
	if err != nil {
		return nil, &SignatureVerificationError{
			Reason:  "jwks_fetch_failed",
			KeyID:   kid,
			Message: "failed to fetch JWKS public keys",
			Err:     err,
		}
	}

	v.mu.Lock()
	v.keys = keys
	v.fetchedAt = v.now()
	pub, ok = v.keys[kid]
	v.mu.Unlock()

	if !ok {
		return nil, &SignatureVerificationError{
			Reason:  "unknown_key_id",
			KeyID:   kid,
			Message: fmt.Sprintf("signing key %q not found in JWKS", kid),
		}
	}
	return pub, nil
}

func (v *SignatureVerifier) fetchJWKS(ctx context.Context) (map[string]ed25519.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", fmt.Sprintf("oilpriceapi-go/%s", Version))

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSResponseBytes))
	if err != nil {
		return nil, err
	}

	var doc jwksDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("invalid JWKS JSON: %w", err)
	}

	keys := make(map[string]ed25519.PublicKey, len(doc.Keys))
	for _, entry := range doc.Keys {
		if entry.Kty != "OKP" || entry.Crv != ed25519AlgorithmName || entry.Kid == "" || entry.X == "" {
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(entry.X, "="))
		if err != nil || len(raw) != ed25519.PublicKeySize {
			continue
		}
		keys[entry.Kid] = ed25519.PublicKey(raw)
	}
	return keys, nil
}

// signatureVerifier returns the client's lazily initialized SignatureVerifier
// bound to the client's baseURL and HTTP client.
func (c *Client) signatureVerifier() *SignatureVerifier {
	c.mu.RLock()
	v := c.verifier
	c.mu.RUnlock()
	if v != nil {
		return v
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.verifier == nil {
		jwksURL := strings.TrimRight(c.baseURL, "/") + "/.well-known/jwks.json"
		c.verifier = NewSignatureVerifier(
			WithJWKSURL(jwksURL),
			WithVerifierHTTPClient(c.httpClient),
		)
	}
	return c.verifier
}

// VerifyResponse verifies an HTTP response offline against the client's
// /.well-known/jwks.json endpoint using zero-dependency Ed25519 verification.
func (c *Client) VerifyResponse(ctx context.Context, rawBody []byte, headers http.Header) (*SignatureReceipt, error) {
	return c.signatureVerifier().VerifyResponse(ctx, rawBody, headers)
}

// VerifyOnline verifies a signed response online via POST /v1/verify and
// returns a typed SignatureReceipt. The endpoint is public and does not require
// an API key.
func (c *Client) VerifyOnline(ctx context.Context, req VerifyRequest) (*SignatureReceipt, error) {
	if strings.TrimSpace(req.Timestamp) == "" {
		return nil, &InvalidInputError{Field: "timestamp", Reason: "is required"}
	}
	if strings.TrimSpace(req.Signature) == "" {
		return nil, &InvalidInputError{Field: "signature", Reason: "is required"}
	}
	if req.Body == "" && strings.TrimSpace(req.ContentSHA256) == "" {
		return nil, &InvalidInputError{Field: "body", Reason: "or content_sha256 is required"}
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	resp, err := c.doRequest(ctx, http.MethodPost, "/v1/verify", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.handleError(resp)
	}

	var result verifyOnlineResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, &MalformedResponseError{
			StatusCode: resp.StatusCode,
			Reason:     "body is not a verify response JSON envelope",
			Err:        err,
		}
	}

	receipt := result.Data
	receipt.Signature = req.Signature
	if receipt.VerifyURL == "" {
		receipt.VerifyURL = DefaultVerifyURL
	}
	receipt.Mode = "online_api"
	return &receipt, nil
}
