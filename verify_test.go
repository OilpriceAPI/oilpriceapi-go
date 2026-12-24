package oilpriceapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func signTestPayload(t *testing.T, priv ed25519.PrivateKey, kid, timestamp string, rawBody []byte) http.Header {
	t.Helper()
	sum := sha256.Sum256(rawBody)
	digest := hex.EncodeToString(sum[:])
	canonical := []byte(timestamp + "." + digest)
	sig := ed25519.Sign(priv, canonical)

	h := make(http.Header)
	h.Set(HeaderKeyID, kid)
	h.Set(HeaderSignatureAlgorithm, "Ed25519")
	h.Set(HeaderSignatureTimestamp, timestamp)
	h.Set(HeaderContentSHA256, digest)
	h.Set(HeaderSignature, "v1="+base64.RawURLEncoding.EncodeToString(sig))
	h.Set(HeaderVerifyURL, DefaultVerifyURL)
	return h
}

func makeJWK(kid string, pub ed25519.PublicKey) jwkEntry {
	return jwkEntry{
		Kty: "OKP",
		Crv: "Ed25519",
		Alg: "EdDSA",
		Use: "sig",
		Kid: kid,
		X:   base64.RawURLEncoding.EncodeToString(pub),
	}
}

func TestVerifyResponseOfflineEd25519(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}

	const kid = "opa-ed25519-2026-v1"
	var jwksHits int32

	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/jwks.json" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt32(&jwksHits, 1)
		_ = json.NewEncoder(w).Encode(jwksDocument{
			Keys: []jwkEntry{makeJWK(kid, pub)},
		})
	}))
	defer jwksServer.Close()

	verifier := NewSignatureVerifier(
		WithJWKSURL(jwksServer.URL+"/.well-known/jwks.json"),
		WithJWKSCacheTTL(time.Hour),
	)

	rawBody := []byte(`{"status":"success","data":{"code":"BRENT_CRUDE_USD","price":75.42}}`)
	ts := "2026-12-24T02:30:00Z"
	headers := signTestPayload(t, priv, kid, ts, rawBody)

	t.Run("verifies valid Ed25519 signed response and caches JWKS", func(t *testing.T) {
		receipt, err := verifier.VerifyResponse(context.Background(), rawBody, headers)
		if err != nil {
			t.Fatalf("expected valid signature, got error: %v", err)
		}
		if !receipt.Valid {
			t.Fatal("expected receipt.Valid == true")
		}
		if receipt.KeyID != kid {
			t.Errorf("expected kid %q, got %q", kid, receipt.KeyID)
		}
		if receipt.Algorithm != "Ed25519" {
			t.Errorf("expected algorithm Ed25519, got %q", receipt.Algorithm)
		}
		if receipt.Timestamp != ts {
			t.Errorf("expected timestamp %q, got %q", ts, receipt.Timestamp)
		}
		if receipt.VerifyURL != DefaultVerifyURL {
			t.Errorf("expected verify URL %q, got %q", DefaultVerifyURL, receipt.VerifyURL)
		}
		if receipt.Mode != "offline_jwks" {
			t.Errorf("expected mode offline_jwks, got %q", receipt.Mode)
		}

		// Second call must hit JWKS cache without a second HTTP fetch.
		if _, err := verifier.VerifyResponse(context.Background(), rawBody, headers); err != nil {
			t.Fatalf("second verification failed: %v", err)
		}
		if got := atomic.LoadInt32(&jwksHits); got != 1 {
			t.Errorf("expected JWKS endpoint to be fetched once (cached), got %d", got)
		}
	})

	t.Run("fails closed on tampered response body", func(t *testing.T) {
		tampered := []byte(`{"status":"success","data":{"code":"BRENT_CRUDE_USD","price":99.99}}`)
		receipt, err := verifier.VerifyResponse(context.Background(), tampered, headers)
		if err == nil {
			t.Fatal("expected error for tampered body")
		}
		if receipt == nil || receipt.Valid {
			t.Fatalf("expected invalid receipt, got %+v", receipt)
		}
		var verErr *SignatureVerificationError
		if !errors.As(err, &verErr) || verErr.Reason != "content_sha256_mismatch" {
			t.Fatalf("expected SignatureVerificationError(content_sha256_mismatch), got %T: %v", err, err)
		}
	})

	t.Run("fails closed on tampered signature", func(t *testing.T) {
		badHeaders := headers.Clone()
		badSig := make([]byte, ed25519.SignatureSize)
		badHeaders.Set(HeaderSignature, "v1="+base64.RawURLEncoding.EncodeToString(badSig))

		receipt, err := verifier.VerifyResponse(context.Background(), rawBody, badHeaders)
		if err == nil {
			t.Fatal("expected error for tampered signature")
		}
		if receipt == nil || receipt.Valid {
			t.Fatalf("expected invalid receipt, got %+v", receipt)
		}
		var verErr *SignatureVerificationError
		if !errors.As(err, &verErr) || verErr.Reason != "invalid_signature" {
			t.Fatalf("expected SignatureVerificationError(invalid_signature), got %T: %v", err, err)
		}
	})

	t.Run("fails closed on tampered timestamp", func(t *testing.T) {
		badHeaders := headers.Clone()
		badHeaders.Set(HeaderSignatureTimestamp, "2026-12-24T02:31:00Z")

		_, err := verifier.VerifyResponse(context.Background(), rawBody, badHeaders)
		var verErr *SignatureVerificationError
		if !errors.As(err, &verErr) || verErr.Reason != "invalid_signature" {
			t.Fatalf("expected invalid_signature on modified timestamp, got %v", err)
		}
	})

	t.Run("fails closed on missing or malformed headers", func(t *testing.T) {
		cases := []struct {
			name       string
			mutate     func(h http.Header)
			wantReason string
		}{
			{"missing kid", func(h http.Header) { h.Del(HeaderKeyID) }, "missing_key_id"},
			{"wrong algo", func(h http.Header) { h.Set(HeaderSignatureAlgorithm, "RS256") }, "unsupported_algorithm"},
			{"missing timestamp", func(h http.Header) { h.Del(HeaderSignatureTimestamp) }, "missing_timestamp"},
			{"missing sha256", func(h http.Header) { h.Del(HeaderContentSHA256) }, "missing_content_sha256"},
			{"missing signature", func(h http.Header) { h.Del(HeaderSignature) }, "missing_signature"},
			{"missing v1 prefix", func(h http.Header) { h.Set(HeaderSignature, "v2=abc") }, "malformed_signature"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := headers.Clone()
				tc.mutate(h)
				_, err := verifier.VerifyResponse(context.Background(), rawBody, h)
				var verErr *SignatureVerificationError
				if !errors.As(err, &verErr) || verErr.Reason != tc.wantReason {
					t.Fatalf("expected reason %q, got %v", tc.wantReason, err)
				}
			})
		}
	})
}

func TestVerifyResponseJWKSRotationAndConcurrency(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, priv2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.RWMutex
	activeKeys := []jwkEntry{makeJWK("kid-v1", pub1)}
	var fetches int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fetches, 1)
		mu.RLock()
		keys := append([]jwkEntry(nil), activeKeys...)
		mu.RUnlock()
		_ = json.NewEncoder(w).Encode(jwksDocument{Keys: keys})
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))
	rawBody := []byte(`{"status":"success","data":{"price":70.1}}`)
	ts := "2026-12-24T03:00:00Z"

	// Verify with v1 key (populates cache).
	h1 := signTestPayload(t, priv1, "kid-v1", ts, rawBody)
	if _, err := client.VerifyResponse(context.Background(), rawBody, h1); err != nil {
		t.Fatalf("v1 verify failed: %v", err)
	}
	if got := atomic.LoadInt32(&fetches); got != 1 {
		t.Fatalf("expected 1 JWKS fetch, got %d", got)
	}

	// Rotate server JWKS to include kid-v2.
	mu.Lock()
	activeKeys = []jwkEntry{makeJWK("kid-v1", pub1), makeJWK("kid-v2", pub2)}
	mu.Unlock()

	// Unknown kid-v2 must trigger automatic JWKS refresh and succeed.
	h2 := signTestPayload(t, priv2, "kid-v2", ts, rawBody)
	receipt, err := client.VerifyResponse(context.Background(), rawBody, h2)
	if err != nil {
		t.Fatalf("v2 verify after rotation failed: %v", err)
	}
	if !receipt.Valid || receipt.KeyID != "kid-v2" {
		t.Fatalf("unexpected rotated receipt: %+v", receipt)
	}
	if got := atomic.LoadInt32(&fetches); got != 2 {
		t.Fatalf("expected 2 JWKS fetches after rotation, got %d", got)
	}

	// Truly unknown kid fails cleanly after refresh.
	hUnknown := signTestPayload(t, priv2, "kid-nonexistent", ts, rawBody)
	_, err = client.VerifyResponse(context.Background(), rawBody, hUnknown)
	var verErr *SignatureVerificationError
	if !errors.As(err, &verErr) || verErr.Reason != "unknown_key_id" {
		t.Fatalf("expected unknown_key_id error, got %v", err)
	}

	// Concurrent verification stress test under -race.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			hdr := h1
			if idx%2 == 1 {
				hdr = h2
			}
			if _, err := client.VerifyResponse(context.Background(), rawBody, hdr); err != nil {
				t.Errorf("concurrent verify %d failed: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
}

func TestVerifyResponseStaticKeyZeroNetwork(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := NewSignatureVerifier(
		WithJWKSURL("http://127.0.0.1:1/unreachable"),
		WithStaticPublicKey("offline-kid", pub),
	)
	rawBody := []byte(`{"price":68.50}`)
	headers := signTestPayload(t, priv, "offline-kid", "2026-12-24T00:00:00Z", rawBody)

	receipt, err := verifier.VerifyResponse(context.Background(), rawBody, headers)
	if err != nil || !receipt.Valid {
		t.Fatalf("expected static-key offline verification to succeed, receipt=%+v err=%v", receipt, err)
	}
}

func TestVerifyOnline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/verify" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var req VerifyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("bad JSON body: %v", err)
		}
		if req.Timestamp == "" || req.Signature == "" || (req.Body == "" && req.ContentSHA256 == "") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"fail","error":{"code":"INVALID_PARAMETERS"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"valid":          true,
				"key_id":         "opa-ed25519-2026-v1",
				"algorithm":      "Ed25519",
				"content_sha256": "abc123",
				"timestamp":      req.Timestamp,
				"verified_at":    "2026-12-24T02:35:00Z",
			},
		})
	}))
	defer server.Close()

	// No API key needed for /v1/verify.
	client := NewClient("", WithBaseURL(server.URL))

	t.Run("valid online verification", func(t *testing.T) {
		receipt, err := client.VerifyOnline(context.Background(), VerifyRequest{
			Body:      `{"status":"success"}`,
			Timestamp: "2026-12-24T02:30:00Z",
			Signature: "v1=testsignature",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !receipt.Valid || receipt.KeyID != "opa-ed25519-2026-v1" || receipt.Mode != "online_api" {
			t.Fatalf("unexpected receipt: %+v", receipt)
		}
		if receipt.VerifyURL != DefaultVerifyURL {
			t.Errorf("expected verify URL %q, got %q", DefaultVerifyURL, receipt.VerifyURL)
		}
	})

	t.Run("validates missing fields before request", func(t *testing.T) {
		var inputErr *InvalidInputError
		if _, err := client.VerifyOnline(context.Background(), VerifyRequest{}); !errors.As(err, &inputErr) {
			t.Fatalf("expected *InvalidInputError, got %v", err)
		}
		if _, err := client.VerifyOnline(context.Background(), VerifyRequest{
			Timestamp: "2026-12-24T02:30:00Z",
			Signature: "v1=abc",
		}); !errors.As(err, &inputErr) {
			t.Fatalf("expected *InvalidInputError when body and content_sha256 both empty, got %v", err)
		}
	})
}

func TestClientLastSignatureReceipt(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"status":"success","data":{"code":"WTI_USD","price":71.25,"currency":"USD","unit":"barrel","updated_at":"2026-12-24T02:00:00Z"}}`)
	signed := true

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if signed {
			for k, vals := range signTestPayload(t, priv, "kid-1", "2026-12-24T02:00:00Z", payload) {
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	client := NewClient("test-key", WithBaseURL(server.URL))
	if client.LastSignatureReceipt() != nil {
		t.Fatal("expected nil receipt before first request")
	}
	if _, err := client.GetLatestPrices(context.Background(), WithCommodity("WTI_USD")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	receipt := client.LastSignatureReceipt()
	if receipt == nil || receipt.KeyID != "kid-1" || receipt.Signature == "" {
		t.Fatalf("expected captured signature receipt, got %+v", receipt)
	}

	// Unsigned response clears LastSignatureReceipt.
	signed = false
	if _, err := client.GetLatestPrices(context.Background(), WithCommodity("WTI_USD")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client.LastSignatureReceipt() != nil {
		t.Fatalf("expected nil receipt after unsigned response, got %+v", client.LastSignatureReceipt())
	}
}
