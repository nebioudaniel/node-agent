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
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	reg := registry.New(nil)
	tokens := coordinator.NewTokenStore(nil)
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

		loaded, err := pg.LoadWorkers(ctx)
		if err != nil {
			slog.Error("load persisted workers failed", "err", err)
			pool.Close()
			os.Exit(1)
		}
		for _, w := range loaded {
			reg.Add(w)
		}
		slog.Info("loaded persisted workers", "count", len(loaded))
	} else {
		slog.Warn("DATABASE_URL is not set; using in-memory storage")
	}

	// TC_ADMIN_KEY protects POST /v1/join-tokens. If it is unset or empty the
	// endpoint refuses every request; an empty key is never "no auth".
	adminKey := os.Getenv("TC_ADMIN_KEY")
	if adminKey == "" {
		slog.Warn("TC_ADMIN_KEY is empty; join-token creation is disabled")
	}

	srv := &http.Server{
		Addr:    *addr,
		Handler: coordinator.NewHandler(reg, tokens, adminKey),
	}

	// Sweeper logs status transitions. Status itself is computed on read.
	go registry.RunSweeper(ctx, reg, 5*time.Second, slog.Default())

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

	// Final flush, then close the pool.
	stopFlush()
	<-flusherDone
	if pool != nil {
		pool.Close()
	}
	slog.Info("coordinator stopped")
}
