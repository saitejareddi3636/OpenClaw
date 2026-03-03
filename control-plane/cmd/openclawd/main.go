package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/openclaw/control-plane/internal/api"
	"github.com/openclaw/control-plane/internal/agents"
	"github.com/openclaw/control-plane/internal/config"
	"github.com/openclaw/control-plane/internal/events"
	"github.com/openclaw/control-plane/internal/policy"
	"github.com/openclaw/control-plane/internal/runs"
	"github.com/openclaw/control-plane/internal/sandbox"
	"github.com/openclaw/control-plane/internal/store"
	"github.com/openclaw/control-plane/internal/tools"
)

func main() {
	cfg := config.LoadFromEnv()

	logger := log.New(os.Stdout, "[openclawd] ", log.LstdFlags|log.LUTC)

	db, err := store.OpenAndMigrate(cfg.DBPath)
	if err != nil {
		logger.Fatalf("failed to open store: %v", err)
	}
	defer db.Close()

	eventStore := events.NewStore(db, logger)

	agentRegistry, err := agents.NewRegistry(cfg.AgentManifestDir, eventStore, logger)
	if err != nil {
		logger.Fatalf("failed to load agent manifests: %v", err)
	}

	policyStore, err := policy.NewStore(cfg.PolicyDir, eventStore, logger)
	if err != nil {
		logger.Fatalf("failed to load policies: %v", err)
	}

	runStore, err := runs.NewStore(db, eventStore, logger)
	if err != nil {
		logger.Fatalf("failed to init run store: %v", err)
	}

	// Sandbox client: use stub when OPENCLAW_USE_STUB_SANDBOX=1 (for demo without root).
	var sandboxClient sandbox.Client
	if os.Getenv("OPENCLAW_USE_STUB_SANDBOX") == "1" {
		sandboxClient = sandbox.NewStubClient(eventStore, logger)
		logger.Println("using stub sandbox (no real process execution)")
	} else {
		sandboxClient = sandbox.NewUnixClient(cfg.SandboxSocketPath, logger)
	}

	toolRegistry := tools.NewRegistry()
	runService := runs.NewService(runStore, agentRegistry, policyStore, sandboxClient, toolRegistry, eventStore, logger)
	runService.ReconcileStaleRuns(context.Background())

	mux := api.NewRouter(agentRegistry, policyStore, runService, toolRegistry, eventStore, logger)

	srv := &http.Server{
		Addr:         cfg.HTTPListenAddr,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		logger.Printf("starting HTTP server on %s", cfg.HTTPListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("http server failed: %v", err)
		}
	}()

	// Graceful shutdown.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Printf("server shutdown error: %v", err)
	}

	logger.Println("server stopped")
}

