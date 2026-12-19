package app

import (
	"context"
	"fmt"
	"time"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/admin"
	"EverythingSuckz/fsb/internal/httpx"
	"EverythingSuckz/fsb/internal/links"
	"EverythingSuckz/fsb/internal/metrics"
	"EverythingSuckz/fsb/internal/store"

	"go.uber.org/zap"
)

// App owns the shared services for one running process.
type App struct {
	Store          *store.Store
	Links          *links.Manager
	Access         *access.Manager
	Admin          *admin.Service
	AdminHTTP      *admin.HTTP
	Streams        *httpx.ActiveStreams
	RateLimiter    *httpx.RateLimiter
	TrustedProxies httpx.TrustedProxies
}

// Default is the process-wide app instance set by run.
var Default *App

func int64List(values []int64) []int64 {
	out := make([]int64, len(values))
	copy(out, values)
	return out
}

// New opens the store and builds all services.
func New(ctx context.Context, cfg *config.Config, log *zap.Logger) (*App, error) {
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	trusted, err := httpx.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("parse trusted proxies: %w", err)
	}
	accessMgr := access.NewManager(
		store.NewUsersRepo(st),
		int64List(cfg.OwnerIDs),
		int64List(cfg.AdminIDs),
		access.Limits{DailyLinks: cfg.DefaultDailyLinks, DailyBytes: cfg.DefaultDailyBytes},
		cfg.AdminEnabled,
	)
	linkMgr := links.NewManager(store.NewLinksRepo(st), accessMgr, cfg.LinkDefaultTTL)
	streams := httpx.NewActiveStreams(cfg.MaxActiveStreams, cfg.MaxStreamsPerIP, metrics.Default)
	rateLimiter := httpx.NewRateLimiter(cfg.RateLimitGlobalRPS, cfg.RateLimitGlobalBurst, cfg.RateLimitIPRPS, cfg.RateLimitIPBurst, metrics.Default)
	adminSvc := admin.NewService(
		store.NewAdminRepo(st),
		accessMgr,
		linkMgr,
		admin.Options{
			Enabled:       cfg.AdminEnabled,
			APIToken:      cfg.AdminAPIToken,
			SecureCookies: cfg.SecureCookies,
			Host:          cfg.Host,
			ActiveStreams: streams.Current,
		},
	)
	adminHTTP := admin.NewHTTP(adminSvc, log.Named("admin"))
	application := &App{
		Store:          st,
		Links:          linkMgr,
		Access:         accessMgr,
		Admin:          adminSvc,
		AdminHTTP:      adminHTTP,
		Streams:        streams,
		RateLimiter:    rateLimiter,
		TrustedProxies: trusted,
	}
	Default = application
	return application, nil
}

// Close stops background helpers and closes the database.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	if a.AdminHTTP != nil {
		a.AdminHTTP.Close()
	}
	if a.RateLimiter != nil {
		a.RateLimiter.Stop()
	}
	if Default == a {
		Default = nil
	}
	if a.Store != nil {
		return a.Store.Close()
	}
	return nil
}

// CleanupLoop removes expired sessions and auth rows periodically.
func (a *App) CleanupLoop(ctx context.Context, log *zap.Logger) {
	if a == nil || a.Store == nil {
		return
	}
	linksRepo := store.NewLinksRepo(a.Store)
	adminRepo := store.NewAdminRepo(a.Store)
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UTC()
			if err := linksRepo.CleanupSessions(ctx, now); err != nil && log != nil {
				log.Warn("Session cleanup failed", zap.Error(err))
			}
			if err := adminRepo.CleanupAuth(ctx, now); err != nil && log != nil {
				log.Warn("Admin auth cleanup failed", zap.Error(err))
			}
		}
	}
}
