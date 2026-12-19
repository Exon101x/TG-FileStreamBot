package httpx

import (
	"math"
	"net/http"
	"sync"
	"time"

	"EverythingSuckz/fsb/internal/metrics"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

type bucket struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// KeyLimiter keeps a bounded map of token buckets keyed by a string.
type KeyLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*bucket
	rps        float64
	burst      int
	maxEntries int
	ttl        time.Duration
	stop       chan struct{}
	stopOnce   sync.Once
}

// NewKeyLimiter creates a limiter with a cleanup job.
func NewKeyLimiter(rps float64, burst int, maxEntries int, ttl time.Duration) *KeyLimiter {
	if rps <= 0 {
		rps = 1
	}
	if burst < 1 {
		burst = 1
	}
	if maxEntries < 1 {
		maxEntries = 4096
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	l := &KeyLimiter{
		buckets:    make(map[string]*bucket),
		rps:        rps,
		burst:      burst,
		maxEntries: maxEntries,
		ttl:        ttl,
		stop:       make(chan struct{}),
	}
	go l.cleanupLoop()
	return l
}

func (l *KeyLimiter) cleanupLoop() {
	interval := time.Minute
	if l.ttl < interval {
		interval = l.ttl
	}
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			l.Cleanup(time.Now())
		case <-l.stop:
			return
		}
	}
}

// Cleanup removes idle buckets.
func (l *KeyLimiter) Cleanup(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, b := range l.buckets {
		if now.Sub(b.lastSeen) > l.ttl {
			delete(l.buckets, key)
		}
	}
}

// Stop ends the cleanup goroutine.
func (l *KeyLimiter) Stop() {
	l.stopOnce.Do(func() { close(l.stop) })
}

// Allow checks one request key and returns a retry delay when rejected.
func (l *KeyLimiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxEntries {
			l.evictLocked(now)
		}
		b = &bucket{limiter: rate.NewLimiter(rate.Limit(l.rps), l.burst)}
		l.buckets[key] = b
	}
	b.lastSeen = now
	if b.limiter.Allow() {
		return true, 0
	}
	return false, retryDelay(l.rps)
}

func (l *KeyLimiter) evictLocked(now time.Time) {
	for key, b := range l.buckets {
		if now.Sub(b.lastSeen) > l.ttl {
			delete(l.buckets, key)
		}
	}
	if len(l.buckets) < l.maxEntries {
		return
	}
	var oldestKey string
	var oldest time.Time
	for key, b := range l.buckets {
		if oldestKey == "" || b.lastSeen.Before(oldest) {
			oldestKey = key
			oldest = b.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

func retryDelay(rps float64) time.Duration {
	if rps <= 0 {
		return time.Second
	}
	seconds := math.Ceil(1 / rps)
	if seconds < 1 {
		seconds = 1
	}
	return time.Duration(seconds) * time.Second
}

// RateLimiter combines a global limiter and a per-IP limiter.
type RateLimiter struct {
	global    *rate.Limiter
	globalRPS float64
	perIP     *KeyLimiter
	metrics   *metrics.Metrics
}

// NewRateLimiter builds a global and per-IP limiter.
func NewRateLimiter(globalRPS float64, globalBurst int, ipRPS float64, ipBurst int, m *metrics.Metrics) *RateLimiter {
	if globalRPS <= 0 {
		globalRPS = 1
	}
	if globalBurst < 1 {
		globalBurst = 1
	}
	return &RateLimiter{
		global:    rate.NewLimiter(rate.Limit(globalRPS), globalBurst),
		globalRPS: globalRPS,
		perIP:     NewKeyLimiter(ipRPS, ipBurst, 4096, 10*time.Minute),
		metrics:   m,
	}
}

// Allow checks the global limit, then the per-IP limit.
func (l *RateLimiter) Allow(ip string) (bool, time.Duration) {
	now := time.Now()
	if !l.global.AllowN(now, 1) {
		return false, retryDelay(l.globalRPS)
	}
	if ip == "" {
		ip = "unknown"
	}
	ok, delay := l.perIP.Allow(ip)
	if !ok {
		return false, delay
	}
	return true, 0
}

// Stop releases limiter goroutines.
func (l *RateLimiter) Stop() {
	if l != nil && l.perIP != nil {
		l.perIP.Stop()
	}
}

// RateLimitMiddleware applies the limiter and returns 429 with Retry-After.
func (l *RateLimiter) RateLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := ClientIPFromContext(c)
		ok, delay := l.Allow(ip)
		if !ok {
			if l.metrics != nil {
				l.metrics.RateLimitReject.Inc()
			}
			setRetryAfter(c.Writer.Header(), delay)
			Error(c, nil, http.StatusTooManyRequests, "too many requests", nil)
			return
		}
		c.Next()
	}
}

func setRetryAfter(header http.Header, delay time.Duration) {
	seconds := int(math.Ceil(delay.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	header.Set("Retry-After", itoa(seconds))
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ActiveStreams enforces global and per-IP active stream limits.
type ActiveStreams struct {
	mu       sync.Mutex
	active   int
	perIP    map[string]int
	max      int
	maxPerIP int
	metrics  *metrics.Metrics
}

// NewActiveStreams creates a stream counter.
func NewActiveStreams(max, maxPerIP int, m *metrics.Metrics) *ActiveStreams {
	if max < 1 {
		max = 1
	}
	if maxPerIP < 1 {
		maxPerIP = 1
	}
	return &ActiveStreams{perIP: make(map[string]int), max: max, maxPerIP: maxPerIP, metrics: m}
}

// Acquire reserves one stream slot for an IP.
func (s *ActiveStreams) Acquire(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active >= s.max {
		return false
	}
	if ip == "" {
		ip = "unknown"
	}
	if s.perIP[ip] >= s.maxPerIP {
		return false
	}
	s.active++
	s.perIP[ip]++
	if s.metrics != nil {
		s.metrics.ActiveStreams.Set(float64(s.active))
	}
	return true
}

// Release frees a stream slot.
func (s *ActiveStreams) Release(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active > 0 {
		s.active--
	}
	if ip == "" {
		ip = "unknown"
	}
	if s.perIP[ip] > 0 {
		s.perIP[ip]--
		if s.perIP[ip] == 0 {
			delete(s.perIP, ip)
		}
	}
	if s.metrics != nil {
		s.metrics.ActiveStreams.Set(float64(s.active))
	}
}

// Current returns the number of active streams.
func (s *ActiveStreams) Current() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(s.active)
}

// AccessLog writes one structured log line per request. It never logs query
// strings, tokens, or PINs.
func AccessLog(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if log == nil {
			return
		}
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		fields := []zap.Field{
			zap.String("request_id", RequestIDFromContext(c.Request.Context())),
			zap.String("method", c.Request.Method),
			zap.String("route", route),
			zap.Int("status", c.Writer.Status()),
			zap.Int("bytes", c.Writer.Size()),
			zap.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000.0),
			zap.String("client_ip", ClientIPFromContext(c)),
		}
		if id := c.GetInt64("fsb.link_id"); id > 0 {
			fields = append(fields, zap.Int64("link_id", id))
		}
		if id := c.GetInt64("fsb.user_id"); id > 0 {
			fields = append(fields, zap.Int64("user_id", id))
		}
		log.Info("http request", fields...)
	}
}

// Recovery logs a panic and returns a safe JSON 500 response.
func Recovery(log *zap.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		Error(c, log, http.StatusInternalServerError, "internal server error", panicError{value: recovered})
	})
}

type panicError struct{ value any }

func (p panicError) Error() string {
	if err, ok := p.value.(error); ok {
		return "panic: " + err.Error()
	}
	return "panic"
}
