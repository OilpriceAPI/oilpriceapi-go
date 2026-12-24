package oilpriceapi

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
)

const (
	// DefaultETagCacheMaxEntries is the default bounded capacity of the
	// client's in-memory ETag cache for GET requests.
	DefaultETagCacheMaxEntries = 256

	// maxETagCachedBodyBytes caps the size of a single response body stored in
	// the ETag cache (10 MiB) so an unexpectedly large payload cannot exhaust
	// process memory.
	maxETagCachedBodyBytes = 10 << 20
)

// ETagCacheStats summarizes the current state of the client's ETag cache.
type ETagCacheStats struct {
	Entries int
	Hits    int64
	Misses  int64
}

type etagCacheEntry struct {
	etag    string
	body    []byte
	headers http.Header
	lastUse uint64
}

// etagCache is a thread-safe, bounded in-memory store for HTTP GET responses
// carrying an ETag header. When a subsequent GET receives 304 Not Modified, the
// cached body and headers are replayed as a 200 OK response.
type etagCache struct {
	mu         sync.RWMutex
	maxEntries int
	seq        uint64
	entries    map[string]*etagCacheEntry
	hits       int64
	misses     int64
}

func newETagCache(maxEntries int) *etagCache {
	if maxEntries <= 0 {
		maxEntries = DefaultETagCacheMaxEntries
	}
	return &etagCache{
		maxEntries: maxEntries,
		entries:    make(map[string]*etagCacheEntry),
	}
}

// get returns a copy-safe snapshot of the cached entry for key, if present.
func (ec *etagCache) get(key string) *etagCacheEntry {
	if ec == nil {
		return nil
	}
	ec.mu.RLock()
	entry, ok := ec.entries[key]
	ec.mu.RUnlock()
	if !ok {
		return nil
	}
	return entry
}

func (ec *etagCache) recordHit(key string) {
	if ec == nil {
		return
	}
	ec.mu.Lock()
	ec.hits++
	if entry, ok := ec.entries[key]; ok {
		ec.seq++
		entry.lastUse = ec.seq
	}
	ec.mu.Unlock()
}

func (ec *etagCache) recordMiss() {
	if ec == nil {
		return
	}
	ec.mu.Lock()
	ec.misses++
	ec.mu.Unlock()
}

// set stores a response body and headers under key, evicting the least recently
// used entry when the cache is at capacity.
func (ec *etagCache) set(key, etag string, body []byte, headers http.Header) {
	if ec == nil || key == "" || etag == "" || len(body) > maxETagCachedBodyBytes {
		return
	}
	bodyCopy := make([]byte, len(body))
	copy(bodyCopy, body)
	headersCopy := headers.Clone()

	ec.mu.Lock()
	defer ec.mu.Unlock()

	ec.seq++
	if existing, ok := ec.entries[key]; ok {
		existing.etag = etag
		existing.body = bodyCopy
		existing.headers = headersCopy
		existing.lastUse = ec.seq
		return
	}

	for len(ec.entries) >= ec.maxEntries {
		var oldestKey string
		var oldestSeq uint64
		first := true
		for k, v := range ec.entries {
			if first || v.lastUse < oldestSeq {
				oldestKey = k
				oldestSeq = v.lastUse
				first = false
			}
		}
		if first {
			break
		}
		delete(ec.entries, oldestKey)
	}

	ec.entries[key] = &etagCacheEntry{
		etag:    etag,
		body:    bodyCopy,
		headers: headersCopy,
		lastUse: ec.seq,
	}
}

func (ec *etagCache) clear() {
	if ec == nil {
		return
	}
	ec.mu.Lock()
	ec.entries = make(map[string]*etagCacheEntry)
	ec.hits = 0
	ec.misses = 0
	ec.seq = 0
	ec.mu.Unlock()
}

func (ec *etagCache) stats() ETagCacheStats {
	if ec == nil {
		return ETagCacheStats{}
	}
	ec.mu.RLock()
	defer ec.mu.RUnlock()
	return ETagCacheStats{
		Entries: len(ec.entries),
		Hits:    ec.hits,
		Misses:  ec.misses,
	}
}

// replayCached304 builds a 200 OK response from a cached entry and merges any
// updated headers sent on the 304 Not Modified response.
func replayCached304(resp304 *http.Response, entry *etagCacheEntry) *http.Response {
	merged := entry.headers.Clone()
	if merged == nil {
		merged = make(http.Header)
	}
	for k, vals := range resp304.Header {
		copied := make([]string, len(vals))
		copy(copied, vals)
		merged[k] = copied
	}

	bodyCopy := make([]byte, len(entry.body))
	copy(bodyCopy, entry.body)

	return &http.Response{
		Status:           "200 OK",
		StatusCode:       http.StatusOK,
		Proto:            resp304.Proto,
		ProtoMajor:       resp304.ProtoMajor,
		ProtoMinor:       resp304.ProtoMinor,
		Header:           merged,
		Body:             io.NopCloser(bytes.NewReader(bodyCopy)),
		ContentLength:    int64(len(bodyCopy)),
		TransferEncoding: nil,
		Close:            false,
		Uncompressed:     resp304.Uncompressed,
		Request:          resp304.Request,
		TLS:              resp304.TLS,
	}
}

// maybeStoreETag buffers and caches a 200 GET response when an ETag header is
// present and the payload fits within maxETagCachedBodyBytes. The returned
// response always has an unread Body ready for the caller.
func (ec *etagCache) maybeStoreETag(key string, resp *http.Response) error {
	if ec == nil || resp == nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	if etag == "" {
		return nil
	}

	// Read up to maxETagCachedBodyBytes+1 to detect oversized responses without
	// allocating unbounded memory.
	limited := io.LimitReader(resp.Body, maxETagCachedBodyBytes+1)
	buf, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if len(buf) > maxETagCachedBodyBytes {
		// Too large to cache: stitch the already-read prefix back onto the
		// remaining stream so the caller still receives the complete body.
		origBody := resp.Body
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(buf), origBody),
			Closer: origBody,
		}
		return nil
	}

	_ = resp.Body.Close()
	ec.set(key, etag, buf, resp.Header)
	resp.Body = io.NopCloser(bytes.NewReader(buf))
	resp.ContentLength = int64(len(buf))
	return nil
}
