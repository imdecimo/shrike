package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/doctor"
	"github.com/decimo/shrike/internal/healthcheck"
	"github.com/decimo/shrike/internal/httpapi"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

func main() {
	// distroless 镜像没有 shell/curl，容器健康检查由二进制自身发起。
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

	adminCount, err := queries.CountPlatformAdmins(context.Background())
	if err != nil {
		logger.Error("count platform admins failed", "error", err)
		os.Exit(1)
	}
	if adminCount == 0 && cfg.AdminBootstrapToken == "" {
		logger.Error("platform has no admin; set ADMIN_BOOTSTRAP_TOKEN to complete setup")
		os.Exit(1)
	}

	handler := httpapi.New(httpapi.Deps{
		Cfg:     cfg,
		Logger:  logger,
		Pool:    pool,
		Queries: queries,
		Preflight: preflight.Runner{
			Queries:    queries,
			CheckerDir: cfg.CheckerDir,
			PublicHost: cfg.PublicHost,
			ValidateTarget: func(row db.Target) []preflight.FieldError {
				return targetPreflightErrors(target.ValidateDB(row, cfg.CheckerDir))
			},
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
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
