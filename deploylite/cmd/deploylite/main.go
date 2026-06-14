// Command deploylite is the DeployLite push-to-deploy orchestrator.
//
// It serves the HTTP API + dashboard, runs a single build/deploy worker
// goroutine, and seeds a default "sample" app pointing at ./sample-app.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/api"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/builder"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/config"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/deployer"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/logbus"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/queue"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Connect to Postgres and migrate.
	startCtx, cancel := context.WithTimeout(rootCtx, 30*time.Second)
	defer cancel()

	st, err := store.New(startCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := st.Migrate(startCtx); err != nil {
		return err
	}
	logger.Info("migrations applied")

	// Seed the default "sample" app.
	buildCtx, err := filepath.Abs("./sample-app")
	if err != nil {
		buildCtx = "./sample-app"
	}
	if err := st.UpsertApp(startCtx, store.App{
		Name:          "sample",
		BuildContext:  buildCtx,
		ContainerPort: 8000,
		Env:           map[string]string{},
	}); err != nil {
		return err
	}
	logger.Info("seeded app", "app", "sample", "build_context", buildCtx)

	// Wire log bus, builder, deployer, queue.
	bus := logbus.New(st.Pool())
	bld := builder.NewDockerBuilder(bus)
	dep := deployer.NewDockerDeployer(bus, cfg.DockerHost)
	q := queue.New(64, st, bld, dep, bus)

	// Start the worker goroutine.
	go q.Run(rootCtx)
	logger.Info("queue worker started")

	// HTTP server.
	srv := &api.Server{
		Store:         st,
		Bus:           bus,
		Queue:         q,
		WebhookSecret: cfg.WebhookSecret,
		Logger:        slogAdapter{logger},
	}
	httpServer := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http listening", "addr", cfg.Addr())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-rootCtx.Done():
		logger.Info("shutdown signal received")
	case err := <-errCh:
		return err
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	return httpServer.Shutdown(shutdownCtx)
}

// slogAdapter adapts *slog.Logger to the api.Logger interface.
type slogAdapter struct{ l *slog.Logger }

func (a slogAdapter) Info(msg string, kv ...any)  { a.l.Info(msg, kv...) }
func (a slogAdapter) Error(msg string, kv ...any) { a.l.Error(msg, kv...) }
