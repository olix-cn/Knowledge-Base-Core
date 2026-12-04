package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/gin-gonic/gin"

	"knowledge-base-core/internal/application/service"
	"knowledge-base-core/internal/config"
	"knowledge-base-core/internal/container"
	"knowledge-base-core/internal/envfile"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/runtime"
	"knowledge-base-core/internal/types/interfaces"
)

func main() {
	if err := envfile.Load(); err != nil {
		fmt.Fprintf(os.Stderr, "configuration: %v\n", err)
		os.Exit(1)
	}
	logger.ConfigureFromEnv()
	if len(os.Args) > 1 && !(len(os.Args) == 2 && os.Args[1] == "serve") {
		logger.SetOutput(os.Stderr)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := runOperator(ctx, os.Args[1:], os.Stdout, os.Stderr)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// Set Gin mode
	if os.Getenv("GIN_MODE") == "release" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}
	// Mute Gin's per-route registration spam (one line per route × ~150
	// routes) — replaced by a single summary printed after router build.
	runtime.SilenceGinRouteSpam()
	// Print the env banner before container build so operators see what
	// config landed even when DB / storage init fails.
	runtime.LogStartupEnv(context.Background())
	runtime.MarkServerStarted()

	// Build dependency injection container
	c := container.BuildContainer(runtime.GetContainer())

	// Run application
	err := c.Invoke(func(
		cfg *config.Config,
		router *gin.Engine,
		resourceCleaner interfaces.ResourceCleaner,
		systemSettingSvc interfaces.SystemSettingService,
		modelCatalogSvc *service.ModelCatalogService,
		keys interfaces.TenantAPIKeyService,
	) error {
		if _, err := keys.BackfillMissingKeyHashes(context.Background()); err != nil {
			return fmt.Errorf("backfill API key hashes: %w", err)
		}
		// Create HTTP server
		server := &http.Server{
			Handler: router,
		}

		addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
		listener, err := listenWithRetry(addr, 10, 300*time.Millisecond)
		if err != nil {
			return fmt.Errorf("failed to start server: %v", err)
		}

		ctx, done := context.WithCancel(context.Background())
		modelCatalogSvc.Start(ctx)

		// Subscribe to setting changes when Redis is configured.
		if err := systemSettingSvc.SubscribeRedis(ctx); err != nil {
			logger.Warnf(ctx, "[system_settings] subscribe failed: %v", err)
		}

		signals := make(chan os.Signal, 1)
		signal.Notify(signals, shutdownSignals...)
		go func() {
			sig := <-signals
			logger.Infof(context.Background(), "Received signal: %v, starting server shutdown...", sig)

			drainBudget, cleanupBudget := runtime.ShutdownBudgets(cfg.Server.ShutdownTimeout)
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), drainBudget)
			defer shutdownCancel()

			// Second signal → force close all connections immediately.
			go func() {
				sig := <-signals
				logger.Warnf(context.Background(), "Received second signal: %v, forcing shutdown...", sig)
				server.Close()
			}()

			// Do NOT close the listener manually before Shutdown. Serve would
			// return the raw accept error ("use of closed network connection")
			// instead of ErrServerClosed, and logger.Fatalf → os.Exit(1) would
			// kill the process before ResourceCleaner runs. Shutdown closes
			// listeners first, so the port is released before the drain.
			if err := server.Shutdown(shutdownCtx); err != nil {
				logger.Errorf(context.Background(), "Server forced to shutdown: %v", err)
				server.Close()
			}

			logger.Info(context.Background(), "Cleaning up resources...")
			// Fresh context sized from the reserved slice of ShutdownTimeout.
			// Drain must not hand cleanup an already-expired context, and the
			// two slices must still add up to one supervisor grace period.
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), cleanupBudget)
			defer cleanupCancel()
			errs := resourceCleaner.Cleanup(cleanupCtx)
			if len(errs) > 0 {
				logger.Errorf(context.Background(), "Errors occurred during resource cleanup: %v", errs)
			}
			logger.Info(context.Background(), "Server has exited")
			done()
		}()

		runtime.LogGinRouteCount(context.Background())
		logger.Infof(context.Background(), "Server is running at %s", addr)
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("server error: %v", err)
		}

		<-ctx.Done()
		return nil
	})
	if err != nil {
		logger.Fatalf(context.Background(), "Failed to run application: %v", err)
	}
}
