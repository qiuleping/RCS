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

	"github.com/qiuleping/RCS/internal/api"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/logx"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/platform/pg"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/platform/timex"
	"github.com/qiuleping/RCS/internal/realtime"
	"github.com/qiuleping/RCS/internal/store"
)

const version = "1.0.0"

func main() {
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-api", cfg.LogLevel)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	pool, err := pg.Connect(ctx, cfg.PGDSN, 30*time.Second)
	if err != nil {
		logger.Error("连接 PostgreSQL 失败", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	rdbClient, err := rdb.Connect(ctx, cfg.RedisAddr, cfg.RedisPass, cfg.RedisDB)
	if err != nil {
		logger.Error("连接 Redis 失败", "err", err)
		os.Exit(1)
	}
	defer rdbClient.Close()

	st := store.New(pool, rdbClient, cfg.Env)
	hub := realtime.NewHub()
	srv := api.New(st, cfg, logger, hub, version)

	httpSrv := &http.Server{Addr: cfg.APIAddr, Handler: srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		logger.Info("rcs-api listening", "addr", cfg.APIAddr, "version", version)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("rcs-api 退出", "err", err)
			cancel()
		}
	}()
	metrics.Gauge("rcs_api_up", 1)

	<-ctx.Done()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelShutdown()
	if err := httpSrv.Shutdown(shutdown); err != nil {
		logger.Warn("优雅停止失败", "err", err)
	}
	slog.Info("rcs-api stopped")
}
