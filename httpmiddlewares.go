package main

import (
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a sliding window rate limiter: for every key (IP address)
// at most limit requests are allowed inside any period-long window.
//
// It is safe for concurrent use. It intentionally does not use an external
// store: the previous implementation (swirl + its in-memory store) shared one
// map between goroutines without locking, which crashed the whole game server
// with "concurrent map read and map write" under parallel downloads.
type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	period  time.Duration
	windows map[string][]time.Time
	lastGC  time.Time
}

func newRateLimiter(limit int, period time.Duration) *rateLimiter {
	return &rateLimiter{
		limit:   limit,
		period:  period,
		windows: make(map[string][]time.Time),
		lastGC:  time.Now(),
	}
}

// Allow reports whether a request from key is allowed. If it is not,
// retryAfter tells how long the caller should wait before the next try.
func (l *rateLimiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	threshold := now.Add(-l.period)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.gcLocked(now)

	hits := l.windows[key]

	// Drop timestamps that left the sliding window.
	expired := 0
	for expired < len(hits) && !hits[expired].After(threshold) {
		expired++
	}
	hits = hits[expired:]

	if len(hits) >= l.limit {
		retryAfter := hits[0].Add(l.period).Sub(now)
		l.windows[key] = hits

		return false, retryAfter
	}

	l.windows[key] = append(hits, now)

	return true, 0
}

// gcLocked drops IPs that had no requests during the last period so the map
// does not grow forever. Must be called with l.mu held.
func (l *rateLimiter) gcLocked(now time.Time) {
	if now.Sub(l.lastGC) < l.period {
		return
	}

	l.lastGC = now
	threshold := now.Add(-l.period)

	for key, hits := range l.windows {
		if len(hits) == 0 || !hits[len(hits)-1].After(threshold) {
			delete(l.windows, key)
		}
	}
}

func rateLimitMiddleware(next http.Handler, limiter *rateLimiter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			// Never fail the request because of the limiter.
			ip = r.RemoteAddr
		}

		allowed, retryAfter := limiter.Allow(ip)
		if !allowed {
			seconds := int64(retryAfter / time.Second)
			if retryAfter%time.Second != 0 {
				seconds++
			}
			if seconds < 1 {
				seconds = 1
			}

			slog.Info("Rate limit exceeded",
				"ip", ip,
				"retry_after", seconds,
			)

			w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)

			return
		}

		next.ServeHTTP(w, r)
	})
}

func ipBlockMiddleware(next http.Handler, blockList []string) http.Handler {
	blockedSubnets := make([]*net.IPNet, 0, len(blockList))
	blockedIPs := make(map[string]struct{}, len(blockList))

	for _, item := range blockList {
		if strings.Contains(item, "/") {
			_, ipNet, err := net.ParseCIDR(item)

			if err != nil {
				slog.Error("Failed to parse CIDR", "cidr", item, "error", err)

				continue
			}

			blockedSubnets = append(blockedSubnets, ipNet)
		} else if strings.Contains(item, "-") {
			parts := strings.Split(item, "-")
			if len(parts) != 2 {
				slog.Error("Invalid range", "range", item)

				continue
			}

			start := net.ParseIP(parts[0])
			end := net.ParseIP(parts[1])
			if start == nil || end == nil {
				slog.Error("Failed to parse IP range", "range", item)

				continue
			}

			ipNet := IPToCidr(start, end)
			if ipNet == nil {
				slog.Error("Failed to create CIDR from range", "range", item)

				continue
			}

			blockedSubnets = append(blockedSubnets, ipNet)
		} else {
			parsed := net.ParseIP(item)
			if parsed != nil {
				blockedIPs[item] = struct{}{}
			}
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			slog.Error("Failed to split remote address", "error", err)

			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		if _, blocked := blockedIPs[ip]; blocked {
			slog.Info("Blocked IP", "ip", ip)

			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}

		for _, ipNet := range blockedSubnets {
			if ipNet.Contains(net.ParseIP(ip)) {
				slog.Info("Blocked IP", "ip", ip)

				http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// IPToCidr https://github.com/raspi/ip-range-to-CIDR/blob/master/lib/cidr.go
func IPToCidr(start, end net.IP) *net.IPNet {
	if !((start.To4() != nil && end.To4() != nil) || (start.To16() != nil && end.To16() != nil)) {
		return nil
	}

	if start.To4() != nil {
		start = start.To4()
	} else {
		start = start.To16()
	}

	if end.To4() != nil {
		end = end.To4()
	} else {
		end = end.To16()
	}

	mask := make([]byte, len(start))

	for idx := range start {
		mask[idx] = 255 - (start[idx] ^ end[idx])
	}

	return &net.IPNet{
		IP:   start,
		Mask: mask,
	}
}
