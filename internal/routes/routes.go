package routes

import (
	"net"
	"sync"
	"time"

	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

// log is kept for existing package tests.
var log = zap.NewNop()

// The old helpers stay for compatibility with existing package tests. New
// routes use httpx.RateLimiter configured from app config.
var (
	globalStreamLimiter = rate.NewLimiter(rate.Every(10*time.Millisecond), 200)
	streamLimitMu       sync.Mutex
	streamLimiters      = make(map[string]*ipStreamLimiter)
)

type ipStreamLimiter struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

func allowStreamRequest(remoteAddr string) bool {
	if !globalStreamLimiter.Allow() {
		return false
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	now := time.Now()
	streamLimitMu.Lock()
	defer streamLimitMu.Unlock()
	if len(streamLimiters) > 4096 {
		for ip, entry := range streamLimiters {
			if now.Sub(entry.lastSeen) > 10*time.Minute {
				delete(streamLimiters, ip)
			}
		}
	}
	entry, ok := streamLimiters[host]
	if !ok {
		entry = &ipStreamLimiter{limiter: rate.NewLimiter(rate.Every(100*time.Millisecond), 20)}
		streamLimiters[host] = entry
	}
	entry.lastSeen = now
	return entry.limiter.Allow()
}
