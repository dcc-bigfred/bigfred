package httpapi

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	handsetFailureWindow = time.Minute
	// handsetFailuresPerKey is per IP address and per login or handset.
	handsetFailuresPerKey = 30
	// handsetCodeFailures is for all callers together: a pairing code has only six
	// digits, so guesses must not multiply with the number of addresses.
	handsetCodeFailures = 300
	maxHandsetRateKeys  = 1024
)

type failureBucket struct {
	start time.Time
	count int
}

// failureLimiter counts failed attempts per key in a fixed window. Successes do
// not count, so a handset that reconnects often does not lock itself out.
type failureLimiter struct {
	mu      sync.Mutex
	limit   int
	buckets map[string]failureBucket
}

func newFailureLimiter(limit int) *failureLimiter {
	return &failureLimiter{limit: limit, buckets: make(map[string]failureBucket)}
}

func (l *failureLimiter) blocked(now time.Time, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		b := l.buckets[key]
		if b.count >= l.limit && now.Sub(b.start) < handsetFailureWindow {
			return true
		}
	}
	return false
}

// fail records one failure. When the table is full new keys are skipped, so a
// flood of addresses cannot lock everybody out.
func (l *failureLimiter) fail(now time.Time, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, b := range l.buckets {
		if now.Sub(b.start) >= handsetFailureWindow {
			delete(l.buckets, key)
		}
	}
	for _, key := range keys {
		b, known := l.buckets[key]
		if !known {
			if len(l.buckets) >= maxHandsetRateKeys {
				continue
			}
			b.start = now
		}
		b.count++
		l.buckets[key] = b
	}
}

type peerAddrKey struct{}

// withPeerAddr remembers the TCP peer before RealIP replaces RemoteAddr with a
// header that the caller controls.
func withPeerAddr(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerAddrKey{}, r.RemoteAddr)))
	})
}

func peerIP(r *http.Request) string {
	addr, ok := r.Context().Value(peerAddrKey{}).(string)
	if !ok {
		addr = r.RemoteAddr
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func limiterKeys(r *http.Request, subject string) []string {
	return []string{"ip:" + peerIP(r), "subject:" + strings.ToLower(subject)}
}
