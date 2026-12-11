package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/credential"
	"github.com/decimo/shrike/internal/doctor"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/healthcheck"
	"github.com/decimo/shrike/internal/httpapi"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/submission"
	"github.com/decimo/shrike/internal/target"
	"github.com/decimo/shrike/internal/worker"
)

func main() {
	// 健康检查由二进制自身发起，不依赖镜像内的 curl 或 shell。
	// 必须在 config.Load 之前处理：该子命令只需要 HTTP_ADDR。
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck())
	}

	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		cfg, err := config.Load()
		if err != nil {
			fmt.Fprintf(os.Stderr, "配置无效: %v\n", err)
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		os.Exit(doctor.Run(ctx, cfg, os.Stdout))
	}

	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: parseLevel(cfg.LogLevel)}))
	slog.SetDefault(logger)

	if cfg.GameboxRuntime == "fake" && cfg.AppEnv == "production" {
		logger.Error("GAMEBOX_RUNTIME=fake is not allowed in production")
		os.Exit(1)
	}

	if err := store.Migrate(cfg.DatabaseURL); err != nil {
		logger.Error("database migration failed", "error", err)
		os.Exit(1)
	}
	pool, err := store.Open(context.Background(), cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	queries := db.New(pool)

	realtimeHub := realtime.New(512, 64)
	publisher := realtime.NewPublisher(realtimeHub)

	adminCount, err := queries.CountPlatformAdmins(context.Background())
	if err != nil {
		logger.Error("count platform admins failed", "error", err)
		os.Exit(1)
	}
	if adminCount == 0 && cfg.AdminBootstrapToken == "" {
		logger.Error("platform has no admin; set ADMIN_BOOTSTRAP_TOKEN to complete setup")
		os.Exit(1)
	}

	appCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var runtime gamebox.Runtime
	var dockerRT *gamebox.DockerRuntime
	if cfg.GameboxRuntime == "fake" {
		logger.Warn("using fake gamebox runtime; no containers will be created")
		runtime = gamebox.NewFake()
	} else {
		dockerRT, err = gamebox.NewDockerRuntime()
		if err != nil {
			logger.Error("docker client failed", "error", err)
			os.Exit(1)
		}
		defer func() { _ = dockerRT.Close() }()
		pingCtx, cancelPing := context.WithTimeout(context.Background(), 5*time.Second)
		if err := dockerRT.Ping(pingCtx); err != nil {
			cancelPing()
			logger.Error("docker engine unavailable; mount /var/run/docker.sock and retry", "error", err)
			os.Exit(1)
		}
		cancelPing()
		runtime = dockerRT
	}

	credKeyring, err := credential.NewKeyring(cfg.SecretKey)
	if err != nil {
		logger.Error("ssh credential keyring failed", "error", err)
		os.Exit(1)
	}
	gameboxService := gamebox.NewService(gamebox.ServiceConfig{
		Pool:        pool,
		Logger:      logger,
		Runtime:     runtime,
		Ports:       gamebox.PortPool{Start: int32(cfg.PortRangeStart), End: int32(cfg.PortRangeEnd)},
		Concurrency: cfg.GameboxConcurrency,
		Publisher:   publisher,
		Credentials: credKeyring,
	})

	keyring, err := flag.NewKeyring(cfg.SecretKey)
	if err != nil {
		logger.Error("flag keyring failed", "error", err)
		os.Exit(1)
	}
	antiCheatService := anticheat.New(queries, logger)
	roundEngine := round.New(round.Config{
		Pool: pool, Logger: logger, Gameboxes: gameboxService,
		Keyring: keyring, CheckerDir: cfg.CheckerDir, PublicHost: cfg.PublicHost,
		SettleTimeout:             time.Duration(cfg.SettleTimeoutSeconds) * time.Second,
		CheckTimeout:              10 * time.Second,
		CheckGlobalConcurrency:    64,
		CheckPerTargetConcurrency: 4,
		Publisher:                 publisher,
		Alerts:                    antiCheatService,
	})
	submissionService := submission.NewService(queries, keyring)

	// A fake runtime has no containers to smoke test, so preflight falls back to
	// configuration-only checks; flag keyring and round wiring still run.
	probe := preflight.Probe(nil)
	if dockerRT != nil {
		probe = preflight.DockerProbe{
			Runtime:      dockerRT,
			Host:         cfg.PublicHost,
			CheckerDir:   cfg.CheckerDir,
			CheckTimeout: 10 * time.Second,
			PullTimeout:  5 * time.Minute,
		}
	}

	handler := httpapi.New(httpapi.Deps{
		Cfg:         cfg,
		Logger:      logger,
		Pool:        pool,
		Queries:     queries,
		Gameboxes:   gameboxService,
		Submissions: submissionService,
		Alerts:      antiCheatService,
		Rounds:      roundEngine,
		Flags:       keyring,
		Hub:         realtimeHub,
		Preflight: preflight.Runner{
			Queries:    queries,
			CheckerDir: cfg.CheckerDir,
			PublicHost: cfg.PublicHost,
			ValidateTarget: func(row db.Target) []preflight.FieldError {
				return targetPreflightErrors(target.ValidateDB(row, cfg.CheckerDir))
			},
			Probe: probe,
		},
	})
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("http server started", "addr", cfg.HTTPAddr, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()

	if report, err := gameboxService.ReconcileAll(appCtx); err != nil {
		logger.Error("startup reconcile failed", "error", err)
	} else {
		logger.Info("startup reconcile complete",
			"checked", report.Checked, "running", report.Running, "stopped", report.Stopped,
			"missing", report.Missing, "errors", report.Errors, "orphans", len(report.Orphans))
	}

	// Checks are independent of the container lifecycle: a slow checker must
	// not starve provisioning or round chaining, and vice versa. Both workers
	// share the pool but claim only their own job kinds.
	gameWorker := worker.New(worker.Config{
		Pool: pool, Logger: logger,
		Concurrency:         cfg.WorkerConcurrency,
		PollInterval:        time.Second,
		Lease:               time.Minute,
		SkipRequeueOrphaned: true,
		Kinds: []string{
			gamebox.JobKindProvision, gamebox.JobKindStop, gamebox.JobKindTeardown,
			round.JobKindRoundStart, round.JobKindRoundSettle,
		},
		Handlers: map[string]worker.Handler{
			gamebox.JobKindProvision: gameboxService.HandleProvisionJob,
			gamebox.JobKindStop:      gameboxService.HandleTeardownJob,
			gamebox.JobKindTeardown:  gameboxService.HandleTeardownJob,
			round.JobKindRoundStart:  roundEngine.HandleStartJob,
			round.JobKindRoundSettle: roundEngine.HandleSettleJob,
		},
	})
	checkWorker := worker.New(worker.Config{
		Pool: pool, Logger: logger,
		Concurrency:         cfg.CheckWorkerConcurrency,
		PollInterval:        time.Second,
		Lease:               time.Minute,
		SkipRequeueOrphaned: true,
		Kinds:               []string{round.JobKindCheckerCheck},
		Handlers: map[string]worker.Handler{
			round.JobKindCheckerCheck: roundEngine.HandleCheckJob,
		},
	})
	if err := gameWorker.RequeueOrphaned(appCtx); err != nil {
		logger.Warn("requeue orphaned jobs failed", "error", err)
	}
	var workerWG sync.WaitGroup
	workerWG.Add(2)
	go func() {
		defer workerWG.Done()
		gameWorker.Run(appCtx)
	}()
	go func() {
		defer workerWG.Done()
		checkWorker.Run(appCtx)
	}()

	<-appCtx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
	workersDone := make(chan struct{})
	go func() {
		workerWG.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-shutdownCtx.Done():
		logger.Warn("worker shutdown timed out; in-flight jobs will be requeued after restart")
	}
}

func runHealthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	u, err := healthcheck.URL(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
		return 1
	}
	if err := healthcheck.Run(context.Background(), u); err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
		return 1
	}
	return 0
}

func parseLevel(raw string) slog.Level {
	switch raw {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// targetPreflightErrors adapts target validation errors to the preflight
// runner interface, which owns its own FieldError type.
func targetPreflightErrors(errs []target.FieldError) []preflight.FieldError {
	out := make([]preflight.FieldError, 0, len(errs))
	for _, e := range errs {
		out = append(out, preflight.FieldError{Field: e.Field, Message: e.Message})
	}
	return out
}
