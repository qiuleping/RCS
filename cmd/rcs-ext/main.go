package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/qiuleping/RCS/internal/extgw"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/logx"
	"github.com/qiuleping/RCS/internal/platform/pg"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/platform/timex"
	"github.com/qiuleping/RCS/internal/store"
)

func main() {
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-ext", cfg.LogLevel)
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
	srv := extgw.New(st, cfg.Env, logger)

	httpSrv := &http.Server{Addr: cfg.ExtAddr, Handler: srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second}
	go func() {
		logger.Info("rcs-ext listening", "addr", cfg.ExtAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("rcs-ext 退出", "err", err)
			cancel()
		}
	}()
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpSrv.Shutdown(shutdown)
	logger.Info("rcs-ext stopped")
}
