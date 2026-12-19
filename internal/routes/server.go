package routes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/admin"
	"EverythingSuckz/fsb/internal/app"
	"EverythingSuckz/fsb/internal/bot"
	"EverythingSuckz/fsb/internal/httpx"
	"EverythingSuckz/fsb/internal/links"
	"EverythingSuckz/fsb/internal/metrics"
	"EverythingSuckz/fsb/internal/store"
	"EverythingSuckz/fsb/internal/stream"
	"EverythingSuckz/fsb/internal/types"
	"EverythingSuckz/fsb/internal/utils"

	"github.com/gin-gonic/gin"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
)

// FileResource is one resolved streamable file. It hides Telegram from the
// HTTP handler so tests can use a fake source.
type FileResource struct {
	File   *types.File
	Photo  func(ctx context.Context) ([]byte, error)
	Stream func(ctx context.Context, start, end int64) (io.ReadCloser, error)
}

// FileProvider resolves a Telegram message into a streamable resource.
type FileProvider interface {
	Open(ctx context.Context, messageID int) (*FileResource, error)
}

// ServerDeps contains the dependencies of the HTTP server.
type ServerDeps struct {
	Log            *zap.Logger
	Version        string
	StartTime      time.Time
	Links          *links.Manager
	Access         *access.Manager
	Admin          *admin.Service
	AdminHTTP      *admin.HTTP
	Streams        *httpx.ActiveStreams
	RateLimiter    *httpx.RateLimiter
	TrustedProxies httpx.TrustedProxies
	Metrics        *metrics.Metrics
	Provider       FileProvider
	ReadyCheck     func(ctx context.Context) error
	Now            func() time.Time
	Store          *store.Store
	AdminListen    string
}

// Server handles stream, health, and admin routes.
type Server struct {
	deps       ServerDeps
	log        *zap.Logger
	metrics    *metrics.Metrics
	now        func() time.Time
	cookieKey  []byte
	pinLimiter *httpx.KeyLimiter
}

// NewServer creates a server handler.
func NewServer(deps ServerDeps) *Server {
	if deps.Log == nil {
		deps.Log = zap.NewNop()
	}
	if deps.Metrics == nil {
		deps.Metrics = metrics.Default
	}
	s := &Server{
		deps:       deps,
		log:        deps.Log.Named("http"),
		metrics:    deps.Metrics,
		now:        deps.Now,
		pinLimiter: httpx.NewKeyLimiter(0.2, 5, 4096, 10*time.Minute),
	}
	if s.now == nil {
		s.now = func() time.Time { return time.Now().UTC() }
	}
	if deps.StartTime.IsZero() {
		s.deps.StartTime = time.Now()
	}
	s.cookieKey = []byte(cookieSecret())
	return s
}

// Close stops background limiters.
func (s *Server) Close() {
	if s != nil && s.pinLimiter != nil {
		s.pinLimiter.Stop()
	}
}

func cookieSecret() string {
	if config.ValueOf.HashSecret != "" {
		return config.ValueOf.HashSecret
	}
	sum := sha256.Sum256([]byte(config.ValueOf.BotToken + ":" + config.ValueOf.ApiHash))
	return hex.EncodeToString(sum[:])
}

func secureCookies() bool {
	if config.ValueOf.SecureCookies {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(config.ValueOf.Host)), "https://")
}

type workerProvider struct {
	log *zap.Logger
}

func (p *workerProvider) Open(ctx context.Context, messageID int) (*FileResource, error) {
	worker := bot.GetNextWorker()
	if worker == nil {
		return nil, errors.New("no healthy worker available")
	}
	client := worker.GetClient()
	if client == nil {
		return nil, errors.New("worker client is nil")
	}
	file, err := utils.FileFromMessage(ctx, client, messageID)
	if err != nil {
		bot.ReportWorkerFailure(worker, err)
		return nil, err
	}
	bot.ReportWorkerSuccess(worker)
	return &FileResource{
		File: file,
		Photo: func(ctx context.Context) ([]byte, error) {
			return downloadPhoto(ctx, client, file.Location)
		},
		Stream: func(ctx context.Context, start, end int64) (io.ReadCloser, error) {
			refresh := func(refreshCtx context.Context) (tg.InputFileLocationClass, error) {
				utils.InvalidateFileCache(messageID, client.Self.ID)
				fresh, err := utils.FileFromMessage(refreshCtx, client, messageID)
				if err != nil {
					return nil, err
				}
				return fresh.Location, nil
			}
			return stream.NewStreamPipeWithID(ctx, client, file.Location, file.ID, start, end, p.log, refresh)
		},
	}, nil
}

// Register installs middleware and all server routes.
func (s *Server) Register(r *gin.Engine) {
	_ = r.SetTrustedProxies(nil)
	r.Use(
		httpx.RequestID(),
		httpx.ClientIPMiddleware(s.deps.TrustedProxies),
		s.metrics.Middleware(),
		httpx.AccessLog(s.deps.Log),
		httpx.Recovery(s.deps.Log),
	)
	r.GET("/", s.rootHandler)
	r.GET("/healthz", s.healthHandler)
	r.GET("/readyz", s.readyHandler)
	if s.deps.AdminHTTP != nil {
		s.deps.AdminHTTP.Register(r)
	}
	handlers := []gin.HandlerFunc{}
	if s.deps.RateLimiter != nil {
		handlers = append(handlers, s.deps.RateLimiter.RateLimitMiddleware())
	}
	handlers = append(handlers, s.streamHandler)
	r.GET("/stream/:messageID", handlers...)
	r.POST("/stream/:messageID", handlers...)
}

func (s *Server) rootHandler(c *gin.Context) {
	c.JSON(http.StatusOK, types.RootResponse{
		Message: "Server is running.",
		Ok:      true,
		Uptime:  utils.TimeFormat(uint64(time.Since(s.deps.StartTime).Seconds())),
		Version: s.deps.Version,
	})
}

func (s *Server) healthHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) readyHandler(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	if s.deps.ReadyCheck != nil {
		if err := s.deps.ReadyCheck(ctx); err != nil {
			httpx.Error(c, s.log, http.StatusServiceUnavailable, "not ready", err)
			return
		}
	}
	if s.deps.Store != nil {
		if err := s.deps.Store.Ping(ctx); err != nil {
			httpx.Error(c, s.log, http.StatusServiceUnavailable, "not ready", err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"status": "ready"})
}

func defaultDeps(log *zap.Logger, version string, start time.Time) ServerDeps {
	application := app.Default
	deps := ServerDeps{
		Log:       log,
		Version:   version,
		StartTime: start,
		Provider:  &workerProvider{log: log.Named("provider")},
	}
	if application != nil {
		deps.Links = application.Links
		deps.Access = application.Access
		deps.Admin = application.Admin
		deps.AdminHTTP = application.AdminHTTP
		deps.Streams = application.Streams
		deps.RateLimiter = application.RateLimiter
		deps.TrustedProxies = application.TrustedProxies
		deps.Store = application.Store
		deps.ReadyCheck = func(ctx context.Context) error {
			if !bot.Workers.HasHealthyWorkers() {
				return errors.New("no healthy workers")
			}
			if application.Store != nil {
				return application.Store.Ping(ctx)
			}
			return nil
		}
	}
	return deps
}

var defaultServer *Server

// Load installs the HTTP routes using the process-wide app.
func LoadWithVersion(log *zap.Logger, r *gin.Engine, version string, start time.Time) {
	deps := defaultDeps(log, version, start)
	defaultServer = NewServer(deps)
	defaultServer.Register(r)
}

// Load installs the HTTP routes using the process-wide app.
func Load(log *zap.Logger, r *gin.Engine) {
	LoadWithVersion(log, r, "", time.Now())
}

func randomCookieToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func parsePositiveInt(raw string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}
