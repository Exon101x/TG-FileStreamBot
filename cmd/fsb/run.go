package main

import (
	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/app"
	"EverythingSuckz/fsb/internal/bot"
	"EverythingSuckz/fsb/internal/cache"
	"EverythingSuckz/fsb/internal/metrics"
	"EverythingSuckz/fsb/internal/routes"
	"EverythingSuckz/fsb/internal/stream"
	"EverythingSuckz/fsb/internal/utils"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

var runCmd = &cobra.Command{
	Use:                "run",
	Short:              "Run the bot with the given configuration.",
	DisableSuggestions: false,
	RunE:               runApp,
}

var startTime time.Time = time.Now()

func runApp(cmd *cobra.Command, args []string) error {
	// initialize logger early so config loading is logged to file
	utils.InitLogger(false)
	if err := config.LoadE(utils.Logger, cmd); err != nil {
		return err
	}
	// reinitialize with correct dev mode
	utils.InitLogger(config.ValueOf.Dev)
	log := utils.Logger
	mainLogger := log.Named("Main")
	defer func() { _ = log.Sync() }()
	mainLogger.Info("Starting server")

	metrics.SetDefault(metrics.New(versionString))
	stream.ConfigureBlockCache(config.ValueOf.StreamCacheSizeMB, config.ValueOf.StreamCacheTTLSec)
	cache.InitCache(log)

	application, err := app.New(context.Background(), config.ValueOf, log)
	if err != nil {
		return err
	}
	defer func() {
		if err := application.Close(); err != nil {
			mainLogger.Warn("Failed to close application", zap.Error(err))
		}
	}()
	cleanupCtx, stopCleanup := context.WithCancel(context.Background())
	defer stopCleanup()
	go application.CleanupLoop(cleanupCtx, log.Named("cleanup"))

	router := getRouter(log)

	adminServer, adminListener, err := startAdminServer(log, config.ValueOf, metrics.Default)
	if err != nil {
		return err
	}
	if adminServer != nil {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = adminServer.Shutdown(shutdownCtx)
			_ = adminListener.Close()
		}()
		go func() {
			if err := adminServer.Serve(adminListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				mainLogger.Error("Admin listener failed", zap.Error(err))
			}
		}()
	}

	mainBot, err := bot.StartClient(log)
	if err != nil {
		return fmt.Errorf("start main bot: %w", err)
	}
	defer mainBot.Stop()
	workers, err := bot.StartWorkers(log)
	if err != nil {
		return fmt.Errorf("start workers: %w", err)
	}
	defer workers.Stop()
	workers.AddDefaultClient(mainBot, mainBot.Self)
	bot.StartUserBot(log)
	defer bot.UserBot.Stop()

	mainLogger.Info("Server started", zap.Int("port", config.ValueOf.Port))
	mainLogger.Info("File Stream Bot", zap.String("version", versionString))
	mainLogger.Sugar().Infof("Server is running at %s", config.ValueOf.Host)

	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", config.ValueOf.Port))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", config.ValueOf.Port, err)
	}
	server := &http.Server{
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.Serve(listener)
	}()

	if config.ValueOf.UsePublicIP && config.ValueOf.PublicIP != "" {
		publicPort := config.ValueOf.PublicPort()
		if !config.CheckPortAccessible(config.ValueOf.PublicIP, publicPort) {
			mainLogger.Warn("Public IP port check failed; check firewall or NAT",
				zap.String("ip", config.ValueOf.PublicIP),
				zap.Int("port", publicPort),
			)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http server failed: %w", err)
		}
	case <-ctx.Done():
		mainLogger.Info("Shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			mainLogger.Warn("Server shutdown failed", zap.Error(err))
			_ = server.Close()
		}
	}
	return nil
}

func getRouter(log *zap.Logger) *gin.Engine {
	if config.ValueOf.Dev {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	routes.LoadWithVersion(log, router, versionString, startTime)
	return router
}

func startAdminServer(log *zap.Logger, cfg *config.Config, m *metrics.Metrics) (*http.Server, net.Listener, error) {
	if strings.TrimSpace(cfg.AdminListen) == "" {
		return nil, nil, nil
	}
	mux := http.NewServeMux()
	metricsHandler := m.Handler()
	if cfg.AdminAPIToken != "" {
		metricsHandler = requireBearer(cfg.AdminAPIToken, metricsHandler)
	}
	mux.Handle("/metrics", metricsHandler)
	if cfg.AdminPprof {
		protect := func(handler http.HandlerFunc) http.Handler {
			if cfg.AdminAPIToken != "" {
				return requireBearer(cfg.AdminAPIToken, handler)
			}
			return handler
		}
		mux.Handle("/debug/pprof/", protect(pprof.Index))
		mux.Handle("/debug/pprof/cmdline", protect(pprof.Cmdline))
		mux.Handle("/debug/pprof/profile", protect(pprof.Profile))
		mux.Handle("/debug/pprof/symbol", protect(pprof.Symbol))
		mux.Handle("/debug/pprof/trace", protect(pprof.Trace))
	}
	listener, err := net.Listen("tcp", cfg.AdminListen)
	if err != nil {
		return nil, nil, fmt.Errorf("admin listener %s: %w", cfg.AdminListen, err)
	}
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Info("Admin listener started", zap.String("address", listener.Addr().String()), zap.Bool("pprof", cfg.AdminPprof))
	return server, listener, nil
}

func requireBearer(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		if header != "Bearer "+token {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
