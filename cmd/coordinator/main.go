package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"node-agent/internal/coordinator"
	"node-agent/internal/coordinator/registry"
	"node-agent/internal/coordinator/store"
)

func main() {
	addr := flag.String("addr", ":9090", "address to listen on")
	defaultModelsDir := os.Getenv("TC_MODELS_DIR")
	if defaultModelsDir == "" {
		defaultModelsDir = "./models"
	}
	modelsDir := flag.String("models-dir", defaultModelsDir, "directory containing model files")
	publicURL := flag.String("public-url", os.Getenv("TC_PUBLIC_URL"), "base URL agents use to reach this coordinator, embedded in load_model commands (env TC_PUBLIC_URL)")
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	reg := registry.New(nil)
	tokens := coordinator.NewTokenStore(nil)
	var modelStore store.ModelStore
	var taskStore store.TaskStore
	var pool *pgxpool.Pool

	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		var err error
		pool, err = pgxpool.New(ctx, dsn)
		if err != nil {
			slog.Error("open database pool failed", "err", err)
			os.Exit(1)
		}

		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = pool.Ping(pingCtx)
		cancel()
		if err != nil {
			slog.Error("database ping failed", "err", err)
			pool.Close()
			os.Exit(1)
		}

		if err := store.Migrate(ctx, pool); err != nil {
			slog.Error("database migration failed", "err", err)
			pool.Close()
			os.Exit(1)
		}

		pg := store.NewPostgres(pool)
		reg = registry.NewWithStore(nil, pg)
		tokens = coordinator.NewTokenStoreWithPersister(nil, pg)
		modelStore = pg
		taskStore = pg

		loaded, err := pg.LoadWorkers(ctx)
		if err != nil {
			slog.Error("load persisted workers failed", "err", err)
			pool.Close()
			os.Exit(1)
		}
		coordinator.RestoreWorkers(reg, loaded, time.Now())
		slog.Info("loaded persisted workers", "count", len(loaded))
	} else {
		modelStore = store.NewMemoryModelStore()
		taskStore = store.NewMemoryTaskStore()
		slog.Warn("DATABASE_URL is not set; using in-memory storage")
	}

	// Users and sessions replace the single-password AdminAuth. When a
	// database is configured, users and sessions are persisted there so a
	// coordinator restart does not log everyone out.
	var users coordinator.UserStore
	var sessions coordinator.SessionStore
	if pg, ok := modelStore.(*store.Postgres); ok {
		users = coordinator.NewPostgresUserStore(pg)
		sessions = coordinator.NewPostgresSessionStore(pg)
	} else {
		users = coordinator.NewMemoryUserStore()
		sessions = coordinator.NewMemorySessionStore()
	}

	// Seed the first admin from TC_ADMIN_PASSWORD only when no users exist.
	adminPassword := os.Getenv("TC_ADMIN_PASSWORD")
	adminEmail := os.Getenv("TC_ADMIN_EMAIL")
	if adminEmail == "" {
		adminEmail = "admin@localhost"
	}
	if adminPassword != "" {
		count, err := users.CountUsers(ctx)
		if err != nil {
			slog.Error("count users failed", "err", err)
			os.Exit(1)
		}
		if count == 0 {
			hash, err := coordinator.HashPassword(adminPassword)
			if err != nil {
				slog.Error("hash admin password failed", "err", err)
				os.Exit(1)
			}
			if _, err := users.CreateUser(ctx, adminEmail, hash, coordinator.RoleAdmin); err != nil {
				slog.Error("seed first admin failed", "err", err)
				os.Exit(1)
			}
			slog.Info("seeded first admin user", "email", adminEmail)
		}
	} else {
		slog.Warn("TC_ADMIN_PASSWORD is empty; admin login is disabled")
	}

	rateLimiter := coordinator.NewRateLimiter(10, time.Minute)

	var quota coordinator.QuotaStore
	if pg, ok := modelStore.(*store.Postgres); ok {
		quota = coordinator.NewPostgresQuotaStore(pg, taskStore)
	} else {
		quota = coordinator.NewMemoryQuotaStore()
	}

	gateway := coordinator.NewGateway(slog.Default())
	streams := coordinator.NewTaskStreams()
	srv := &http.Server{
		Addr: *addr,
		Handler: coordinator.NewHandlerWithGateway(reg, tokens, users, sessions,
			coordinator.NewModelService(modelStore, *modelsDir), gateway,
			coordinator.WithPublicURL(*publicURL), coordinator.WithRateLimiter(rateLimiter),
			coordinator.WithQuota(quota),
			coordinator.WithTasks(taskStore), coordinator.WithStreams(streams)),
	}

	// Sweeper logs status transitions. Status itself is computed on read.
	go registry.RunSweeper(ctx, reg, 5*time.Second, slog.Default())

	// The reaper marks stalled tasks failed and ends their open SSE streams.
	go coordinator.RunReaper(ctx, taskStore, nil, coordinator.ReaperConfig{
		OnTimeout: func(taskID, reason string) {
			slog.Warn("ending timed-out chat stream", "task", taskID, "reason", reason)
			streams.FailTask(taskID, reason)
		},
	})

	// Write-behind: heartbeats only mark workers dirty. This flushes the batch
	// every 15s and once more after the HTTP server has stopped accepting work.
	flushCtx, stopFlush := context.WithCancel(context.Background())
	flusherDone := make(chan struct{})
	go func() {
		defer close(flusherDone)
		registry.RunFlusher(flushCtx, reg, 15*time.Second, slog.Default())
	}()

	go func() {
		slog.Info("coordinator listening", "addr", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("coordinator shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown error", "err", err)
	}
	// WebSocket connections are hijacked, so Server.Shutdown does not touch
	// them. Close them explicitly so agents reconnect to the new process.
	gateway.CloseAll()

	// Final flush, then close the pool.
	stopFlush()
	<-flusherDone
	if pool != nil {
		pool.Close()
	}
	slog.Info("coordinator stopped")
}
