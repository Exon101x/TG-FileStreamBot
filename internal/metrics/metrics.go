package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds the Prometheus collectors for one application instance.
type Metrics struct {
	Registry        *prometheus.Registry
	HTTPRequests    *prometheus.CounterVec
	HTTPDuration    *prometheus.HistogramVec
	ActiveStreams   prometheus.Gauge
	BytesSent       prometheus.Counter
	CacheHits       prometheus.Counter
	CacheMisses     prometheus.Counter
	TelegramCalls   *prometheus.CounterVec
	WorkerHealthy   *prometheus.GaugeVec
	RateLimitReject prometheus.Counter
	BuildInfo       *prometheus.GaugeVec
}

var Default = New("dev")

// New creates a fresh registry so tests do not collide.
func New(version string) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fsb_http_requests_total",
			Help: "HTTP requests by method, route pattern, and status.",
		}, []string{"method", "route", "status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "fsb_http_request_duration_seconds",
			Help:    "HTTP request duration by method and route pattern.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "route"}),
		ActiveStreams: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "fsb_active_streams",
			Help: "Number of active stream requests.",
		}),
		BytesSent: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "fsb_stream_bytes_sent_total",
			Help: "Total bytes sent by stream responses.",
		}),
		CacheHits: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "fsb_block_cache_hits_total",
			Help: "Block cache hits.",
		}),
		CacheMisses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "fsb_block_cache_misses_total",
			Help: "Block cache misses.",
		}),
		TelegramCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fsb_telegram_calls_total",
			Help: "Telegram API calls by operation and result.",
		}, []string{"operation", "result"}),
		WorkerHealthy: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "fsb_worker_healthy",
			Help: "Worker health, 1 when healthy.",
		}, []string{"worker"}),
		RateLimitReject: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "fsb_rate_limit_rejected_total",
			Help: "Requests rejected by rate or stream limits.",
		}),
		BuildInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "fsb_build_info",
			Help: "Build information.",
		}, []string{"version"}),
	}
	reg.MustRegister(
		m.HTTPRequests, m.HTTPDuration, m.ActiveStreams, m.BytesSent,
		m.CacheHits, m.CacheMisses, m.TelegramCalls, m.WorkerHealthy,
		m.RateLimitReject, m.BuildInfo,
	)
	m.BuildInfo.WithLabelValues(version).Set(1)
	return m
}

// SetDefault replaces the global metrics instance.
func SetDefault(m *Metrics) {
	if m != nil {
		Default = m
	}
}

// Handler returns the Prometheus scrape handler.
func (m *Metrics) Handler() http.Handler {
	if m == nil || m.Registry == nil {
		return http.NotFoundHandler()
	}
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}

// Middleware records request counts and durations.
func (m *Metrics) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if m == nil {
			return
		}
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		m.HTTPRequests.WithLabelValues(c.Request.Method, route, strconv.Itoa(c.Writer.Status())).Inc()
		m.HTTPDuration.WithLabelValues(c.Request.Method, route).Observe(time.Since(start).Seconds())
	}
}

// IncTelegram records a Telegram API call result.
func (m *Metrics) IncTelegram(operation string, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	m.TelegramCalls.WithLabelValues(operation, result).Inc()
}
