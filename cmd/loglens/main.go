package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/guanjiall/LogLens/internal/alert"
	"github.com/guanjiall/LogLens/internal/config"
	"github.com/guanjiall/LogLens/internal/server"
	"github.com/guanjiall/LogLens/internal/store"
	"github.com/guanjiall/LogLens/internal/victorialogs"
	"github.com/guanjiall/LogLens/web"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	logger := newLogger(cfg.LogLevel)

	if err := cfg.EnsureSQLiteDir(); err != nil {
		logger.Error("failed to prepare sqlite directory", "error", err)
		os.Exit(1)
	}

	st, err := store.Open(cfg.SQLitePath)
	if err != nil {
		logger.Error("failed to initialize sqlite store", "error", err, "sqlite_path", cfg.SQLitePath)
		os.Exit(1)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Warn("failed to close sqlite store cleanly", "error", err)
		}
	}()

	// 若配置了 LOGLENS_ADMIN_USERNAME 与 LOGLENS_ADMIN_PASSWORD，则幂等引导初始管理员账号。
	// 安全约束：绝不覆盖已存在的账号，且严禁在任何日志中打印密码。
	if cfg.AdminUsername != "" && cfg.AdminPassword != "" {
		passwordHash, err := server.HashPassword(cfg.AdminPassword)
		if err != nil {
			logger.Error("failed to hash initial admin password", "error", err)
			os.Exit(1)
		}
		bootCtx, bootCancel := context.WithTimeout(context.Background(), 5*time.Second)
		created, err := st.BootstrapAdmin(bootCtx, cfg.AdminUsername, passwordHash)
		bootCancel()
		if err != nil {
			logger.Error("failed to bootstrap initial admin user", "error", err, "username", cfg.AdminUsername)
			os.Exit(1)
		}
		if created {
			logger.Info("bootstrapped initial admin user", "username", cfg.AdminUsername)
		} else {
			logger.Info("initial admin user already exists; skipping bootstrap", "username", cfg.AdminUsername)
		}
	}

	vlClient := victorialogs.NewClient(victorialogs.Options{
		BaseURL:              cfg.VictoriaLogsURL,
		QueryTimeout:         cfg.QueryTimeout,
		MaxConcurrentQueries: cfg.MaxConcurrentQueries,
	})

	// 初始化并启动后台告警规则周期评估器；退出时通过 context 优雅停止，防止 goroutine 泄漏。
	alertEvaluator := alert.NewEvaluator(alert.Options{
		Store:    st,
		VL:       vlClient,
		Interval: cfg.AlertEvalInterval,
		Logger:   logger,
	})
	evalCtx, evalCancel := context.WithCancel(context.Background())
	alertEvaluator.Start(evalCtx)
	defer func() {
		evalCancel()
		alertEvaluator.Stop()
	}()

	httpServer := &http.Server{
		Addr: cfg.Addr,
		Handler: server.NewHandlerWithDeps(cfg, web.DistFS, logger, server.Dependencies{
			VictoriaLogs:   vlClient,
			Store:          st,
			AlertEvaluator: alertEvaluator,
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting LogLens server",
			"addr", cfg.Addr,
			"env", cfg.Env,
			"sqlite_path", cfg.SQLitePath,
			"version", server.Version,
		)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("server exited with error", "error", err)
			os.Exit(1)
		}
	case sig := <-sigCh:
		logger.Info("shutting down LogLens server", "signal", sig.String())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(ctx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
