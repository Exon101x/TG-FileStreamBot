package routes

import (
	"net"
	"reflect"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

type Route struct {
	Name   string
	Engine *gin.Engine
}

func (r *Route) Init(engine *gin.Engine) {
	r.Engine = engine
}

type allRoutes struct {
	log *zap.Logger
}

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

func Load(log *zap.Logger, r *gin.Engine) {
	log = log.Named("routes")
	defer log.Sugar().Info("Loaded all API Routes")
	route := &Route{Name: "/", Engine: r}
	route.Init(r)
	Type := reflect.TypeOf(&allRoutes{log})
	Value := reflect.ValueOf(&allRoutes{log})
	for i := 0; i < Type.NumMethod(); i++ {
		Type.Method(i).Func.Call([]reflect.Value{Value, reflect.ValueOf(route)})
	}
}
