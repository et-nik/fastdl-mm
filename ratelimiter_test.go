package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimiterAllowsConfiguredLimit(t *testing.T) {
	limiter := newRateLimiter(3, 200*time.Millisecond)

	for i := 0; i < 3; i++ {
		if allowed, _ := limiter.Allow("192.0.2.10"); !allowed {
			t.Fatalf("request %d must be allowed", i+1)
		}
	}

	allowed, retryAfter := limiter.Allow("192.0.2.10")
	if allowed {
		t.Fatal("request above the limit must be denied")
	}

	if retryAfter <= 0 || retryAfter > 200*time.Millisecond {
		t.Fatalf("unexpected retry after value: %v", retryAfter)
	}

	// Other IPs have their own windows.
	if allowed, _ := limiter.Allow("192.0.2.11"); !allowed {
		t.Fatal("other IP must not be limited")
	}

	// The window slides, so the IP is allowed again after one period.
	time.Sleep(220 * time.Millisecond)

	if allowed, _ := limiter.Allow("192.0.2.10"); !allowed {
		t.Fatal("request must be allowed after the window")
	}
}

func TestRateLimiterConcurrent(t *testing.T) {
	const limit = 10

	limiter := newRateLimiter(limit, time.Second)

	var (
		wg      sync.WaitGroup
		allowed int64
	)

	for i := 0; i < 50; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if ok, _ := limiter.Allow("192.0.2.99"); ok {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}

	wg.Wait()

	if allowed != limit {
		t.Fatalf("allowed %d requests, expected exactly %d", allowed, limit)
	}
}
