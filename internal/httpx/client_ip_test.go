package httpx

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"EverythingSuckz/fsb/internal/metrics"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestClientIPTrustedAndUntrustedProxy(t *testing.T) {
	trusted, err := ParseTrustedProxies([]string{"10.0.0.0/8", "127.0.0.1"})
	if err != nil {
		t.Fatalf("parse trusted: %v", err)
	}
	cases := []struct {
		name       string
		remoteAddr string
		xff        string
		realIP     string
		want       string
	}{
		{
			name:       "untrusted peer ignores proxy headers",
			remoteAddr: "198.51.100.9:1234",
			xff:        "203.0.113.5",
			realIP:     "203.0.113.6",
			want:       "198.51.100.9",
		},
		{
			name:       "trusted peer walks XFF right to left",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.1, 203.0.113.5, 10.0.0.3",
			want:       "203.0.113.5",
		},
		{
			name:       "all trusted XFF keeps leftmost",
			remoteAddr: "10.0.0.2:1234",
			xff:        "198.51.100.1, 10.0.0.3",
			want:       "198.51.100.1",
		},
		{
			name:       "trusted peer uses X-Real-IP fallback",
			remoteAddr: "127.0.0.1:1234",
			realIP:     "203.0.113.8",
			want:       "203.0.113.8",
		},
		{
			name:       "trusted peer without headers uses peer",
			remoteAddr: "10.0.0.4:1234",
			want:       "10.0.0.4",
		},
		{
			name:       "ipv6 peer parsed",
			remoteAddr: "[2001:db8::1]:443",
			want:       "2001:db8::1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			if got := ClientIP(req, trusted); got != tc.want {
				t.Fatalf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccessLogUsesSafeFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	router := gin.New()
	router.Use(RequestID(), ClientIPMiddleware(nil), AccessLog(logger))
	router.GET("/stream/:messageID", func(c *gin.Context) {
		c.Set("fsb.link_id", int64(42))
		c.Set("fsb.user_id", int64(99))
		c.Status(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/stream/10?hash=topsecret&pin=1234", nil)
	req.RemoteAddr = "192.0.2.5:1111"
	req.Header.Set("X-Link-Pin", "9999")
	router.ServeHTTP(httptest.NewRecorder(), req)

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if fmt.Sprint(fields["route"]) != "/stream/:messageID" {
		t.Fatalf("logged route = %v", fields["route"])
	}
	if fmt.Sprint(fields["client_ip"]) != "192.0.2.5" {
		t.Fatalf("logged client_ip = %v", fields["client_ip"])
	}
	if fmt.Sprint(fields["link_id"]) != "42" || fmt.Sprint(fields["user_id"]) != "99" {
		t.Fatalf("logged ids = %v / %v", fields["link_id"], fields["user_id"])
	}
	if fmt.Sprint(fields["request_id"]) == "" {
		t.Fatal("request_id field is missing")
	}
	for key, value := range fields {
		text := fmt.Sprint(value)
		if strings.Contains(text, "topsecret") || strings.Contains(text, "1234") || strings.Contains(text, "9999") {
			t.Fatalf("log field %s leaked a secret: %q", key, text)
		}
	}
}

func TestRateLimitMiddlewareReturnsRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := metrics.New("test")
	limiter := NewRateLimiter(100, 100, 0.001, 1, m)
	defer limiter.Stop()
	router := gin.New()
	router.Use(RequestID(), ClientIPMiddleware(nil), limiter.RateLimitMiddleware())
	router.GET("/x", func(c *gin.Context) { c.Status(http.StatusOK) })
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.RemoteAddr = "192.0.2.30:1234"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if i == 0 && rec.Code != http.StatusOK {
			t.Fatalf("first request status = %d", rec.Code)
		}
		if i == 1 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("second request status = %d, want 429", rec.Code)
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatal("429 is missing Retry-After")
			}
		}
	}
}

func TestKeyLimiterEvictsBoundedMapAndCleansUp(t *testing.T) {
	l := NewKeyLimiter(1000, 1, 2, time.Hour)
	defer l.Stop()
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("first key must be allowed")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("second key must be allowed")
	}
	l.mu.Lock()
	for _, b := range l.buckets {
		b.lastSeen = time.Now().Add(-time.Minute)
	}
	l.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("existing key must be allowed after refresh")
	}
	l.mu.Lock()
	if len(l.buckets) > 2 {
		t.Fatalf("bucket map size = %d, want <= 2", len(l.buckets))
	}
	for _, b := range l.buckets {
		b.lastSeen = time.Now().Add(-2 * time.Hour)
	}
	l.mu.Unlock()
	l.Cleanup(time.Now())
	l.mu.Lock()
	if len(l.buckets) != 0 {
		t.Fatalf("buckets after cleanup = %d, want 0", len(l.buckets))
	}
	l.mu.Unlock()
}

func TestActiveStreamsGlobalAndPerIP(t *testing.T) {
	m := metrics.New("test")
	s := NewActiveStreams(2, 1, m)
	if !s.Acquire("198.51.100.1") {
		t.Fatal("first stream for IP 1 must pass")
	}
	if s.Acquire("198.51.100.1") {
		t.Fatal("second stream for IP 1 must hit per-IP limit")
	}
	if !s.Acquire("198.51.100.2") {
		t.Fatal("first stream for IP 2 must pass")
	}
	if s.Acquire("198.51.100.3") {
		t.Fatal("third stream must hit global limit")
	}
	if s.Current() != 2 {
		t.Fatalf("current = %d, want 2", s.Current())
	}
	s.Release("198.51.100.1")
	if !s.Acquire("198.51.100.3") {
		t.Fatal("released slot must be reusable")
	}
	s.Release("198.51.100.2")
	s.Release("198.51.100.3")
	if s.Current() != 0 {
		t.Fatalf("current after releases = %d, want 0", s.Current())
	}
}
