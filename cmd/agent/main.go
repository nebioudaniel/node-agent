package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"node-agent/internal/agent"
	"node-agent/internal/agent/runtime"
	"node-agent/internal/metrics"
	"node-agent/internal/server"
	"node-agent/internal/specs"
)

// version is replaced at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if code := run(); code != 0 {
		os.Exit(code)
	}
}

// envDefault returns the environment variable value for key, or fallback when
// the variable is unset or empty.
func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run() int {
	listen := flag.String("listen", "127.0.0.1:8080", "address to listen on (host:port)")
	name := flag.String("name", "", "Override reported hostname")
	coordinator := flag.String("coordinator", envDefault("TC_COORDINATOR", ""), "coordinator base URL (env TC_COORDINATOR)")
	token := flag.String("token", envDefault("TC_TOKEN", ""), "join token sent on registration (env TC_TOKEN)")
	llamaServer := flag.String("llama-server", "llama-server", "path to the llama-server binary")
	modelsDir := flag.String("models-dir", "", "directory for downloaded model files (default <data-dir>/models)")

	defaultDataDir := ""
	if dir, err := os.UserConfigDir(); err == nil {
		defaultDataDir = filepath.Join(dir, "team-compute-agent")
	}
	dataDir := flag.String("data-dir", defaultDataDir, "directory for identity.json")
	showVersion := flag.Bool("version", false, "print version and exit")

	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return 0
	}

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	if *dataDir == "" {
		slog.Error("cannot determine data directory; pass -data-dir", "err", "os.UserConfigDir failed")
		return 1
	}
	if *modelsDir == "" {
		*modelsDir = filepath.Join(*dataDir, "models")
	}

	standalone := *coordinator == ""
	if standalone {
		slog.Warn("no coordinator configured; running standalone, heartbeats disabled",
			"flag", "-coordinator", "env", "TC_COORDINATOR")
	}

	s, err := specs.Collect()
	if err != nil {
		slog.Error("collect specs failed", "err", err)
		return 1
	}
	if *name != "" {
		s.Hostname = *name
	}

	// The local /specs endpoint re-collects on every request so it always
	// reports current data. Run gets the snapshot collected above.
	collect := func() (specs.Specs, error) {
		cs, err := specs.Collect()
		if err != nil {
			return specs.Specs{}, err
		}
		if *name != "" {
			cs.Hostname = *name
		}
		return cs, nil
	}

	srv := &http.Server{
		Addr:    *listen,
		Handler: server.NewHandler(collect),
	}
	serverErr := make(chan error, 1)
	go func() {
		slog.Info("agent http server listening", "addr", *listen)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The supervisor is wired to the agent's lifetime now; Step 3.4 calls
	// Start for a model. Stop on every return path guarantees no llama-server
	// outlives the agent.
	supervisor := runtime.NewSupervisor(*llamaServer)
	defer supervisor.Stop(5 * time.Second)

	var wg sync.WaitGroup
	if !standalone {
		sampler := metrics.NewSampler("")
		wg.Add(1)
		go func() {
			defer wg.Done()
			sampler.Run(ctx, 2*time.Second)
		}()

		client := agent.NewClient(*coordinator, *dataDir, slog.Default())
		client.SetSampler(sampler)
		client.SetVersion(version)
		client.SetLoadedModels(supervisor.LoadedModels)
		wg.Add(1)
		go func() {
			defer wg.Done()
			client.Run(ctx, *token, s)
		}()

		modelStore := runtime.NewStore(*modelsDir, *coordinator, "", nil)
		modelStore.Token = client.TokenFunc()
		commands := agent.NewCommandHandler(*coordinator, slog.Default())
		commands.SetModelRuntime(modelStore, supervisor)
		wg.Add(1)
		go func() {
			defer wg.Done()
			client.RunCommands(ctx, commands)
		}()
	}

	exitCode := 0
	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	case err := <-serverErr:
		slog.Error("http server failed", "err", err)
		exitCode = 1
		stop() // cancel the root context so Run stops too
	}
	// Restore default signal handling so a second Ctrl+C force-kills a hung
	// shutdown. Safe to call more than once.
	stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed", "err", err)
		exitCode = 1
	}

	wg.Wait()
	slog.Info("agent stopped")
	return exitCode
}
